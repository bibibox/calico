package calico

import (
	"path/filepath"
	"testing"
)

func TestInboxSourceLabelsJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const root = process.argv[1];
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(root, "web", "i18n.js"), "utf8");
const appSrc = bundle.readWebAppJS(root);
const panelsSrc = bundle.readWebAppPanelsJS(root);
const allAppSrc = bundle.readWebAllAppJS(root);

// ─── 1. Static contracts in web/ ───
{
  const label = "web/app*.js", src = allAppSrc;
  assert.ok(src.includes("function formatThreadSourceLabel("), label + " must define formatThreadSourceLabel");
  assert.ok(src.includes("function formatThreadSourceInfo("), label + " must define formatThreadSourceInfo");
  assert.ok(src.includes("function formatEventSourceLabel("), label + " must define formatEventSourceLabel");
}

// ─── 2. Runtime VM harness with real web/i18n.js + web/app.js ───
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

function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id,
    tagName: tag,
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    open: false,
    tabIndex: 0,
    className: "",
    title: "",
    dataset: {},
    classList: makeClassList(),
    children: [],
    options: [],
    selectedOptions: [],
    scrollTop: 0,
    scrollHeight: 200,
    clientHeight: 500,
    clientWidth: 600,
    offsetWidth: 200,
    offsetHeight: 32,
    offsetParent: {},
    isConnected: true,
    _qs: {},
    _qsa: {},
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    addEventListener(type, fn) { (listeners.get(type) || (listeners.set(type, []), listeners.get(type))).push(fn); },
    removeEventListener() {},
    dispatchEvent() {},
    querySelector(sel) {
      if (Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(n) { return n === el; },
    append(...nodes) { el.children.push(...nodes); },
    appendChild(n) { el.children.push(n); return n; },
    remove() {},
    after() {},
    focus() {},
    click() {},
    scrollIntoView() {},
    getBoundingClientRect() { return { top: 40, bottom: 72, left: 20, right: 220, width: 200, height: 32 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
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
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#file-view").hidden = true;

const storage = new Map();
const docEl = makeEl("html", "HTML");
const bodyEl = makeEl("body", "BODY");
const doc = {
  documentElement: docEl,
  body: bodyEl,
  title: "Calico",
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};

let mockTriggersResp = { triggers: [], threads: [] };
const fetchCalls = [];

const ctx = {
  console, URL, URLSearchParams, JSON, Math, Date, Map, Set, RegExp, Promise, Array, Object, Number, String, Boolean, Error, Proxy,
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  setTimeout: () => 0,
  clearTimeout() {},
  setInterval: () => 0,
  clearInterval() {},
  queueMicrotask,
  performance: { now: () => 1000 },
  document: doc,
  EventSource: class { addEventListener() {} close() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} unobserve() {} },
  HTMLElement: function() {},
  HTMLDialogElement: { prototype: {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  crypto: { randomUUID: () => "inbox-src-test-uuid" },
  isSecureContext: true,
  innerWidth: 1440,
  innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  focus() {},
  dispatchEvent() {},
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux", clipboard: { writeText: async () => {} } },
  location: { origin: "http://127.0.0.1:7788", hostname: "127.0.0.1", hash: "#/auto", search: "", pathname: "/" },
  history: { state: {}, pushState() {}, replaceState() {}, back() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getSelection: () => ({ toString: () => "" }),
  addEventListener() {},
  removeEventListener() {},
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame() {},
  fetch: async (url) => {
    const u = String(url);
    fetchCalls.push(u);
    const okJson = (obj) => ({
      ok: true,
      status: 200,
      headers: { get: () => "application/json" },
      text: async () => JSON.stringify(obj),
      json: async () => obj,
    });
    if (u === "/api/super/triggers") return okJson(mockTriggersResp);
    return okJson({ ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { buildInboxThreadFormatCtx, inboxHTML, inboxRowHTML, selectInboxThread, loadAuto, syncPick, openPick, closePick, pickPop, autoCache, mountAppPanelsIfRegistered, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, setInboxThread: (t) => { inboxThread = t; }, getInboxThread: () => inboxThread, setIntPayload: (p) => { intPayload = p; }, getBody: () => $(\"#auto-body\") };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { formatThreadSourceLabel, formatThreadSourceInfo, formatEventSourceLabel });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();
const T = ctx.__test;

(async () => {
  const now = new Date().toISOString();

  // ─── 3. Core formatThreadSourceLabel unit matrix (zh & en) ───
  // 3a) chat:main
  assert.equal(T.formatThreadSourceLabel("chat:main"), "主会话");
  assert.equal(T.formatThreadSourceLabel(""), "主会话");

  // 3e) Code hosting providers (GitHub, GitLab, custom CLI providers)
  assert.equal(T.formatThreadSourceLabel("github:acme/shop-api#12"), "GitHub · shop-api #12");
  assert.equal(T.formatThreadSourceLabel("github:acme/shop-api"), "GitHub · shop-api");
  assert.equal(T.formatThreadSourceLabel("github:events"), "GitHub 动态");
  assert.equal(T.formatThreadSourceLabel("gitlab:acme/platform/web-ui!42"), "GitLab · web-ui !42");
  assert.equal(T.formatThreadSourceLabel("gitlab:acme/billing#9"), "GitLab · billing #9");
  assert.equal(T.formatThreadSourceLabel("my-forge:team/core#7"), "My Forge · core #7");
  T.setIntPayload({ integrations: [{ kind: "my-forge", name: "Acme Forge" }] });
  assert.equal(T.formatThreadSourceLabel("my-forge:team/core#7"), "Acme Forge · core #7");
  T.setIntPayload(null);

  // 3f) Feishu / Lark / Group feedback / Webhook / generic colon IDs
  assert.equal(T.formatThreadSourceLabel("feishu:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f"), "飞书会话");
  assert.equal(T.formatThreadSourceLabel("feishu:group-feedback:oc_a1b2c3d4e5f6"), "飞书群反馈");
  assert.equal(T.formatThreadSourceLabel("feishu:events"), "飞书 动态");
  assert.equal(T.formatThreadSourceLabel("lark:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f"), "Lark 会话");
  assert.equal(T.formatThreadSourceLabel("group:feedback"), "群反馈");
  assert.equal(T.formatThreadSourceLabel("group:ops-room"), "群聊 · ops room");
  assert.equal(T.formatThreadSourceLabel("webhook:ci"), "Webhook · CI");
  assert.equal(T.formatThreadSourceLabel("ci:build-42"), "CI · build 42");
  assert.equal(T.formatThreadSourceLabel("ci:ci"), "CI");

  // ─── 4. English language switch on formatter ───
  ctx.CalicoI18n.setLang("en");
  assert.equal(T.formatThreadSourceLabel("chat:main"), "Main chat");
  assert.equal(T.formatThreadSourceLabel("github:acme/shop-api#12"), "GitHub · shop-api #12");
  assert.equal(T.formatThreadSourceLabel("github:events"), "GitHub events");
  assert.equal(T.formatThreadSourceLabel("feishu:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f"), "Feishu chat");
  assert.equal(T.formatThreadSourceLabel("feishu:group-feedback:oc_a1b2c3d4e5f6"), "Feishu group feedback");
  assert.equal(T.formatThreadSourceLabel("group:feedback"), "Group feedback");
  assert.equal(T.formatThreadSourceLabel("group:ops-room"), "Group · ops room");
  ctx.CalicoI18n.setLang("zh");

  // ─── 5. All UI display points in inboxHTML + custom picker (syncPick / openPick) ───
  const sampleTriggers = [
    { id: "t1", source: "chat", thread: "chat:main", from: "you", action: "respond", status: "delivered", text: "你好", at: now, targets: ["calico"] },
    { id: "t4", source: "webhook:github", thread: "github:acme/shop-api#12", from: "octo-dev", action: "candidate", status: "delivered", text: "LGTM", at: now, targets: ["calico"] },
    { id: "t5", source: "webhook:feishu", thread: "feishu:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f", from: "ou_1234567890ab", action: "respond", status: "delivered", text: "群里反馈一个问题", at: now, targets: ["calico"] },
    { id: "t6", source: "chat", thread: "chat:security", from: "Eve <img src=x>", action: "respond", status: "delivered", text: "escape test", at: now, targets: ["calico"] },
  ];
  const sampleThreads = [
    { id: "chat:main", triggers: ["t1"], subscribers: [], last_at: now },
    { id: "github:acme/shop-api#12", triggers: ["t4"], subscribers: ["codex-1"], last_at: now },
    { id: "feishu:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f", triggers: ["t5"], subscribers: [], last_at: now },
    { id: "chat:security", triggers: ["t6"], subscribers: [], last_at: now },
  ];

  const htmlZh = T.inboxHTML(sampleTriggers, sampleThreads);

  // Dropdown <option> keeps real threadId in value, shows human-readable label & clean non-redundant data-sub
  assert.ok(htmlZh.includes('<option value="chat:main" data-sub="→ Calico · 1 条" >主会话</option>'), "chat:main option must show 主会话 without redundant → Calico（主会话）");
  assert.ok(!htmlZh.includes("→ Calico（主会话）"), "must not repeat （主会话） under 主会话");
  assert.ok(htmlZh.includes('<option value="github:acme/shop-api#12" data-sub="订阅：codex-1 · 1 条" >GitHub · shop-api #12</option>'), "GitHub option formatted cleanly");
  assert.ok(htmlZh.includes('<option value="feishu:oc_a1b2c3d4e5f6:om_9e8d7c6b5a4f" data-sub="→ Calico · 1 条" >飞书会话</option>'), "Feishu option formatted cleanly");

  // Routes panel buttons keep data-inbox-pick-thread as real ID and display human label
  assert.ok(htmlZh.includes('data-inbox-pick-thread="chat:main" title="筛选该来源">主会话</button><span class="muted">→ Calico</span>'), "routes panel chat:main uses clean label");
  assert.ok(htmlZh.includes('data-inbox-pick-thread="github:acme/shop-api#12" title="筛选该来源">GitHub · shop-api #12</button>'), "routes panel github thread uses clean label");

  // Event rows must NEVER expose raw thread/source internal strings in visible text
  const listPart = htmlZh.slice(htmlZh.indexOf('id="inbox-list"'));
  assert.ok(listPart.includes("<span>对话</span><span>主会话</span>"), "chat row shows 对话 + 主会话");
  assert.ok(listPart.includes("<span>GitHub · shop-api #12</span><span>from octo-dev</span>"), "GitHub row omits duplicate GitHub badge");
  assert.ok(listPart.includes("<span>飞书会话</span>"), "Feishu row shows 飞书会话");
  assert.ok(!listPart.includes("webhook:github"), "event rows must never leak webhook: prefix");
  assert.ok(!listPart.includes("webhook:feishu"), "event rows must never leak webhook:feishu");
  assert.ok(!listPart.includes("chat:main"), "event rows must never leak chat:main");
  assert.ok(!listPart.includes("github:acme/"), "event rows must never leak raw github: string");
  assert.ok(!listPart.includes("oc_a1b2c3d4e5f6"), "event rows must never leak Feishu chat_id");
  assert.ok(!listPart.includes("ou_1234567890ab"), "event rows must never leak Feishu open_id");
  assert.ok(!htmlZh.includes("<img src=x>"), "XSS characters in sender name must be escaped");
  assert.ok(htmlZh.includes("Eve &lt;img src=x&gt;"), "escaped sender name renders safely");

  // Custom select trigger (syncPick) + popover (openPick) render human-readable selected label & clean sub
  const mockSelect = makeEl("inbox-thread-filter", "SELECT");
  mockSelect.dataset = { pick: "compact", title: "按事件来源筛选" };
  const optMain = { tagName: "OPTION", value: "chat:main", textContent: "主会话", selected: true, disabled: false, dataset: { sub: "→ Calico · 1 条" } };
  const optForge = { tagName: "OPTION", value: "github:acme/shop-api#12", textContent: "GitHub · shop-api #12", selected: false, disabled: false, dataset: { sub: "→ Calico · 1 条" } };
  mockSelect.options = [optMain, optForge];
  mockSelect.children = [optMain, optForge];
  mockSelect.selectedOptions = [optMain];
  const triggerBtn = makeEl("pick-btn", "BUTTON");
  const pvEl = makeEl("pv", "SPAN");
  triggerBtn._qs[".pv"] = pvEl;
  mockSelect._pick = triggerBtn;
  T.syncPick(mockSelect);
  assert.equal(pvEl.innerHTML, '<span class="pt">主会话</span>', "dropdown trigger shows selected 主会话");
  T.openPick(mockSelect);
  assert.ok(T.pickPop.innerHTML.includes('data-v="chat:main"') && T.pickPop.innerHTML.includes("<span>主会话</span><small>→ Calico · 1 条</small>"), "popover renders clean 主会话 title and non-redundant sub");
  assert.ok(T.pickPop.innerHTML.includes('data-v="github:acme/shop-api#12"') && T.pickPop.innerHTML.includes("<span>GitHub · shop-api #12</span><small>→ Calico · 1 条</small>"), "popover renders pal title with real threadId data-v");

  // Filtering still works using real threadId
  T.setView("auto");
  T.setAutoTab("inbox");
  T.autoCache.inbox = { triggers: sampleTriggers, threads: sampleThreads };
  T.selectInboxThread("github:acme/shop-api#12");
  assert.equal(T.getInboxThread(), "github:acme/shop-api#12");
  const filteredHtml = T.getBody().innerHTML;
  assert.ok(filteredHtml.includes('data-inbox-id="t4"') && !filteredHtml.includes('data-inbox-id="t5"'), "filtering by real forge threadId isolates matching events");
  assert.ok(filteredHtml.includes('value="github:acme/shop-api#12"') && filteredHtml.includes("selected>GitHub · shop-api #12</option>"), "selected option preserves real value and human label");

  // Live bilingual switch repaints #auto-body immediately in English
  T.selectInboxThread("");
  ctx.CalicoI18n.setLang("en");
  const htmlEn = T.getBody().innerHTML;
  assert.ok(htmlEn.includes('<option value="chat:main" data-sub="→ Calico · 1 events" >Main chat</option>'), "English dropdown uses Main chat with clean sub");
  assert.ok(!htmlEn.includes("→ Calico (main)"), "English dropdown omits redundant (main)");
  assert.ok(htmlEn.includes("<span>Feishu chat</span>"), "English Feishu row uses Feishu chat");
  ctx.CalicoI18n.setLang("zh");

  console.log("OK: all inbox source label unit, bilingual, picker tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("inbox source labels JS test failed: %v\n%s", err, out)
	}
}
