package web

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestComposerQuoteReplyPreservation(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..")
	script := `
const vm = require("vm");
const assert = require("node:assert/strict");
const path = require("path");
const { readWebAppJS, readWebAppThreadJS } = require(path.resolve("scripts/web-bundle.cjs"));
const appSrc = readWebAppJS(process.cwd());
const threadSrc = readWebAppThreadJS(process.cwd());

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) set.add(c);
      else set.delete(c);
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id,
    tagName,
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    open: false,
    className: "",
    title: "",
    _files: [],
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {},
    classList: makeClassList(),
    children: [],
    selectedOptions: [],
    options: [],
    scrollTop: 0,
    scrollHeight: 600,
    clientHeight: 600,
    scrollWidth: 400,
    clientWidth: 400,
    offsetWidth: 400,
    offsetHeight: 80,
    offsetParent: {},
    isConnected: true,
    _qs: {},
    _qsa: {},
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const l = listeners.get(type);
      if (!l) return;
      const i = l.indexOf(fn);
      if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      const e = {
        type,
        target: el,
        currentTarget: el,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        composedPath: () => [el],
        ...ev,
      };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    requestSubmit() {
      return el.dispatch("submit");
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) {
      return el._qsa[sel] || [];
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {},
    replaceChildren() {},
    remove() {},
    after() {},
    focus() { doc.activeElement = el; },
    blur() { if (doc.activeElement === el) doc.activeElement = null; },
    click() { el.dispatch("click"); },
    scrollIntoView() {},
    showModal() { el.open = true; },
    close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send", "BUTTON");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach", "BUTTON");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]", "INPUT");
}
const reDraft = getEl("#re-draft");
reDraft.hidden = true;
const reWho = makeEl("#re-draft .re-who", "SPAN");
const reTopic = makeEl("#re-draft .re-topic", "SPAN");
const reT = makeEl("#re-draft .re-t", "SPAN");
const reCloseBtn = makeEl("#re-draft button", "BUTTON");
reDraft._qs[".re-who"] = reWho;
reDraft._qs[".re-topic"] = reTopic;
reDraft._qs[".re-t"] = reT;
reDraft._qs["button"] = reCloseBtn;

getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#file-view").hidden = true;
getEl("#login").hidden = true;
getEl("#app").hidden = false;

const docListeners = new Map();
const storage = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false,
  visibilityState: "visible",
  activeElement: null,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel === "#re-draft button") return reCloseBtn;
    return getEl(sel);
  },
  querySelectorAll: (sel) => (sel === ".menu" ? [getEl("#calico-menu")] : []),
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = {
      type,
      target: makeEl("doc-target"),
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
      composedPath: () => [],
      ...ev,
    };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

const fetchCalls = [];
let saySeq = 100;
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms) => { const t = setTimeout(fn, ms); t.unref?.(); return t; },
  clearTimeout,
  setInterval: (fn, ms) => { const t = setInterval(fn, ms); t.unref?.(); return t; },
  clearInterval,
  queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true,
  innerWidth: 1440,
  innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "quote-preserve-uuid-" + (++saySeq) },
  performance: { now: () => 10000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({ matches: q === "(prefers-reduced-motion: reduce)", addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url, body });
    if (url.includes("/api/super/say")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ ok: true, entry: "e" + (++saySeq) }) };
    }
    return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__test = {",
  "    getSup: () => sup,",
  "    setSup: (s, opts) => { sup = normSup(s, opts); },",
  "    setLiveSynced: (v) => { liveSuperSynced = !!v; },",
  "    setView: (v) => { view = v; },",
  "    getView: () => view,",
  "    setReply,",
  "    getReplyTo: () => replyTo,",
  "    reconcileStaleReplyTo,",
  "    reconcileChatDeletion,",
  "    schedulePendingChatDelete,",
  "    undoPendingChatDelete,",
  "    dismissPending,",
  "    dismissAllPending,",
  "    handleQuickOptionClick,",
  "    submitInlineDecision,",
  "    openThreadDrawer,",
  "    closeThreadDrawer,",
  "    route,",
  "    renderSuper,",
  "    clearTransient: () => { dismissedLocal.clear(); pickedReplyOpts.clear(); inlineDecisionDrafts.clear(); pendingSays.length = 0; openInlineDecisionId = null; },",
  "  };",
  "})();",
].join("\n");
assert.ok(appSrc.includes(marker), "boot marker present");
vm.createContext(ctx);
vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
vm.runInContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__test;

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const superInput = getEl("#super-input");
const superComposer = getEl("#super-composer");
const tdInput = getEl("#td-input");
const tdComposer = getEl("#td-composer");

function makeOptBtn(entryId, optText) {
  const grp = makeEl("grp-" + entryId);
  grp.dataset.entry = entryId;
  const btn = makeEl("opt-" + entryId, "BUTTON");
  btn.dataset.opt = optText;
  btn.closest = (sel) => {
    if (sel === ".reply-opt[data-opt]") return btn;
    if (sel === ".reply-opts[data-entry]") return grp;
    return null;
  };
  return btn;
}

(async () => {
  const baseEntries = [
    { id: "e1", role: "calico", thread: "chat:main", text: "第一段：架构说明。\n第二段：缓存淘汰阈值建议设为 256MB。", topic: "缓存优化" },
    { id: "e2", role: "calico", thread: "chat:main", text: "PR #142 全量测试通过，是否合入？", options: ["直接合入", "先补测试"] },
    { id: "e3", role: "calico", thread: "chat:main", text: "另一条待决策项，是否发版？", options: ["立即发版", "暂缓"] },
    { id: "e4", role: "user", thread: "chat:main", text: "跟进一下", re: { entry: "e1", who: "Calico", text: "第一段：架构说明。" } },
  ];
  const resetBase = () => {
    T.clearTransient();
    T.setLiveSynced(false);
    T.setSup({
      chat_revision: 1,
      router: { status: "idle", alive: true },
      entries: baseEntries.map((e) => ({ ...e })),
      workers: [],
      pending: [
        { id: "e2", summary: "PR #142", options: ["直接合入", "先补测试"] },
        { id: "e3", summary: "是否发版", options: ["立即发版", "暂缓"] },
      ],
      pinned: [],
    });
    T.setLiveSynced(true);
    T.setView("calico");
    superInput.value = "";
    superComposer._files = [];
    T.setReply(null);
    fetchCalls.length = 0;
  };

  const go = (hash) => {
    ctx.location.hash = hash;
    T.route();
  };

  // 1) Switching sidebar views with empty composer preserves quote & excerpt, while clearing empty supplement
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", focus: false });
  assert.equal(T.getReplyTo()?.entry, "e1");
  go("#/auto");
  assert.equal(T.getView(), "auto");
  assert.equal(T.getReplyTo()?.entry, "e1", "leaving calico with empty composer must preserve normal quote");
  assert.equal(reDraft.hidden, false);
  go("#/calico");
  assert.equal(T.getView(), "calico");
  assert.equal(T.getReplyTo()?.entry, "e1", "returning to calico keeps normal quote intact");

  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "缓存淘汰阈值建议设为 256MB", topic: "缓存优化", focus: false });
  go("#/prefs");
  assert.equal(T.getView(), "prefs");
  go("#/calico");
  assert.equal(T.getView(), "calico");
  assert.equal(T.getReplyTo()?.entry, "e1", "view round-trip with empty composer must preserve selection excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);
  assert.equal(T.getReplyTo()?.text, "缓存淘汰阈值建议设为 256MB");
  assert.equal(T.getReplyTo()?.topic, "缓存优化");

  // Supplement mode keeps original empty-composer view-leave cleanup & non-empty draft preservation
  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  superInput.value = "";
  go("#/auto");
  assert.equal(T.getView(), "auto");
  assert.equal(T.getReplyTo(), null, "leaving calico with empty composer must still clear supplement mode");
  go("#/calico");
  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  superInput.value = "补充半句草稿";
  go("#/auto");
  assert.equal(T.getView(), "auto");
  assert.equal(T.getReplyTo()?.entry, "e2", "leaving calico with typed draft must preserve supplement mode");
  go("#/calico");

  // 2) Opening thread drawer & sending inside thread drawer preserves quote & excerpt, while keeping supplement rules
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "缓存淘汰阈值建议设为 256MB", focus: false });
  superInput.value = "";
  T.openThreadDrawer("e1", "e4", "e4");
  assert.equal(T.getReplyTo()?.entry, "e1", "opening thread drawer with empty composer must preserve excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);

  // Sending a reply inside thread drawer (targeting same thread / entry) must NOT clear main composer quote
  tdInput.value = "在抽屉里顺手跟进一条";
  tdComposer.requestSubmit();
  await wait(20);
  assert.equal(T.getReplyTo()?.entry, "e1", "sending in thread drawer must preserve main composer excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);
  T.closeThreadDrawer({ dismissAll: true });

  // Supplement mode in thread drawer: empty clears on open; typed draft preserved on open; same-target drawer send clears
  T.setReply(T.getSup().entries[0], { mode: "supplement", focus: false });
  superInput.value = "";
  T.openThreadDrawer("e1", "e4", "e4");
  assert.equal(T.getReplyTo(), null, "opening thread drawer with empty composer still clears supplement mode");
  T.closeThreadDrawer({ dismissAll: true });

  T.setReply(T.getSup().entries[0], { mode: "supplement", focus: false });
  superInput.value = "主输入框补充草稿";
  T.openThreadDrawer("e1", "e4", "e4");
  assert.equal(T.getReplyTo()?.entry, "e1", "opening thread drawer preserves non-empty supplement");
  T.closeThreadDrawer({ dismissAll: true });

  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  superInput.value = "主输入框针对 e2 的补充";
  T.openThreadDrawer("e2", "e2", "e2");
  tdInput.value = "在抽屉里回复 e2";
  tdComposer.requestSubmit();
  await wait(20);
  assert.equal(T.getReplyTo(), null, "thread drawer send targeting same entry still clears supplement mode");
  T.closeThreadDrawer({ dismissAll: true });

  // 3) Clicking decision buttons (other entry OR same entry) & submitting inline decision preserves quote/excerpt
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", focus: false });
  superInput.value = "";
  await T.handleQuickOptionClick({ target: makeOptBtn("e2", "直接合入"), preventDefault() {} });
  assert.equal(T.getReplyTo()?.entry, "e1", "clicking another entry's decision button must preserve quote even with empty composer");

  // Clicking SAME entry's decision button must preserve active excerpt quote on that entry
  T.setReply(T.getSup().entries[2], { mode: "quote", excerptText: "是否发版", focus: false });
  superInput.value = "";
  await T.handleQuickOptionClick({ target: makeOptBtn("e3", "立即发版"), preventDefault() {} });
  assert.equal(T.getReplyTo()?.entry, "e3", "clicking same entry's decision button must NOT drop user excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);

  // Submitting inline decision on another entry or same entry must preserve user quote
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", focus: false });
  await T.submitInlineDecision("e2", "先合入再观察");
  assert.equal(T.getReplyTo()?.entry, "e1", "inline decision submit on other entry must preserve quote");
  T.setReply(T.getSup().entries[2], { mode: "quote", excerptText: "待决策项", focus: false });
  await T.submitInlineDecision("e3", "明天再发");
  assert.equal(T.getReplyTo()?.entry, "e3", "inline decision submit on same entry must preserve excerpt quote");

  // Supplement mode keeps original decision-button / inline-submit clearing rules
  resetBase();
  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  superInput.value = "正在补充 e2";
  await T.handleQuickOptionClick({ target: makeOptBtn("e3", "暂缓"), preventDefault() {} });
  assert.equal(T.getReplyTo()?.entry, "e2", "decision click on other entry preserves non-empty supplement");
  await T.handleQuickOptionClick({ target: makeOptBtn("e2", "直接合入"), preventDefault() {} });
  assert.equal(T.getReplyTo(), null, "decision click on same entry clears its supplement");

  resetBase();
  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  superInput.value = "";
  await T.handleQuickOptionClick({ target: makeOptBtn("e3", "暂缓"), preventDefault() {} });
  assert.equal(T.getReplyTo(), null, "decision click on other entry still clears empty supplement");

  // 4) Background SSE refresh (reconcileStaleReplyTo): preserves quote & excerpt on new reply / pick, clears supplement
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", focus: false });
  T.getSup().entries.push({ id: "e5", role: "user", thread: "chat:main", text: "第一问", re: { entry: "e1", who: "Calico", text: "架构说明" } });
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo()?.entry, "e1", "SSE new user reply to same target must preserve normal quote");

  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "缓存淘汰阈值建议设为 256MB", focus: false });
  T.getSup().entries.push({ id: "e6", role: "user", thread: "chat:main", text: "第二问", re: { entry: "e1", who: "Calico", text: "架构说明" } });
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo()?.entry, "e1", "SSE new user reply to same target must preserve selection excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);

  T.setReply(T.getSup().entries[1], { mode: "quote", excerptText: "PR #142 全量测试通过", focus: false });
  T.getSup().entries[1].pick = { state: "picked", text: "直接合入", at: "2026-12-10T00:00:00Z" };
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo()?.entry, "e2", "SSE pick landing on target must preserve selection excerpt quote");
  assert.equal(T.getReplyTo()?.excerpt, true);

  // Supplement mode still clears on SSE reply & SSE pick
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "supplement", focus: false });
  T.getSup().entries.push({ id: "e5", role: "user", thread: "chat:main", text: "跨端回复", re: { entry: "e1", who: "Calico", text: "架构说明" } });
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo(), null, "SSE new user reply must still clear supplement mode");

  T.setReply(T.getSup().entries[1], { mode: "supplement", focus: false });
  T.getSup().entries[1].pick = { state: "picked", text: "直接合入", at: "2026-12-10T00:00:00Z" };
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo(), null, "SSE pick must still clear supplement mode");

  // 5) Explicit clearing actions still work as specified
  // 5a) Click x button and press Escape
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "架构说明", focus: false });
  superInput.value = "已经打了一半字";
  reCloseBtn.dispatch("click");
  assert.equal(T.getReplyTo(), null, "clicking #re-draft close button clears quote");
  assert.equal(superInput.value, "已经打了一半字", "canceling quote preserves typed draft");

  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "架构说明", focus: false });
  superInput.dispatch("keydown", { key: "Escape", isComposing: false, keyCode: 27 });
  assert.equal(T.getReplyTo(), null, "Escape in #super-input clears excerpt quote");

  // 5b) Sending from main composer clears quote and posts re + quote_text
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "缓存淘汰阈值建议设为 256MB", topic: "缓存优化", focus: false });
  superInput.value = "这个 256MB 是按单节点算的吗？";
  superComposer.requestSubmit();
  await wait(20);
  assert.equal(T.getReplyTo(), null, "sending from main composer clears quote");
  const sayReq = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.ok(sayReq, "main composer send issued /api/super/say");
  assert.equal(sayReq.body.re, "e1");
  assert.equal(sayReq.body.quote_text, "缓存淘汰阈值建议设为 256MB");

  // 5c) Dismissing the quoted entry clears quote; dismissing another entry preserves quote
  resetBase();
  T.setReply(T.getSup().entries[1], { mode: "quote", focus: false });
  await T.dismissPending("e3");
  assert.equal(T.getReplyTo()?.entry, "e2", "dismissing unrelated entry must preserve quote");
  await T.dismissPending("e2");
  assert.equal(T.getReplyTo(), null, "dismissing quoted entry itself clears quote");

  // Server-side sup.dismissed in reconcileStaleReplyTo clears even active quote/excerpt
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "架构说明", focus: false });
  T.getSup().dismissed = { e1: true };
  T.reconcileStaleReplyTo(T.getSup().entries);
  assert.equal(T.getReplyTo(), null, "reconcileStaleReplyTo clears quote when target is dismissed");

  // 5d) Chat deletion reconciliation (contiguous & non-contiguous) and local delete + undo restoration
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "架构说明", topic: "缓存优化", focus: false });
  // Contiguous delete of another entry preserves quote
  T.reconcileChatDeletion({ chat_revision: 2, deleted_entries: ["e3"], entries: T.getSup().entries.filter((e) => e.id !== "e3") });
  assert.equal(T.getReplyTo()?.entry, "e1", "contiguous deletion of other entry preserves quote");
  // Non-contiguous jump deleting other entries while e1 survives in snapshot preserves quote
  T.reconcileChatDeletion({ chat_revision: 5, deleted_entries: ["e4"], entries: [T.getSup().entries[0], T.getSup().entries[1]] });
  assert.equal(T.getReplyTo()?.entry, "e1", "non-contiguous deletion preserves quote when quoted entry survives in snapshot");
  // Contiguous delete of e1 itself clears quote
  T.getSup().chat_revision = 5;
  T.reconcileChatDeletion({ chat_revision: 6, deleted_entries: ["e1"], entries: [T.getSup().entries[1]] });
  assert.equal(T.getReplyTo(), null, "deleting quoted entry itself clears quote");

  // Local pending delete + undo restores full excerpt quote snapshot cleanly
  resetBase();
  T.setReply(T.getSup().entries[0], { mode: "quote", excerptText: "缓存淘汰阈值建议设为 256MB", topic: "缓存优化", focus: false });
  T.schedulePendingChatDelete({ id: "e1", scope: "message", ids: ["e1"] });
  assert.equal(T.getReplyTo(), null, "local pending delete of quoted entry clears quote");
  T.undoPendingChatDelete();
  assert.equal(T.getReplyTo()?.entry, "e1", "undoing delete restores quoted entry id");
  assert.equal(T.getReplyTo()?.excerpt, true, "undoing delete preserves excerpt flag");
  assert.equal(T.getReplyTo()?.text, "缓存淘汰阈值建议设为 256MB", "undoing delete preserves excerpt text");
  assert.equal(T.getReplyTo()?.topic, "缓存优化", "undoing delete preserves topic");

  // 5e) Switching to another quote cleanly replaces previous quote
  T.setReply(T.getSup().entries[1], { mode: "quote", focus: false });
  assert.equal(T.getReplyTo()?.entry, "e2", "switching to another quote replaces target");
  assert.equal(T.getReplyTo()?.excerpt, undefined);

  console.log("OK: all composer quote preservation & supplement split tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, root, script)
	if err != nil {
		t.Fatalf("composer quote preservation test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all composer quote preservation & supplement split tests passed") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
