package calico

import (
	"path/filepath"
	"testing"
)

func TestWebAccentPolishAndPresets(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const panelsSrc = require("./scripts/web-bundle.cjs").readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static HTML & CSS visual hierarchy contracts ───
assert.equal(htmlSrc.includes('<meta name="color-scheme" content="light dark">'), true, "index.html must declare color-scheme meta");
assert.equal(htmlSrc.includes('g("accent")'), false, "index.html pre-paint script must not read retired calico.accent");
assert.equal(htmlSrc.includes("dataset.accent"), false, "index.html pre-paint script must not write retired data-accent");
assert.equal(cssSrc.includes('data-accent="'), false, "CSS must not retain legacy :root[data-accent=...] override blocks");
assert.equal(cssSrc.includes(".accent-pick"), false, "CSS must remove retired .accent-pick picker styles");
assert.equal(cssSrc.includes("--swatch-amber"), false, "CSS must remove retired --swatch-* accent tokens");
assert.equal(i18nSrc.includes('"prefs.accent"'), false, "i18n must remove retired prefs.accent keys");

function cssBlock(selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = cssSrc.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.ok(m, "expected CSS block for " + selector);
  return m[1];
}

// Neutral monochrome thread navigation, unread divider & active states (no --attn tint)
for (const sel of [
  ".unread-sep",
  ".th-head-btn.has-active",
  "#v-calico .re.active",
  "#v-calico .re.active :is(.re-topic, .re-who)",
  "#v-calico .re.active .re-tail",
  ".msg-acts button.focus-btn.active",
  ".item-th-btn.active",
  ".th-pop-item.active",
  ".th-pop-item.active .th-pop-title",
]) {
  assert.ok(!cssBlock(sel).includes("--attn"), sel + " must stay neutral monochrome without --attn");
}
assert.ok(!cssSrc.includes(".thread-entry") && !cssSrc.includes(".msg-foot"), "Plan A must remove obsolete .thread-entry and .msg-foot rules");
assert.ok(
  cssBlock(".unread-sep").includes("var(--fg-3)") &&
  cssBlock(".unread-sep::after").includes("var(--line-2)") &&
  !cssBlock(".unread-sep::after").includes("--attn"),
  ".unread-sep text and hairline gradient must stay restrained neutral gray"
);

// Neutral pending tray surface, border, label, dismiss; only .pending-dot lights up with --attn
for (const sel of [".pending-bar", ".pending-label", ".pending-done", ".pending-more"]) {
  assert.ok(!cssBlock(sel).includes("--attn"), sel + " must stay neutral without --attn fill/border/text");
}
assert.ok(cssBlock(".pending-dot").includes("var(--attn)"), ".pending-dot must use var(--attn)");
assert.ok(!cssSrc.includes(".pending-dot.is-later"), "pending bar must not style retired .pending-dot.is-later");
assert.ok(!cssSrc.includes(".pending-dot.neutral"), "pending bar must no longer style a gray .pending-dot.neutral");
assert.ok(cssBlock(".pending-bar").includes("border-radius: 10px"), ".pending-bar must use 10px micro-rounded floating bar");
assert.ok(!cssBlock(".pending-done").includes("border-left"), ".pending-done must not render a hard vertical divider line");
assert.ok(
  cssBlock(".pin-ind svg").includes("stroke-width: 1.6") &&
  cssBlock(".msg-acts button.pin-btn svg").includes("stroke-width: 1.6"),
  "all site-wide pin SVG icons must share unified 1.6 linear stroke-width"
);
assert.ok(
  cssBlock(".msg-acts button.pin-btn .pin-body").includes("fill: transparent") &&
  cssBlock(".msg-acts button.pin-btn.on .pin-body").includes("fill: currentColor") &&
  cssBlock(".msg-acts button.pin-btn.on:hover").includes("color: var(--fg)") &&
  cssBlock(".pin-ind .pin-body").includes("fill: currentColor"),
  "unpinned pin icon must stay hollow while pinned button and indicator use solid currentColor fill with crisp hover"
);
assert.ok(cssSrc.includes(".msg-acts .act-sep"), "message action bar must include subtle group divider .act-sep");
assert.ok(cssSrc.includes("@supports (-webkit-touch-callout: none)"), "iPadOS/iOS WebKit scroll-clip guard must exist");
assert.ok(
  cssSrc.includes(".pending-bar:hover .pending-done") &&
  cssSrc.includes(".pending-bar:focus-within .pending-done") &&
  cssSrc.includes("@media (hover: none) and (pointer: coarse), (max-width: 760px)"),
  "done button must stay muted until hover/focus on desktop and remain clearly visible on touch/mobile devices"
);

// True attention anchors use --attn cleanly
for (const sel of [".count-pill.attn", ".count-pill.unread", ".super-jump .sj-badge", "#router-ctx.warn"]) {
  assert.ok(cssBlock(sel).includes("--attn"), sel + " must use --attn");
}
assert.ok(
  cssBlock(".toast.attn").includes("var(--attn-solid)") && !cssBlock(".toast.attn").includes("#b45309"),
  ".toast.attn must use --attn-solid token instead of hardcoded amber"
);
assert.ok(!cssSrc.includes("#9a4208; color: #fff"), "dark .toast.attn must not hardcode amber background");

// Dynamic oklab --attn-soft / --attn-line & dark --st-solid-* base repairs
{
  const lightRoot = cssBlock(":root");
  const sysDarkRoot = cssBlock(':root:not([data-theme="light"])');
  const expDarkRoot = cssBlock(':root[data-theme="dark"]');
  assert.equal(lightRoot.includes("--attn-soft: color-mix(in oklab, var(--attn) 10%, var(--bg));"), true, "light --attn-soft must use oklab 10% mix");
  assert.equal(lightRoot.includes("--attn-line: color-mix(in oklab, var(--attn) 38%, var(--line-2));"), true, "light --attn-line must use oklab 38% mix");
  for (const [label, blk] of [["system dark", sysDarkRoot], ["explicit dark", expDarkRoot]]) {
    assert.equal(blk.includes("--attn-soft: color-mix(in oklab, var(--attn) 14%, var(--bg));"), true, label + " --attn-soft must use oklab 14% mix");
    assert.equal(blk.includes("--attn-line: color-mix(in oklab, var(--attn) 38%, var(--line-2));"), true, label + " --attn-line must use oklab 38% mix");
    assert.equal(blk.includes("--st-solid-bg: var(--accent);"), true, label + " --st-solid-bg must follow var(--accent)");
    assert.equal(blk.includes("--st-solid-fg: var(--on-accent);"), true, label + " --st-solid-fg must follow var(--on-accent)");
  }
}

// All 6 coats x light/dark (12 screens) calibrated --attn tokens meet WCAG AA >= 4.5 on bg and bg-2
function hexToRgb(h) {
  const s = h.replace("#", "");
  return [0, 2, 4].map((i) => parseInt(s.slice(i, i + 2), 16) / 255);
}
function relLum(h) {
  const [r, g, b] = hexToRgb(h).map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
function contrast(a, b) {
  const la = relLum(a), lb = relLum(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}
function extractHexTokens(block) {
  const out = {};
  for (const m of block.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;/g)) {
    out[m[1]] = m[2].toLowerCase();
  }
  return out;
}
function checkCoatAttnContrast(label, block, wantAttn, wantSolid) {
  const tok = extractHexTokens(block);
  for (const k of ["bg", "bg-2", "attn", "attn-solid", "on-attn", "on-attn-solid"]) {
    assert.equal(Boolean(tok[k]), true, label + " missing --" + k);
  }
  assert.equal(tok["attn"], wantAttn, label + " --attn hex mismatch");
  assert.equal(tok["attn-solid"], wantSolid, label + " --attn-solid hex mismatch");
  assert.equal(contrast(tok["attn"], tok["bg"]) >= 4.5, true, label + " --attn vs --bg < 4.5");
  assert.equal(contrast(tok["attn"], tok["bg-2"]) >= 4.5, true, label + " --attn vs --bg-2 < 4.5");
  assert.equal(contrast(tok["on-attn"], tok["attn"]) >= 4.5, true, label + " --on-attn vs --attn < 4.5");
  assert.equal(contrast(tok["on-attn-solid"], tok["attn-solid"]) >= 4.5, true, label + " --on-attn-solid vs --attn-solid < 4.5");
}
checkCoatAttnContrast("border-calico light", cssBlock(":root"), "#9e4908", "#9e4908");
checkCoatAttnContrast("border-calico system dark", cssBlock(':root:not([data-theme="light"])'), "#e0a258", "#9e4908");
checkCoatAttnContrast("border-calico explicit dark", cssBlock(':root[data-theme="dark"]'), "#e0a258", "#9e4908");
for (const [coatId, lAttn, lSolid, dAttn, dSolid] of [
  ["shiba", "#a44127", "#a44127", "#e0886b", "#9c3b22"],
  ["husky", "#9e4908", "#9e4908", "#e0a258", "#9e4908"],
  ["russian-blue", "#9e4908", "#9e4908", "#e0a258", "#9e4908"],
  ["ragdoll", "#9e4908", "#9e4908", "#e0a258", "#9e4908"],
  ["black-cat", "#8f6008", "#8f6008", "#dda642", "#8f6008"],
]) {
  checkCoatAttnContrast(coatId + " light", cssBlock(':root[data-coat="' + coatId + '"]'), lAttn, lSolid);
  checkCoatAttnContrast(coatId + " system dark", cssBlock(':root:not([data-theme="light"])[data-coat="' + coatId + '"]'), dAttn, dSolid);
  checkCoatAttnContrast(coatId + " explicit dark", cssBlock(':root[data-theme="dark"][data-coat="' + coatId + '"]'), dAttn, dSolid);
}

// Residual real error/failed/invalid selectors converged to brick-red --danger-fg (no --attn leakage)
for (const sel of [
  "input:where(:not([type=range], [type=checkbox], [type=radio])):user-invalid, textarea:user-invalid",
  '.login-card input[aria-invalid="true"]',
  ".login-error",
  ".event.error",
  ".tool.err summary::before",
  ".tool.subagent.err",
  ".tool.subagent.err > summary.sub-sum::before",
  ".tool.subagent.err .sub-dot",
  ".tool.subagent.err .sub-state",
  ".file.err",
  ".file.err > svg.fi-ico",
  ".file.err .fs",
  ".file button.retry",
  ".wd-todo-item.is-failed",
  ".set-save-state.error",
  ".form-error",
  ".toolrun .errs",
  ".tm-rec-state.error",
  ".tm-run-dot.is-failed",
  ".tm-run-st.is-failed",
  ".tm-sum.err",
  ".int-field-err",
  ".int-test-status.err",
  ".int-char-cnt.is-over",
  ".chp-eng-confirm-err",
  ".side.is-plan-a .nav-auto-slim .auto-meta.is-err",
  ".tl-step.is-error .tl-dot",
  ".tl-badge.is-err",
  ".tool-panel.is-err",
]) {
  const blk = cssBlock(sel);
  assert.equal(blk.includes("var(--danger-fg)"), true, sel + " must use var(--danger-fg)");
  assert.equal(blk.includes("--attn"), false, sel + " must not use --attn");
}

function extractPinToken(block, label) {
  const m = block.match(/--pin:\s*(#[0-9a-fA-F]{6})\s*;/);
  assert.ok(m, label + " missing --pin hex token");
  return m[1].toLowerCase();
}
function isNeutralMono(hex) {
  const [r, g, b] = hexToRgb(hex).map((c) => Math.round(c * 255));
  return Math.max(r, g, b) - Math.min(r, g, b) <= 8;
}
const pinLight = extractPinToken(cssBlock(":root"), "light :root");
const pinSysDark = extractPinToken(cssBlock(':root:not([data-theme="light"])'), "system dark");
const pinDark = extractPinToken(cssBlock(':root[data-theme="dark"]'), "explicit dark");
assert.equal(pinSysDark, pinDark, "system dark and explicit dark --pin tokens must stay identical");
assert.ok(isNeutralMono(pinLight), "light --pin must stay monochrome ink, got " + pinLight);
assert.ok(isNeutralMono(pinDark), "dark --pin must stay monochrome graphite white, got " + pinDark);
assert.ok(contrast(pinLight, "#ffffff") >= 10 && contrast(pinLight, "#f7f7f6") >= 10, "light --pin contrast must be >= 10:1");
assert.ok(contrast(pinDark, "#111113") >= 10 && contrast(pinDark, "#151518") >= 10, "dark --pin contrast must be >= 10:1");
assert.ok(relLum(pinDark) > relLum("#858580") * 2.5, "dark --pin must clearly stand out from unpinned --fg-3");

// ─── 2. Live DOM / JS behavior tests ───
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
    id,
    tagName: "DIV",
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    className: "",
    title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {},
    classList: makeClassList(),
    children: [],
    scrollTop: 0,
    scrollHeight: 200,
    clientHeight: 200,
    offsetWidth: 400,
    offsetParent: {},
    isConnected: true,
    _qs: {},
    _qsa: {},
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const list = listeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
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
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {},
    remove() {},
    after() {},
    focus() { el._focused = true; },
    click() {},
    scrollIntoView() {},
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
const metaColorScheme = makeEl('meta[name="color-scheme"]');
metaColorScheme.content = "light dark";
bySel.set('meta[name="color-scheme"]', metaColorScheme);
const metaThemeColor = makeEl('meta[name="theme-color"]');
metaThemeColor.content = "#ffffff";

const storage = new Map();
const winListeners = new Map();
let darkMatches = false;
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [metaThemeColor] : []),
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
  isSecureContext: true,
  innerWidth: 1280,
  innerHeight: 800,
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "accent-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({ matches: q.includes("dark") ? darkMatches : false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener(type, fn) {
    if (!winListeners.has(type)) winListeners.set(type, []);
    winListeners.get(type).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    for (const fn of (winListeners.get(ev.type) || [])) fn(ev);
  },
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "{}" }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setState: (st) => { localState = st; state = mergedState(); }, setView: (v) => { view = v; }, renderSuper, renderPendingBar, renderPrefs, applyLook, prefs };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });

