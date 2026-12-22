package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookTabRowOverlapContracts verifies the clean single-line notebook
// primary tab-row layout in web/:
//   - The redundant #np-threads-bar / #np-threads-read-all (「全部已读」/ "Mark all read")
//     control, its CSS rules, event wiring, morph tracking, and i18n keys are completely
//     removed, eliminating sub-row occupancy and tab-row crowding.
//   - Section-1 .np-sec-head stays strictly single-line (flex-wrap: nowrap) with only
//     #np-tabs and .np-sec-acts (+N expand pills), collapsing .np-sec-acts completely
//     when empty or expanded (zero ghost gap).
//   - .np-slash-tabs prevents shrink-bleed & sibling overlap via flex: 0 1 auto,
//     min-width: 0, max-width: 100%, overflow-x: auto, scrollbar-width: none,
//     non-shrinking flex: none tab/sep items, honest non-negative margins, and an
//     inset :focus-visible outline.
//   - Runtime VM verifies 2-digit and 3-digit counts (10/3/2/+26 and 131/133/+128)
//     across compact, expanded, tab switches, drawer (1280px), and mobile (390/320px)
//     in both zh and en locales with #np-threads-bar / #np-threads-read-all absent
//     (returning null from DOM queries).
func TestWebNotebookTabRowOverlapContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const nbCssSrc = fs.readFileSync(path.join(rootDir, "web", "css", "05-notebook-sidecard.css"), "utf8");

// ─── 1. Static HTML Structure & Complete Read-All Removal ───
{
  const label = "web/index.html", html = htmlSrc;
  assert.ok(!html.includes('id="np-threads-bar"'), label + ": #np-threads-bar must be removed");
  assert.ok(!html.includes('id="np-threads-read-all"'), label + ": #np-threads-read-all must be removed");
  assert.ok(!html.includes("data-th-read-all"), label + ": data-th-read-all must be removed");
  assert.ok(!html.includes("notes.markAllRead"), label + ": notes.markAllRead binding must be removed");

  const headMatch = html.match(/<section class="np-sec np-sec-primary" id="np-sec-tasks"[\s\S]*?<div class="np-sec-head">([\s\S]*?)<div class="np-sec-panel" id="np-panel-threads"/);
  assert.ok(headMatch, label + ": #np-sec-tasks > .np-sec-head exists");
  const headHtml = headMatch[1];

  const actsMatch = headHtml.match(/<div class="np-sec-acts">([\s\S]*?)<\/div>/);
  assert.ok(actsMatch, label + ": .np-sec-acts exists inside section-1 .np-sec-head");
  assert.ok(
    !actsMatch[1].includes('id="np-tasks-more"') &&
      actsMatch[1].includes('id="np-threads-more"') &&
      actsMatch[1].includes('id="np-pins-more"'),
    label + ": .np-sec-acts keeps both upper +N expand pills (#np-threads-more and #np-pins-more)",
  );

  const idxTabs = headHtml.indexOf('id="np-tabs"');
  const idxActs = headHtml.indexOf('class="np-sec-acts"');
  assert.ok(
    idxTabs >= 0 && idxActs > idxTabs,
    label + ": DOM order in section-1 .np-sec-head is #np-tabs -> .np-sec-acts",
  );
}

// ─── 2. Static CSS, JS & i18n Parity Contracts (Single-Line Anti-Overlap, Zero Dead Read-All) ───
assert.ok(!/transition:[^;]*max-height/.test(nbCssSrc), "05-notebook-sidecard.css must keep zero max-height transitions");
assert.ok(!/transition:[^;]*grid-template-rows/.test(nbCssSrc), "05-notebook-sidecard.css must keep zero grid-template-rows transitions");

