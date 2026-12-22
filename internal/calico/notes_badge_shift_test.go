package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebNotesExpandPendingBadgeStabilityContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webCss = bundle.readWebAppCSS(rootDir);

{
  const name = "web/app.css", src = webCss;
  // 1) .np-body reserves vertical scrollbar gutter on desktop so +N expand never shifts badges left
  assert.match(
    src,
    /\.np-body\s*\{[^}]*overflow-y:\s*auto;\s*overflow-x:\s*hidden;[^}]*scrollbar-gutter:\s*stable;/,
    name + " .np-body must set scrollbar-gutter: stable so expanding +N never causes a scrollbar-width jump",
  );
  const mobIdx = src.indexOf("/* Mobile (<= 760px): unified rounded bottom sheet");
  assert.ok(mobIdx > 0, name + " mobile notes media block must exist");
  const mobCss = src.slice(mobIdx);
  assert.match(
    mobCss,
    /\.notepane \.np-body,\s*\.notepane\.is-expanded \.np-body\s*\{[^}]*scrollbar-gutter:\s*auto;/,
    name + " mobile <=760px .np-body must reset scrollbar-gutter: auto",
  );

  // 2) Primary active rows (.np-th-list > .th-pop-item) must NOT be clamped to max-width: 100%,
  //    which previously inset their right edge and 待拍板 badge 12px left of +N and .np-th-sublist rows.
  assert.ok(
    !src.includes(".np-th-list > :not(.np-fold-more), .np-th-sublist > * { min-width: 0; max-width: 100%; }"),
    name + " must not clamp direct .th-pop-item children of .np-th-list to max-width: 100%",
  );
  assert.ok(
    src.includes(".np-th-list > :not(.np-fold-more):not(.th-pop-item), .np-th-sublist > :not(.th-pop-item) { min-width: 0; max-width: 100%; }"),
    name + " non-bleed children of .np-th-list/.np-th-sublist stay capped at 100%",
  );
  assert.ok(
    src.includes(".np-th-list > .np-fold-more, .np-th-list > .th-pop-item, .np-th-sublist > .th-pop-item { min-width: 0; max-width: calc(100% + 12px); }"),
    name + " both primary and sublist .th-pop-item rows must share calc(100% + 12px) bleed max-width",
  );

  // 3) .th-pop-main grid track containment + .th-pop-cue locked to right edge of row 1
  assert.match(
    src,
    /\.th-pop-main\s*\{[^}]*display:\s*grid;\s*grid-template-columns:\s*10px minmax\(0,\s*1fr\);[^}]*align-items:\s*center;\s*min-width:\s*0;/,
    name + " .th-pop-main must contain its track with min-width: 0",
  );
  assert.match(
    src,
    /\.th-pop-cue\s*\{[^}]*justify-self:\s*end;\s*white-space:\s*nowrap;/,
    name + " .th-pop-cue must pin to end of its grid track with nowrap",
  );

  // 4) Expanding .notepane keeps card width and header pill layout height invariant (compositor-only fade)
  assert.match(
    src,
    /\.notepane\.is-expanded\s*\{[^}]*width:\s*var\(--notes-w\);/,
    name + " .notepane.is-expanded must keep fixed var(--notes-w) width",
  );
  assert.match(
    src,
    /\.notepane\.is-expanded \.np-more-pill\s*\{\s*opacity:\s*0;\s*pointer-events:\s*none;\s*\}/,
    name + " .np-more-pill must fade out via pure opacity without shifting row Y",
  );
}

// 5) Runtime VM contract: toggling +N expand/collapse on threads tab must not rebuild #calico-threads-list DOM
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  let html = "";
  let htmlSets = 0;
  const el = {
    id, tagName: "DIV", value: "", textContent: "",
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v ?? ""); htmlSets++; },
    get _htmlSets() { return htmlSets; },
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 236, offsetWidth: 246, offsetHeight: 98,
    offsetParent: {}, isConnected: true, _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (!el._qs[sel]) el._qs[sel] = makeEl(id + ":" + sel); return el._qs[sel]; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(n) { return n; }, insertBefore(n) { return n; }, removeChild(n) { return n; },
    replaceChildren() {}, remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 236, width: 236, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