const T = ctx.__test;
T.setView("calico");

// 2a) Context gauge threshold: < 75% stays calm (no .warn), >= 75% or handover triggers .warn
const cx = getEl("#router-ctx");
function checkCtx(router, wantWarn, wantText) {
  T.setSup({ router, entries: [], pending: [], pinned: [], workers: [] });
  T.renderSuper();
  assert.equal(cx.textContent, wantText, "context label mismatch for " + JSON.stringify(router));
  assert.equal(cx.classList.contains("warn"), wantWarn, "context warn class mismatch for " + JSON.stringify(router));
}
checkCtx({ alive: true, status: "idle", context: 55, rotate_at: 60 }, false, "上下文 55%");
checkCtx({ alive: true, status: "idle", context: 74, rotate_at: 70 }, false, "上下文 74%");
checkCtx({ alive: true, status: "idle", context: 75, rotate_at: 80 }, true, "上下文 75%");
checkCtx({ alive: true, status: "idle", context: 88, rotate_at: 0 }, true, "上下文 88%");
checkCtx({ alive: true, status: "working", context: 40, handover: true, rotate_at: 70 }, true, "正在交接记忆…");

// 2b) Clean pending floating bar (opt > check only; pinned stays independent):
const nowMs = Date.now();
const isoAt = (s) => new Date(nowMs - s * 1000).toISOString();
const pendingWrap = getEl("#pending-wrap");
const pendingBar = getEl("#pending-bar");
const pendingList = getEl("#pending-list");
T.setSup({
  router: { alive: true, status: "idle", context: 42 },
  entries: [
    { id: "e1", role: "calico", text: "要立刻发布吗？", at: isoAt(30), options: ["发布", "稍后"] },
    { id: "e2", role: "calico", text: "确认线上证书已更新", at: isoAt(10), check: true },
    { id: "ePin", role: "calico", text: "架构文档留档", at: isoAt(5) },
  ],
  pending: [
    { id: "e1", at: isoAt(30), summary: "要立刻发布吗？", options: ["发布", "稍后"], kind: "opt" },
    { id: "e2", at: isoAt(10), summary: "确认线上证书已更新", check: true, kind: "check" },
  ],
  pinned: [
    { id: "ePin", at: isoAt(5), summary: "架构文档留档", role: "calico" },
  ],
  workers: [],
});
T.renderPendingBar();
assert.equal(pendingWrap.hidden, false);
assert.equal(pendingWrap.classList.contains("pin-only"), false);
assert.ok(pendingBar.innerHTML.includes('class="pending-dot is-opt"'), "pending tray must show active .pending-dot.is-opt");
assert.ok(!pendingBar.innerHTML.includes("pending-dot neutral"), "pending tray must not use neutral dot");
assert.ok(pendingBar.innerHTML.includes('data-goto-pending="e1"'), "mixed tray main bar must jump directly to highest-priority pending item");
assert.ok(pendingBar.innerHTML.includes('class="pending-more"') && pendingBar.innerHTML.includes('>2<'), "mixed tray must show compact count trigger (2, excluding pinned)");

