package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAutoNavQueueInPlaceContract locks the sidebar 「自动化」 quiet-by-default
// and #t17505 in-place actionable state contracts:
//   - static HTML/CSS/i18n anchors (DOM id compatibility for #nav-queue,
//     retired pill box, empty/hidden #nav-auto-sub and .nav-auto-right collapse
//     so normal state stays cleanly blank with zero phantom spacing, tabular-nums
//   - compositor-only breathing dot with reduced-motion opt-in & background
//     pause, desktop 34px / mobile 40px zero height drift);
//   - Node VM runtime state transitions across all four states: normal quiet
//     blank + hover tooltip (configured / integrations-only / timers-only /
//     unconfigured), queued=0 -> queued=3 -> recovery, intErr > 0 highest priority (including plugin errors,
//     without timer noise, with queued count surfaced in tooltip), and zh/en
//     runtime parity.
func TestAutoNavQueueInPlaceContract(t *testing.T) {
	requireNode(t)
	root := filepath.Join("..", "..")
	readRepo := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	indexHTML := readRepo(filepath.Join("web", "index.html"))
	appCSS := readRepo(filepath.Join("web", "app.css"))
	i18nJS := readRepo(filepath.Join("web", "i18n.js"))

	mustContain := func(haystack, needle, what string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("auto nav queue contract: %s missing %q", what, needle)
		}
	}

	// 1) Static DOM id compatibility & CSS rules
	mustContain(indexHTML, `id="nav-auto"`, "nav-auto anchor kept")
	mustContain(indexHTML, `<span class="nav-auto-right" hidden>`, "nav-auto-right starts hidden before actionable states")
	mustContain(indexHTML, `<span class="auto-meta" id="nav-auto-sub" hidden></span>`, "nav-auto-sub starts empty and hidden for zero first-paint noise")
	mustContain(indexHTML, `<span class="nav-right nav-auto-pills" hidden>`, "nav-auto-pills starts hidden with both legacy pill boxes retired")
	mustContain(indexHTML, `id="nav-int-err"`, "nav-int-err pill id kept")
	mustContain(indexHTML, `id="nav-queue"`, "nav-queue DOM id preserved for compatibility")
	mustContain(indexHTML, `id="rail-auto"`, "rail-auto id kept")
	mustContain(indexHTML, `id="rail-auto-dot"`, "rail-auto-dot id kept")

	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta:empty,`, "collapse empty auto-meta")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta[hidden] { display: none; }`, "collapse hidden auto-meta")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-right[hidden],`, "collapse hidden nav-auto-right")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim:has(> .nav-auto-right[hidden]),`, "drop trailing grid track/gap when right container is hidden")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta.is-err::before`, "static amber dot cue on in-place error meta")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta.is-queued`, "in-place queued meta style")
	mustContain(appCSS, `font-variant-numeric: tabular-nums;`, "tabular-nums on auto-meta")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta.is-queued::before`, "lightweight breathing dot")
	mustContain(appCSS, `@keyframes auto-queue-breathe`, "compositor breathing keyframes")
	mustContain(appCSS, `html.is-bg .side.is-plan-a .nav-auto-slim .auto-meta.is-queued::before`, "pause breathing dot in background tab")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .nav-auto-pills[hidden],`, "hide retired pills wrapper explicitly for Safari/WebKit fallback")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .nav-auto-pills:not(:has(> :not([hidden]))) { display: none; }`, "collapse empty pills wrapper so no phantom flex gap remains")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim #nav-int-err { display: none !important; }`, "retire #nav-int-err pill box visually to eliminate duplicate error digits")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim #nav-queue { display: none !important; }`, "retire #nav-queue pill box visually")
	mustContain(appCSS, `min-height: 34px;`, "desktop #nav-auto 34px height preserved")
	mustContain(appCSS, `min-height: 40px; padding: 8px 10px;`, "mobile #nav-auto 40px height preserved")

	// 2) Bilingual i18n keys present in BOTH D.zh and D.en, and unused legacy keys removed
	keys := []string{
		"side.autoErrOnly",
		"side.autoErrTip",
		"side.autoQueued",
		"side.autoQueuedTip",
		"side.autoQueuedTipSub",
		"side.autoErrQueuedTip",
		"side.autoTipConnected",
		"side.autoTipTimers",
		"side.autoTipIdle",
	}
	for _, k := range keys {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("i18n key %s must be defined once in D.zh and once in D.en (found %d)", k, n)
		}
	}
	for _, dead := range []string{
		"side.autoErrTimers",
		"side.autoErrShort",
		"side.autoSubDefault",
		"side.autoIntCount",
		"side.autoTimerCount",
	} {
		if strings.Contains(i18nJS, `"`+dead+`":`) {
			t.Errorf("unused legacy i18n key %s should be removed from web/i18n.js", dead)
		}
	}

	// 3) Runtime Node VM behavioral contract
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeEl(id) {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) { for (const fn of [...(listeners.get(type) || [])]) fn({ type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev }); },
    querySelector(sel) { if (!this._qs[sel]) this._qs[sel] = makeEl(id + ":" + sel); return this._qs[sel]; },
    querySelectorAll(sel) { return this._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() { this.dispatch("click"); }, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 34, left: 0, right: 260, width: 260, height: 34 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const storage = new Map();
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) { const el = makeEl(sel); el.parentElement = makeEl(sel + ":parent"); bySel.set(sel, el); }
  return bySel.get(sel);
}
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"),
  hidden: false, hasFocus() { return true; },
  createElement(tag) { return makeEl(tag); },
  getElementById(id) { return getEl("#" + id); },
  querySelector(sel) { return sel === "dialog[open]" ? null : getEl(sel); },
  querySelectorAll() { return []; },
  addEventListener() {}, removeEventListener() {},
};
const ctx = {
  console, document: doc, window: null, globalThis: null,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
  localStorage: {
    getItem(k) { return storage.has(k) ? storage.get(k) : null; },
    setItem(k, v) { storage.set(k, String(v)); },
    removeItem(k) { storage.delete(k); },
  },
  matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape(s) { return String(s); }, supports() { return true; } },
  URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID() { return "aq-uuid-1"; } },
  performance: { now() { return 1000; } },
  requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
  cancelAnimationFrame() {},
  setTimeout() { return 0; }, clearTimeout() {},
  setInterval() { return 0; }, clearInterval() {},
  queueMicrotask, addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event, CustomEvent, HTMLDialogElement: { prototype: {} },
  getComputedStyle() { return { getPropertyValue() { return ""; } }; },
  getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
  fetch: async () => ({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const expose = "  globalThis.__T = { setState: (s) => { state = s; }, setSup: (s) => { sup = normSup(s); }, setExt: (e) => { ext = e; }, setHist: (h) => { hist = h || []; }, getAutoTab: () => autoTab, setAutoTab: (t) => { autoTab = t; }, renderSide, formatAutoNavSub };\n})();";
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__T;

const baseState = { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }] };
T.setState(baseState);
T.setExt([]);
T.setHist([]);

