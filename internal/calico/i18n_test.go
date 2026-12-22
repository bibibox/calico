package calico

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bibibox/calico/web"
)

func TestWebI18nEmbedded(t *testing.T) {
	t.Parallel()
	embedded, err := fs.ReadFile(web.FS, "i18n.js")
	if err != nil {
		t.Fatalf("web/i18n.js must be embedded in web.FS: %v", err)
	}
	if len(embedded) < 1024 {
		t.Fatalf("embedded web/i18n.js unexpectedly small (%d bytes)", len(embedded))
	}
	rawWeb, err := os.ReadFile(filepath.Join("..", "..", "web", "i18n.js"))
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}
	if len(embedded) >= len(rawWeb) {
		t.Fatalf("served web.FS i18n.js (%d B) should be stripped smaller than raw web/i18n.js (%d B)", len(embedded), len(rawWeb))
	}
}

func TestWebBilingualI18nAndNamingContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const quotaSrc = fs.readFileSync("web/quota.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const panelsSrc = require("./scripts/web-bundle.cjs").readWebAppPanelsJS();

// ─── 1. Pre-paint anti-flicker & script order contracts ───
assert.ok(htmlSrc.includes('localStorage.getItem("calico.lang")'), "web/index.html <head> must initialize language before first paint");
assert.ok(htmlSrc.indexOf('<script src="/i18n.js"></script>') > 0 &&
  htmlSrc.indexOf('<script src="/i18n.js"></script>') < htmlSrc.indexOf('<script src="/quota.js"></script>') &&
  htmlSrc.indexOf('<script src="/quota.js"></script>') < htmlSrc.indexOf('<script src="/app.js"></script>'),
  "web/index.html must load i18n.js before quota.js and app.js");

// ─── 2. Load CalicoI18n module & verify 100% dictionary completeness & parity ───
// signals controls the three auto-detection sources: navigator.language (navLang),
// the full navigator.languages list (languages, defaults to [navLang]) and the
// Intl resolved locale (intlLocale, defaults to navLang; intlPresent=false
// simulates a runtime without Intl).
function loadI18n({ navLang = "zh-CN", languages = null, savedPref = null, intlLocale = undefined, intlPresent = true } = {}) {
  const storage = new Map();
  if (savedPref !== null) storage.set("calico.lang", savedPref);
  const navLanguages = languages !== null ? languages : [navLang];
  const resolvedIntlLocale = intlLocale === undefined ? navLang : intlLocale;
  const attrs = new Map();
  const docEl = {
    lang: "",
    dataset: {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? null; },
  };
  const listeners = new Map();
  const nodes = {
    text: [],
    ph: [],
    title: [],
    aria: [],
    lead: [],
    notesBtn: null,
  };
  const doc = {
    documentElement: docEl,
    title: "Calico",
    querySelectorAll(sel) {
      if (sel === "[data-i18n]") return nodes.text;
      if (sel === "[data-i18n-placeholder]") return nodes.ph;
      if (sel === "[data-i18n-title]") return nodes.title;
      if (sel === "[data-i18n-aria]") return nodes.aria;
      if (sel === "[data-i18n-lead]") return nodes.lead;
      return [];
    },
    querySelector(sel) {
      if (sel === "#open-notes-btn > span:first-child") return nodes.notesBtn;
      return null;
    },
    getElementById() { return null; },
  };
  const win = {
    navigator: { language: navLang, languages: navLanguages },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    document: doc,
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
  };
  if (intlPresent) {
    win.Intl = {
      DateTimeFormat: function () {
        return { resolvedOptions: () => ({ locale: resolvedIntlLocale }) };
      },
    };
  } else {
    win.Intl = undefined;
  }
  win.window = win;
  win.globalThis = win;
  vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });
  return { I: win.CalicoI18n, docEl, storage, nodes, win, listeners };
}

const { I } = loadI18n({ navLang: "zh-CN" });
const zhKeys = Object.keys(I.D.zh).sort();
const enKeys = Object.keys(I.D.en).sort();
assert.deepEqual(zhKeys, enKeys, "D.zh and D.en must have identical key sets");
assert.ok(zhKeys.length >= 1000, "dictionary should cover the full UI surface (" + zhKeys.length + " keys)");

