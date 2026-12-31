package calico

import (
	"path/filepath"
	"testing"
)

func TestWebPetCoatThemesAndPicker(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const panelsSrc = require("./scripts/web-bundle.cjs").readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

const oldIDs = ["border-calico", "shiba", "husky", "russian-blue", "ragdoll", "black-cat"];
for (const retired of [...oldIDs.slice(1), "dachshund", "siamese"]) {
  assert.equal(cssSrc.includes('data-coat="' + retired + '"'), false, "retired coat must not exist in CSS: " + retired);
  assert.equal(appSrc.includes('"' + retired + '"'), false, "retired coat must not exist in JS: " + retired);
  assert.equal(htmlSrc.includes(retired), false, "retired coat must not exist in index.html: " + retired);
  assert.equal(i18nSrc.includes("prefs.coat." + retired), false, "retired coat must not exist in i18n: " + retired);
}

// ─── 2. CSS token & WCAG 2.1 contrast audit ───
function cssBlock(src, selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.equal(Boolean(m), true, "expected CSS block for " + selector);
  return m[1];
}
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
function extractHexVars(block) {
  const out = {};
  for (const m of block.matchAll(/--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;/g)) {
    out[m[1]] = m[2].toLowerCase();
  }
  return out;
}

// Default Calico coat (light + dark) exposes --rose, --composer-bg, calibrated --attn & color-mix soft/line tokens
{
  const lBlk = cssBlock(cssSrc, ":root");
  const dBlk = cssBlock(cssSrc, ':root[data-theme="dark"]');
  const sBlk = cssBlock(cssSrc, ':root:not([data-theme="light"])');
  const lTok = extractHexVars(lBlk);
  const dTok = extractHexVars(dBlk);
  const sTok = extractHexVars(sBlk);
  assert.equal(lTok["bg"], "#ffffff");
  assert.equal(dTok["bg"], "#111113");
  assert.equal(sTok["bg"], "#111113");
  assert.equal(lTok["rose"], "#a8556b");
  assert.equal(dTok["rose"], "#d48498");
  assert.equal(sTok["rose"], "#d48498");
  assert.equal(lTok["attn"], "#9e4908");
  assert.equal(lTok["attn-solid"], "#9e4908");
  assert.equal(dTok["attn"], "#e0a258");
  assert.equal(dTok["attn-solid"], "#9e4908");
  assert.equal(sTok["attn"], dTok["attn"]);
  assert.equal(sTok["attn-solid"], dTok["attn-solid"]);
  assert.equal(lBlk.includes("--attn-soft: color-mix(in oklab, var(--attn) 10%, var(--bg));"), true, "light --attn-soft must use oklab 10% color-mix");
  assert.equal(dBlk.includes("--attn-soft: color-mix(in oklab, var(--attn) 14%, var(--bg));"), true, "explicit dark --attn-soft must use oklab 14% color-mix");
  assert.equal(sBlk.includes("--attn-soft: color-mix(in oklab, var(--attn) 14%, var(--bg));"), true, "system dark --attn-soft must use oklab 14% color-mix");
  assert.equal(lBlk.includes("--attn-line: color-mix(in oklab, var(--attn) 38%, var(--line-2));"), true, "light --attn-line must use oklab 38% color-mix");
  assert.equal(dBlk.includes("--attn-line: color-mix(in oklab, var(--attn) 38%, var(--line-2));"), true, "explicit dark --attn-line must use oklab 38% color-mix");
  assert.equal(sBlk.includes("--attn-line: color-mix(in oklab, var(--attn) 38%, var(--line-2));"), true, "system dark --attn-line must use oklab 38% color-mix");
  assert.equal(dBlk.includes("--st-solid-bg: var(--accent);") && dBlk.includes("--st-solid-fg: var(--on-accent);"), true, "explicit dark --st-solid-* must alias --accent/--on-accent");
  assert.equal(sBlk.includes("--st-solid-bg: var(--accent);") && sBlk.includes("--st-solid-fg: var(--on-accent);"), true, "system dark --st-solid-* must alias --accent/--on-accent");
  assert.equal(contrast(lTok["rose"], lTok["bg"]) >= 4.7, true, "border-calico light --rose contrast >= 4.7");
  assert.equal(contrast(dTok["rose"], dTok["bg"]) >= 6.5, true, "border-calico dark --rose contrast >= 6.5");
  assert.equal(contrast(lTok["attn"], lTok["bg"]) >= 4.5, true, "border-calico light --attn/bg AA >= 4.5");
  assert.equal(contrast(lTok["attn"], lTok["bg-2"]) >= 4.5, true, "border-calico light --attn/bg-2 AA >= 4.5");
  assert.equal(contrast(lTok["on-attn"], lTok["attn"]) >= 4.5, true, "border-calico light --on-attn/attn AA >= 4.5");
  assert.equal(contrast(lTok["on-attn-solid"], lTok["attn-solid"]) >= 4.5, true, "border-calico light --on-attn-solid/attn-solid AA >= 4.5");
  assert.equal(contrast(dTok["attn"], dTok["bg"]) >= 4.5, true, "border-calico dark --attn/bg AA >= 4.5");
  assert.equal(contrast(dTok["attn"], dTok["bg-2"]) >= 4.5, true, "border-calico dark --attn/bg-2 AA >= 4.5");
  assert.equal(contrast(dTok["on-attn"], dTok["attn"]) >= 4.5, true, "border-calico dark --on-attn/attn AA >= 4.5");
  assert.equal(contrast(dTok["on-attn-solid"], dTok["attn-solid"]) >= 4.5, true, "border-calico dark --on-attn-solid/attn-solid AA >= 4.5");
}

// ─── 3. Pre-paint anti-FOUC inline script contract (all 6 coats x 3 theme modes + invalid) ───
const headHtml = htmlSrc.match(/<head>([\s\S]*?)<\/head>/)?.[1] || "";
const firstStylePos = headHtml.indexOf('<link rel="stylesheet"');
const themeScriptPos = headHtml.indexOf('g("theme")');
assert.equal(firstStylePos > 0 && themeScriptPos > 0 && themeScriptPos < firstStylePos, true, "anti-FOUC look script must run before stylesheets in <head>");

const headScripts = [...headHtml.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((m) => m[1]);
function makeMeta(name, content, media = "", themeColorKind = "") {
  const attrs = new Map();
  if (name) attrs.set("name", String(name));
  if (content !== undefined) attrs.set("content", String(content));
  if (media) attrs.set("media", media);
  const el = {
    tagName: "META",
    name,
    content,
    media,
    dataset: themeColorKind ? { themeColor: themeColorKind } : {},
    parentNode: null,
    setAttribute(k, v) {
      const s = String(v);
      attrs.set(k, s);
      if (k === "name") el.name = s;
      else if (k === "content") el.content = s;
      else if (k === "media") el.media = s;
      else if (k === "data-theme-color") el.dataset.themeColor = s;
    },
    getAttribute(k) { return attrs.get(k) ?? null; },
    removeAttribute(k) {
      attrs.delete(k);
      if (k === "media") el.media = "";
    },
    hasAttribute(k) { return attrs.has(k); },
    remove() {
      if (el.parentNode && Array.isArray(el.parentNode.children)) {
        const idx = el.parentNode.children.indexOf(el);
        if (idx >= 0) el.parentNode.children.splice(idx, 1);
      }
      el.parentNode = null;
    },
  };
  return el;
}
function runPrePaint(storedTheme, storedCoat, storedAccent = null) {
  const cs = makeMeta("color-scheme", "light dark");
  const lightM = makeMeta("theme-color", "#ffffff", "(prefers-color-scheme: light)", "light");
  const darkM = makeMeta("theme-color", "#111113", "(prefers-color-scheme: dark)", "dark");
  const root = { dataset: {}, lang: "" };
  const s = new Map();
  if (storedTheme !== null) s.set("calico.theme", JSON.stringify(storedTheme));
  if (storedCoat !== null) s.set("calico.coat", JSON.stringify(storedCoat));
  if (storedAccent !== null) s.set("calico.accent", storedAccent);
  const ctx = vm.createContext({
    JSON,
    Object,
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: { getItem: (k) => (s.has(k) ? s.get(k) : null) },
    document: {
      documentElement: root,
      querySelector: (sel) => (sel === 'meta[name="color-scheme"]' ? cs : null),
      querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [lightM, darkM] : []),
    },
  });
  for (const sc of headScripts) vm.runInContext(sc, ctx);
  return { root, cs, lightM, darkM };
}

for (const id of oldIDs) {
  // Explicit light
  {
    const r = runPrePaint("light", id);
    assert.equal(r.root.dataset.theme, "light");
    assert.equal(r.root.dataset.coat, undefined);
    assert.equal(r.cs.content, "light");
    assert.equal(r.lightM.hasAttribute("media"), false);
    assert.equal(r.lightM.content, "#ffffff");
    assert.equal(r.darkM.getAttribute("media"), "not all");
  }
  // Explicit dark
  {
    const r = runPrePaint("dark", id);
    assert.equal(r.root.dataset.theme, "dark");
    assert.equal(r.root.dataset.coat, undefined);
    assert.equal(r.cs.content, "dark");
    assert.equal(r.lightM.hasAttribute("media"), false);
    assert.equal(r.lightM.content, "#111113");
    assert.equal(r.darkM.getAttribute("media"), "not all");
  }
  // System mode preserves media-scoped pair with Calico light/dark --bg
  {
    const r = runPrePaint(null, id);
    assert.equal(r.root.dataset.theme, undefined);
    assert.equal(r.root.dataset.coat, undefined);
    assert.equal(r.cs.content, "light dark");
    assert.equal(r.lightM.getAttribute("media"), "(prefers-color-scheme: light)");
    assert.equal(r.lightM.content, "#ffffff");
    assert.equal(r.darkM.getAttribute("media"), "(prefers-color-scheme: dark)");
    assert.equal(r.darkM.content, "#111113");
  }
}

// Invalid / retired / prototype-key coats are rejected cleanly pre-paint
for (const bad of ["dachshund", "siamese", "toString", "__proto__", "neon"]) {
  const r = runPrePaint("dark", bad);
  assert.equal(r.root.dataset.coat, undefined, "pre-paint must ignore invalid coat: " + bad);
  assert.equal(r.lightM.content, "#111113", "pre-paint invalid coat must keep default dark bg");
}
// Legacy calico.accent in localStorage is silently ignored pre-paint without writing data-accent
for (const legacyAccent of [JSON.stringify("cobalt"), JSON.stringify("pine"), JSON.stringify("ink"), "{bad-json"]) {
  const r = runPrePaint("dark", "shiba", legacyAccent);
  assert.equal(r.root.dataset.coat, undefined);
  assert.equal(r.root.dataset.accent, undefined, "pre-paint must silently ignore legacy calico.accent: " + legacyAccent);
}

// ─── 4. Live VM behavior: picker render, switching, persistence, keyboard, storage sync, i18n ───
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
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, offsetWidth: 400, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = {
        type, target: el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el],
        ...ev,
      };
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
    append() {}, remove() {}, after() {}, focus() { el._focused = true; }, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) {
    Object.defineProperty(el, _k, { value: null, writable: true, enumerable: false, configurable: true });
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

const metaCS = makeMeta("color-scheme", "light dark");
const metaLight = makeMeta("theme-color", "#ffffff", "(prefers-color-scheme: light)", "light");
const metaDark = makeMeta("theme-color", "#111113", "(prefers-color-scheme: dark)", "dark");
const headEl = makeEl("head");
headEl.tagName = "HEAD";
headEl.appendChild = (c) => { c.parentNode = headEl; headEl.children.push(c); return c; };
headEl.removeChild = (c) => { const i = headEl.children.indexOf(c); if (i >= 0) headEl.children.splice(i, 1); c.parentNode = null; return c; };
headEl.appendChild(metaCS);
headEl.appendChild(metaLight);
headEl.appendChild(metaDark);
const storage = new Map();
const winListeners = new Map();
let darkMatches = false;
let themeEvents = 0;

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  head: headEl,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => (String(tag || "").toLowerCase() === "meta" ? makeMeta("", "") : makeEl(tag)),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === 'meta[name="color-scheme"]' ? metaCS : sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]'
    ? headEl.children.filter((n) => n && n.tagName === "META" && (n.name === "theme-color" || n.getAttribute?.("name") === "theme-color"))
    : []),
  addEventListener() {},
  removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1280, innerHeight: 800,
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "coat-uuid" },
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
  matchMedia: (q) => ({ get matches() { return q.includes("dark") ? darkMatches : false; }, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) {
    if (ev && ev.type === "calico:theme") themeEvents++;
    for (const fn of (winListeners.get(ev.type) || [])) fn(ev);
  },
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "{}" }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, renderPrefs, applyLook, prefs };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });

