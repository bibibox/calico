package calico

import (
	"path/filepath"
	"testing"
)

func TestWebV0290DispatchCapsuleSwapAndPendingGuard(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const allAppSrc = bundle.readWebAllAppJS();

// 1) Static contract checks (opt-in #t-bar stays hidden by default; fallback lives in Settings)
assert.ok(htmlSrc.includes('<div class="chips is-collapsed" id="t-bar" hidden>') && htmlSrc.includes('id="t-toggle"') && htmlSrc.includes('id="t-controls" hidden') && htmlSrc.includes('id="t-reset"') && htmlSrc.includes('id="t-quota"'), "index.html must keep opt-in dispatch capsule hidden by default with controls, reset, and quota %");
assert.ok(allAppSrc.includes("不同任务想用不同模型？直接在对话里告诉 Calico，说一遍就能记住。"), "settings fallback card must carry the pale-gray chat hint");
assert.ok(allAppSrc.includes('id="fs-swap-toggle-btn"') && allAppSrc.includes('id="fs-swap-panel"'), "Feishu configured modal must provide inline swap bot entry");
assert.ok(cssSrc.includes(".dispatch-pill") && cssSrc.includes(".dispatch-reset") && cssSrc.includes(".int-sec-head") && cssSrc.includes(".int-set-note"), "app.css must style dispatch capsule, swap button header, and settings hint note");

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
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, offsetWidth: 400, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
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
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

const storage = new Map();
const fetchLog = [];
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1280, innerHeight: 800,
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "v0290-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init) => {
    const body = init?.body ? JSON.parse(init.body) : null;
    fetchLog.push({ url, method: init?.method || "GET", body });
    if (String(url).includes("/api/super/settings")) {
      return { ok: true, status: 200, json: async () => ({ settings: { worker_machine: "", worker_kind: "codex", worker_model: "gpt-default", worker_effort: "medium" } }) };
    }
    if (String(url).includes("/api/models")) {
      return { ok: true, status: 200, json: async () => ({ models: [{ id: "gpt-default", label: "GPT Default" }, { id: "claude-sonnet", label: "Sonnet" }], efforts: ["low", "medium", "high"] }) };
    }
    if (String(url).includes("/api/super/say")) {
      return { ok: true, status: 200, json: async () => ({ ok: true, entry: "e99", trigger: "t99" }) };
    }
    if (String(url).includes("/api/super/integrations/feishu/onboard")) {
      return { ok: true, status: 200, json: async () => ({ state: "idle" }) };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setState: (st) => { localState = st; state = mergedState(); }, setView: (v) => { view = v; }, renderTarget, sendSuper, activePending, renderSuper, settingsHTML, entryPendingNow, mountAppPanelsIfRegistered };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();

(async () => {
  const T = ctx.__test;
  T.setView("calico");
  T.setState({ ok: true, machines: [{ id: "", name: "本机", local: true, online: true, agents: ["codex", "claude"] }], agents: [], shells: [] });

  // 2) renderTarget(true) still hydrates targetDefault from settings without crashing when #t-bar is absent
  await T.renderTarget(true);
  await new Promise((r) => setImmediate(r));

  // 3) #t17337 Rule 2 guard: unquoted sendSuper recedes ONLY an immediately
  //    preceding <5m --opt card; >5m --opt and earlier async cards stay pending.
  const nowIso = new Date().toISOString();
  const oldIso = new Date(Date.now() - 6 * 60 * 1000).toISOString();
  const entries = [
    { id: "e1", role: "calico", text: "要直接合并吗？", at: oldIso, options: ["合并", "再看看"] },
  ];
  T.setSup({
    router: { alive: true, status: "idle" },
    entries,
    pending: [{ id: "e1", at: oldIso, summary: "要直接合并吗？", options: ["合并", "再看看"] }],
    pinned: [],
    workers: [],
  });
  await T.sendSuper("顺便帮我查下另一个报错", null, false);
  assert.equal(T.activePending().length, 1, "unquoted sendSuper must keep >5m --opt pending");
  assert.equal(T.activePending()[0].id, "e1");
  const lastSay = fetchLog.filter((x) => x.url === "/api/super/say").pop();
  assert.equal(lastSay.body.kind, "", "reset dispatch bar must send empty kind");
  assert.equal(lastSay.body.machine, "", "reset dispatch bar must send empty machine");

  // Legacy hub fallback without sup.pending also keeps --opt across unquoted user message
  const legacy = [
    { id: "e1", role: "calico", text: "要合并吗？", at: nowIso, options: ["合并", "不合并"] },
    { id: "e2", role: "user", text: "另起一个新话题", at: nowIso },
  ];
  T.setSup({ router: { alive: true, status: "idle" }, entries: legacy, pinned: [], workers: [] });
  assert.equal(T.entryPendingNow(legacy, 0, "e1"), true, "legacy fallback must keep --opt pending on unquoted user msg");
  legacy.push({ id: "e3", role: "user", text: "合并", at: nowIso, re: { entry: "e1" } });
  assert.equal(T.entryPendingNow(legacy, 0, "e1"), false, "explicit quote resolves --opt in legacy fallback");

  // 4) Settings HTML contains fallback subtitle and pale-gray chat hint below the worker fields
  const sHtml = T.settingsHTML({ settings: { router_kind: "claude", worker_kind: "codex", worker_cwd: "~", reply_chars: 200, stall_minutes: 10 }, router_dir: "/tmp/r" });
  assert.ok(sHtml.includes("不同任务想用不同模型？直接在对话里告诉 Calico，说一遍就能记住。"));
  assert.ok(sHtml.includes('class="int-set-note set-worker-chat-hint"'));

  console.log("ALL V0290 WEB UI TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node v0290 web UI test failed: %v\n%s", err, out)
	}
}