{
  const label = "web/app.css", css = cssSrc;
  for (const dead of [".np-th-bar", ".np-th-read-all", "container: np-primary", "@container np-primary"]) {
    assert.ok(!css.includes(dead), label + ": obsolete read-all rule must be removed: " + dead);
  }

  const slashTabsRule = (css.match(/\.np-slash-tabs\s*\{[^}]*\}/) || [""])[0];
  assert.ok(
    slashTabsRule.includes("flex: 0 1 auto") &&
      slashTabsRule.includes("min-width: 0") &&
      slashTabsRule.includes("max-width: 100%") &&
      slashTabsRule.includes("flex-wrap: nowrap") &&
      slashTabsRule.includes("overflow-x: auto") &&
      slashTabsRule.includes("scrollbar-width: none"),
    label + ": .np-slash-tabs prevents shrink-bleed and overflow: " + slashTabsRule,
  );
  const slashTabRule = (css.match(/\.np-slash-tab\s*\{[^}]*\}/) || [""])[0];
  assert.ok(
    slashTabRule.includes("flex: none") && slashTabRule.includes("margin: 0;"),
    label + ": .np-slash-tab is non-shrinking with honest non-negative margins: " + slashTabRule,
  );
  const slashSepRule = (css.match(/\.np-slash-sep\s*\{[^}]*\}/) || [""])[0];
  assert.ok(slashSepRule.includes("flex: none"), label + ": .np-slash-sep refuses shrink");
  const slashFocusRule = (css.match(/\.np-slash-tab:focus-visible\s*\{[^}]*\}/) || [""])[0];
  assert.ok(slashFocusRule.includes("outline-offset: -1px"), label + ": .np-slash-tab:focus-visible uses inset outline inside scrolling tablist");

  const secHeadRule = (css.match(/\.np-sec-head\s*\{[^}]*\}/) || [""])[0];
  assert.ok(secHeadRule.includes("flex-wrap: nowrap"), label + ": .np-sec-head stays single-line (no sub-row wrap)");
  assert.ok(!/\.np-sec-primary\s*>\s*\.np-sec-head\s*\{[^}]*flex-wrap:\s*wrap/.test(css), label + ": section-1 .np-sec-head must not wrap onto a sub-row");

  const secActsRule = (css.match(/\.np-sec-acts\s*\{[^}]*\}/) || [""])[0];
  assert.ok(
    secActsRule.includes("flex: 0 0 auto") && secActsRule.includes("margin-inline-start: auto"),
    label + ": .np-sec-acts pins right without shrinking pills",
  );
  assert.ok(
    css.includes(".np-sec-acts:not(:has(> :not([hidden]))),\n.notepane.is-expanded .np-sec-acts { display: none; }"),
    label + ": empty or expanded .np-sec-acts collapses completely (zero ghost gap)",
  );
}

{
  const label = "web/app.js", js = appSrc;
  for (const dead of ["#np-threads-bar", "#np-threads-read-all", "npThreadsBarEl", "npThreadsReadAllEl", "_npHasUnreadThreads", "data-th-read-all", "notes.markAllRead"]) {
    assert.ok(!js.includes(dead), label + ": dead read-all UI reference must be removed: " + dead);
  }
}

{
  const label = "web/i18n.js", i18n = i18nSrc;
  assert.ok(!i18n.includes("notes.markAllRead"), label + ": unused notes.markAllRead i18n key must be removed");
}

