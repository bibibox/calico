package calico

import (
	"path/filepath"
	"testing"
)

// TestWebModalTabJitterContracts locks zero-jitter steady geometry, scrollbar
// gutter stability, WebKit top-layer safety (transform: none + contain: style),
// in-place plugin tab updates without empty-state collapse, scroll preservation
// across in-place re-renders, and zero-shift loading placeholders in web/.
func TestWebModalTabJitterContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
process.on("unhandledRejection", () => {});

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const allAppSrc = bundle.readWebAllAppJS();

// ─── 1. Static CSS contracts ───
const cssMarkers = [
  "dialog#launch {\n  height: min(520px, calc(var(--vh, 100dvh) - 48px));",
  "dialog.mem-io-sheet {\n  margin: auto; padding: 0;\n  width: min(460px, calc(100vw - 32px)); max-width: calc(100vw - 32px);\n  height: min(440px, calc(var(--vh, 100dvh) - 56px));",
  "dialog.tm-sheet {\n  margin: auto; padding: 0;\n  width: min(520px, calc(100vw - 32px)); max-width: calc(100vw - 32px);\n  height: min(440px, calc(var(--vh, 100dvh) - 56px));",
  ".tm-when { display: flex; align-items: center; align-content: flex-start; gap: 8px; flex-wrap: wrap; min-width: 0; }",
  "dialog.int-sheet {\n  margin: auto; padding: 0;\n  flex-direction: column;\n  width: min(544px, calc(100vw - 32px)); max-width: calc(100vw - 32px);\n  height: min(560px, calc(var(--vh, 100dvh) - 44px));",
  'dialog.int-sheet[data-modal-kind="plugin-install"],\ndialog.int-sheet[data-modal-kind="cli-guide"] {\n  height: min(440px, calc(var(--vh, 100dvh) - 44px));',
  ".int-sheet-body {\n  flex: 1 1 auto; min-height: 0; overflow-y: auto; overflow-x: hidden; overscroll-behavior: contain;\n  scrollbar-gutter: stable;",
  ".int-sheet-foot {\n  display: flex; align-items: center; justify-content: space-between; gap: 10px;\n  min-height: 54px;",
  ".int-probe-box {\n  display: flex; align-items: center; gap: 9px; padding: 9px 11px; border-radius: 9px;\n  min-height: 54px;",
  ".plg-panel { display: grid; grid-template-columns: minmax(0, 1fr); gap: 13px; align-content: start; min-width: 0; }",
  ".mobile-connect-sheet {\n  width: min(420px, calc(100vw - 28px));\n  height: min(540px, calc(var(--vh, 100dvh) - 48px));",
  ".mc-qr-placeholder {\n  width: 166px;\n  height: 166px;",
  ".mc-code-placeholder {\n  visibility: hidden;",
];
{
  const name = "web/app.css", src = cssSrc;
  for (const m of cssMarkers) {
    assert.ok(src.includes(m), name + " missing steady-modal CSS marker: " + m);
  }
  assert.doesNotMatch(src, /\.tm-when\s*\{[^}]*min-height:\s*112px/, name + ": .tm-when must not force 112px empty vertical gap");
  // WebKit red line: none of the modal dialogs may introduce contain: layout
  for (const sel of [".sheet", "dialog#launch", "dialog.int-sheet", "dialog.tm-sheet", "dialog.mem-io-sheet", ".mobile-connect-sheet"]) {
    const escaped = sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const re = new RegExp("(?:^|\\n)[ \\t]*" + escaped + "\\s*\\{[^}]*contain:\\s*[^;]*layout");
    assert.doesNotMatch(src, re, name + ": " + sel + " must not set contain: layout");
  }
}

// ─── 2. Static JS contracts ───
const jsMarkers = [
  "function stopPluginModalResources()",
  "function resetIntModalChrome()",
  "function syncPluginTabInk(",
  "function schedulePluginTabInk(",
  "function switchPluginTab(",
  'intModal.setAttribute("data-modal-kind", kind === "feishu" ? "feishu" : "gitforge")',
  'intModal.setAttribute("data-modal-kind", "plugin")',
  'intModal.setAttribute("data-modal-kind", "plugin-install")',
  'intModal.setAttribute("data-modal-kind", "cli-guide")',
  'class="plg-panel" role="tabpanel"',
  "runForgeProbe(item, { skipInitialRender: true })",
  "mc-code-placeholder",
];
{
  const name = "web/app*.js", src = allAppSrc;
  for (const m of jsMarkers) {
    assert.ok(src.includes(m), name + " missing modal stability JS marker: " + m);
  }
  // Hoisted functions only (no late const arrows for new modal helpers)
  assert.doesNotMatch(src, /const\s+(?:resetIntModalChrome|stopPluginModalResources|syncPluginTabInk|schedulePluginTabInk|switchPluginTab)\s*=/, name + ": modal helpers must be hoisted functions");
}