const sub = getEl("#nav-auto-sub");
const autoRight = getEl(".nav-auto-right");
const navAutoPills = getEl(".nav-auto-pills");
const navAuto = getEl("#nav-auto");
const railAuto = getEl("#rail-auto");
const navQueue = getEl("#nav-queue");
const navIntErr = getEl("#nav-int-err");
const railDot = getEl("#rail-auto-dot");
const visibleAutoSlots = () => [sub, navIntErr, navQueue].filter((el) => !el.hidden && el.textContent);

// 1) Normal idle state (queued=0, intErr=0, legacy snapshot): quiet blank right slot + hover tooltip
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 7,
  integrations_summary: { connected: 2, error: 0 },
  peers_summary: { enabled: true, active: 1 },
  plugins_summary: { running: 1, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "", "normal state keeps #nav-auto-sub blank");
assert.equal(sub.hidden, true, "normal state hides empty #nav-auto-sub");
assert.equal(sub.title, "", "hidden #nav-auto-sub carries no redundant title");
assert.equal(autoRight.hidden, true, "normal state hides .nav-auto-right so no phantom spacing remains");
assert.equal(sub.classList.contains("is-queued"), false);
assert.equal(sub.classList.contains("is-err"), false);
assert.equal(navQueue.hidden, true);
assert.equal(navQueue.textContent, "");
assert.equal(navIntErr.hidden, true);
assert.equal(railDot.hidden, true);
assert.equal(navAuto.title, "自动化 · 已连通 3 项 · 7 个定时");
assert.equal(railAuto.title, "自动化 · 已连通 3 项 · 7 个定时");