const T = ctx.__test;
const htmlEl = doc.documentElement;
const prefsBody = getEl("#prefs-body");

const themeMetas = () => doc.querySelectorAll('meta[name="theme-color"]');

// 4a) Default state
assert.equal(htmlEl.dataset.coat, undefined, "default border-calico must omit data-coat");
assert.equal(themeMetas().length, 2);
assert.equal(themeMetas()[0].content, "#ffffff");
assert.equal(themeMetas()[1].content, "#111113");

// Appearance keeps the theme selector in both locales.
T.setView("prefs");
T.renderPrefs();
const zhHtml = prefsBody.innerHTML;
for (const retired of ["边牧", "柴犬", "哈士奇", "狗狗"]) {
  assert.equal(zhHtml.includes(retired), false, "zh appearance panel must not show retired dog label " + retired);
}
assert.equal(zhHtml.includes('data-pref="accent"'), false, "appearance panel must remove standalone accent row");
assert.equal(zhHtml.indexOf('data-pref="lang"') < zhHtml.indexOf('data-pref="theme"'), true);
assert.equal(zhHtml.includes('data-pref="coat"'), false);
assert.ok(zhHtml.indexOf('data-pref="theme"') < zhHtml.indexOf('data-pref="text"'));
// Explicit dark with a legacy preference updates pinned theme-color meta cleanly (1 fresh node, zero media="not all")
storage.set("calico.coat", JSON.stringify("shiba"));
storage.set("calico.theme", JSON.stringify("dark"));
T.applyLook();
assert.equal(htmlEl.dataset.theme, "dark");
assert.equal(htmlEl.dataset.coat, undefined);
assert.equal(themeMetas().length, 1);
assert.equal(themeMetas()[0].hasAttribute("media"), false);
assert.equal(themeMetas()[0].content, "#111113");
storage.set("calico.theme", JSON.stringify("light"));
T.applyLook();
assert.equal(themeMetas().length, 1);
assert.equal(themeMetas()[0].hasAttribute("media"), false);
assert.equal(themeMetas()[0].content, "#ffffff");
storage.set("calico.theme", JSON.stringify("system"));
T.applyLook();
assert.equal(themeMetas().length, 2);
assert.equal(themeMetas()[0].getAttribute("media"), "(prefers-color-scheme: light)");
assert.equal(themeMetas()[0].content, "#ffffff");
assert.equal(themeMetas()[1].getAttribute("media"), "(prefers-color-scheme: dark)");
assert.equal(themeMetas()[1].content, "#111113");

// 4f) Cross-tab storage sync for calico.coat
storage.set("calico.coat", JSON.stringify("ragdoll"));
ctx.dispatchEvent({ type: "storage", key: "calico.coat" });
assert.equal(htmlEl.dataset.coat, undefined);

// 4g) Bilingual English i18n verification (no legacy accent row)
ctx.CalicoI18n.setLang("en");
T.renderPrefs();
const enHtml = prefsBody.innerHTML;
assert.equal(enHtml.includes('data-pref="coat"'), false);
assert.ok(enHtml.includes('data-pref="theme"'));
assert.equal(enHtml.includes('data-pref="accent"'), false, "English appearance panel must omit legacy accent row");
for (const retired of ["Border Calico", "Shiba", "Husky", ">Dogs<"]) {
  assert.equal(enHtml.includes(retired), false, "en appearance panel must not show retired dog label " + retired);
}

console.log("ALL PET COAT THEME TESTS PASSED");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node pet coat themes test failed: %v\n%s", err, out)
	}
}