{
  const label = "web/app.js", appSrc = bundle.readWebAppJS(rootDir);
  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Uint8Array, Intl, TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", hostname: "127.0.0.1" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel" },
    innerWidth: 1600, innerHeight: 900,
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    performance: { now: () => 0 },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const needle = "})();";
  const idx = appSrc.lastIndexOf(needle);
  assert.ok(idx > 0, label + ": expected IIFE closing");
  const hook = [
    "window.__badgeShiftTest = {",
    "  setView: (v) => { view = v; },",
    "  setSup: (s) => { sup = normSup(s); },",
    "  renderSuper: (o) => renderSuper(o),",
    "  syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
    "  setNotesExpanded: (v) => setNotesExpanded(v),",
    "  getNotesExpanded: () => notesExpanded,",
    "};",
  ].join("\n");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + appSrc.slice(idx)), ctx, { filename: label });
  const T = ctx.window.__badgeShiftTest;

  const now = Date.now();
  const ts = (m) => new Date(now - m * 60000).toISOString();
  const entries = [];
  const pending = [];
  for (let i = 1; i <= 5; i++) {
    const rId = "r" + i;
    const oId = "o" + i;
    const topic = "待拍板话题 " + i;
    entries.push({ id: rId, role: "user", text: "发起话题 " + i, at: ts(20 + i), topic });
    entries.push({ id: oId, role: "calico", text: "请拍板方案 A 还是 B？", at: ts(i), re: { entry: rId, who: "你", text: "发起话题 " + i }, topic, options: ["方案 A", "方案 B"] });
    pending.push({ id: oId, at: ts(i), summary: "请拍板方案 A 还是 B？", options: ["方案 A", "方案 B"] });
  }

  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");
  T.setSup({ entries, workers: [], pending });
  T.syncNotebookVisibility({ immediate: true });
  T.renderSuper({ force: true });

  const listEl = getEl("#calico-threads-list");
  assert.ok(listEl.innerHTML.includes('class="th-pop-cue is-opt"'), label + ": must render 待拍板 badge");
  assert.ok(listEl.innerHTML.includes("np-fold-more"), label + ": 5 active threads must fold rows 4..5 into .np-fold-more");
  const setsBefore = listEl._htmlSets;
  const htmlBefore = listEl.innerHTML;

  // Clicking +N pill expands without rebuilding #calico-threads-list DOM
  const moreTarget = makeEl("more");
  moreTarget.closest = (sel) => (sel === "[data-np-expand]" ? moreTarget : null);
  getEl("#notes-pane").dispatch("click", { target: moreTarget });
  assert.equal(T.getNotesExpanded(), true, label + ": clicking +N must expand");
  assert.equal(getEl("#notes-pane").classList.contains("is-expanded"), true, label + ": #notes-pane must gain .is-expanded");
  assert.equal(listEl._htmlSets, setsBefore, label + ": expanding +N must NOT rebuild #calico-threads-list DOM");
  assert.equal(listEl.innerHTML, htmlBefore, label + ": #calico-threads-list markup must remain identical across expand");

  // Collapsing back also leaves #calico-threads-list untouched
  T.setNotesExpanded(false);
  assert.equal(getEl("#notes-pane").classList.contains("is-expanded"), false, label + ": collapsing must remove .is-expanded");
  assert.equal(listEl._htmlSets, setsBefore, label + ": collapsing must NOT rebuild #calico-threads-list DOM");
}

console.log("ALL_NOTES_BADGE_SHIFT_CONTRACTS_OK");
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notes badge shift contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
}