// 1b) Normal state variants: integrations-only, timers-only, and unconfigured default tooltip
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 0,
  integrations_summary: { connected: 4, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(navAuto.title, "自动化 · 已连通 4 项");

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 7,
  integrations_summary: { connected: 0, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(navAuto.title, "自动化 · 7 个定时");

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 0,
  integrations_summary: { connected: 0, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(navAuto.title, "自动化 · 管理记忆、定时与接入");
assert.equal(railAuto.title, "自动化 · 管理记忆、定时与接入");

// 2) Queued state (queued=3, intErr=0): replaces #nav-auto-sub in place, #nav-queue stays hidden
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 3, timers_count: 4,
  integrations_summary: { connected: 2, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "排队 3");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.classList.contains("is-queued"), true);
assert.equal(sub.classList.contains("is-err"), false);
assert.equal(sub.title, "自动化 · 3 条消息排队中 · 已连通 2 项 · 4 个定时");
assert.equal(navAuto.title, "自动化 · 3 条消息排队中 · 已连通 2 项 · 4 个定时");
assert.equal(railAuto.title, "自动化 · 3 条消息排队中 · 已连通 2 项 · 4 个定时");
assert.equal(navQueue.hidden, true, "#nav-queue pill must remain hidden when queued > 0");
assert.equal(navQueue.textContent, "", "#nav-queue text must remain empty");
assert.equal(navIntErr.hidden, true);
assert.equal(railDot.hidden, false, "collapsed rail dot stays visible while queued > 0");

// 2b) Queued state with empty integrations & timers: clean tooltip without trailing separator
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 2, timers_count: 0,
  integrations_summary: { connected: 0, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "排队 2");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.title, "自动化 · 2 条消息排队中");

// 3) Integration/plugin error (intErr > 0) takes highest priority over queued=3 (without timer noise);
//    tooltip includes both, #nav-int-err pill stays hidden so error count appears strictly ONCE (#t23443)
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 3, timers_count: 4,
  integrations_summary: { connected: 1, error: 1 },
});
T.renderSide();
assert.equal(sub.textContent, "1 接入异常");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.classList.contains("is-err"), true);
assert.equal(sub.classList.contains("is-queued"), false);
assert.equal(sub.title, "1 个外部接入异常 · 3 条消息排队中，点开检查");
assert.equal(navAuto.title, "1 个外部接入异常 · 3 条消息排队中，点开检查");
assert.equal(railAuto.title, "1 个外部接入异常 · 3 条消息排队中，点开检查");
assert.equal(navIntErr.hidden, true, "#nav-int-err pill must stay hidden to avoid duplicate error count");
assert.equal(navIntErr.textContent, "", "#nav-int-err text must stay empty");
assert.equal(navIntErr.title, "", "#nav-int-err title must stay empty");
assert.equal(navAutoPills.hidden, true, ".nav-auto-pills stays hidden when both legacy pills are retired");
assert.equal(navQueue.hidden, true, "#nav-queue pill stays hidden even during intErr + queued");
assert.equal(navQueue.textContent, "");
assert.equal(railDot.hidden, false, "collapsed rail dot stays visible during intErr > 0");
assert.equal(visibleAutoSlots().length, 1, "error state renders exactly one visible status slot");

// Clicking #nav-auto / #nav-auto-sub / #rail-auto while intErr > 0 jumps to integrations tab
for (const trigger of [navAuto, sub, railAuto]) {
  storage.set("calico.autoTab", JSON.stringify("timers"));
  trigger.click();
  assert.equal(JSON.parse(storage.get("calico.autoTab")), "integrations", trigger.id + " click during intErr must jump to integrations tab");
}

// 3b) Integration/plugin error without queued keeps standard error tooltip and omits normal timers
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 4,
  integrations_summary: { connected: 1, error: 0 },
  plugins_summary: { running: 1, error: 2 },
});
T.renderSide();
assert.equal(sub.textContent, "2 接入异常");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.classList.contains("is-err"), true);
assert.equal(sub.title, "2 个外部接入异常，点开检查接入状态");
assert.equal(navIntErr.hidden, true, "#nav-int-err pill stays hidden for plugin errors too");
assert.equal(navIntErr.textContent, "");
assert.equal(navAutoPills.hidden, true);
assert.equal(railDot.hidden, false);
assert.equal(visibleAutoSlots().length, 1);

