package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerDrawerAndPaneModelSwitchNoStale(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Copy unification contract (#t17661) ───
assert.ok(i18nSrc.includes('"calico.head.thinking": "在想…"'), "zh calico.head.thinking must be 在想…");
assert.ok(i18nSrc.includes('"calico.head.thinking": "Thinking…"'), "en calico.head.thinking must stay Thinking…");
assert.ok(!i18nSrc.includes('"calico.head.thinking": "思考中…"'), "stale 思考中… must be removed from i18n");
assert.ok(appSrc.includes('tx("calico.head.thinking", "在想…")'), "app.js fallback for calico.head.thinking must be 在想…");
assert.ok(!appSrc.includes('tx("calico.head.thinking", "思考中…")'), "app.js must not keep 思考中… fallback");

// ─── 2. Runtime VM harness with faithful innerHTML <-> textContent semantics ───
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
function stripTags(html) {
  return String(html).replace(/<[^>]*>/g, "");
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  let _textContent = "";
  const el = {
    id, tagName, value: "",
    get textContent() { return _textContent; },
    set textContent(v) {
      const s = String(v ?? "");
      _textContent = s;
      _innerHTML = s;
    },
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) {
      const s = String(v ?? "");
      _innerHTML = s;
      _textContent = stripTags(s);
    },
    get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
    get firstElementChild() { return el.children[0] || null; },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "", src: "",
    style: {
      transform: "", opacity: "", transition: "", paddingLeft: "", paddingRight: "", maxWidth: "", left: "", right: "", top: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 400, clientWidth: 1120,
    offsetWidth: 1140, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { if (k === "href" && !attrs.has(k)) return el.href; return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); } },
    appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    insertBefore(n, ref) { n.parentNode = el; const i = ref ? el.children.indexOf(ref) : -1; if (i >= 0) el.children.splice(i, 0, n); else el.children.push(n); return n; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); c.parentNode = null; return c; },
    remove() { if (el.parentNode) el.parentNode.removeChild(el); },
    after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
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
for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#wd-model").hidden = true;
getEl("#d-model").hidden = true;

// Deferred /api/models controller so tests can pause and resolve model lookups in arbitrary order.
function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
const modelDeferreds = new Map();
function deferModels(kind, machine = "") {
  const key = kind + "@" + machine;
  const d = makeDeferred();
  modelDeferreds.set(key, d);
  return d;
}
function okJSON(data) {
  const raw = JSON.stringify(data);
  return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => raw, json: async () => data };
}