// Single check item only: direct jump + unified ✓ done button
T.setSup({
  router: { alive: true, status: "idle", context: 42 },
  entries: [{ id: "e2", role: "calico", text: "确认线上证书已更新", at: isoAt(10), check: true }],
  pending: [{ id: "e2", at: isoAt(10), summary: "确认线上证书已更新", check: true, kind: "check" }],
  pinned: [{ id: "ePin", at: isoAt(5), summary: "架构文档留档", role: "calico" }],
  workers: [],
});
T.renderPendingBar();
assert.equal(pendingWrap.hidden, false);
assert.ok(pendingBar.innerHTML.includes('class="pending-dot is-check"'), "single check bar must render .pending-dot.is-check");
assert.ok(pendingBar.innerHTML.includes('data-goto-pending="e2"'), "single check bar must jump directly to message");
assert.ok(pendingBar.innerHTML.includes('class="pending-done" data-dismiss="e2"'), "single check bar must use unified .pending-done");

// Multi check/opt items (>1): newest on main bar + count pill expanding list
T.setSup({
  router: { alive: true, status: "idle", context: 42 },
  entries: [
    { id: "e2", role: "calico", text: "第一条待确认", at: isoAt(60), check: true },
    { id: "e3", role: "calico", text: "第二条待确认", at: isoAt(30), check: true },
    { id: "e4", role: "calico", text: "第三条最新待确认", at: isoAt(5), check: true },
  ],
  pending: [
    { id: "e4", at: isoAt(5), summary: "第三条最新待确认", check: true, kind: "check" },
    { id: "e3", at: isoAt(30), summary: "第二条待确认", check: true, kind: "check" },
    { id: "e2", at: isoAt(60), summary: "第一条待确认", check: true, kind: "check" },
  ],
  pinned: [],
  workers: [],
});
T.renderPendingBar();
assert.equal(pendingWrap.hidden, false);
assert.ok(pendingBar.innerHTML.includes('data-goto-pending="e4"'), "multi check bar must default to newest item for direct jump");
assert.ok(pendingBar.innerHTML.includes('class="pending-more"') && pendingBar.innerHTML.includes('data-toggle-pending') && pendingBar.innerHTML.includes('>3<') && !pendingBar.innerHTML.includes('data-dismiss-all'), "multi bar must show compact 3-item toggle pill and keep dismiss-all inside overflow menu");
assert.equal(pendingList.hidden, true);
// Toggle open via click on [data-toggle-pending]
const toggleBtn = makeEl("toggle-btn");
toggleBtn.closest = (sel) => (sel === "[data-toggle-pending]" ? toggleBtn : null);
pendingWrap.dispatch("click", { target: toggleBtn });
assert.equal(pendingWrap.classList.contains("open"), true, "clicking count pill opens pending list");
assert.equal(pendingList.hidden, false, "pending list becomes visible when open");
assert.ok(
  pendingList.innerHTML.includes('id="pending-more-menu" popover="auto"') &&
  pendingList.innerHTML.includes('data-dismiss-all') &&
  pendingList.innerHTML.includes('data-goto-pending="e4"') &&
  pendingList.innerHTML.includes('data-goto-pending="e3"') &&
  pendingList.innerHTML.includes('data-goto-pending="e2"') &&
  pendingList.innerHTML.includes('data-dismiss="e4"') &&
  !pendingList.innerHTML.includes("data-unpin"),
  "expanded pending list must render overflow menu with dismiss-all and all pending rows with jump and unified done controls"
);
// Clicking a row jumps and closes the list
const pickOlder = makeEl("pick-e2");
pickOlder.dataset.gotoPending = "e2";
pickOlder.closest = (sel) => (sel === "[data-goto-pending]" ? pickOlder : null);
pendingWrap.dispatch("click", { target: pickOlder });
assert.equal(pendingWrap.classList.contains("open"), false, "jumping to a row closes list");

