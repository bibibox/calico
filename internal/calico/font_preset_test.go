package calico

import (
	"path/filepath"
	"testing"
)

func TestWebReadingFontPresetsAndPicker(t *testing.T) {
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

const FONT_PRESETS = [
  { id: "sans", zh: "默认", en: "Default", isDefault: true },
  { id: "serif", zh: "衬线", en: "Serif", isDefault: false },
  { id: "mono", zh: "等宽", en: "Mono", isDefault: false },
];

function cssBlock(src, selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.equal(Boolean(m), true, "expected CSS block for " + selector);
  return m[1];
}

// ─── 1. CSS font token architecture, pure system stacks, zero external CDN, zero-shadow ───
{
  const emDashFace = cssBlock(cssSrc, "@font-face");
  assert.equal(emDashFace.includes('font-family: "Calico EmDash";'), true, "@font-face must declare Calico EmDash family");
  assert.equal(emDashFace.includes("unicode-range: U+2014;"), true, "@font-face must scope exclusively to U+2014 em-dash");
  assert.equal(emDashFace.includes("font-weight: 100 900;"), true, "@font-face must cover regular through bold weights");
  assert.equal(emDashFace.includes("url("), false, "@font-face must use local() system fonts only, never remote/data url()");
  for (const localFont of ["PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC"]) {
    assert.equal(emDashFace.includes('local("' + localFont + '")'), true, "@font-face must include local(" + localFont + ")");
  }

  const rootBlk = cssBlock(cssSrc, ":root");
  assert.equal(
    rootBlk.includes('--font-sans: "Calico EmDash", -apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", "Hiragino Sans GB", "Segoe UI", sans-serif;'),
    true,
    ":root must prepend Calico EmDash before Latin sans stack in --font-sans",
  );
  assert.equal(
    rootBlk.includes("--font-serif:") &&
      rootBlk.includes('"Songti SC"') &&
      rootBlk.includes('"STSong"') &&
      rootBlk.includes('"Noto Serif CJK SC"') &&
      rootBlk.includes('"Source Han Serif SC"') &&
      rootBlk.includes('"Source Han Serif CN"') &&
      rootBlk.includes("Georgia") &&
      rootBlk.includes('"Times New Roman"') &&
      rootBlk.includes("serif;"),
    true,
    ":root must define pure system CJK/Latin serif stack in --font-serif",
  );
  assert.equal(
    rootBlk.includes('--font-mono: "JetBrains Mono", "SF Mono", ui-monospace, "MesloLGS NF", "Symbols Nerd Font Mono", Menlo, Consolas, monospace;'),
    true,
    ":root must preserve original mono stack in --font-mono",
  );
  assert.equal(rootBlk.includes("--sans: var(--font-sans);"), true, "--sans must default to var(--font-sans)");
  assert.equal(rootBlk.includes("--mono: var(--font-mono);"), true, "--mono must bind to var(--font-mono)");
  assert.equal(rootBlk.includes("--calico-font: var(--sans);"), true, "--calico-font must track --sans");
  assert.equal(rootBlk.includes("--calico-mono: var(--mono);"), true, "--calico-mono must track --mono");

  // Pure system fonts only: no webfont CDN links or @font-face font fetches added
  for (const forbidden of ["fonts.googleapis.com", "fonts.gstatic.com", "use.typekit.net"]) {
    assert.equal(htmlSrc.includes(forbidden), false, "index.html must not load external font CDN: " + forbidden);
    assert.equal(cssSrc.includes(forbidden), false, "app.css must not load external font CDN: " + forbidden);
  }

  // :root[data-font="serif"] & :root[data-font="mono"] override --sans cleanly and never clobber --mono
  const serifBlk = cssBlock(cssSrc, ':root[data-font="serif"]');
  const monoBlk = cssBlock(cssSrc, ':root[data-font="mono"]');
  assert.equal(serifBlk.includes("--sans: var(--font-serif);"), true, "serif preset must point --sans to --font-serif");
  assert.equal(serifBlk.includes("--mono:"), false, "serif preset must never override --mono");
  assert.equal(serifBlk.includes("--font-mono:"), false, "serif preset must never override --font-mono");
  assert.equal(monoBlk.includes("--sans: var(--font-mono);"), true, "mono preset must point --sans to --font-mono");
  assert.equal(monoBlk.includes("--mono:"), false, "mono preset must never override --mono");
  assert.equal(monoBlk.includes("--font-mono:"), false, "mono preset must never override --font-mono");

  // Orthogonal text-size composition under mono preset
  assert.equal(cssSrc.includes(':root[data-font="mono"][data-text="small"]'), true, "mono + small text size rule must exist");
  assert.equal(cssSrc.includes(':root[data-font="mono"][data-text="large"]'), true, "mono + large text size rule must exist");

  // Zero-shadow 1px hairline segmented control + self-preview font families + min-block-size
  const segBlk = cssBlock(cssSrc, ".font-seg");
  const btnBlk = cssBlock(cssSrc, ".font-seg button");
  const focusBlk = cssBlock(cssSrc, ".font-seg button:focus-visible");
  assert.equal(segBlk.includes("box-shadow: none"), true, ".font-seg must have zero box-shadow");
  assert.equal(segBlk.includes("min-block-size: 32px"), true, ".font-seg must use min-block-size instead of fixed height");
  assert.equal(btnBlk.includes("box-shadow: none"), true, ".font-seg button must have zero box-shadow");
  assert.equal(btnBlk.includes("min-block-size: 26px"), true, ".font-seg button must use min-block-size");
  assert.equal(focusBlk.includes("outline: 2px solid var(--accent)"), true, ".font-seg button:focus-visible must expose outline");
  assert.equal(cssBlock(cssSrc, ".font-seg button.font-opt-sans").includes("font-family: var(--font-sans)"), true);
  assert.equal(cssBlock(cssSrc, ".font-seg button.font-opt-serif").includes("font-family: var(--font-serif)"), true);
  assert.equal(cssBlock(cssSrc, ".font-seg button.font-opt-mono").includes("font-family: var(--font-mono)"), true);
}
assert.equal(i18nSrc.includes('"prefs.font.serif"'), true, "web/i18n.js must include font i18n keys");

// ─── 2. Pre-paint anti-FOUC inline script contract (web/index.html) ───
function makeMeta(name, content, media = "", themeColorKind = "") {
  const attrs = new Map();
  if (media) attrs.set("media", media);
  return {
    name,
    content,
    dataset: themeColorKind ? { themeColor: themeColorKind } : {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
  };
}

{
  const label = "web/index.html", src = htmlSrc;
  const headHtml = src.match(/<head>([\s\S]*?)<\/head>/)?.[1] || "";
  const firstStylePos = headHtml.indexOf('<link rel="stylesheet"');
  const fontScriptPos = headHtml.indexOf('g("font")');
  assert.equal(firstStylePos > 0 && fontScriptPos > 0 && fontScriptPos < firstStylePos, true, label + " anti-FOUC font script must run before stylesheets");

  const headScripts = [...headHtml.matchAll(/<script>([\s\S]*?)<\/script>/g)].map((m) => m[1]);
  function runPrePaint(entries) {
    const cs = makeMeta("color-scheme", "light dark");
    const lightM = makeMeta("theme-color", "#ffffff", "(prefers-color-scheme: light)", "light");
    const darkM = makeMeta("theme-color", "#111113", "(prefers-color-scheme: dark)", "dark");
    const root = { dataset: {}, lang: "" };
    const s = new Map(entries);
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

  // Default / unset / "sans" omits data-font
  assert.equal(runPrePaint([]).root.dataset.font, undefined, label + " unset font must omit data-font");
  assert.equal(runPrePaint([["calico.font", JSON.stringify("sans")]]).root.dataset.font, undefined, label + " sans must omit data-font");

  // "serif" and "mono" restore synchronously and orthogonally alongside theme + legacy coat
  for (const preset of ["serif", "mono"]) {
    const r = runPrePaint([
      ["calico.theme", JSON.stringify("dark")],
      ["calico.coat", JSON.stringify("shiba")],
      ["calico.font", JSON.stringify(preset)],
      ["calico.accent", JSON.stringify("pine")],
      ["calico.text", JSON.stringify("large")],
    ]);
    assert.equal(r.root.dataset.font, preset, label + " must restore font " + preset);
    assert.equal(r.root.dataset.theme, "dark", label + " font must not clobber theme");
    assert.equal(r.root.dataset.coat, undefined, label + " font must ignore legacy coat");
    assert.equal(r.root.dataset.accent, undefined, label + " retired calico.accent must stay silently ignored");
    assert.equal(r.root.dataset.text, "large", label + " font must not clobber text");
    assert.equal(r.lightM.content, "#111113", label + " font must not alter theme-color");
  }

  // Invalid / prototype / malformed JSON font values fall back cleanly without breaking other look keys
  for (const raw of [JSON.stringify("cursive"), JSON.stringify("toString"), JSON.stringify("__proto__"), JSON.stringify(42), "{broken-json"]) {
    const r = runPrePaint([
      ["calico.theme", JSON.stringify("light")],
      ["calico.coat", JSON.stringify("husky")],
      ["calico.font", raw],
      ["calico.text", JSON.stringify("small")],
    ]);
    assert.equal(r.root.dataset.font, undefined, label + " must reject invalid font " + raw);
    assert.equal(r.root.dataset.theme, "light", label + " invalid font must not break theme restore");
    assert.equal(r.root.dataset.coat, undefined, label + " invalid font must ignore legacy coat");
    assert.equal(r.root.dataset.text, "small", label + " invalid font must not break text restore");
  }
}

// ─── 3. Live VM behavior: render, click switch, persistence, orthogonality, keyboard, storage sync, i18n ───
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
    _qs: {}, _qsa: {}, _focused: false,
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
const storage = new Map();
const winListeners = new Map();
let darkMatches = false;
let themeEvents = 0;

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === 'meta[name="color-scheme"]' ? metaCS : sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [metaLight, metaDark] : []),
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
  crypto: { randomUUID: () => "font-uuid" },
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

// 3a) Default state
assert.equal(T.prefs.font(), "sans");
assert.equal(htmlEl.dataset.font, undefined, "default sans must omit data-font");

// 3b) Render appearance panel in Chinese: placed directly below theme and above text
T.setView("prefs");
T.renderPrefs();
const zhHtml = prefsBody.innerHTML;
assert.equal(zhHtml.includes('<b id="pref-font-label">阅读字体</b>'), true);
assert.equal(zhHtml.includes('class="seg font-seg" role="radiogroup" aria-labelledby="pref-font-label" aria-describedby="pref-font-sub" data-pref="font"'), true);
assert.equal(zhHtml.indexOf('data-pref="theme"') < zhHtml.indexOf('data-pref="font"'), true, "font control must follow coat picker");
assert.equal(zhHtml.indexOf('data-pref="font"') < zhHtml.indexOf('data-pref="text"'), true, "font control must precede text size control");
const fontRadioMatches = zhHtml.match(/class="font-opt font-opt-(?:sans|serif|mono)(?:\s+on)?"/g) || [];
assert.equal(fontRadioMatches.length, 3, "font segmented control must render exactly 3 radio options");
for (const fp of FONT_PRESETS) {
  assert.equal(zhHtml.includes('data-v="' + fp.id + '" class="font-opt font-opt-' + fp.id + (fp.isDefault ? " on" : "") + '">' + fp.zh + "</button>"), true, "missing zh font option " + fp.id);
}

// 3c) Click through all 3 presets while coat & theme stay orthogonally preserved
storage.set("calico.coat", JSON.stringify("ragdoll"));
storage.set("calico.theme", JSON.stringify("dark"));
T.applyLook();

function clickFont(id) {
  const group = makeEl("font-seg");
  group.dataset.pref = "font";
  const btn = makeEl("font-" + id);
  btn.dataset.v = id;
  btn.closest = (sel) => {
    if (sel.includes(".seg[data-pref]")) return btn;
    if (sel === "[data-pref]") return group;
    return null;
  };
  prefsBody.dispatch("click", { target: btn });
}

for (const id of ["serif", "mono", "sans"]) {
  const beforeEv = themeEvents;
  clickFont(id);
  assert.equal(storage.get("calico.font"), JSON.stringify(id));
  assert.equal(T.prefs.font(), id);
  assert.equal(htmlEl.dataset.font, id === "sans" ? undefined : id);
  assert.equal(htmlEl.dataset.coat, undefined, "switching font must ignore legacy coat");
  assert.equal(htmlEl.dataset.theme, "dark", "switching font must not alter theme");
  assert.equal(themeEvents > beforeEv, true, "calico:theme event dispatched for font " + id);
  assert.equal(
    prefsBody.innerHTML.includes('role="radio" aria-checked="true" tabindex="0" data-v="' + id + '" class="font-opt font-opt-' + id + ' on"'),
    true,
    "active radio markup updated for font " + id,
  );
}

// 3d) Keyboard navigation (ArrowRight, ArrowDown, ArrowLeft, ArrowUp, End, Home) + focus management
const fakeFontGroup = makeEl("font-rg");
fakeFontGroup.dataset.pref = "font";
const fontRadios = FONT_PRESETS.map((fp) => {
  const b = makeEl("fr-" + fp.id);
  b.dataset.v = fp.id;
  b.closest = (sel) => (sel.includes("radiogroup") ? fakeFontGroup : sel.includes('role="radio"') ? b : null);
  return b;
});
fakeFontGroup._qsa['button[role="radio"]'] = fontRadios;

const focusTargets = {};
for (const fp of FONT_PRESETS) {
  const tBtn = makeEl("focus-" + fp.id);
  focusTargets[fp.id] = tBtn;
  prefsBody._qs['.seg[data-pref="font"] button[data-v="' + fp.id + '"]'] = tBtn;
}

prefsBody.dispatch("keydown", { key: "ArrowRight", target: fontRadios[0] });
assert.equal(htmlEl.dataset.font, "serif", "ArrowRight from sans selects serif");
assert.equal(focusTargets.serif._focused, true, "ArrowRight moves focus to serif");

prefsBody.dispatch("keydown", { key: "ArrowDown", target: fontRadios[1] });
assert.equal(htmlEl.dataset.font, "mono", "ArrowDown from serif selects mono");
assert.equal(focusTargets.mono._focused, true, "ArrowDown moves focus to mono");

prefsBody.dispatch("keydown", { key: "ArrowRight", target: fontRadios[2] });
assert.equal(htmlEl.dataset.font, undefined, "ArrowRight from mono wraps to sans");
assert.equal(focusTargets.sans._focused, true, "ArrowRight wrap moves focus to sans");

prefsBody.dispatch("keydown", { key: "ArrowLeft", target: fontRadios[0] });
assert.equal(htmlEl.dataset.font, "mono", "ArrowLeft from sans wraps to mono");

prefsBody.dispatch("keydown", { key: "ArrowUp", target: fontRadios[2] });
assert.equal(htmlEl.dataset.font, "serif", "ArrowUp from mono selects serif");

prefsBody.dispatch("keydown", { key: "Home", target: fontRadios[1] });
assert.equal(htmlEl.dataset.font, undefined, "Home selects default sans");

prefsBody.dispatch("keydown", { key: "End", target: fontRadios[0] });
assert.equal(htmlEl.dataset.font, "mono", "End selects mono");

// 3e) Invalid stored font falls back to sans and clears dataset.font
for (const bad of ["comic", "__proto__", "toString", "", 123, null]) {
  storage.set("calico.font", JSON.stringify(bad));
  T.applyLook();
  assert.equal(T.prefs.font(), "sans", "invalid font must fall back to sans: " + String(bad));
  assert.equal(htmlEl.dataset.font, undefined, "invalid font must clear data-font: " + String(bad));
}

// 3f) Cross-tab storage sync for calico.font
storage.set("calico.font", JSON.stringify("serif"));
ctx.dispatchEvent({ type: "storage", key: "calico.font" });
assert.equal(htmlEl.dataset.font, "serif");
assert.equal(prefsBody.innerHTML.includes('aria-checked="true" tabindex="0" data-v="serif" class="font-opt font-opt-serif on"'), true);

// 3g) Bilingual English i18n verification
ctx.CalicoI18n.setLang("en");
T.renderPrefs();
const enHtml = prefsBody.innerHTML;
assert.equal(enHtml.includes('<b id="pref-font-label">Reading font</b>'), true);
assert.equal(enHtml.includes("Switches UI and reading typography; code blocks and terminals stay monospace"), true);
for (const fp of FONT_PRESETS) {
  assert.equal(enHtml.includes('data-v="' + fp.id + '" class="font-opt font-opt-' + fp.id), true);
  assert.equal(enHtml.includes(">" + fp.en + "</button>"), true, "missing en font label " + fp.en);
}

console.log("ALL READING FONT PRESET TESTS PASSED");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node reading font presets test failed: %v\n%s", err, out)
	}
}
