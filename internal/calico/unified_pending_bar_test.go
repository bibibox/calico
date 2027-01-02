package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestUnifiedPendingBarA1A2A3ContractsAndBehaviorJS verifies the streamlined unified
// pending queue (06a-pending-queue.js):
//  1. Extracted high-cohesion module web/js/06a-pending-queue.js (<800 lines,
//     hoisted functions / var state, zero TDZ, cache.js reversible preservation,
//     dvh max-height instead of non-inherited @property --vh, contain: layout style).
//  2. Unified single number: blocked terminal approvals join #pending-bar
//     at rank 0 (ahead of irreversible opt > reversible opt > check; pinned stays
//     independent), stream-tail .needs cards are gone, sidebar #live-count drops "N 等你",
//     and document.title / PWA badge / #gp-badge / #pending-bar / Notebook
//     all reflect the exact same count.
//  3. Focused context-jump UX: batch apply-recommended bar & inline opt/note clutter
//     are removed so users click a pending row to jump cleanly to original context
//     (and auto-close the list), while terminal approval choices remain actionable
//     in-place and "全部不处理 / Dismiss all" lives inside #pending-more-menu[popover="auto"].
func TestUnifiedPendingBarA1A2A3ContractsAndBehaviorJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");
const pqModSrc = fs.readFileSync("web/js/06a-pending-queue.js", "utf8");
const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const webCssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();

// 1) Module extraction, layout containment & dvh ghost-bar fix contracts
const pqLines = pqModSrc.split("\n").length;
assert.ok(pqLines <= 800, "06a-pending-queue.js must stay <= 800 lines, got " + pqLines);
assert.ok(!/^  (?:const|let)\s+/m.test(pqModSrc), "06a-pending-queue.js must avoid top-level const/let to prevent TDZ");
assert.ok(webCssSrc.includes("@supports (position-area: block-end)"), "popover anchor positioning gated behind @supports in web CSS");
assert.ok(!webCssSrc.includes("calc(var(--vh, 100dvh) * .46)"), ".pending-list must NOT use non-inherited @property var(--vh) which collapses to a ghost empty bar");
assert.ok(webCssSrc.includes("contain: layout style;"), ".pending-list must isolate layout/style containment");
assert.ok(!webAppSrc.includes("data-apply-recommended") && !webAppSrc.includes("data-pq-note-toggle"), "batch apply-recommended and inline note clutter must be removed");

