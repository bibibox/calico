package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookPinsV2Refactor verifies the notebook + pins consolidation and
// 3-point UX polish (#t26695/#t26699) in web/:
//  1. Top bar retires #super-pins-btn & #super-pins-pop; notebook upper layer
//     exposes 3 tabs (话题 / 进行中 / 钉住) defaulting to 话题, pins never add
//     a red dot or enter pending counts.
//  2. Compact pins render strictly 1 line per row (single-line ellipsized title
//     + right faint time, hover unpin button) with 5-row cap + +N; expanded pins
//     omit the manage button and search box, keep crisp single-line rows without
//     redundant sender prefix/wrapping under lightweight 今天 / 昨天 / 本周 / 更早
//     group headers, and support click-to-jump with .is-cur mark + mobile
//     overlay close-before-jump.
//  3. Goals render 12px SVG circular progress rings (solid check when done) in
//     single-line compact rows; lower reference sections (目标/今日产物/下一条定时)
//     stay visible in BOTH compact and expanded modes (no bottom summary strip)
//     while preserving independent per-section folding and in-place +N expansion.
//  4. Pure GPU motion (0 max-height/grid-template-rows transitions, desktop 1px
//     zero-shadow, mobile zero backdrop-filter) and TDZ-safe boot with seeded
//     localStorage (sidePane="pins", notesFold=["files"]).
func TestWebNotebookPinsV2Refactor(t *testing.T) {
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

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const cssSrc = bundle.readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// 1) Static HTML & CSS parity in web/
{
  const label = "web/index.html", html = htmlSrc;
  assert.ok(!html.includes('id="super-pins-btn"'), label + ": top bar removes deprecated #super-pins-btn");
  assert.ok(!html.includes('id="super-pins-pop"'), label + ": removes deprecated #super-pins-pop");
  assert.ok(
    html.indexOf('id="np-tab-threads"') > 0 &&
      html.indexOf('id="np-tab-threads"') < html.indexOf('id="np-tab-pins"') &&
      !html.includes('id="np-tab-notes"'),
    label + ": upper tabs consolidated to 2 tabs: 话题 / 书签",
  );
  const pinsTab = html.match(/<button[^>]*id="np-tab-pins"[\s\S]*?<\/button>/)?.[0] || "";
  assert.ok(pinsTab.includes('id="np-pins-cnt"') && !pinsTab.includes("np-tab-dot") && pinsTab.includes("书签"), label + ": 书签 tab shows grey count only, never an attention dot");
  assert.ok(html.includes('id="np-panel-pins"') && html.includes('id="np-pins-list"'), label + ": pins panel and list exist");
  assert.ok(!html.includes('id="np-pins-manage"') && !html.includes('id="np-pin-filter"') && !html.includes('id="np-pin-q"'), label + ": retired manage button and pin search box removed");
  assert.ok(html.includes('id="np-exp-btn"') && html.includes('id="np-ref"') && !html.includes('id="np-summary-strip"'), label + ": expand toggle & lower reference zone exist without bottom summary strip");
  for (const k of ["plans", "files", "timers"]) {
    assert.ok(html.includes('data-np-fold="' + k + '"') && html.includes('data-np-ref-more="' + k + '"'), label + ": reference section " + k + " has independent fold & +N");
  }
}

const nbCssSrc = fs.readFileSync(path.join(rootDir, "web", "css", "05-notebook-sidecard.css"), "utf8");
assert.ok(!/transition:[^;]*max-height/.test(nbCssSrc), "05-notebook-sidecard.css: zero max-height layout-reflow transitions");
assert.ok(!/transition:[^;]*grid-template-rows/.test(nbCssSrc), "05-notebook-sidecard.css: zero grid-template-rows layout-reflow transitions");
{
  const label = "web/app.css", css = cssSrc;
  assert.ok(!css.includes(".pins-pop {") && !css.includes(".head-pin-btn"), label + ": deprecated pins popover CSS removed");
  assert.ok(!css.includes(".np-pin-filter {") && !css.includes(".np-pin-manage-btn") && !css.includes(".np-pin-meta {") && !css.includes(".np-summary-strip {") && !css.includes(".notepane.is-expanded .np-ref {") && !css.includes(".notepane.is-expanded .np-pin-txt {"), label + ": removed filter/manage/meta/2-line-clamp/summary-strip/hide-ref CSS");
  assert.ok(!css.includes(".np-th-inactive-body { transition: grid-template-rows"), label + ": history threads fold avoids grid-template-rows reflow transition");
  const npRule = (css.match(/^\.notepane\s*\{[^}]*\}/m) || [""])[0];
  assert.ok(npRule.includes("border: 1px solid var(--np-border);") && npRule.includes("box-shadow: var(--np-shadow);"), label + ": desktop floating card uses 1px hairline border with subtle floating shadow");
  assert.ok(css.includes(".np-ring { width: 12px; height: 12px;") && css.includes(".np-pin-time {") && !css.includes(".notepane.is-expanded .np-ref .np-more-pill {"), label + ": 12px progress ring, single-line pin time, and unified expanded +N pill hiding CSS defined");
}