// 2c) Standalone accent picker removed; legacy localStorage calico.accent silently ignored
const htmlEl = doc.documentElement;
assert.equal(typeof T.prefs.accent, "undefined", "retired prefs.accent accessor must be removed");
assert.equal(htmlEl.dataset.accent, undefined, "boot must not set data-accent");

T.setView("prefs");
T.renderPrefs();
const prefsBody = getEl("#prefs-body");
const initialHtml = prefsBody.innerHTML;
assert.equal(initialHtml.includes('data-pref="accent"'), false, "appearance panel must not render standalone accent row");
assert.equal(initialHtml.includes("accent-pick"), false, "appearance panel must not render .accent-pick");
assert.equal(initialHtml.includes("点睛色"), false, "appearance panel must not show retired 点睛色 label");
assert.equal(
  initialHtml.indexOf('data-pref="lang"') < initialHtml.indexOf('data-pref="theme"') &&
  initialHtml.indexOf('data-pref="theme"') < initialHtml.indexOf('data-pref="coat"') &&
  initialHtml.indexOf('data-pref="coat"') < initialHtml.indexOf('data-pref="text"'),
  true,
  "appearance panel must stay converged as lang -> theme -> coat -> text"
);

// Legacy browser localStorage calico.accent values are silently ignored on applyLook and storage events
for (const rawLegacy of [JSON.stringify("cobalt"), JSON.stringify("pine"), JSON.stringify("ink"), JSON.stringify("amber"), "{corrupt"]) {
  storage.set("calico.accent", rawLegacy);
  htmlEl.dataset.accent = "cobalt";
  T.applyLook();
  assert.equal(htmlEl.dataset.accent, undefined, "applyLook must clear/ignore legacy calico.accent: " + rawLegacy);
  ctx.dispatchEvent({ type: "storage", key: "calico.accent" });
  assert.equal(htmlEl.dataset.accent, undefined, "storage event for calico.accent must not write data-accent");
}

// Theme switching keeps <meta name="color-scheme"> synchronized
storage.set("calico.theme", JSON.stringify("dark"));
T.applyLook();
assert.equal(metaColorScheme.content, "dark");
storage.set("calico.theme", JSON.stringify("system"));
T.applyLook();
assert.equal(metaColorScheme.content, "light dark");

console.log("ALL ACCENT POLISH TESTS PASSED");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node accent polish test failed: %v\n%s", err, out)
	}
}