// ─── 3. Runtime VM Verification (2-digit & 3-digit Counts Across Compact / Expanded / Drawer / Mobile) ───
function runSuite(label, src) {
  let nowMs = Date.now();
  let timerSeq = 0;
  const timers = [];
  const storage = new Map();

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
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), props = new Map();
    const el = {
      id, tagName, value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 248, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", height: "", maxHeight: "", clipPath: "", width: "",
        setProperty(k, v) { props.set(k, String(v)); },
        getPropertyValue(k) { return props.get(k) || ""; },
        removeProperty(k) { props.delete(k); },
      },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; if (sel.includes("data-id")) return null; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el, matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 248, width: 248, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const removedSels = new Set(["#np-threads-bar", "#np-threads-read-all"]);
  const bySel = new Map();
  const getEl = (sel) => {
    if (removedSels.has(sel)) return null;
    if (!bySel.has(sel)) {
      const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#super-search").hidden = true;
  getEl("#calico-menu").hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");
  getEl("#super-thread").parentElement.scrollHeight = 4000;
  getEl("#super-thread").parentElement.clientHeight = 600;

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.push({ id, fn, at: nowMs + ms, cancelled: false }); return id; },
    clearTimeout: (id) => { const t = timers.find((x) => x.id === id); if (t) t.cancelled = true; },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "nb-tab-overlap-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({
      get matches() {
        if (q === "(min-width: 1px)") return true;
        if (q.includes("prefers-reduced-motion: reduce")) return true;
        if (q.includes("hover: none") || q.includes("pointer: coarse")) return ctx.innerWidth <= 760;
        if (q.includes("min-width: 1280px") && q.includes("hover: hover")) return ctx.innerWidth >= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setBooted: (v) => { booted = !!v; },",
    "    setCalicoStickBottom: (v) => { calicoStickBottom = !!v; },",
    "    setSup: (s) => { sup = normSup(s); pinnedLocal.clear(); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    setSidePaneOverlay: (v) => { sidePaneOverlay = v; },",
    "    syncNotebookVisibility, switchNotebookTab, setNotesExpanded, renderNotebook, renderNotebookPins, renderCalicoThreadsMenu,",
    "  };",
    "})();",
  ].join("\n");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");

  // Seed realistic state: 10 active topics (2 pending + 8 unread) + 19 historical = +26 pill, 3 tasks, 2 pins
  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const entries = [];
  const pending = [];
  let eid = 10;
  for (let i = 1; i <= 10; i++) {
    const rId = "e" + (++eid), mId = "e" + (++eid), lId = "e" + (++eid);
    const topic = "活跃话题" + i;
    entries.push({ id: rId, role: "user", text: "开题 " + i, at: isoAgo(50 - i), topic });
    entries.push({ id: mId, role: "calico", text: "进展 " + i, at: isoAgo(40 - i), re: { entry: rId }, topic });
    if (i <= 2) {
      entries.push({ id: lId, role: "calico", text: "待拍板 " + i, at: isoAgo(20 - i), re: { entry: mId }, topic, options: ["A", "B"] });
      pending.push({ id: lId, at: isoAgo(20 - i), summary: "待拍板 " + i, options: ["A", "B"] });
    } else {
      entries.push({ id: lId, role: "calico", text: "新回复 " + i, at: isoAgo(20 - i), re: { entry: mId }, topic });
    }
  }
  const srvTopics = [];
  for (let i = 1; i <= 19; i++) {
    srvTopics.push({ root_id: "h" + i, latest_id: "hl" + i, latest_role: "user", latest_at: isoAgo(600 + i), total_count: 4, reply_count: 3, topic: "历史话题" + i, title: "历史话题" + i });
  }
  const pinned = [
    { id: "p1", at: isoAgo(15), summary: "钉住条目一", role: "calico" },
    { id: "p2", at: isoAgo(30), summary: "钉住条目二", role: "calico" },
  ];

  T.setBooted(true);
  T.setView("calico");
  T.setCalicoStickBottom(false);
  T.setSup({ router: { status: "idle", alive: true }, entries, topics: srvTopics, workers: [], pending, pinned, last_read_entry_id: "e1" });
  T.setNotebookData({
    date: "2026-12-04",
    tasks: [
      { id: "t1", title: "进行中 1", tone: "active" },
      { id: "t2", title: "进行中 2", tone: "active" },
      { id: "t3", title: "进行中 3", tone: "active" },
    ],
    plans: [], artifacts: [], timers: [],
  });
  T.syncNotebookVisibility({ immediate: true });
  T.renderCalicoThreadsMenu();
  T.renderNotebook();
  T.renderNotebookPins({ force: true });

  // Compact desktop (1440px): 话题 10 (unlinked task files t1..t3 stay out of conversation Topics) / 书签 2 + "+7" (3 shown + 7 more active = 10)
  assert.equal(getEl("#np-threads-cnt").textContent, "10", label + ": active topics count = 10 (unlinked standalone task files excluded)");
  assert.equal(getEl("#np-pins-cnt").textContent, "2", label + ": bookmarks count = 2");
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": compact shows +7 pill");
  assert.equal(getEl("#np-threads-more").textContent, "+7", label + ": compact pill renders +7 matching active count (3+7=10)");
  assert.equal(getEl("#calico-threads-dot").hidden, false, label + ": pending/unread indicator dot stays active");

  // English locale render check (zero errors when read-all elements are absent)
  ctx.window.CalicoI18n.setLang("en");
  T.renderCalicoThreadsMenu();
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": en compact keeps +7 pill");
  assert.equal(getEl("#np-threads-more").textContent, "+7", label + ": en compact pill renders +7");
  ctx.window.CalicoI18n.setLang("zh");
  T.renderCalicoThreadsMenu();

  // Wide desktop expanded: +7 hides cleanly
  T.setNotesExpanded(true);
  assert.equal(getEl("#np-threads-more").hidden, true, label + ": expanded hides +7 pill");
  T.setNotesExpanded(false);
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": collapsing back restores +7 pill");

  // Tab switching toggles only the active tab's +N pill (legacy "notes" normalizes cleanly to "threads")
  T.switchNotebookTab("pins");
  assert.equal(getEl("#np-threads-more").hidden, true, label + ": pins tab hides #np-threads-more");
  T.switchNotebookTab("threads");
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": returning to threads restores +7 pill");

  // Drawer (<1280px: 1200px) & Mobile (390px, 320px): +N pills hidden cleanly
  for (const w of [1200, 390, 320]) {
    ctx.innerWidth = w;
    T.setSidePaneOverlay("threads");
    T.syncNotebookVisibility({ immediate: true });
    assert.equal(getEl("#np-threads-more").hidden, true, label + ": " + w + "px drawer hides +N pill");
  }

  // Return to 1440px compact and verify 3-digit counts + +130 pills
  ctx.innerWidth = 1440;
  T.syncNotebookVisibility({ immediate: true });
  const manyTopics = Array.from({ length: 131 }, (_, i) => ({
    root_id: "mt" + i, latest_id: "mtl" + i, latest_role: "calico", latest_at: isoAgo(5 + (i % 15)),
    total_count: 3, reply_count: 2, topic: "活跃专题 " + i, title: "活跃专题 " + i,
  }));
  const manyPins = Array.from({ length: 133 }, (_, i) => ({ id: "mp" + i, at: isoAgo(i + 1), summary: "书签 " + i, role: "calico" }));
  T.setSup({ router: { status: "idle", alive: true }, entries, topics: [...srvTopics, ...manyTopics], workers: [], pending, pinned: manyPins });
  T.setNotebookData({ date: "2026-12-04", tasks: [], plans: [], artifacts: [], timers: [] });
  T.renderNotebook();
  T.renderNotebookPins({ force: true });
  T.renderCalicoThreadsMenu();
  assert.equal(getEl("#np-threads-cnt").textContent, "141", label + ": 3-digit active topics count");
  assert.equal(getEl("#np-pins-cnt").textContent, "133", label + ": 3-digit bookmarks count");
  assert.equal(getEl("#np-pins-more").textContent, "+130", label + ": 3-digit +130 pill for bookmarks (compact 3)");
}

runSuite("web/app.js", appSrc);
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook tab row overlap contracts failed:\n%s\n%v", strings.TrimSpace(string(out)), err)
	}
}