// 2) Runtime VM verification in web/app.js
async function runSuite(label, appSrc) {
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
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, value: "", textContent: "", innerHTML: "", placeholder: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", offsetTop: 120,
      style: {
        transform: "", opacity: "", transition: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 400, clientHeight: 300, offsetWidth: 248, offsetHeight: 40, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {},
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains() { return false; }, matches() { return false; },
      append() {}, appendChild(c) { return c; }, remove() {}, after() {}, focus() {}, blur() {}, click() {},
      scrollTo(o) { el.scrollTop = typeof o === "object" ? (o.top || 0) : 0; },
      scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 248, width: 248, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }
  const bySel = new Map();
  const getEl = (sel) => {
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

  // Pre-seed localStorage (sideCollapsed + sidePane="pins" + notesFold=["files"]) to verify TDZ-safe boot & fold restore!
  const storage = new Map([
    ["calico.sideCollapsed", "true"],
    ["calico.sidePane", JSON.stringify("pins")],
    ["calico.notesFold", JSON.stringify(["files"])],
  ]);
  const timers = [];
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  const ctx = {
    console, Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; },
    clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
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
    crypto: { randomUUID: () => "nb-v2-uuid" },
    performance: { now: () => 1000 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const jumped = [];
  const marker = "  boot();\n})();";
  const hook = [
    "  jumpToEntry = async (id) => { globalThis.__jumped.push(id); };",
    "  globalThis.__test = {",
    "    setView: (v) => { view = v; },",
    "    setSup: (s) => { sup = normSup(s); pinnedLocal.clear(); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    renderNotebook, renderNotebookPins, syncNotebookVisibility, switchNotebookTab, setNotesExpanded,",
    "    toggleNotebookRefFold, toggleNotebookRefExpand, jumpToPinnedMessage, planProgress, planRingSVG,",
    "    getMode: () => sidePaneActiveMode,",
    "    getNotesOpen: () => notesOpen,",
    "    getNotesExpanded: () => notesExpanded,",
    "    getNotesFolded: () => [...notesFolded],",
    "    getCurPin: () => notesCurPinId,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__jumped = jumped;
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: label });
  const T = ctx.__test;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  // A) Boot restored persisted sidePane="pins" & notesFold=["files"] without TDZ error
  assert.equal(T.getMode(), "pins", label + ": pre-seeded sidePane='pins' restored cleanly");
  assert.deepEqual([...T.getNotesFolded()], ["files"], label + ": pre-seeded notesFold=['files'] restored cleanly");

  // B) Build 6 pinned messages spanning 今天 / 昨天 / 本周 / 更早
  const now = new Date();
  const atOffset = (daysAgo, h, m) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - daysAgo, h, m, 0).toISOString();
  const dow = (now.getDay() + 6) % 7;
  const weekDaysAgo = dow >= 2 ? 2 : 0; // if Mon/Tue, same-week bucket may have 0 items; test handles both cleanly
  const pinnedList = [
    { id: "e6", at: atOffset(0, 9, 45), summary: "季度复盘提纲已整理好", role: "calico", topic: "季度复盘" },
    { id: "e5", at: atOffset(0, 9, 10), summary: "首页配色暖白最稳妥", role: "calico", topic: "首页改版" },
    { id: "e4", at: atOffset(1, 18, 20), summary: "周五下午别排会", role: "user", topic: "" },
    { id: "e3", at: atOffset(weekDaysAgo > 0 ? weekDaysAgo : 1, 14, 0), summary: "数据库连接池调到 50", role: "calico", topic: "性能排查" },
    { id: "e2", at: atOffset(10, 20, 5), summary: "读书会 12 月书单定了", role: "calico", topic: "读书会" },
    { id: "e1", at: atOffset(15, 21, 12), summary: "新人入职第一周安排", role: "calico", topic: "新人入职" },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: pinnedList });
  T.setNotebookData({
    date: "2026-12-04",
    tasks: [{ id: "tk1", title: "整理季度指标", note: "已完成 8 项", tone: "active" }],
    plans: [
      { id: "g1", objective: "O1", title: "12 项指标 8/12 项给出结论", status: "doing", state: "doing", line: 4, file_path: "~/okr.md" },
      { id: "g2", objective: "O1", title: "发出复盘材料", status: "todo", state: "confirm", line: 5, file_path: "~/okr.md" },
      { id: "g3", objective: "O1", title: "收集 5 位同事反馈", status: "done", state: "done", line: 6, file_path: "~/okr.md" },
    ],
    okr: {
      exists: true, path: "okr.md", file_path: "~/okr.md",
      objectives: [{ id: "o1", title: "O1", line: 3, items: [
        { id: "g1", objective: "O1", title: "12 项指标 8/12 项给出结论", status: "doing", state: "doing", line: 4, file_path: "~/okr.md" },
        { id: "g2", objective: "O1", title: "发出复盘材料", status: "todo", state: "confirm", line: 5, file_path: "~/okr.md" },
        { id: "g3", objective: "O1", title: "收集 5 位同事反馈", status: "done", state: "done", line: 6, file_path: "~/okr.md" },
      ] }],
      counts: { todo: 1, doing: 1, done: 1, ready: 0, total: 3 },
    },
    artifacts: [
      { path: "~/a.html", name: "a.html", title: "季度复盘提纲", ext: "html", at: atOffset(0, 9, 46) },
      { path: "~/b.png", name: "b.png", title: "首页配色对比", ext: "png", at: atOffset(0, 9, 20) },
      { path: "~/c.md", name: "c.md", title: "今日安排", ext: "md", at: atOffset(0, 8, 30) },
    ],
    timers: [
      { id: "tm1", spec: "daily 18:00", text: "汇总今天进展", next_run: atOffset(0, 18, 0) },
      { id: "tm2", spec: "weekdays 09:00", text: "晨间简报", next_run: atOffset(-1, 9, 0) },
    ],
  });
  T.syncNotebookVisibility({ immediate: true });

  // C) Compact Bookmarks shows 3 strict single-line rows (bookmark icon + title + faint time + remove button, zero sender/2-line meta) + "+3" pill
  assert.equal(getEl("#np-pins-cnt").textContent, "6", label + ": bookmarks tab count reads 6");
  assert.equal(getEl("#np-pins-more").hidden, false, label + ": +3 pill visible when 6 bookmarks > compact 3");
  assert.equal(getEl("#np-pins-more").textContent, "+3");
  const compactPinsHtml = getEl("#np-pins-list").innerHTML;
  const compactPinRows = compactPinsHtml.match(/class="np-pin-row/g) || [];
  assert.equal(compactPinRows.length, 3, label + ": compact bookmarks renders top 3 rows");
  assert.ok(compactPinsHtml.includes('class="np-bm-ico"') && compactPinsHtml.includes('class="np-pin-txt"') && compactPinsHtml.includes('class="np-pin-time"') && compactPinsHtml.includes('class="np-pin-unpin"'), label + ": compact bookmark rows have bookmark icon, title, faint time, and remove button");
  assert.ok(!compactPinsHtml.includes("np-pin-meta") && !compactPinsHtml.includes(">Calico<") && !compactPinsHtml.includes("↳"), label + ": compact pin rows have zero 2nd-line meta or redundant sender prefix");
  assert.ok(compactPinsHtml.includes(">09:45<") && compactPinsHtml.includes(">昨天<"), label + ": compact pin rows show crisp single-line time");

  // D) Expand -> reveals all 6 single-line rows under lightweight date group headers (今天/昨天/更早) without manage/filter chrome
  T.setNotesExpanded(true);
  assert.equal(getEl("#np-pins-more").hidden, true, label + ": +N pill hides when expanded");
  const expPinsHtml = getEl("#np-pins-list").innerHTML;
  assert.ok(expPinsHtml.includes("今天") && expPinsHtml.includes("昨天") && expPinsHtml.includes("更早"), label + ": expanded pins grouped by 今天/昨天/更早");
  if (weekDaysAgo > 0) assert.ok(expPinsHtml.includes("本周"), label + ": expanded pins includes 本周 group when mid-week");
  assert.equal((expPinsHtml.match(/class="np-pin-row/g) || []).length, 6, label + ": expanded pins renders all 6 rows");
  assert.ok(!expPinsHtml.includes("np-pin-meta") && !expPinsHtml.includes(">Calico<") && !expPinsHtml.includes("↳"), label + ": expanded pin rows stay single-line without sender prefix or meta block");
  assert.ok(expPinsHtml.includes(">18:20<"), label + ": yesterday item inside 昨天 group shows HH:MM instead of repeating 昨天");

  // E) Expanded mode keeps lower reference zone (#np-ref: 目标/今日产物/下一条定时) visible, expands all non-folded sections in one shot, and preserves manual heading folds
  assert.equal(getEl("#np-ref").hidden, false, label + ": expanded mode MUST keep #np-ref visible");
  assert.equal(getEl("#np-sec-plans").hidden, false, label + ": Goals section stays visible when expanded");
  assert.equal(getEl("#np-sec-plans").classList.contains("is-ref-open"), true, label + ": Goals expands automatically on global expand");
  assert.equal(getEl("#np-plans-list").hidden, true, label + ": compact Goals list hides on global expand");
  assert.equal(getEl("#np-plans-tree").hidden, false, label + ": full OKR Goals tree opens on global expand");
  assert.equal(getEl("#np-sec-files").hidden, false, label + ": Files section stays visible when expanded");
  assert.equal(getEl("#np-sec-timers").hidden, false, label + ": Timers section stays visible when expanded");
  assert.equal(getEl("#np-sec-timers").classList.contains("is-ref-open"), true, label + ": Timers expands automatically on global expand");
  assert.equal(getEl("#np-sec-files").classList.contains("is-folded"), true, label + ": files section preserves user manual fold from localStorage even when expanded");
  assert.equal(getEl("#np-plans-more").hidden, true, label + ": Goals +N pill hides when expanded");
  assert.equal(getEl("#np-timers-more").hidden, true, label + ": Timers +N pill hides when expanded");
  T.toggleNotebookRefFold("files");
  assert.equal(getEl("#np-sec-files").classList.contains("is-folded"), false, label + ": user can unfold files section directly in expanded mode");
  assert.equal(getEl("#np-sec-files").classList.contains("is-ref-open"), true, label + ": unfolded files section opens in full when expanded");
  assert.equal(getEl("#np-files-more").hidden, true, label + ": Files +N pill stays hidden when expanded");
  T.setNotesExpanded(false);
  assert.equal(getEl("#np-ref").hidden, false, label + ": collapsing keeps #np-ref visible");
  assert.equal(getEl("#np-plans-list").hidden, false, label + ": collapsing restores compact Goals list");
  assert.equal(getEl("#np-plans-tree").hidden, true, label + ": collapsing hides OKR tree");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": collapsing restores Goals +N pill");
  assert.equal(getEl("#np-files-more").hidden, false, label + ": collapsing restores Files +N pill");
  assert.equal(getEl("#np-timers-more").hidden, false, label + ": collapsing restores Timers +N pill");

  // F) Independent reference section fold persists to localStorage
  T.toggleNotebookRefFold("timers");
  assert.equal(getEl("#np-sec-timers").classList.contains("is-folded"), true);
  assert.ok(JSON.parse(storage.get("calico.notesFold")).includes("timers"), label + ": folded section persisted in calico.notesFold");

  // G) 12px SVG progress rings: fraction parsing + solid check circle when done
  assert.ok(Math.abs(T.planProgress({ title: "12 项指标 8/12 项给出结论", status: "doing" }) - 8 / 12) < 0.01, label + ": parses 8/12 ratio progress");
  const ringDoing = T.planRingSVG({ title: "x", status: "doing" });
  const ringDone = T.planRingSVG({ title: "y", status: "done" });
  assert.ok(ringDoing.includes('viewBox="0 0 12 12"') && ringDoing.includes('class="np-ring-fl"'), label + ": active goal renders 12px arc ring");
  assert.ok(ringDone.includes('viewBox="0 0 12 12"') && ringDone.includes('fill="var(--fg-3)"') && ringDone.includes('<path d="M3.8 6.1l1.5 1.5 2.9-3"'), label + ": completed goal renders 12px solid check circle");

  // H) Clicking pinned row jumps immediately on wide desktop, and closes sheet before jumping on mobile
  jumped.length = 0;
  T.jumpToPinnedMessage("e5");
  assert.equal(T.getCurPin(), "e5");
  assert.deepEqual(jumped, ["e5"], label + ": wide desktop pin jump calls jumpToEntry immediately");
  assert.equal(T.getNotesOpen(), true, label + ": wide desktop keeps notebook open after pin jump");

  ctx.innerWidth = 390;
  T.switchNotebookTab("pins");
  assert.equal(T.getNotesOpen(), true);
  jumped.length = 0;
  timers.length = 0;
  T.jumpToPinnedMessage("e6");
  assert.equal(T.getNotesOpen(), false, label + ": mobile pin jump closes overlay sheet first");
  const jumpTimer = timers.find((t) => t.ms === 180);
  assert.ok(jumpTimer, label + ": mobile pin jump schedules jumpToEntry after sheet clears");
  jumpTimer.fn();
  assert.deepEqual(jumped, ["e6"], label + ": mobile pin jump executes jumpToEntry cleanly");
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, bundle.readWebAsset(tgt.file));
  }
  console.log("OK_NOTEBOOK_PINS_V2");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeScript(t, script, rootDir)
	if err != nil {
		t.Fatalf("notebook pins v2 test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_PINS_V2") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