// Every key non-empty + 100% placeholder parity
for (const k of zhKeys) {
  assert.equal(typeof I.D.zh[k], "string", "zh key must be string: " + k);
  assert.equal(typeof I.D.en[k], "string", "en key must be string: " + k);
  assert.ok(I.D.zh[k].length > 0, "zh key must be non-empty: " + k);
  assert.ok(I.D.en[k].length > 0, "en key must be non-empty: " + k);
  const zp = [...I.D.zh[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  const ep = [...I.D.en[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  assert.deepEqual(zp, ep, "placeholder mismatch for key: " + k);
}

// Every referenced key in HTML / app.js / quota.js exists in both dictionaries
const usedKeys = new Set();
for (const m of htmlSrc.matchAll(/data-i18n(?:-[a-z-]+)?="([^"]+)"/g)) usedKeys.add(m[1]);
for (const m of appSrc.matchAll(/\btx\(\s*["']([^"']+)["']/g)) {
  if (!m[1].endsWith(".")) usedKeys.add(m[1]);
}
for (const m of quotaSrc.matchAll(/\btr\(\s*["']([^"']+)["']/g)) usedKeys.add(m[1]);
for (const k of usedKeys) {
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh key: " + k);
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en key: " + k);
}

// ─── 3. Auto system language detection & switching ───
for (const [nav, wantLang, wantHtmlLang] of [
  ["zh-CN", "zh", "zh-CN"],
  ["zh-TW", "zh", "zh-CN"],
  ["zh-HK", "zh", "zh-CN"],
  ["zh", "zh", "zh-CN"],
  ["en-US", "en", "en"],
  ["en-GB", "en", "en"],
  ["ja-JP", "en", "en"],
  ["fr-FR", "en", "en"],
  ["", "en", "en"],
]) {
  const r = loadI18n({ navLang: nav });
  assert.equal(r.I.getPref(), "auto");
  assert.equal(r.I.getLang(), wantLang, "auto detection failed for navigator.language=" + nav);
  assert.equal(r.docEl.lang, wantHtmlLang, "html lang failed for navigator.language=" + nav);
}

// ─── 3b. Multi-signal system detection regression: scan the full navigator.languages
// list and the Intl resolved locale, not just navigator.language's first item.
// Reproduces the Chinese-system / English-first-browser case (e.g. ["en-US","zh-CN"]). ───
// Explicit-argument contract stays deterministic: string uses the zh prefix rule;
// array is "zh" when ANY item matches.
assert.equal(I.detectSystemLang("en-US"), "en", "explicit string detectSystemLang(\"en-US\") stays en");
assert.equal(I.detectSystemLang("zh-CN"), "zh", "explicit string detectSystemLang(\"zh-CN\") stays zh");
assert.equal(I.detectSystemLang("zh-Hans-CN"), "zh", "explicit string zh-Hans-CN matches the zh prefix");
assert.equal(I.detectSystemLang(["en-US", "zh-CN"]), "zh", "explicit array [en-US, zh-CN] -> zh");
assert.equal(I.detectSystemLang(["en-US", "en-GB"]), "en", "explicit all-English array -> en");
assert.equal(I.detectSystemLang([]), "en", "explicit empty array -> en");

// Reported macOS scenario: navigator.language is English but the languages list
// carries zh-CN; the Intl locale is English too. The full list must win.
{
  const r = loadI18n({ navLang: "en-US", languages: ["en-US", "zh-CN"], intlLocale: "en-US" });
  assert.equal(r.I.getPref(), "auto");
  assert.equal(r.I.getLang(), "zh", '["en-US","zh-CN"] must resolve to zh via navigator.languages');
  assert.equal(r.docEl.lang, "zh-CN", "html lang must be zh-CN for the mixed-list case");
  assert.equal(r.I.detectSystemLang(), "zh", "auto detectSystemLang() reads the mocked full signal set");
}

// Only the Intl.DateTimeFormat resolved locale is Chinese (all navigator signals English).
{
  const r = loadI18n({ navLang: "en-US", languages: ["en-US"], intlLocale: "zh-Hans-CN" });
  assert.equal(r.I.getLang(), "zh", "Intl locale zh-Hans-CN alone must resolve to zh");
  assert.equal(r.docEl.lang, "zh-CN");
  assert.equal(r.I.detectSystemLang(), "zh");
}

// Pure English signals across navigator.language, languages and Intl -> en.
{
  const r = loadI18n({ navLang: "en-US", languages: ["en-US"], intlLocale: "en-US" });
  assert.equal(r.I.getLang(), "en", "pure English signals must resolve to en");
  assert.equal(r.docEl.lang, "en");
  assert.equal(r.I.detectSystemLang(), "en");
}

// A runtime without Intl must still detect via the navigator list and never throw.
{
  const r = loadI18n({ navLang: "en-US", languages: ["en-US", "zh-CN"], intlPresent: false });
  assert.equal(r.I.getLang(), "zh", "navigator.languages scan still catches zh when Intl is absent");
}

// Explicit user preference stored in localStorage is 100% authoritative over system signals.
{
  const r = loadI18n({
    navLang: "zh-CN",
    languages: ["zh-CN", "zh-Hans-CN"],
    intlLocale: "zh-Hans-CN",
    savedPref: JSON.stringify("en"),
  });
  assert.equal(r.I.getPref(), "en");
  assert.equal(r.I.getLang(), "en", 'saved preference "en" must override all-Chinese system signals');
  assert.equal(r.docEl.lang, "en");

  const r2 = loadI18n({
    navLang: "en-US",
    languages: ["en-US"],
    intlLocale: "en-US",
    savedPref: JSON.stringify("zh"),
  });
  assert.equal(r2.I.getPref(), "zh");
  assert.equal(r2.I.getLang(), "zh", 'saved preference "zh" must override an English system');
  assert.equal(r2.docEl.lang, "zh-CN");
}

// Explicit preference overrides navigator.language and updates DOM without reload
{
  const r = loadI18n({ navLang: "zh-CN" });
  const mkNode = (attrs) => {
    const a = { ...attrs };
    return {
      textContent: "",
      placeholder: "",
      title: "",
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(a, k) ? a[k] : null; },
      setAttribute(k, v) { a[k] = String(v); this[k] = String(v); },
    };
  };
  const textEl = mkNode({ "data-i18n": "side.quota" });
  const phEl = mkNode({ "data-i18n-placeholder": "calico.composerPh" });
  const titleEl = mkNode({ "data-i18n-title": "side.prefs" });
  const ariaEl = mkNode({ "data-i18n-aria": "side.prefs" });
  const notesSpan = { textContent: "小本本" };
  r.nodes.text.push(textEl);
  r.nodes.ph.push(phEl);
  r.nodes.title.push(titleEl);
  r.nodes.aria.push(ariaEl);
  r.nodes.notesBtn = notesSpan;

  let changes = 0;
  r.I.onChange(() => changes++);
  r.I.setLang("en");
  assert.equal(r.I.getPref(), "en");
  assert.equal(r.I.getLang(), "en");
  assert.equal(JSON.parse(r.storage.get("calico.lang")), "en");
  assert.equal(r.docEl.lang, "en");
  assert.equal(textEl.textContent, "Quota");
  assert.equal(titleEl.title, "Settings");
  assert.equal(ariaEl["aria-label"], "Settings");
  assert.equal(notesSpan.textContent, "Notes");
  assert.equal(changes, 1);

  r.I.setLang("zh");
  assert.equal(r.I.getLang(), "zh");
  assert.equal(r.docEl.lang, "zh-CN");
  assert.equal(textEl.textContent, "订阅额度");
  assert.equal(titleEl.title, "设置");
  assert.equal(notesSpan.textContent, "小本本");
  assert.equal(changes, 2);

  r.I.setLang("auto");
  assert.equal(r.I.getPref(), "auto");
  assert.equal(r.I.getLang(), "zh");
}

// Removed integration keys should not appear in either language.
assert.ok(!zhKeys.some((key) => key.startsWith("peer.")));


// ─── 5. Live zero-reload switching in web/app.js + web/quota.js together ───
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
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 600, clientHeight: 600,
    scrollWidth: 400, clientWidth: 400, offsetWidth: 160, offsetHeight: 32, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; if (sel.startsWith("#")) return getEl(sel); const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, click() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 32, left: 0, right: 160, width: 160, height: 32 }; },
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

const storage = new Map();
const docEl = makeEl("html");
const doc = {
  documentElement: docEl,
  body: makeEl("body"),
  title: "Calico",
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
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/prefs", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/prefs", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", userAgent: "Mozilla/5.0 (Macintosh)", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: { closedBy: "any" } },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "i18n-test-uuid" },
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
    const u = String(url);
    const okJson = (obj) => ({ ok: true, status: 200, text: async () => JSON.stringify(obj), json: async () => obj });
    return okJson({ ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInNewContext(quotaSrc, ctx, { filename: "web/quota.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__i18nTest = { renderPrefs, openCliGuideModal, renderRouterPendingBars, syncNavPendingBadge, locEv, isHiddenSuperEntry, setSup: (s) => { sup = normSup(s); }, setState: (s) => { Object.assign(state, s); }, setView: (v) => { view = v; } };\n})();"
);
let badgeCalls = [];
ctx.navigator.setAppBadge = async (n) => { badgeCalls.push(["set", n]); };
ctx.navigator.clearAppBadge = async () => { badgeCalls.push(["clear"]); };
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
// The CLI guide modal lives in the lazy /app-panels.js chunk.
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
const T = ctx.__i18nTest;

(async () => {
  // P0-2 copy & guardrail contracts; pairing intro matches the public release installer
  assert.ok(["最新正式版", "herdr", "后台服务"].every((s) => I.D.zh["dev.pairMachineIntro"].includes(s)) && !/源码|\bGo\b/.test(I.D.zh["dev.pairMachineIntro"]), "zh dev.pairMachineIntro must describe stable release download + herdr + background service, without source/Go");
  assert.ok(["latest stable release", "herdr", "background service"].every((s) => I.D.en["dev.pairMachineIntro"].includes(s)) && !/source|\bGo\b/.test(I.D.en["dev.pairMachineIntro"]), "en dev.pairMachineIntro must describe stable release download + herdr + background service, without source/Go");
  assert.ok(I.D.zh["int.advScriptPrompt"].includes("<CALICO_HOOK_KEY>") && I.D.en["int.advScriptPrompt"].includes("<CALICO_HOOK_KEY>"), "webhook AI prompt must use placeholder hook key");
  assert.ok(I.D.zh["int.cliGuidePrompt"].includes("~/.calico/providers/") && I.D.en["int.cliGuidePrompt"].includes("~/.calico/providers/"), "CLI guide AI prompt must reference ~/.calico/providers/");

  T.setView("prefs");
  T.renderPrefs();
  assert.ok(getEl("#prefs-body").innerHTML.includes("语言") && getEl("#prefs-body").innerHTML.includes("跟随系统"), "prefs renders Chinese language control");
  assert.ok(getEl("#prefs-body").innerHTML.includes('lang="zh-CN"') && getEl("#prefs-body").innerHTML.includes('lang="en"'), "WCAG 3.1.2 lang spans present on language options");

  // Switch live to English — zero reload, open views repaint immediately
  ctx.CalicoI18n.setLang("en");
  assert.equal(docEl.lang, "en");
  assert.equal(JSON.parse(storage.get("calico.lang")), "en");
  assert.ok(getEl("#prefs-body").innerHTML.includes("Language") && getEl("#prefs-body").innerHTML.includes("Auto"), "prefs repaints immediately in English");

  // Switch back to Chinese live
  ctx.CalicoI18n.setLang("zh");
  assert.equal(docEl.lang, "zh-CN");
  assert.ok(getEl("#prefs-body").innerHTML.includes("语言"), "prefs repaints immediately back to Chinese");

  // P0-2 CLI guide modal live language switch
  T.openCliGuideModal();
  assert.equal(getEl("#int-modal-title").textContent, "自定义代码托管 CLI");
  assert.ok(getEl("#int-modal-foot").innerHTML.includes("复制给 AI 自动生成并自测"));
  ctx.CalicoI18n.setLang("en");
  assert.equal(getEl("#int-modal-title").textContent, "Custom Git CLI");
  assert.ok(getEl("#int-modal-foot").innerHTML.includes("Copy prompt for AI setup"));
  ctx.CalicoI18n.setLang("zh");

  // P0-4 document.title includes activePending + blocked & progressive app badge
  T.setView("calico");
  T.setSup({ router: { alive: true }, pending: [{ id: "e1", summary: "Approve PR?" }, { id: "e2", summary: "Deploy?" }] });
  T.setState({
    agents: [{ id: "a1", pane_id: "w1:p1", status: "blocked" }],
    todo: [
      { id: "ask:w1:p1", kind: "ask", pane_id: "w1:p1" },
      { id: "e1", summary: "Approve PR?" },
      { id: "e2", summary: "Deploy?" },
    ],
  });
  T.syncNavPendingBadge();
  assert.equal(ctx.document.title, "(3) Calico", "document.title must include activePending + blocked count");
  assert.deepEqual(badgeCalls[badgeCalls.length - 1], ["set", 3], "navigator.setAppBadge must sync with needYou count");
  T.setSup({ router: { alive: true }, pending: [] });
  T.setState({ agents: [], todo: [] });
  T.syncNavPendingBadge();
  assert.equal(ctx.document.title, "Calico", "document.title resets when pending and blocked clear");
  assert.deepEqual(badgeCalls[badgeCalls.length - 1], ["clear"], "navigator.clearAppBadge called when needYou returns to 0");


  console.log("OK: bilingual i18n, completeness (" + zhKeys.length + " keys), and naming convergence contracts passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("bilingual i18n contracts failed: %v\n%s", err, string(out))
	}
}

func TestAIDistributionAndSecurityDocs(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(raw)
	}

	sec := read("SECURITY.md")
	if regexp.MustCompile(`\bv0\.\d+\.\d+\b`).MatchString(sec) {
		t.Fatalf("SECURITY.md must not hardcode a release version")
	}
	for _, want := range []string{
		"https://github.com/bibibox/calico",
		"https://bibibox.github.io/calico/install.sh",
		"https://github.com/bibibox/calico/releases",
		"sh docs/install.sh",
		"checksums.txt",
		".exe",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("SECURITY.md missing %q", want)
		}
	}

	readme := read("README.md")
	if !strings.Contains(readme, "<!-- AI Agent Install Protocol") {
		t.Error("README.md missing AI Agent Install Protocol comment")
	}
	if !strings.Contains(readme, "SECURITY.md") || !strings.Contains(readme, "docs/install.sh") {
		t.Error("README.md missing SECURITY.md or docs/install.sh link")
	}
}