// ─── 3. Node VM behavioral checks ───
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
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let html = "";
  const el = {
    id, tagName: "DIV", value: "", textContent: "",
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v); el._htmlWrites++; },
    _htmlWrites: 0,
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 800, clientHeight: 500,
    scrollWidth: 400, clientWidth: 400, offsetLeft: 18, offsetWidth: 56, offsetHeight: 32, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {}, _anims: [],
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
      set transform(v) { styles.set("transform", String(v)); },
      get transform() { return styles.get("transform") || ""; },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel.startsWith("#")) return getEl(sel);
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    matches() { return false; },
    animate(keyframes, options) {
      const a = { keyframes, options, cancelled: false, cancel() { this.cancelled = true; }, onfinish: null, oncancel: null };
      el._anims.push(a);
      return a;
    },
    getAnimations() { return el._anims.filter((a) => !a.cancelled); },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {},
    focus() {}, select() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; el.dispatch("close"); },
    getBoundingClientRect() { return { top: 150, bottom: 750, left: 448, right: 992, width: 544, height: 600 }; },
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
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#launch")._qs[".sheet-body"] = getEl("#launch-body");

let resolveCfgFetch;
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: { closedBy: "any" } },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "modal-jitter-uuid" },
  performance: { now: () => 1000 },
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
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: (url) => {
    const u = String(url);
    if (u.includes("/plugins/demo/config")) {
      return new Promise((res) => {
        resolveCfgFetch = () => res({ ok: true, status: 200, text: async () => JSON.stringify({ schema: [{ key: "k", label: "K", type: "string" }], values: { k: "v" }, secret_set: {} }) });
      });
    }
    if (u.includes("/integrations/github/probe")) {
      return new Promise(() => {}); // stays pending so we inspect initial open render
    }
    return Promise.resolve({ ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setIntPayload: (v) => { intPayload = v; }, setPluginsPayload: (v) => { pluginsPayload = v; }, openIntModal, openPluginModal, switchPluginTab, renderIntModal, setLaunchMode, getDraft: () => intModalDraft, mountAppPanelsIfRegistered };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();
const T = ctx.__test;

(async () => {
  // 3a) Opening GitHub integration with gh auth initializes probeState="probing" on first render (no double-render flash)
  T.setIntPayload({
    integrations: [
      { kind: "github", name: "GitHub", configured: false, enabled: false, config: { auth_mode: "gh" }, extra: { supports_gh: true, supports_pat: true } },
      { kind: "feishu", name: "飞书机器人", configured: false, enabled: false, config: { region: "cn" }, extra: {} },
    ],
  });
  const bodyEl = getEl("#int-modal-body");
  bodyEl._htmlWrites = 0;
  T.openIntModal("github");
  assert.equal(getEl("#int-modal").getAttribute("data-modal-kind"), "gitforge");
  assert.equal(T.getDraft().probeState, "probing");
  assert.equal(bodyEl._htmlWrites, 1, "openIntModal(github) must render once directly in probing state without double-render flash");

  // 3b) In-place Feishu re-render preserves body.scrollTop while modal is open
  T.openIntModal("feishu");
  assert.equal(getEl("#int-modal").getAttribute("data-modal-kind"), "feishu");
  bodyEl.scrollTop = 165;
  T.renderIntModal({ kind: "feishu", name: "飞书机器人", configured: false, enabled: false, config: { region: "cn" }, extra: {} });
  assert.equal(bodyEl.scrollTop, 165, "in-place Feishu re-render must preserve body scrollTop");

  // 3c) Plugin modal tab switch: in-place tab bar preservation + direct loading render (no empty-state flash)
  T.setPluginsPayload({
    plugins: [{ id: "demo", name: "Demo", kind: "service", version: "1.0.0", state: "connected", capabilities: { logs: true, start: true, stop: true }, config_schema: [] }],
  });
  const tabsEl = getEl("#int-modal-tabs");
  tabsEl._htmlWrites = 0;
  T.openPluginModal("demo", "overview");
  assert.equal(getEl("#int-modal").getAttribute("data-modal-kind"), "plugin");
  const initialTabWrites = tabsEl._htmlWrites;
  assert.equal(initialTabWrites, 1, "openPluginModal mounts tab bar once");

  bodyEl.scrollTop = 120;
  bodyEl._htmlWrites = 0;
  T.switchPluginTab("config");
  assert.equal(tabsEl._htmlWrites, initialTabWrites, "switching plugin tab must update aria-selected in-place without rebuilding tab bar DOM");
  assert.equal(bodyEl._htmlWrites, 1, "switching to unloaded config tab must render once directly into loading state");
  assert.ok(bodyEl.innerHTML.includes("int-modal-loading"), "config tab immediately renders steady loading state instead of empty-state flash");
  assert.equal(bodyEl.scrollTop, 0, "switching plugin tab resets body scrollTop to 0");
  resolveCfgFetch();
  await new Promise((r) => setTimeout(r, 15));
  assert.ok(bodyEl.innerHTML.includes("plg-config-form"), "config form renders once fetch settles");
  assert.equal(tabsEl._htmlWrites, initialTabWrites, "async config resolution must not destroy tab bar DOM");

  // 3d) The launcher's terminal tab resets #launch .sheet-body scrollTop to 0; its Agent tab hands over
  // to the new-session picker (07g) instead of a form of its own.
  const launchBody = getEl("#launch-body");
  launchBody.scrollTop = 140;
  T.setLaunchMode("shell");
  assert.equal(launchBody.scrollTop, 0, "switching #launch to shell tab resets scrollTop to 0");
  getEl("#launch").showModal();
  T.setLaunchMode("agent");
  assert.equal(getEl("#launch").open, false, "the Agent tab closes the terminal sheet");
  assert.ok(getEl("#proj-launch").open && getEl("#proj-launch").innerHTML.includes("data-pl-kind="), "and opens the new-session picker");

  console.log("OK: all modal tab jitter contracts passed");
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("modal tab jitter contract tests failed: %v\n%s", err, out)
	}
}
