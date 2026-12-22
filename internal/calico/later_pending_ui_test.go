package calico

import (
	"path/filepath"
	"testing"
)

// TestLaterPendingWebUIContractsAndBehaviorJS verifies restored independent "Pin" (钉住)
// UX and lossless legacy "later" migration in web/:
//  1. Pin button works on BOTH human and Calico messages (including file cards and opt/check),
//     posting POST /api/super/pin {id, pinned}.
//  2. Pinned items live strictly in the notebook's 3rd tab (#np-tab-pins / #np-pins-list),
//     with deprecated top-bar #super-pins-btn / #super-pins-pop completely removed,
//     and NEVER mix into #pending-bar, #open-notes-dot, or #nav-pending red-dot badge counts.
//  3. web/cache.js & normSup losslessly migrate legacy cached kind="later" entries out of
//     pending[] into pinned[] without dropping data.
//  4. Bilingual zh/en Pin copy (钉住/取消钉住, Pin/Unpin) stays in sync.
func TestLaterPendingWebUIContractsAndBehaviorJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const webCssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const webI18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webCacheSrc = fs.readFileSync("web/cache.js", "utf8");

// 1) Static parity contracts
{
  const name = "web/app.css", css = webCssSrc;
  assert.ok(!css.includes(".pending-dot.is-later"), name + " must drop .pending-dot.is-later");
  assert.ok(!css.includes(".pending-kind.is-later"), name + " must drop .pending-kind.is-later");
  assert.ok(!css.includes(".th-pop-dot.is-later"), name + " must drop .th-pop-dot.is-later");
  assert.ok(!css.includes(".td-later-bar"), name + " must drop .td-later-bar");
  assert.ok(!css.includes(".pending-list-sep"), name + " must drop .pending-list-sep");
  assert.ok(!css.includes(".pins-pop {") && !css.includes(".head-pin-btn"), name + " must remove deprecated standalone pins popover CSS");
  assert.ok(css.includes(".np-pin-row {") && css.includes(".np-pin-time {") && !css.includes(".np-pin-filter {"), name + " must style compact single-line notebook pins tab without search box");
  assert.ok(css.includes(".pin-ind") && css.includes(".msg-acts button.pin-btn"), name + " must style restored Pin button & indicator");
}
{
  const name = "web/app.js", js = webAppSrc;
  assert.ok(js.includes('"/api/super/pin"'), name + " must call /api/super/pin");
  assert.ok(!js.includes("pinsOnly"), name + " must drop pinsOnly");
  assert.ok(!js.includes("pin-only"), name + " must drop pin-only");
}

// 2) web/cache.js losslessly migrates legacy pending[kind="later"] into pinned[]
{
  const cacheCtx = { window: null, TextEncoder, TextDecoder, Date, Math, Array, Object, String, Number, Boolean, JSON, Uint32Array, Uint8Array, RegExp, Map, Set };
  cacheCtx.window = cacheCtx;
  cacheCtx.globalThis = cacheCtx;
  vm.runInNewContext(webCacheSrc, cacheCtx, { filename: "web/cache.js" });
  const C = cacheCtx.window.__calicoCache;
  const map = new Map();
  const st = {
    get length() { return map.size; },
    key: (i) => [...map.keys()][i] ?? null,
    getItem: (k) => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => { map.set(k, String(v)); },
    removeItem: (k) => { map.delete(k); },
  };
  const nowIso = new Date().toISOString();
  C.writeNow({
    sup: {
      router: { status: "idle", alive: true },
      entries: [{ id: "e1", role: "calico", text: "架构评审纪要", at: nowIso }],
      pending: [{ id: "e1", at: nowIso, summary: "架构评审纪要", topic: "架构评审", kind: "later" }],
      pinned: [{ id: "e0", at: nowIso, summary: "已钉住的备忘", role: "user" }],
      workers: [],
    },
    state: null,
  }, { origin: "http://127.0.0.1:7788", token: "tok-pin", storage: st });
  const snap = C.read({ origin: "http://127.0.0.1:7788", token: "tok-pin", storage: st });
  assert.equal(snap.sup.pending.length, 0, "cache.js must strip legacy kind='later' from pending[]");
  assert.deepEqual(snap.sup.pinned.map((p) => p.id), ["e0", "e1"], "cache.js must losslessly merge legacy later into pinned[]");
  assert.equal(snap.sup.pinned[1].topic, "架构评审", "migrated pinned item preserves topic");
}

