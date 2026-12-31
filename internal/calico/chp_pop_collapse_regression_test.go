package calico

import (
	"path/filepath"
	"testing"
)

// TestChpPopModelListCollapseRegression pins both the content-aware anti-collapse
// CSS floor for #calico-head-pop (.chp-pop .pop-sec-models) and the JS state
// reset ensuring expanding "排障与维护" (.chp-maint-fold) resets chpMaintOpen
// and clears chpPopSig when the popover closes via either closeCalicoHeadPop()
// or a native popover toggle-close event.
func TestChpPopModelListCollapseRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Anti-collapse CSS contracts (web bundle) ───
{
  const label = "web", css = cssSrc;
  assert.match(
    css,
    /\.chp-pop\s*\{[^}]*max-height:\s*min\(540px,\s*calc\(var\(--vh,\s*100dvh\)\s*-\s*var\(--head-h,\s*54px\)\s*-\s*env\(safe-area-inset-top,\s*0px\)\s*-\s*16px\)\);[^}]*overflow-y:\s*auto;/,
    label + ": desktop .chp-pop must relax max-height to 540px and stay vertically scrollable",
  );
  assert.ok(
    css.includes("@media (max-width: 430px) {\n  .chp-pop { width: calc(100vw - 24px); max-height: min(520px, calc(var(--vh, 100dvh) - var(--head-h, 54px) - env(safe-area-inset-top, 0px) - 16px)); }"),
    label + ": phone <=430px .chp-pop must relax max-height to 520px",
  );

  const modelsBlock = css.match(/\.chp-pop \.pop-sec-models\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(modelsBlock.length > 0, label + ": missing .chp-pop .pop-sec-models block");
  assert.equal(/min-height:\s*0\s*;/.test(modelsBlock), false, label + ": .pop-sec-models must not use bare min-height: 0");
  assert.match(
    modelsBlock,
    /--chp-list-min:\s*46px;[\s\S]*--chp-extra-min:\s*0px;[\s\S]*--chp-state-min:\s*0px;[\s\S]*flex:\s*1 1 auto;[\s\S]*min-height:\s*calc\(44px \+ var\(--chp-list-min\) \+ var\(--chp-extra-min\) \+ var\(--chp-state-min\)\);[\s\S]*display:\s*flex;[\s\S]*flex-direction:\s*column;/,
    label + ": .pop-sec-models must define content-aware min-height floor",
  );

  const has2 = ".chp-pop .pop-sec-models:has(.model-opt:nth-child(2)) { --chp-list-min: 92px; }";
  const has3 = ".chp-pop .pop-sec-models:has(.model-opt:nth-child(3)) { --chp-list-min: 116px; }";
  const hasFallback = ".chp-pop .pop-sec-models:has(.chp-fallback-bar) { --chp-extra-min: 46px; }";
  const hasConfirm = ".chp-pop .pop-sec-models:has(.chp-eng-confirm) { --chp-extra-min: 118px; }";
  const hasState = ".chp-pop .pop-sec-models:has(.model-list-state) { --chp-state-min: 30px; }";
  for (const rule of [has2, has3, hasFallback, hasConfirm, hasState]) {
    assert.ok(css.includes(rule), label + ": missing :has() rule: " + rule);
  }
  assert.ok(
    css.indexOf(has2) < css.indexOf(has3),
    label + ": :nth-child(3) rule must follow :nth-child(2) so 3+ items resolve to 116px",
  );

  const labelBlock = css.match(/\.chp-pop \.pop-sec-label\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(/flex:\s*none;/.test(labelBlock), label + ": .chp-pop .pop-sec-label must set flex: none");

  const listBlock = css.match(/\.chp-pop \.model-list\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(
    /flex:\s*1 1 auto;/.test(listBlock) && /min-height:\s*0;/.test(listBlock) && /overflow-y:\s*auto;/.test(listBlock),
    label + ": .chp-pop .model-list must stay flex:1 1 auto; min-height:0; overflow-y:auto",
  );

  const fallbackBlock = css.match(/\.chp-fallback-bar\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(/flex:\s*none;/.test(fallbackBlock), label + ": .chp-fallback-bar must set flex: none");

  const confirmBlock = css.match(/\.chp-eng-confirm\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(/flex:\s*none;/.test(confirmBlock), label + ": .chp-eng-confirm must set flex: none");

  const stateBlock = css.match(/\.chp-pop \.model-list-state\s*\{[^}]*\}/)?.[0] || "";
  assert.ok(/flex:\s*none;/.test(stateBlock), label + ": .chp-pop .model-list-state must set flex: none");
}

// ─── 2. JS VM regression test: chpMaintOpen resets & clears chpPopSig on close ───
function makeClassList(initial = []) {
  const set = new Set(initial);
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const bubbleListeners = new Map();
  const captureListeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  let _innerHTML = "";
  let _popoverOpen = false;
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 390, clientWidth: 390,
    offsetWidth: 390, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn, opts) {
      const cap = typeof opts === "boolean" ? opts : !!(opts && opts.capture);
      const map = cap ? captureListeners : bubbleListeners;
      if (!map.has(type)) map.set(type, []);
      map.get(type).push(fn);
    },
    removeEventListener(type, fn, opts) {
      const cap = typeof opts === "boolean" ? opts : !!(opts && opts.capture);
      const map = cap ? captureListeners : bubbleListeners;
      const l = map.get(type);
      if (!l) return;
      const i = l.indexOf(fn);
      if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}, opts = {}) {
      const e = {
        type, target: ev.target || el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath: () => [ev.target || el, el],
        ...ev,
      };
      for (const fn of [...(captureListeners.get(type) || [])]) fn(e);
      if (!opts.captureOnly) {
        for (const fn of [...(bubbleListeners.get(type) || [])]) fn(e);
      }
      return e;
    },
    matches(sel) {
      if (sel === ":popover-open") return _popoverOpen;
      return false;
    },
    showPopover() { _popoverOpen = true; },
    hidePopover() { _popoverOpen = false; },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains(node) { return node === el; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
    getBoundingClientRect() { return { top: 44, bottom: 84, left: 12, right: 348, width: 336, height: 40 }; },
  };
  for (const k of ["parentNode", "parentElement"]) {
    Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
  }
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), {
    value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">",
    enumerable: false,
    configurable: true,
  });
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