async function runSuite(label, appSrc) {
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
  function makeEl(id = "") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id, tagName: "DIV", hidden: false, disabled: false, open: false,
      value: "", textContent: "", _innerHTML: "", className: "", title: "",
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" }, dataset: {},
      classList: makeClassList(), children: [], selectedOptions: [], options: [],
      parentElement: null, parentNode: null,
      scrollTop: 180, scrollLeft: 0, scrollHeight: 1600, clientHeight: 500,
      offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      focused: false, selectionStart: 0, selectionEnd: 0,
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.push(n); } },
      appendChild(n) { el.append(n); return n; },
      prepend(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.unshift(n); } },
      insertBefore(n) { el.append(n); return n; },
      removeChild(n) { const i = el.children.indexOf(n); if (i >= 0) el.children.splice(i, 1); return n; },
      remove() {},
      replaceChildren(...ns) { el.children = []; el.append(...ns); },
      dispatch(t, ev = {}) {
        let def = false, stop = false;
        const e = Object.assign({
          type: t, target: el,
          preventDefault() { def = true; },
          stopPropagation() { stop = true; },
          composedPath: () => [el],
          get defaultPrevented() { return def; },
          get stopped() { return stop; },
        }, ev);
        for (const fn of listeners.get(t) || []) fn(e);
        return e;
      },
      focus() { el.focused = true; sandbox.document.activeElement = el; },
      blur() { el.focused = false; },
      setSelectionRange(a, b) { el.selectionStart = a; el.selectionEnd = b; },
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el; },
      _qs: Object.create(null),
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        if (sel.includes("data-pq-note-input")) return getEl("__pq_note_input__");
        if (sel.includes("data-pq-note-toggle")) return getEl("__pq_note_toggle__");
        if (sel.startsWith("#")) return getEl(sel);
        if (!el._qs[sel]) el._qs[sel] = makeEl();
        return el._qs[sel];
      },
      querySelectorAll() { return []; },
      getBoundingClientRect: () => ({ top: 600, bottom: 640, left: 0, right: 400, width: 400, height: 40 }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }
  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const e = makeEl(sel.replace(/^#/, ""));
      e.parentElement = makeEl("parent");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }
  const threadEl = getEl("#super-thread");
  const scroller = makeEl("scroller");
  scroller.scrollTop = 180;
  scroller.scrollHeight = 1600;
  scroller.clientHeight = 500;
  threadEl.parentElement = scroller;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  const badgeCalls = [];
  const fetchCalls = [];
  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };
  const sandbox = {
    console,
    setTimeout: (fn, ms = 0) => (ms <= 500 ? setTimeout(fn, 1) : 1), clearTimeout, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math, Date, RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_3 like Mac OS X) AppleWebKit/605.1.15",
      clipboard: { writeText: async () => {} },
      setAppBadge: (n) => { badgeCalls.push(["set", n]); return Promise.resolve(); },
      clearAppBadge: () => { badgeCalls.push(["clear"]); return Promise.resolve(); },
    },
    localStorage,
    sessionStorage: localStorage,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async (url, init = {}) => {
      const body = init.body ? JSON.parse(init.body) : null;
      fetchCalls.push({ url, method: init.method || "GET", body });
      const mk = (d, status = 200) => ({ ok: status >= 200 && status < 300, status, headers: { get: () => "application/json" }, json: async () => d, text: async () => JSON.stringify(d) });
      if (url === "/api/super/ask/answer") return mk({ ok: true });
      if (url === "/api/super/say") return mk({ entry: "e999", trigger: "t999", picked: !!body?.pick, in_place: !!body?.in_place });
      if (url === "/api/super/dismiss" || url === "/api/super/dismiss-all") return mk({ ok: true, count: 1 });
      return mk({}, 401);
    },
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: makeEl("html"),
      body: makeEl("body"),
      hidden: false,
      title: "Calico",
      activeElement: null,
      head: makeEl("head"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => { const e = makeEl(); e.tagName = tag.toUpperCase(); return e; },
      createDocumentFragment: () => makeEl("frag"),
      addEventListener() {},
      removeEventListener() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    innerWidth: 1280, innerHeight: 860,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    "globalThis.__pqTest = {",
    "  setSup: (s) => { sup = normSup(s); },",
    "  setState: (st) => { localState = st; state = mergedState(); },",
    "  setView: (v) => { view = v; },",
    "  setDrawers: (th, wk) => { activeThreadRoot = th; activeWorkerKey = wk; },",
    "  getDrawers: () => ({ activeThreadRoot, activeWorkerKey }),",
    "  setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); },",
    "  getPendingOpen: () => pendingOpen, getState: () => state,",
    "  unifiedPendingQueue, unifiedPendingCount,",
    "  renderSuper, renderSide, renderPendingBar, syncNavPendingBadge,",
    "  answerPendingAsk,",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0);
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = sandbox.__pqTest;
  sandbox.CalicoI18n.setLang("zh");
  T.setView("calico");

  const now = Date.now();
  const ts = (m) => new Date(now - m * 60000).toISOString();

  // Seed: 1 blocked worker (ask) + 1 irreversible opt + 2 reversible opts + 1 check = 5 active pending (plus 1 separate pinned item).
  // The Hub's state.todo carries them in queue order: dialogs, then opt (newest first), then check.
  const askDialog = {
    id: "dlg-1",
    question: "Run deployment dry-run command?",
    choices: [
      { text: "1", label: "Allow once", current: true, keys: ["enter"] },
      { text: "2", label: "Deny", keys: ["down", "enter"] },
    ],
  };
  // As session_actions.go judges them: workers' own local Codex / Claude Code panes (paneActions) and their runs live there (workerActions).
  const workerPaneActs = { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", suggest: true };
  const liveWorkerActs = { read: true, terminal: true, interrupt: true, approve: true, send: "worker" };
  T.setState({
    ok: true,
    agents: [
      { pane_id: "w8:p1", name: "deploy-wk", label: "部署检查", kind: "codex", status: "blocked", is_agent: true, cwd: "/repo", created_at: ts(2), actions: workerPaneActs },
      { pane_id: "w9:p1", name: "bench-wk", label: "压测中", kind: "claude", status: "working", is_agent: true, cwd: "/repo", created_at: ts(5), actions: workerPaneActs },
    ],
    shells: [],
    machines: [],
    todo: [
      { id: "ask:w8:p1", kind: "ask", pane_id: "w8:p1", name: "deploy-wk", at: ts(2), summary: "", ask: askDialog },
      { id: "e3", at: ts(4), summary: "清理旧分支？", topic: "分支维护", options: ["清理", "保留"], kind: "opt" },
      { id: "e2", at: ts(6), summary: "去重阈值定 0.85？", topic: "语料去重", options: ["0.85", "0.9"], kind: "opt" },
      { id: "e1", at: ts(10), summary: "是否合并上线 v1.5？", topic: "正式发版", options: ["上线", "再等等"], kind: "opt" },
      { id: "e4", at: ts(3), summary: "控制台手动续签证书", topic: "证书", check: true, kind: "check" },
    ],
    todo_count: 5,
  });
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e1", role: "calico", text: "是否合并上线 v1.5？", topic: "正式发版", at: ts(10), options: ["上线", "再等等"] },
      { id: "e2", role: "calico", text: "去重阈值定 0.85？", topic: "语料去重", at: ts(6), options: ["0.85", "0.9"] },
      { id: "e3", role: "calico", text: "清理旧分支？", topic: "分支维护", at: ts(4), options: ["清理", "保留"] },
      { id: "e4", role: "calico", text: "控制台手动续签证书", topic: "证书", at: ts(3), check: true },
      { id: "e5", role: "calico", text: "架构备忘文档", topic: "架构", at: ts(1) },
    ],
    pending: [
      { id: "e1", at: ts(10), summary: "是否合并上线 v1.5？", topic: "正式发版", options: ["上线", "再等等"], kind: "opt" },
      { id: "e2", at: ts(6), summary: "去重阈值定 0.85？", topic: "语料去重", options: ["0.85", "0.9"], kind: "opt" },
      { id: "e3", at: ts(4), summary: "清理旧分支？", topic: "分支维护", options: ["清理", "保留"], kind: "opt" },
      { id: "e4", at: ts(3), summary: "控制台手动续签证书", topic: "证书", check: true, kind: "check" },
    ],
    pinned: [
      { id: "e5", at: ts(1), summary: "架构备忘文档", topic: "架构", role: "calico" },
    ],
    workers: [
      { name: "deploy-wk", label: "部署检查", kind: "codex", pane_id: "w8:p1", status: "blocked", topic: "正式发版", created_at: ts(2), actions: liveWorkerActs },
      { name: "bench-wk", label: "压测中", kind: "claude", pane_id: "w9:p1", status: "working", created_at: ts(5), actions: liveWorkerActs },
    ],
  });

  T.renderSide();
  T.renderSuper({ force: true });

  // ── A1: Single unified count (5, excluding pinned e5) & priority order & zero duplicate stream/sidebar reminders ──
  const q = T.unifiedPendingQueue();
  assert.deepEqual(q.map((x) => x.id), ["ask:w8:p1", "e3", "e2", "e1", "e4"], label + ": priority order ask > opt (newest first) > check");
  assert.equal(T.unifiedPendingCount(), 5, label + ": unified count is 5 (pinned excluded)");
  const hubState = T.getState(), hubTodo = hubState.todo;
  T.setState({ ...hubState, todo: [...hubTodo.slice(1), { ...hubTodo[0], blocked_kind: "router" }] });
  assert.deepEqual(T.unifiedPendingQueue().map((x) => x.id), ["e3", "e2", "e1", "e4", "ask:w8:p1"], label + ": the queue keeps the Hub's order, a dialog the assistant may answer last");
  T.setState(hubState);
  assert.equal(sandbox.document.title, "(5) Calico", label + ": title shows unified 5");
  assert.deepEqual(badgeCalls[badgeCalls.length - 1], ["set", 5], label + ": PWA app badge shows unified 5");
  assert.equal(getEl("#gp-badge").textContent, "5", label + ": sidebar message counter shows unified 5");
  assert.ok(!getEl("#live-count").textContent.includes("等你"), label + ": sidebar working count removes duplicate 等你 suffix");
  assert.ok(!threadEl.innerHTML.includes('class="needs"'), label + ": main stream no longer pins duplicate .needs approval cards");
  assert.ok(getEl("#pending-bar").innerHTML.includes('class="pending-count">5<'), label + ": bottom pending bar shows unified 5");
  assert.equal(getEl("#open-notes-dot").hidden, false, label + ": Notebook dot reflects unified pending");
  assert.equal(getEl("#open-notes-btn").dataset.pendingCount, "5", label + ": Notebook button tracks unified count 5");

  // ── Streamlined expanded list: NO batch apply-recommended / inline opt / inline note clutter ──
  T.setPendingOpen(true);
  const listHtml = getEl("#pending-list").innerHTML;
  assert.ok(!listHtml.includes("data-apply-recommended"), label + ": batch apply-recommended bar removed");
  assert.ok(!listHtml.includes("data-pq-opt-entry"), label + ": inline opt pills removed from pending list (jump to context instead)");
  assert.ok(!listHtml.includes("data-pq-note-toggle"), label + ": inline note toggle removed from pending list");
  assert.ok(listHtml.includes('id="pending-more-btn"') && listHtml.includes('id="pending-more-menu" popover="auto"') && listHtml.includes(">全部不处理<"), label + ": 全部不处理 tucked inside native popover menu");
  assert.ok(listHtml.includes('data-ask-pane="w8:p1" data-ask-id="dlg-1"') && listHtml.includes('data-choice="0"') && listHtml.includes("Allow once"), label + ": blocked terminal approval exposes inline choice buttons");
  assert.ok(listHtml.includes('data-goto-pending="e1"') && listHtml.includes('data-dismiss="e1"'), label + ": Calico opt row exposes direct context jump & done control");

  // A pane whose actions don't say approve (an old sample, a read-only one) shows its answers disabled, as
  // answerAsk refuses them, and keeps the jump; that change alone re-renders the open list, both ways.
  const askPane = q[0].agent, askPaneActs = askPane.actions;
  askPane.actions = { read: true };
  T.renderPendingBar({ skipJump: true });
  const roHtml = getEl("#pending-list").innerHTML;
  assert.ok(roHtml.includes('data-choice="0" disabled>') && roHtml.includes('data-k="esc" disabled>'), label + ": a read-only pane's choice and Esc buttons are disabled");
  assert.ok(/class="pending-jump" data-pq-open-worker="w8:p1" title="[^"]*">/.test(roHtml), label + ": a read-only pane's ask row still opens its context");
  askPane.actions = askPaneActs;
  T.renderPendingBar({ skipJump: true });
  assert.ok(getEl("#pending-list").innerHTML.includes('data-choice="0">'), label + ": approve back re-renders the answers enabled");

  // An answer being typed is put back, focus and all, each time the list is drawn again.
  const draft = { value: "中号", dataset: { draft: JSON.stringify(["w8:p1", "", "dlg-1"]) }, isConnected: false, selectionStart: 1, selectionEnd: 2 };
  const fresh = { value: "", dataset: draft.dataset, focus() { this.on = true; }, setSelectionRange(...r) { this.range = r; } };
  getEl("#pending-wrap").dispatch("input", { target: draft });
  getEl("#pending-list").querySelectorAll = () => [fresh];
  sandbox.document.activeElement = draft;
  q[0].asking.freeform = true;
  T.renderPendingBar({ skipJump: true });
  assert.ok(getEl("#pending-list").innerHTML.includes('data-draft="' + draft.dataset.draft.replace(/"/g, "&quot;") + '"'), label + ": its input names its draft");
  assert.deepEqual([fresh.value, fresh.on, fresh.range], ["中号", true, [1, 2]], label + ": the draft is back");
  getEl("#pending-wrap").dispatch("input", { target: { value: "", dataset: draft.dataset } });
  getEl("#pending-list").querySelectorAll = () => [];
  sandbox.document.activeElement = null;
  delete q[0].asking.freeform;
  T.renderPendingBar({ skipJump: true });

  // A terminal approval choice goes to the Hub as (dialog id, choice index) in-place, without closing drawers or jumping;
  // the Hub checks the dialog and types the keys.
  T.setDrawers("e1", "bench-wk");
  scroller.scrollTop = 180;
  fetchCalls.length = 0;
  // Background GETs (e.g. /api/agent-plugins) may land here; only POSTs are approval submissions.
  const posts = () => fetchCalls.filter((c) => c.method === "POST");
  await T.answerPendingAsk("w8:p1", 1, "", "dlg-0");
  assert.equal(posts().length, 0, label + ": a click from an older dialog id is refused without a request");
  await T.answerPendingAsk("w8:p1", 1, "");
  assert.deepEqual(posts().map((c) => [c.url, c.body]), [["/api/super/ask/answer", { pane: "w8:p1", id: "dlg-1", choice: 1 }]], label + ": terminal approval choice posts the dialog id and choice, never raw keys");
  assert.ok(getEl("#pending-list").innerHTML.includes('data-choice="0" disabled>'), label + ": answered dialog's button keeps its id and stays disabled until the Hub's queue moves on");
  await T.answerPendingAsk("w8:p1", 0, "");
  assert.equal(posts().length, 1, label + ": a second click on the same dialog is ignored while it is answered");
  assert.equal(scroller.scrollTop, 180, label + ": terminal approval answer must NOT jump #super-thread");
  assert.deepEqual(T.getDrawers(), { activeThreadRoot: "e1", activeWorkerKey: "bench-wk" }, label + ": terminal approval answer must NOT close drawers");

  // Clicking a pending row closes the list and jumps to original message
  const gotoBtn = makeEl("goto-e1");
  gotoBtn.dataset.gotoPending = "e1";
  gotoBtn.closest = (sel) => (sel === "[data-goto-pending]" ? gotoBtn : null);
  getEl("#pending-wrap").dispatch("click", { target: gotoBtn });
  assert.equal(T.getPendingOpen(), false, label + ": clicking a pending row auto-closes pending list");

  // EN copy parity (2 items so expanded list stays open)
  sandbox.CalicoI18n.setLang("en");
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [
      { id: "e20", role: "calico", text: "Use 0.85 threshold?", at: ts(2), options: ["0.85", "0.9"] },
      { id: "e21", role: "calico", text: "Confirm cert renewal", at: ts(1), check: true },
    ],
    pending: [
      { id: "e20", at: ts(2), summary: "Use 0.85 threshold?", options: ["0.85", "0.9"], kind: "opt" },
      { id: "e21", at: ts(1), summary: "Confirm cert renewal", check: true, kind: "check" },
    ],
    pinned: [],
    workers: [],
  });
  T.setState({ ok: true, agents: [], shells: [], machines: [], todo: [
    { id: "e20", at: ts(2), summary: "Use 0.85 threshold?", options: ["0.85", "0.9"], kind: "opt" },
    { id: "e21", at: ts(1), summary: "Confirm cert renewal", check: true, kind: "check" },
  ] });
  T.setPendingOpen(true);
  const enList = getEl("#pending-list").innerHTML;
  assert.ok(enList.includes("Dismiss all") && !enList.includes("Apply ") && !enList.includes("Add note"), label + ": EN streamlined pending list copy parity: " + enList);
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL UNIFIED PENDING BAR A1-A3 TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("unified pending bar A1-A3 test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL UNIFIED PENDING BAR A1-A3 TESTS PASSED") {
		t.Fatalf("unified pending bar A1-A3 test exited without completion marker:\n%s", string(out))
	}
	t.Logf("%s", string(out))
}