// 3) Full VM behavioral verification in web/app.js
class DomNode {
  constructor(tag = "div", id = "") {
    this.tagName = tag.toUpperCase();
    this.id = id;
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + ">";
    this.style = { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" };
    this.dataset = {};
    this.attributes = new Map();
    this._qs = {};
    this._cls = new Set();
    this.classList = {
      add: (...cs) => cs.forEach((c) => c && this._cls.add(c)),
      remove: (...cs) => cs.forEach((c) => this._cls.delete(c)),
      toggle: (c, f) => (f === undefined ? (this._cls.has(c) ? (this._cls.delete(c), false) : (this._cls.add(c), true)) : (f ? (this._cls.add(c), true) : (this._cls.delete(c), false))),
      contains: (c) => this._cls.has(c),
    };
    this.hidden = false;
    this.disabled = false;
    this.isConnected = true;
    this.offsetParent = {};
    this._innerHTML = "";
    this._textContent = "";
    this.children = [];
    this.parentElement = null;
    this.parentNode = null;
    this._listeners = new Map();
    this.value = "";
    this.scrollTop = 0;
    this.scrollHeight = 400;
    this.clientHeight = 400;
    this.clientWidth = 900;
    this.offsetWidth = 300;
    this.offsetHeight = 40;
  }
  get className() { return [...this._cls].join(" "); }
  set className(v) { this._cls = new Set(String(v || "").split(/\s+/).filter(Boolean)); }
  get innerHTML() { return this._innerHTML; }
  set innerHTML(v) { this._innerHTML = String(v || ""); }
  get textContent() { return this._textContent; }
  set textContent(v) { this._textContent = String(v || ""); }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { return this.children[this.children.length - 1] || null; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); if (k === "class") this.className = v; }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  hasAttribute(k) { return this.attributes.has(k); }
  addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); }
  removeEventListener() {}
  append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = this; this.children.push(n); } }
  appendChild(n) { this.append(n); return n; }
  insertBefore(n) { this.append(n); return n; }
  removeChild(n) { const i = this.children.indexOf(n); if (i >= 0) this.children.splice(i, 1); return n; }
  remove() {}
  replaceChildren(...ns) { this.children = []; this.append(...ns); }
  querySelector(sel) {
    if (sel === "dialog[open]") return null;
    if (!this._qs[sel]) this._qs[sel] = new DomNode("div");
    return this._qs[sel];
  }
  querySelectorAll() { return []; }
  closest() { return null; }
  contains() { return false; }
  focus() {}
  blur() {}
  getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 320, width: 320, height: 40 }; }
}