const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};
doc.activeElement = doc.body;

function HTMLElementCtor() {}
HTMLElementCtor.prototype = { popover: "" };

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  HTMLElement: HTMLElementCtor,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "chp-uuid" },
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
  fetch: async (url) => {
    const u = String(url || "");
    if (u.includes("/api/super/engines")) {
      return { ok: true, status: 200, json: async () => ({ engines: [{ kind: "claude", label: "Claude", installed: true }] }) };
    }
    if (u.includes("/api/super/settings")) {
      return { ok: true, status: 200, json: async () => ({ settings: { router_kind: "claude", router_model: "claude-sonnet-4-5" } }) };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true, models: [] }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { getState: () => ({ chpOpen, chpMaintOpen, chpEngineMenuOpen, chpPopSig }), closeCalicoHeadPop, renderCalicoHeadPop, setRouter: (r) => { sup.router = r; }, focusInside: () => chpFocusInsidePop(true), setModels: (models) => { chpModelsKind = 'claude'; chpModelsInfo = { models, efforts: ['low', 'high'] }; }, chooseEngine: (k) => chpChooseEngine(k) };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;
T.setRouter({ kind: "claude", model: "claude-sonnet-4-5", alive: true, status: "idle", context: 25, rotate_at: 80 });

const pop = getEl("#calico-head-pop");
const maintDetails = { classList: makeClassList(["pop-sec", "chp-maint-fold"]), open: true };

// 2a) Opening renders collapsed details; expanding details sets chpMaintOpen=true;
//     native popover toggle-close (!open) resets chpMaintOpen=false & clears chpPopSig
//     so reopening forces a fresh render with collapsed details.
pop.showPopover();
pop.dispatch("beforetoggle", { newState: "open" });
pop.dispatch("toggle", { newState: "open" });
assert.equal(T.getState().chpOpen, true, "popover opens");
assert.equal(T.getState().chpMaintOpen, false, "maintenance fold starts collapsed");
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold">'), true, "initial markup has collapsed details");
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold" open>'), false, "initial markup must not have open attribute");
const initialSig = T.getState().chpPopSig;
assert.ok(initialSig.length > 0, "renderCalicoHeadPop populated chpPopSig");

// Browser natively opens <details> and dispatches non-bubbling toggle (captured by pop).
pop.dispatch("toggle", { target: maintDetails }, { captureOnly: true });
assert.equal(T.getState().chpMaintOpen, true, "expanding details sets chpMaintOpen=true");
assert.equal(pop.classList.contains("is-maint-open"), true, "the maintenance list takes the popover over");
// The model rows are hidden behind it: neither the arrows nor the focus helper may reach them.
let picked = 0;
const radio = makeEl("radio"), sum = pop.querySelector(".chp-maint-sum");
radio.click = () => { picked++; };
pop._qsa['[role="radio"]'] = [radio];
pop.dispatch("keydown", { key: "ArrowDown" });
assert.equal(picked, 0, "arrows pick no hidden model");
let focused = null;
sum.focus = () => { focused = sum; };
T.focusInside();
assert.equal(focused, sum, "focus stays on the way back");
pop._qsa['[role="radio"]'] = [];
// Simulate browser DOM already having the open attribute while chpPopSig is still stale.
pop.innerHTML = pop.innerHTML.replace('<details class="pop-sec chp-maint-fold">', '<details class="pop-sec chp-maint-fold" open>');

// Light-dismiss / native popover close fires toggle with newState="closed".
pop.hidePopover();
pop.dispatch("toggle", { newState: "closed" });
assert.equal(T.getState().chpOpen, false, "toggle close sets chpOpen=false");
assert.equal(T.getState().chpEngineMenuOpen, false, "toggle close resets chpEngineMenuOpen");
assert.equal(T.getState().chpMaintOpen, false, "toggle close resets chpMaintOpen");
assert.equal(pop.classList.contains("is-maint-open"), true, "do not flash model options during the maintenance view exit");
assert.equal(T.getState().chpPopSig, "", "toggle close clears chpPopSig when chpMaintOpen changed");

// Reopen: because chpPopSig was cleared, renderCalicoHeadPop re-renders collapsed details.
pop.showPopover();
pop.dispatch("beforetoggle", { newState: "open" });
pop.dispatch("toggle", { newState: "open" });
assert.equal(pop.classList.contains("is-maint-open"), false, "model options are visible again on reopen");
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold">'), true, "reopen after toggle-close restores collapsed details");
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold" open>'), false, "reopen must not retain stale open attribute");

// 2b) Programmatic closeCalicoHeadPop() also resets chpMaintOpen and clears chpPopSig.
pop.dispatch("toggle", { target: maintDetails }, { captureOnly: true });
assert.equal(T.getState().chpMaintOpen, true, "re-expanding details sets chpMaintOpen=true");
T.renderCalicoHeadPop();
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold" open>'), true, "render while expanded keeps open attribute");
T.closeCalicoHeadPop();
assert.equal(T.getState().chpOpen, false, "closeCalicoHeadPop sets chpOpen=false");
assert.equal(T.getState().chpEngineMenuOpen, false, "closeCalicoHeadPop resets chpEngineMenuOpen");
assert.equal(T.getState().chpMaintOpen, false, "closeCalicoHeadPop resets chpMaintOpen");
assert.equal(T.getState().chpPopSig, "", "closeCalicoHeadPop clears chpPopSig when chpMaintOpen changed");

pop.showPopover();
pop.dispatch("beforetoggle", { newState: "open" });
pop.dispatch("toggle", { newState: "open" });
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold">'), true, "reopen after closeCalicoHeadPop restores collapsed details");
assert.equal(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold" open>'), false, "reopen after closeCalicoHeadPop has no open attribute");

// 2c) Closing when chpMaintOpen is already false preserves chpPopSig (no unnecessary invalidation).
const sigBeforeClosed = T.getState().chpPopSig;
assert.ok(sigBeforeClosed.length > 0, "chpPopSig populated while open");
pop.hidePopover();
pop.dispatch("toggle", { newState: "closed" });
assert.equal(T.getState().chpMaintOpen, false, "remains false");
assert.equal(T.getState().chpPopSig, sigBeforeClosed, "toggle close preserves chpPopSig when chpMaintOpen was already false");

pop.showPopover();
pop.dispatch("beforetoggle", { newState: "open" });
pop.dispatch("toggle", { newState: "open" });
const sigBeforeProgClose = T.getState().chpPopSig;
T.closeCalicoHeadPop();
assert.equal(T.getState().chpPopSig, sigBeforeProgClose, "closeCalicoHeadPop preserves chpPopSig when chpMaintOpen was already false");

// 3) A live update redraws only the sections that changed: the model list keeps its scroll and hover.
pop.showPopover();
pop.dispatch("beforetoggle", { newState: "open" });
pop.dispatch("toggle", { newState: "open" });
// Each by the name it is given. Two of one name: their second line tells them apart.
T.setModels([{ id: "zhipu/glm-5", label: "GLM-5" }, { id: "volc/glm-5", label: "GLM-5" }, { id: "volc/kimi-k3", label: "[Volc] Kimi K3" }]);
T.renderCalicoHeadPop();
assert.deepEqual([...pop.innerHTML.matchAll(/model-opt-name">([^<]*)<\/span>(?:<span class="model-opt-sub">([^<]*))?/g)].slice(1, 4).map((m) => [m[1], m[2]]),
  [["GLM-5", "zhipu/glm-5"], ["GLM-5", "volc/glm-5"], ["[Volc] Kimi K3", "kimi-k3"]]);
const drawn = [];
pop.children = ["head", "models", "effort", "ctx", "maint"].map((name) => ({ set outerHTML(html) { drawn.push([name, html]); } }));
const router = { kind: "claude", model: "claude-sonnet-4-5", alive: true, status: "idle", context: 25, rotate_at: 80 };
T.setRouter({ ...router, context: 26 });
T.renderCalicoHeadPop();
assert.deepEqual(drawn.map(([name]) => name), ["ctx"], "only the context section follows the meter");
assert.ok(drawn[0][1].includes("26%"));
T.setRouter({ ...router, context: 26, status: "working" });
T.renderCalicoHeadPop();
assert.deepEqual(drawn.map(([name]) => name), ["ctx", "head"], "only the head follows the status");
// Left with the list open, nothing on the page says so any more: all of it is drawn anew, folded.
pop.dispatch("toggle", { target: maintDetails }, { captureOnly: true });
T.closeCalicoHeadPop();
pop.innerHTML = "";
pop.dispatch("beforetoggle", { newState: "open" });
assert.ok(pop.innerHTML.includes('<details class="pop-sec chp-maint-fold">') && pop.innerHTML.includes("pop-sec-models"), "reopened folded and whole");

console.log("chp pop model-list anti-collapse & maint-reset regression ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("chp pop collapse regression test failed: %v\n%s", err, string(out))
	}
}