const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "wd-model-test-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class {
    constructor(url) { this.url = String(url || ""); }
    addEventListener() {}
    close() {}
  },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url) => {
    const u = String(url);
    if (u.startsWith("/api/models?")) {
      const sp = new URLSearchParams(u.slice("/api/models?".length));
      const key = (sp.get("kind") || "") + "@" + (sp.get("machine") || "");
      const d = modelDeferreds.get(key);
      if (d) {
        const data = await d.promise;
        return okJSON(data);
      }
      return okJSON({ models: [], efforts: [] });
    }
    return okJSON({ ok: true, turns: [] });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setCurrent: (c) => { current = c; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, openWorkerDrawer, closeWorkerDrawer, syncWorkerDrawerMeta, renderWdModel, renderHead, renderWorkerModel, route, chpHeadState, wdMoreState, modelInfo, modelInfoResolved };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

async function flushMicrotasks(n = 24) {
  for (let i = 0; i < n; i++) await Promise.resolve();
}

(async () => {
  // Check chpHeadState copy unification (#t17661)
  assert.equal(T.chpHeadState({ status: "working", alive: true }).human, "在想…", "chpHeadState working label must be 在想…");
  assert.equal(T.chpHeadState({ status: "waiting", alive: true }).human, "在想…", "chpHeadState waiting label must be 在想…");

  // Shared workers & agents fixture:
  // - audit-query-fp: claude / custom-claude-gw (no effort)
  // - fix-chip-align: antigravity / gemini-4-neon-xhigh (label resolves to Gemini 4 Neon (XHigh))
  // - fix-term-copy: antigravity / gemini-4-neon-xhigh (same effortful model as fix-chip-align)
  // - default-codex: codex / ["", ""] (agent default model, unknown until modelsFor resolves)
  // - manual-plain: no run info
  T.setView("calico");
  T.setState({
    agents: [
      { pane_id: "p-claude", name: "audit-query-fp", label: "排查检索误杀", kind: "claude", status: "working", is_agent: true, cwd: "/repo/a", run: ["custom-claude-gw", ""] },
      { pane_id: "p-agy1", name: "fix-chip-align", label: "修复行内文件芯片基线对齐", kind: "agy", status: "working", is_agent: true, cwd: "/repo/b", run: ["gemini-4-neon-xhigh", ""] },
      { pane_id: "p-agy2", name: "fix-term-copy", label: "修网页终端光标复制", kind: "antigravity", status: "working", is_agent: true, cwd: "/repo/c", run: ["gemini-4-neon-xhigh", ""] },
      { pane_id: "p-codex", name: "default-codex", label: "默认模型任务", kind: "codex", status: "working", is_agent: true, cwd: "/repo/d", run: ["", ""] },
      { pane_id: "p-plain", name: "manual-plain", label: "手动启动", kind: "claude", status: "idle", is_agent: true, cwd: "/repo/e" },
    ],
    shells: [
      { pane_id: "p-sh", name: "sh-1", kind: "shell", is_agent: false, cwd: "/repo/s" },
    ],
    machines: [],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "audit-query-fp", label: "排查检索误杀", pane_id: "p-claude", kind: "claude", status: "working", run: ["custom-claude-gw", ""], ended: false },
      { name: "fix-chip-align", label: "修复行内文件芯片基线对齐", pane_id: "p-agy1", kind: "antigravity", status: "working", run: ["gemini-4-neon-xhigh", ""], ended: false },
      { name: "fix-term-copy", label: "修网页终端光标复制", pane_id: "p-agy2", kind: "antigravity", status: "working", run: ["gemini-4-neon-xhigh", ""], ended: false },
      { name: "default-codex", label: "默认模型任务", pane_id: "p-codex", kind: "codex", status: "working", run: ["", ""], ended: false },
      { name: "manual-plain", label: "手动启动", pane_id: "p-plain", kind: "claude", status: "idle", ended: false },
    ],
  });

  const wdModel = getEl("#wd-model");
  const wdStatus = getEl("#wd-status");

  // ── Case 1: claude (custom-claude-gw) -> agy (gemini-4-neon-xhigh) with SLOW modelsFor("agy") ──
  const claudeDef = deferModels("claude");
  const agyDef = deferModels("agy");
  claudeDef.resolve({ models: [], efforts: ["low", "medium", "high"] });

  T.openWorkerDrawer({ worker: "audit-query-fp" });
  await flushMicrotasks();
  assert.equal(wdModel.hidden, false);
  assert.equal(wdModel.textContent, "Custom Claude Gw");
  assert.ok(wdStatus.innerHTML.includes("Custom Claude Gw") && wdStatus.title.includes("custom-claude-gw"));

  // Now switch drawer to agy worker while /api/models?kind=agy is STILL pending!
  T.openWorkerDrawer({ worker: "fix-chip-align" });
  // Synchronously — zero microtasks later — Custom Claude Gw MUST be completely gone!
  assert.ok(!wdModel.textContent.includes("Custom Claude"), "stale claude model must NEVER remain in #wd-model during slow modelsFor");
  assert.ok(!wdStatus.innerHTML.includes("Custom Claude") && !wdStatus.title.includes("custom-claude"), "stale claude model must NEVER remain in #wd-status during slow modelsFor");
  assert.equal(wdModel.hidden, false, "known run[0] renders preliminary model immediately");
  assert.equal(wdModel.textContent, "Gemini 4 Neon · 很高", "known run[0] must show immediate friendly fallback + extracted effort before modelsFor resolves");

  // SSE tick while modelsFor("agy") is still pending must keep new preliminary model intact
  T.syncWorkerDrawerMeta();
  assert.equal(wdModel.textContent, "Gemini 4 Neon · 很高");
  assert.ok(wdStatus.innerHTML.includes("Gemini 4 Neon") && wdStatus.innerHTML.includes("很高"));

  // Now resolve /api/models?kind=agy
  agyDef.resolve({
    models: [{ id: "gemini-4-neon-xhigh", label: "Gemini 4 Neon (XHigh)" }],
    efforts: [],
  });
  await flushMicrotasks();
  assert.equal(wdModel.hidden, false);
  assert.ok(wdModel.innerHTML.includes('<span class="wd-model-name">Gemini 4 Neon</span>'), "resolved agy model upgrades to pretty label");
  assert.ok(wdModel.innerHTML.includes('<span class="wd-model-effort"> · 很高</span>'), "resolved agy model extracts compact effort span");
  assert.equal(wdModel.textContent, "Gemini 4 Neon · 很高");
  assert.ok(wdStatus.innerHTML.includes("Gemini 4 Neon") && wdStatus.title.includes("gemini-4-neon-xhigh"));

  // ── Case 2: setHTML dirty-_html regression (agy effort -> claude no-effort -> agy same effort) ──
  // Switch agy1 (effort) -> claude (no effort) -> agy2 (same effort, cached modelsFor).
  // Previously setText/textContent left wdModel._html stale, causing setHTML to skip updating innerHTML!
  T.openWorkerDrawer({ worker: "audit-query-fp" });
  assert.equal(wdModel.textContent, "Custom Claude Gw");
  assert.equal(wdModel.innerHTML, "Custom Claude Gw");

  T.openWorkerDrawer({ worker: "fix-term-copy" });
  assert.ok(!wdModel.textContent.includes("Custom Claude"), "cached agy switch must immediately replace claude model");
  assert.ok(wdModel.innerHTML.includes('<span class="wd-model-name">Gemini 4 Neon</span>'), "cached agy switch renders immediately without stale _html skip");
  assert.equal(wdModel.textContent, "Gemini 4 Neon · 很高");

  // Also test direct renderWdModel transitions without openWorkerDrawer reset (defending setText -> setHTML coherence)
  await T.renderWdModel({ pane_id: "p-claude", kind: "claude", run: ["custom-claude-gw", ""] }, null);
  assert.equal(wdModel.textContent, "Custom Claude Gw");
  await T.renderWdModel({ pane_id: "p-agy1", kind: "agy", run: ["gemini-4-neon-xhigh", ""] }, null);
  assert.equal(wdModel.textContent, "Gemini 4 Neon · 很高", "direct renderWdModel must never hit stale setHTML _html cache");
  assert.ok(wdModel.innerHTML.includes('<span class="wd-model-name">Gemini 4 Neon</span>'));

  // ── Case 3: Switch from custom-claude-gw to default-only worker (run: ["", ""]) with SLOW modelsFor("codex") ──
  const codexDef = deferModels("codex");
  T.openWorkerDrawer({ worker: "audit-query-fp" });
  assert.equal(wdModel.textContent, "Custom Claude Gw");

  T.openWorkerDrawer({ worker: "default-codex" });
  assert.equal(wdModel.hidden, true, "default-only worker hides #wd-model while modelsFor is pending");
  assert.equal(wdModel.textContent, "", "default-only worker clears old text while modelsFor is pending");
  assert.ok(!wdStatus.innerHTML.includes("Custom Claude"), "#wd-status must not show stale claude model");

  // Repeated SSE tick while codex modelsFor is still pending must keep #wd-model hidden
  T.syncWorkerDrawerMeta();
  assert.equal(wdModel.hidden, true);

  codexDef.resolve({
    default: "gpt-5.4",
    models: [{ id: "gpt-5.4", label: "GPT-5.4" }],
    efforts: ["low", "medium", "high"],
  });
  await flushMicrotasks();
  assert.equal(wdModel.hidden, false);
  assert.equal(wdModel.textContent, "GPT-5.4（默认）");
  assert.ok(wdStatus.innerHTML.includes("GPT-5.4") && wdStatus.title.includes("gpt-5.4"));

  // ── Case 4: Close drawer while modelsFor is in flight -> late resolve must NOT pollute closed drawer ──
  const slowDef = deferModels("pi");
  T.setState({
    agents: [
      { pane_id: "p-pi", name: "slow-pi", label: "慢接口", kind: "pi", status: "working", is_agent: true, cwd: "/repo/p", run: ["", ""] },
      { pane_id: "p-claude", name: "audit-query-fp", label: "排查检索误杀", kind: "claude", status: "working", is_agent: true, cwd: "/repo/a", run: ["custom-claude-gw", ""] },
      { pane_id: "p-agy1", name: "fix-chip-align", label: "修复行内文件芯片基线对齐", kind: "agy", status: "working", is_agent: true, cwd: "/repo/b", run: ["gemini-4-neon-xhigh", ""] },
      { pane_id: "p-codex", name: "default-codex", label: "默认模型任务", kind: "codex", status: "working", is_agent: true, cwd: "/repo/d", run: ["", ""] },
      { pane_id: "p-plain", name: "manual-plain", label: "手动启动", kind: "claude", status: "idle", is_agent: true, cwd: "/repo/e" },
    ],
    shells: [{ pane_id: "p-sh", name: "sh-1", kind: "shell", is_agent: false, cwd: "/repo/s" }],
    machines: [],
  });
  T.openWorkerDrawer({ worker: "slow-pi", paneId: "p-pi" });
  assert.equal(wdModel.hidden, true);
  T.closeWorkerDrawer({ immediate: true });
  slowDef.resolve({ default: "pi-model-x", models: [{ id: "pi-model-x", label: "Pi Model X" }], efforts: [] });
  await flushMicrotasks();
  assert.equal(wdModel.hidden, true, "late modelsFor must not unhide closed drawer #wd-model");
  assert.equal(wdModel.textContent, "", "late modelsFor must not write into closed drawer #wd-model");

  // ── Case 5: Standalone pane view (#d-model) switching with slow modelsFor ──
  // Reset model caches for a fresh uncached slow lookup on standalone pane view
  delete T.modelInfo["agy@"];
  delete T.modelInfoResolved["agy@"];
  delete T.modelInfo["doubao@"];
  delete T.modelInfoResolved["doubao@"];
  const paneAgyDef = deferModels("agy");
  const paneDoubaoDef = deferModels("doubao");

  T.setState({
    agents: [
      { pane_id: "p-claude", name: "audit-query-fp", kind: "claude", status: "working", is_agent: true, cwd: "/repo/a", run: ["custom-claude-gw", ""] },
      { pane_id: "p-agy1", name: "fix-chip-align", kind: "agy", status: "working", is_agent: true, cwd: "/repo/b", run: ["gemini-4-neon-xhigh", ""] },
      { pane_id: "p-doubao", name: "default-doubao", kind: "doubao", status: "working", is_agent: true, cwd: "/repo/f", run: ["", ""] },
      { pane_id: "p-plain", name: "manual-plain", kind: "claude", status: "idle", is_agent: true, cwd: "/repo/e" },
    ],
    shells: [{ pane_id: "p-sh", name: "sh-1", kind: "shell", is_agent: false, cwd: "/repo/s" }],
    machines: [],
  });

  const dModel = getEl("#d-model");
  ctx.location.hash = "#/p/p-claude";
  T.route();
  await flushMicrotasks();
  assert.equal(dModel.hidden, false);
  assert.equal(dModel.textContent, "Custom Claude Gw");
  assert.ok(dModel.innerHTML.includes('class="eng-ico"') && dModel.title.includes("custom-claude-gw"));

  // Switch standalone pane to agy while /api/models?kind=agy is pending
  ctx.location.hash = "#/p/p-agy1";
  T.route();
  assert.ok(!dModel.textContent.includes("Custom Claude"), "standalone #d-model must never retain stale claude model during slow modelsFor");
  assert.equal(dModel.hidden, false);
  assert.equal(dModel.textContent, "Gemini 4 Neon·很高");

  paneAgyDef.resolve({ models: [{ id: "gemini-4-neon-xhigh", label: "Gemini 4 Neon (XHigh)" }], efforts: [] });
  await flushMicrotasks();
  assert.equal(dModel.textContent, "Gemini 4 Neon·很高");
  assert.ok(dModel.title.includes("gemini-4-neon-xhigh"));

  // Switch standalone pane to default-only doubao while /api/models?kind=doubao is pending
  ctx.location.hash = "#/p/p-doubao";
  T.route();
  assert.equal(dModel.hidden, true, "standalone #d-model hides while default-only modelsFor is pending");
  assert.equal(dModel.textContent, "", "standalone #d-model clears old text while default-only modelsFor is pending");

  paneDoubaoDef.resolve({ default: "Auto", models: [{ id: "Auto", label: "Doubao Auto" }], efforts: ["high"] });
  await flushMicrotasks();
  assert.equal(dModel.hidden, false);
  assert.equal(dModel.textContent, "Doubao Auto");
  assert.ok(dModel.innerHTML.includes('title="Doubao"'));

  // Switch standalone pane to a pane without run info -> cleared & hidden
  ctx.location.hash = "#/p/p-plain";
  T.route();
  assert.equal(dModel.hidden, true);
  assert.equal(dModel.textContent, "");
  assert.equal(dModel.title, "");

  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, out)
	}
}