// 3c) Recovery from error back to healthy hides #nav-auto-sub and .nav-auto-right again
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 4,
  integrations_summary: { connected: 2, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(sub.classList.contains("is-err"), false);
assert.equal(sub.classList.contains("is-queued"), false);
assert.equal(navIntErr.hidden, true);
assert.equal(navIntErr.textContent, "");
assert.equal(navAutoPills.hidden, true);
assert.equal(railDot.hidden, true);
assert.equal(navAuto.title, "自动化 · 已连通 2 项 · 4 个定时");
T.setAutoTab("timers");
storage.set("calico.autoTab", JSON.stringify("timers"));
navAuto.click();
assert.equal(T.getAutoTab(), "timers", "healthy click must keep timers tab");
assert.equal(JSON.parse(storage.get("calico.autoTab")), "timers", "healthy click must not hijack autoTab to integrations");
T.setAutoTab("inbox");
storage.set("calico.autoTab", JSON.stringify("inbox"));
navAuto.click();
assert.equal(T.getAutoTab(), "inbox", "healthy click must preserve inbox tab");
assert.equal(JSON.parse(storage.get("calico.autoTab")), "inbox", "healthy click must not reset inbox autoTab in localStorage");
for (const legacyTab of ["settings", "removed-tab"]) {
  T.setAutoTab(legacyTab);
  storage.set("calico.autoTab", JSON.stringify(legacyTab));
  navAuto.click();
  assert.equal(T.getAutoTab(), "memory", "healthy click must reset removed tab " + legacyTab + " back to memory");
  assert.equal(JSON.parse(storage.get("calico.autoTab")), "memory", "removed tab " + legacyTab + " resets localStorage autoTab to memory");
}

// 4) Negative / missing queued treated as 0 (quiet blank + hover tooltip)
assert.deepEqual(
  Object.assign({}, T.formatAutoNavSub({ queued: -5, integrations_summary: { connected: 1, error: 0 }, timers_count: 1 })),
  { text: "", err: false, title: "自动化 · 已连通 1 项 · 1 个定时" },
);

// 5) English runtime parity across all three states (normal quiet, queued, error)
ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 3, timers_count: 4,
  integrations_summary: { connected: 2, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "Queued 3");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.classList.contains("is-queued"), true);
assert.equal(sub.classList.contains("is-err"), false);
assert.equal(sub.title, "Automation · 3 queued · 2 connected · 4 timers");
assert.equal(navQueue.hidden, true);

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 3, timers_count: 0,
  integrations_summary: { connected: 0, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "Queued 3");
assert.equal(sub.title, "Automation · 3 queued");

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 3, timers_count: 4,
  integrations_summary: { connected: 1, error: 1 },
});
T.renderSide();
assert.equal(sub.textContent, "1 integration err");
assert.equal(sub.hidden, false);
assert.equal(autoRight.hidden, false);
assert.equal(sub.classList.contains("is-err"), true);
assert.equal(sub.classList.contains("is-queued"), false);
assert.equal(sub.title, "1 integration error(s) · 3 queued — click to inspect");
assert.equal(navIntErr.hidden, true);
assert.equal(navIntErr.textContent, "");
assert.equal(navAutoPills.hidden, true);
assert.equal(navQueue.hidden, true);
assert.equal(visibleAutoSlots().length, 1);

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 4,
  integrations_summary: { connected: 2, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(sub.classList.contains("is-queued"), false);
assert.equal(sub.classList.contains("is-err"), false);
assert.equal(navAuto.title, "Automation · 2 connected · 4 timers");
assert.equal(railAuto.title, "Automation · 2 connected · 4 timers");

T.setSup({
  router: { status: "idle", alive: true }, entries: [], workers: [],
  queued: 0, timers_count: 0,
  integrations_summary: { connected: 0, error: 0 },
});
T.renderSide();
assert.equal(sub.textContent, "");
assert.equal(sub.hidden, true);
assert.equal(autoRight.hidden, true);
assert.equal(navAuto.title, "Automation · Manage memory, timers & integrations");

console.log("OK: auto nav quiet-by-default & actionable states contract (zh/en, 4 states, empty container collapsed) passed");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("auto nav queue VM contract failed: %v\n%s", err, string(out))
	}
	t.Logf("auto nav queue contract output:\n%s", string(out))
}