// TestPendingQueueRouterLoginToggleAndDetailPeekJS verifies P1 fixes in
// web/app.js:
//  1. isRouterLogin propagation, for a dialog the Hub marks sign_in, from
//     blockedAskPendingItems into #pending-bar and #pending-list (label
//     switches from 终端审批 to 底层引擎待登录 / CLI sign-in needed, expanded
//     body renders .ask-login-hint + login-retry + terminal entry button,
//     and loading -> login transition bypasses stale head/list caches).
//  2. Clicking [data-toggle-pending] calls stopPropagation() so document
//     outside-click listeners never collapse it on the same tick, and both
//     .pending-main and .pending-more buttons keep accurate aria-expanded &
//     aria-controls="pending-list".
//  3. A blocked router pane opens in its terminal where the chat cannot answer
//     its dialog (a sign-in page, or one with no card), else in the chat.
//  4. A look at a terminal lasts for that visit: each pane and worker opens in
//     the default view, which in developer mode is the one set in settings.
func TestPendingQueueRouterLoginToggleAndDetailPeekJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

async function runSuite(label, appSrc) {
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
  const docListeners = new Map();
  const winListeners = new Map();
  const openedES = [];

  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id, tagName, hidden: false, disabled: false, open: false,
      value: "", textContent: "", _innerHTML: "", className: "", title: "",
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" }, dataset: {},
      classList: makeClassList(), children: [], selectedOptions: [], options: [],
      parentElement: null, parentNode: null,
      scrollTop: 0, scrollLeft: 0, scrollHeight: 800, clientHeight: 500,
      offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.push(n); } },
      appendChild(n) { el.append(n); return n; },
      prepend(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.unshift(n); } },
      removeChild(n) { const i = el.children.indexOf(n); if (i >= 0) el.children.splice(i, 1); return n; },
      remove() {},
      replaceChildren(...ns) { el.children = []; el.append(...ns); },
      dispatch(t, ev = {}) {
        let def = false, stop = false;
        const e = Object.assign({
          type: t, target: el,
          preventDefault() { def = true; },
          stopPropagation() { stop = true; },
          composedPath: () => [el],
          get defaultPrevented() { return def; },
          get stopped() { return stop; },
        }, ev);
        for (const fn of listeners.get(t) || []) fn(e);
        if (!stop) {
          for (const fn of docListeners.get(t) || []) fn(e);
        }
        return e;
      },
      focus() { sandbox.document.activeElement = el; },
      blur() {},
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el; },
      _qs: Object.create(null),
      _qsa: Object.create(null),
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        if (el._qs[sel]) return el._qs[sel];
        if (sel.startsWith("#")) return getEl(sel);
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      getBoundingClientRect: () => ({ top: 600, bottom: 640, left: 0, right: 400, width: 400, height: 40 }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const e = makeEl(sel.replace(/^#/, ""));
      e.parentElement = makeEl("parent");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }

  // Wire #mode-seg buttons (chat / screen / log) so applyMode updates them directly.
  const modeChatBtn = makeEl("mode-chat", "BUTTON"); modeChatBtn.dataset.mode = "chat";
  const modeScreenBtn = makeEl("mode-screen", "BUTTON"); modeScreenBtn.dataset.mode = "screen";
  const modeLogBtn = makeEl("mode-log", "BUTTON"); modeLogBtn.dataset.mode = "log";
  const modeSegButtons = [modeChatBtn, modeScreenBtn, modeLogBtn];

  // Wire #pending-bar to expose both toggle buttons through querySelectorAll("[data-toggle-pending]").
  const barEl = getEl("#pending-bar");
  const toggleMainBtn = makeEl("pq-main-btn", "BUTTON");
  const toggleMoreBtn = makeEl("pq-more-btn", "BUTTON");
  barEl._qsa["[data-toggle-pending]"] = [toggleMainBtn, toggleMoreBtn];
  barEl._qs["[data-toggle-pending]"] = toggleMainBtn;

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
    close() { this.closed = true; }
  }

  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };

  let curHash = "#/calico";
  const locationObj = {
    get hash() { return curHash; },
    set hash(v) {
      const next = String(v || "");
      if (next === curHash) return;
      curHash = next;
      locationObj.href = "http://127.0.0.1:7788/" + next;
      for (const fn of winListeners.get("hashchange") || []) fn({ type: "hashchange" });
    },
    origin: "http://127.0.0.1:7788",
    href: "http://127.0.0.1:7788/#/calico",
    pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788",
  };

  const sandbox = {
    console,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math, Date, RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: locationObj,
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
      clipboard: { writeText: async () => {} },
    },
    localStorage,
    sessionStorage: localStorage,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async () => {
      const obj = { ok: true, agents: [], shells: [], machines: [], router: { status: "idle", alive: true }, workers: [], entries: [], pending: [] };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => obj, text: async () => JSON.stringify(obj) };
    },
    EventSource: FakeEventSource,
    document: {
      documentElement: makeEl("html"),
      body: makeEl("body"),
      hidden: false,
      title: "Calico",
      activeElement: null,
      head: makeEl("head"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: (sel) => (sel === "#mode-seg button" ? modeSegButtons : []),
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl(tag, tag.toUpperCase()),
      createDocumentFragment: () => makeEl("frag"),
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener() {},
    },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatchEvent() { return true; },
    innerWidth: 1280, innerHeight: 860,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    "globalThis.__p1Test = {",
    "  setSup: (s) => { sup = normSup(s); },",
    "  setState: (st) => { localState = st; state = mergedState(); },",
    "  setView: (v) => { view = v; },",
    "  getView: () => view,",
    "  getCurrent: () => current,",
    "  getPendingOpen: () => pendingOpen,",
    "  setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); },",
    // Calico queues a pane's dialog in the Hub's state.todo; ask stays empty until its screen is read.
    "  setAsk: (pane, a) => { localState = { ...localState, todo: [{ kind: 'ask', id: 'ask:' + pane, pane_id: pane, ...(a ? { ask: a } : {}) }] }; state = mergedState(); },",
    "  dropAsk: () => { localState = { ...localState, todo: [] }; state = mergedState(); },",
    "  blockedAskPendingItems, renderPendingBar, openPendingAskContext, openDetailScreenPeek, resolveSuperBusy,",
    "  curMode, setMode, route, prefs, store,",
    "  getDetailPeekMode: () => detailPeekMode,",
    "};",
  ].join("\n");
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(marker, hook + "\n})();");
  assert.notEqual(instrumented, appSrc, label + ": boot() tail marker must be present");
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(instrumented, ctx, { filename: label });
  const T = sandbox.__p1Test;

  // ── 2. isRouterLogin propagation, cache invalidation (loading -> login), ZH/EN copy ──
  sandbox.CalicoI18n.setLang("zh");
  T.store.set("devMode", false);
  T.setView("calico");
  const ts = new Date().toISOString();
  T.setState({
    ok: true,
    agents: [
      { pane_id: "w1:p1", name: "calico", kind: "codex", status: "blocked", is_agent: true, cwd: "/repo", created_at: ts },
      { pane_id: "w2:p1", name: "wk-normal", kind: "claude", status: "working", is_agent: true, cwd: "/repo", created_at: ts },
    ],
    shells: [],
    machines: [],
  });
  T.setSup({ router: { alive: true, status: "blocked", kind: "codex" }, entries: [], pending: [], pinned: [], workers: [] });

  // First render while the queued dialog's screen is not read yet (not yet classified as login).
  T.setAsk("w1:p1", null);
  T.renderPendingBar();
  assert.ok(barEl.innerHTML.includes("终端审批"), label + ": loading router ask initially renders fallback 终端审批");

  // Once Codex first-run login screen arrives, bar and expanded list must immediately switch to router-login presentation.
  T.setAsk("w1:p1", {
    sign_in: true,
    question: "Choose how you want to use Codex.",
    screen: "Choose how you want to use Codex.\n› Sign in with ChatGPT\n  Sign in with Device Code\n  Use an API key",
    choices: [
      { text: "1", label: "Sign in with ChatGPT", current: true, keys: ["enter"] },
      { text: "2", label: "Use an API key", keys: ["down", "enter"] },
    ],
  });
  const items = T.blockedAskPendingItems();
  assert.equal(items.length, 1, label + ": one blocked router ask item");
  assert.equal(items[0].isRouterLogin, true, label + ": isRouterLogin must be propagated on pending ask item");
  assert.equal(items[0].who, "Codex CLI", label + ": router login item uses Codex CLI title");
  assert.ok(items[0].loginHint.includes("ask-login-hint") && items[0].loginHint.includes('data-act="login-retry"'), label + ": loginHint HTML propagated");

  T.renderPendingBar();
  assert.ok(barEl.innerHTML.includes("Codex CLI") && barEl.innerHTML.includes("底层引擎待登录"), label + ": collapsed bar switches from 终端审批 to 底层引擎待登录");
  assert.ok(!barEl.innerHTML.includes("终端审批"), label + ": collapsed bar must not hardcode 终端审批 for router login");
  assert.ok(
    barEl.innerHTML.includes('class="pending-main" data-toggle-pending data-pq-ask-pane="w1:p1" aria-expanded="false" aria-controls="pending-list"'),
    label + ": ask .pending-main carries aria-expanded and aria-controls",
  );
  assert.ok(
    barEl.innerHTML.includes('class="pending-more" data-toggle-pending aria-expanded="false" aria-controls="pending-list"'),
    label + ": .pending-more carries aria-expanded and aria-controls",
  );

  // ── 3. Clicking [data-toggle-pending] stops propagation & keeps both aria-expanded in sync ──
  // Simulate a detached/outside target so document click listener WOULD collapse if stopPropagation() were missing.
  const toggleClickTarget = makeEl("detached-toggle", "BUTTON");
  toggleClickTarget.closest = (sel) => (sel === "[data-toggle-pending]" ? toggleClickTarget : null);
  const evOpen = getEl("#pending-wrap").dispatch("click", { target: toggleClickTarget, composedPath: () => [toggleClickTarget] });
  assert.equal(evOpen.defaultPrevented, true, label + ": toggle click calls preventDefault()");
  assert.equal(evOpen.stopped, true, label + ": toggle click calls stopPropagation()");
  assert.equal(T.getPendingOpen(), true, label + ": pending list stays open (not collapsed by document outside-click)");
  assert.equal(toggleMainBtn.getAttribute("aria-expanded"), "true", label + ": .pending-main aria-expanded syncs to true");
  assert.equal(toggleMoreBtn.getAttribute("aria-expanded"), "true", label + ": .pending-more aria-expanded syncs to true");

  const listHtml = getEl("#pending-list").innerHTML;
  assert.ok(listHtml.includes("Codex CLI") && listHtml.includes("底层引擎待登录"), label + ": expanded row shows Codex CLI + 底层引擎待登录");
  assert.ok(!listHtml.includes("终端审批"), label + ": expanded row must not hardcode 终端审批 for router login");
  assert.ok(listHtml.includes('class="ask-login-hint"') && listHtml.includes("该引擎可能未登录"), label + ": expanded body renders login guidance hint");
  assert.ok(listHtml.includes('data-act="login-retry"') && listHtml.includes("我已登录，重试"), label + ": expanded body renders login-retry button");
  assert.ok(listHtml.includes('data-pq-open-worker="w1:p1"') && listHtml.includes("查看终端"), label + ": expanded body includes terminal entry button");

  // EN parity check while expanded.
  sandbox.CalicoI18n.setLang("en");
  T.renderPendingBar();
  assert.ok(barEl.innerHTML.includes("CLI sign-in needed"), label + ": EN bar shows CLI sign-in needed");
  assert.ok(getEl("#pending-list").innerHTML.includes("Signed in — Retry") && getEl("#pending-list").innerHTML.includes("View terminal"), label + ": EN expanded list shows retry + View terminal");
  sandbox.CalicoI18n.setLang("zh");
  T.renderPendingBar();

  // Second click collapses and resets both aria-expanded attributes to "false".
  const evClose = getEl("#pending-wrap").dispatch("click", { target: toggleClickTarget, composedPath: () => [toggleClickTarget] });
  assert.equal(evClose.stopped, true, label + ": collapse click also calls stopPropagation()");
  assert.equal(T.getPendingOpen(), false, label + ": second click collapses pending list");
  assert.equal(toggleMainBtn.getAttribute("aria-expanded"), "false", label + ": .pending-main aria-expanded resets to false");
  assert.equal(toggleMoreBtn.getAttribute("aria-expanded"), "false", label + ": .pending-more aria-expanded resets to false");

  // ── 4. Non-devMode blocked router detail opens in detailPeekMode="screen" ──
  assert.equal(T.prefs.devMode(), false, label + ": devMode is OFF");
  openedES.length = 0;
  T.openPendingAskContext("w1:p1");
  assert.equal(locationObj.hash, "#/p/w1%3Ap1", label + ": navigates to router pane hash");
  assert.equal(T.getView(), "pane", label + ": enters pane view");
  assert.equal(T.getCurrent(), "w1:p1", label + ": current pane is router pane");
  assert.equal(T.getDetailPeekMode(), "screen", label + ": detailPeekMode enters screen peek");
  assert.equal(T.curMode(), "screen", label + ": curMode resolves to screen without devMode");
  assert.equal(getEl("#viewer").dataset.mode, "screen", label + ": #viewer switches to screen mode");
  assert.equal(getEl("#mode-seg").hidden, false, label + ": #mode-seg is visible so user is not locked out of switching");
  assert.equal(modeChatBtn.hidden, false, label + ": chat tab stays available");
  assert.equal(modeLogBtn.hidden, true, label + ": log tab stays hidden when devMode is OFF");
  assert.ok(openedES.some((es) => es.url.includes("/api/panes/w1%3Ap1/stream?mode=screen")), label + ": opens live /stream?mode=screen");

  // User can switch back to chat cleanly via setMode("chat").
  T.setMode("chat");
  assert.equal(T.curMode(), "chat", label + ": switching to chat exits screen peek");
  assert.equal(T.getDetailPeekMode(), "", label + ": detailPeekMode clears on chat switch");
  assert.equal(getEl("#mode-seg").hidden, true, label + ": #mode-seg hides again in chat mode when devMode is OFF");

  // Navigating away clears peek state; direct navigation to blocked router pane also peeks screen.
  locationObj.hash = "#/calico";
  assert.equal(T.getView(), "calico", label + ": returned to calico view");
  assert.equal(T.getDetailPeekMode(), "", label + ": leaving pane clears detailPeekMode");
  locationObj.hash = "#/p/w1%3Ap1";
  assert.equal(T.curMode(), "screen", label + ": direct #/p/<routerPane> while blocked enters screen peek in non-devMode");
  assert.equal(getEl("#mode-seg").hidden, false, label + ": direct blocked router entry reveals #mode-seg");

  // A dialog the chat's card can answer opens there; its terminal is one button away.
  locationObj.hash = "#/calico";
  T.setAsk("w1:p1", { question: "Pick a branch", choices: [{ text: "1", label: "main", keys: ["enter"] }, { text: "2", label: "dev", keys: ["down", "enter"] }] });
  T.openPendingAskContext("w1:p1");
  assert.equal(T.curMode(), "chat", label + ": a dialog with a card opens in the chat");
  T.openPendingAskContext("w1:p1", true);
  assert.equal(T.curMode(), "screen", label + ": its terminal button opens the terminal");

  // With no card, the chat's own row leads to the terminal, and so does the pane's page.
  locationObj.hash = "#/calico";
  const blocked = { status: "blocked", pane_id: "w1:p1" };
  assert.equal(T.resolveSuperBusy(blocked, []).termPane, "", label + ": a card is queued, no link of its own");
  T.dropAsk();
  const busy = T.resolveSuperBusy(blocked, []);
  assert.deepEqual([busy.text, busy.termPane], ["Calico 停在一个对话框上", "w1:p1"], label + ": the row names the pane");
  assert.equal(T.resolveSuperBusy({ status: "dreaming", pane_id: "w1:p1" }, []).termPane, "", label + ": dreaming is no dialog");
  locationObj.hash = "#/p/w1%3Ap1";
  assert.equal(T.curMode(), "screen", label + ": the page of a dialog with no card opens in the terminal");

  // Developer mode: a switch is for this visit; the default view set in settings is what each pane opens in.
  T.store.set("devMode", true);
  locationObj.hash = "#/p/w2%3Ap1";
  assert.equal(T.curMode(), "chat", label + ": opens in the chat");
  T.setMode("log");
  assert.equal(T.curMode(), "log");
  locationObj.hash = "#/calico";
  locationObj.hash = "#/p/w2%3Ap1";
  assert.equal(T.curMode(), "chat", label + ": the log view was for that visit");
  T.openDetailScreenPeek("w2:p1");
  assert.equal(T.curMode(), "screen", label + ": a link to the terminal opens it in developer mode too");
  T.setMode("chat");
  assert.equal(T.curMode(), "chat", label + ": and can be left");
  T.store.set("mode2", "screen"); // the last view an older version remembered: no default anyone set
  locationObj.hash = "#/calico";
  locationObj.hash = "#/p/w2%3Ap1";
  assert.equal(T.curMode(), "chat", label + ": a view remembered before is let go");
  T.store.set("defaultView", "screen");
  locationObj.hash = "#/calico";
  locationObj.hash = "#/p/w2%3Ap1";
  assert.equal(T.curMode(), "screen", label + ": the default view set in settings holds");
  T.store.set("defaultView", "chat");
  T.store.set("devMode", false);
  locationObj.hash = "#/calico";

  // Navigating to a normal non-blocked worker pane keeps default chat mode.
  locationObj.hash = "#/p/w2%3Ap1";
  assert.equal(T.getDetailPeekMode(), "", label + ": normal working pane does not inherit screen peek");
  assert.equal(T.curMode(), "chat", label + ": normal working pane stays in chat mode when devMode is OFF");
  assert.equal(getEl("#mode-seg").hidden, true, label + ": normal working pane keeps #mode-seg hidden");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL P1 PENDING ROUTER LOGIN & DETAIL PEEK TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("pending queue P1 test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL P1 PENDING ROUTER LOGIN & DETAIL PEEK TESTS PASSED") {
		t.Fatalf("pending queue P1 test exited without completion marker:\n%s", string(out))
	}
	t.Logf("%s", string(out))
}