async function runSuite(label, appSrc) {
  const bySel = new Map();
  const getEl = (sel) => {
    const key = String(sel || "");
    if (!bySel.has(key)) {
      const id = key.startsWith("#") ? key.slice(1) : "";
      const el = new DomNode(key.includes("input") ? "textarea" : "div", id);
      el.parentElement = new DomNode("div");
      bySel.set(key, el);
    }
    return bySel.get(key);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = new DomNode("button");
    f._qs[".files"] = new DomNode("div");
    f._qs[".attach"] = new DomNode("button");
    f._qs['input[type="file"]'] = new DomNode("input");
  }
  const threadEl = getEl("#super-thread");
  const scroller = new DomNode("div", "super-scroll");
  threadEl.parentElement = scroller;
  const tdListEl = getEl("#td-list");
  const tdBodyEl = getEl("#td-body");
  tdListEl.parentElement = tdBodyEl;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };
  const fetchCalls = [];
  const doc = {
    documentElement: new DomNode("html"),
    body: new DomNode("body"),
    hidden: false,
    title: "Calico",
    hasFocus: () => true,
    activeElement: null,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("frag"),
    addEventListener() {},
    removeEventListener() {},
  };
  const ctx = {
    console, document: doc, localStorage, sessionStorage: localStorage,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, replaceState() {}, pushState() {} },
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", clipboard: { writeText: async () => {} } },
    innerWidth: 1280, innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
    cancelAnimationFrame() {},
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async (url, init) => {
      fetchCalls.push({ url: String(url || ""), method: init?.method || "GET", body: init?.body || "" });
      const u = String(url || "");
      if (u.includes("/api/super/pin") || u.includes("/api/super/dismiss") || u.includes("/api/super/say")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, entry: "e99" }), text: async () => '{"ok":true,"entry":"e99"}' };
      }
      return { ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
    },
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error, TypeError, Uint8Array, Intl,
    performance: { now: () => Date.now() },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1") },
    HTMLDialogElement: { prototype: {} }, HTMLElement: DomNode, Element: DomNode, Node: DomNode,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(webI18nSrc, ctx, { filename: "i18n.js" });

  const hook = [
    "window.__pinTest = {",
    "  setView: (v) => { view = v; },",
    "  setSup: (s) => { sup = normSup(s); dismissedLocal.clear(); pinnedLocal.clear(); pickedReplyOpts.clear(); pendingSays.length = 0; },",
    "  setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); },",
    "  renderSuper: (o) => renderSuper(o),",
    "  renderPendingBar: (o) => renderPendingBar(o),",
    "  renderPinsUI: () => renderPinsUI(),",
    "  syncNavPendingBadge: () => syncNavPendingBadge(),",
    "  activePending: () => activePending(),",
    "  activePinned: () => activePinned(),",
    "  togglePin: (id, v) => togglePin(id, v),",
    "  dismissPending: (id) => dismissPending(id),",
    "  dismissAllPending: () => dismissAllPending(),",
    "  sendSuper: (t, r, a, m, o) => sendSuper(t, r, a, m, o),",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = ctx.window.__pinTest;

  const now = Date.now();
  const ts = (m) => new Date(now - m * 60000).toISOString();
  const entries = [
    { id: "u1", role: "user", text: "帮我看下性能报告", at: ts(20), topic: "性能复盘" },
    { id: "cPlain", role: "calico", text: "已经整理好了结论和关键数据。", at: ts(15), re: { entry: "u1", who: "你", text: "帮我看下性能报告" }, topic: "性能复盘" },
    { id: "cFile", role: "calico", text: "附上完整分析文件。", files: ["~/demo/report.pdf"], at: ts(12), re: { entry: "cPlain", who: "Calico", text: "已经整理好了结论" }, topic: "性能复盘" },
    { id: "cOpt", role: "calico", text: "是否立即切流？", at: ts(10), topic: "切流拍板", options: ["切流", "暂缓"] },
    { id: "cChk", role: "calico", text: "线下确认工单审批。", at: ts(8), topic: "工单核对", check: true },
  ];

  T.setView("calico");
  ctx.window.CalicoI18n.setLang("zh");
  T.setSup({
    router: { status: "idle", alive: true },
    entries,
    workers: [],
    pending: [
      { id: "cOpt", at: ts(10), summary: "是否立即切流？", topic: "切流拍板", options: ["切流", "暂缓"], kind: "opt" },
      { id: "cChk", at: ts(8), summary: "线下确认工单审批。", topic: "工单核对", check: true, kind: "check" },
    ],
    pinned: [],
  });
  T.renderSuper({ force: true });

  const threadHtml = threadEl.innerHTML;
  // A) Pin button restored on BOTH user and Calico messages (zero retired data-later)
  assert.ok(threadHtml.includes('data-pin="u1"'), label + ": human user message has Pin button");
  assert.ok(threadHtml.includes('data-pin="cPlain"'), label + ": plain Calico message has Pin button");
  assert.ok(threadHtml.includes('data-pin="cFile"'), label + ": file-card Calico message has Pin button");
  assert.ok(threadHtml.includes('data-pin="cOpt"'), label + ": Calico --opt message can also be pinned");
  assert.ok(!threadHtml.includes('data-later='), label + ": legacy data-later attribute must be gone");
  assert.equal(getEl("#np-pins-cnt").textContent, "", label + ": notebook pins tab count stays empty when 0 pins");

  // B) Clicking Pin posts /api/super/pin {id, pinned: true}, updates #np-pins-cnt & #np-pins-list,
  //    and NEVER leaks into #pending-bar or #nav-pending!
  fetchCalls.length = 0;
  await T.togglePin("cFile", true);
  const pinCall = fetchCalls.find((c) => c.url === "/api/super/pin");
  assert.ok(pinCall && pinCall.method === "POST" && pinCall.body === JSON.stringify({ id: "cFile", pinned: true }), label + ": togglePin must POST /api/super/pin {id,pinned}");
  assert.deepEqual(T.activePending().map((p) => p.id), ["cOpt", "cChk"], label + ": pinned item MUST NOT enter pending queue");
  assert.deepEqual(T.activePinned().map((p) => p.id), ["cFile"], label + ": pinned item appears in activePinned()");
  assert.equal(getEl("#np-pins-cnt").textContent, "1", label + ": notebook pins tab shows count 1");
  T.renderPinsUI();
  assert.ok(getEl("#np-pins-list").innerHTML.includes('data-goto-pin="cFile"') && getEl("#np-pins-list").innerHTML.includes('data-unpin="cFile"'), label + ": notebook pins list renders pinned item with jump & unpin");
  T.syncNavPendingBadge();
  assert.equal(getEl("#nav-pending").textContent, "2", label + ": #nav-pending badge stays 2 (never inflated by pins)");

  // C) Pinned-only state -> #pending-wrap stays completely hidden, zero red-dot noise!
  T.setSup({
    router: { status: "idle", alive: true },
    entries,
    workers: [],
    pending: [{ id: "cPlain", at: ts(15), summary: "legacy cached later", kind: "later" }],
    pinned: [{ id: "cFile", at: ts(12), summary: "附上完整分析文件。", topic: "性能复盘", role: "calico" }],
  });
  T.renderSuper({ force: true });
  T.syncNavPendingBadge();
  assert.equal(T.activePending().length, 0, label + ": normSup migrates legacy kind='later' out of pending");
  assert.deepEqual(T.activePinned().map((p) => p.id), ["cFile", "cPlain"], label + ": normSup preserves legacy kind='later' inside pinned[]");
  assert.equal(getEl("#pending-wrap").hidden, true, label + ": #pending-wrap hides completely when only pinned items exist");
  assert.equal(getEl("#nav-pending").hidden, true, label + ": #nav-pending badge hides when only pinned items exist");
  assert.equal(getEl("#np-pins-cnt").textContent, "2", label + ": notebook pins tab shows migrated count 2");

  // English copy check
  ctx.window.CalicoI18n.setLang("en");
  T.renderSuper({ force: true });
  T.renderPinsUI();
  assert.ok(threadEl.innerHTML.includes('title="Remove bookmark"'), label + ": en active bookmark title reads Remove bookmark");
  assert.ok(getEl("#np-pins-list").innerHTML.includes('title="Remove bookmark"'), label + ": en notebook bookmarks list uses Remove bookmark");
  ctx.window.CalicoI18n.setLang("zh");

  // D) Quoted follow-up reply does NOT auto-clear pinned bookmarks (bookmarks stay until manually unpinned)
  await T.sendSuper("这份报告第 2 节我看了", { entry: "cFile", who: "Calico", text: "附上完整分析文件。" }, false);
  assert.ok(T.activePinned().some((p) => p.id === "cFile"), label + ": pinned bookmark persists across replies until user unpins");
  await T.togglePin("cFile", false);
  assert.ok(!T.activePinned().some((p) => p.id === "cFile"), label + ": unpin removes cFile cleanly");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL LATER PENDING WEB UI TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("later pending web UI test failed: %v\n%s", err, out)
	}
}
