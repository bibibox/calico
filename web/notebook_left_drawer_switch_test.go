package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookLeftDrawerSwitchContracts verifies default-right Notebook
// preservation (zero auto-collapse when no right drawer is open), dynamic
// left-slot shift & mutual exclusion when a right drawer opens on wide desktop
// (54px rail + 256px left Notebook <-> 300px sidebar, never 4 cols), automatic
// return to right slot + sidebar restore on drawer close, and the Topic Drawer
// header dropdown switcher across both web/ and docs/demo/.
func TestWebNotebookLeftDrawerSwitchContracts(t *testing.T) {
	t.Parallel()

	// 4. Runtime VM suite (in-place topic filter keeps Notebook on right; right drawer shifts Notebook left)
	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, []byte(inlinedAppJS(t)), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const subBySel = new Map();
  const styleProps = new Map();
  let popOpen = false;
  const el = {
    id, tagName: tag, hidden: false, _className: "", _html: "", textContent: "", value: "",
    placeholder: "", checked: false, disabled: false, open: false, inert: false, tabIndex: 0,
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, clientWidth: 640, offsetWidth: 640, offsetHeight: 48,
    isConnected: true, dataset: {}, attrs: {}, children: [],
    style: {
      setProperty(k, v) { styleProps.set(k, String(v)); },
      removeProperty(k) { styleProps.delete(k); },
      getPropertyValue(k) { return styleProps.get(k) || ""; },
      _map: styleProps,
    },
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === "class") this.classList._setFromString(v);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        this.dataset[dk] = String(v);
      }
    },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    hasAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k); },
    removeAttribute(k) { delete this.attrs[k]; },
    addEventListener(t, fn) {
      if (!listeners.has(t)) listeners.set(t, []);
      listeners.get(t).push(fn);
    },
    removeEventListener(t, fn) {
      const l = listeners.get(t);
      if (!l) return;
      const i = l.indexOf(fn);
      if (i >= 0) l.splice(i, 1);
    },
    dispatchEvent(ev) {
      const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, target: this, currentTarget: this, ...ev };
      for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
      return e;
    },
    showPopover() {
      if (popOpen) return;
      popOpen = true;
      this.dispatchEvent({ type: "toggle", newState: "open", oldState: "closed" });
    },
    hidePopover() {
      if (!popOpen) return;
      popOpen = false;
      this.dispatchEvent({ type: "toggle", newState: "closed", oldState: "open" });
    },
    matches(sel) {
      if (sel === ":popover-open") return popOpen;
      if (sel === ".is-open") return this.classList.contains("is-open");
      return false;
    },
    append(...cs) { for (const c of cs) this.appendChild(c); },
    prepend() {},
    appendChild(c) { if (c && typeof c === "object") { c.parentNode = this; this.children.push(c); } return c; },
    removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); if (c) c.parentNode = null; return c; },
    insertBefore(c, ref) {
      if (!c || typeof c !== "object") return c;
      c.parentNode = this;
      const idx = ref ? this.children.indexOf(ref) : -1;
      if (idx >= 0) this.children.splice(idx, 0, c);
      else this.children.push(c);
      return c;
    },
    remove() { this.parentNode?.removeChild?.(this); },
    replaceWith() {}, replaceChildren() { this.children = []; },
    focus() { doc.activeElement = this; }, blur() {}, select() {}, scrollTo() {}, scrollIntoView() {},
    querySelector(sel) {
      if (sel && sel.startsWith("#")) return getEl(sel.slice(1));
      if (sel && sel.includes('[aria-selected="true"]')) {
        return this._qsaOpts?.find((o) => o.getAttribute("aria-selected") === "true") || null;
      }
      if (sel === ".td-topic-item") return this._qsaOpts?.[0] || null;
      if (!subBySel.has(sel)) subBySel.set(sel, makeEl("", "DIV"));
      return subBySel.get(sel);
    },
    querySelectorAll(sel) {
      if (sel === ".td-topic-item") return this._qsaOpts || [];
      return [];
    },
    closest(sel) {
      let cur = this;
      while (cur) {
        if (sel && sel.split(",").some((part) => {
          const s = part.trim();
          if (s.startsWith("#")) return cur.id === s.slice(1);
          if (s.startsWith(".")) return cur.classList?.contains?.(s.slice(1));
          if (s === "[data-th-pick]") return cur.hasAttribute?.("data-th-pick");
          return false;
        })) return cur;
        cur = cur.parentNode;
      }
      return null;
    },
    contains(node) {
      let cur = node;
      while (cur) { if (cur === this) return true; cur = cur.parentNode; }
      return false;
    },
    getBoundingClientRect() { return { top: 12, bottom: 44, left: 1380, right: 1620, width: 240, height: 32 }; },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get innerHTML() { return this._html; },
    set innerHTML(v) {
      this._html = String(v || "");
      if (this.id === "td-topic-switch-list") {
        const opts = [];
        const re = /<button([^>]*)class="td-topic-item[^"]*"([^>]*)>([\s\S]*?)<\/button>/g;
        let m;
        while ((m = re.exec(this._html))) {
          const attrsStr = (m[1] || "") + " " + (m[2] || "");
          const opt = makeEl("", "BUTTON");
          opt.classList.add("td-topic-item");
          opt.parentNode = this;
          const attrRe = /([a-zA-Z0-9_-]+)="([^"]*)"/g;
          let am;
          while ((am = attrRe.exec(attrsStr))) opt.setAttribute(am[1], am[2]);
          opt.textContent = m[3].replace(/<[^>]+>/g, " ").trim();
          opts.push(opt);
        }
        this._qsaOpts = opts;
      }
    },
    get parentElement() { return this.parentNode; },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    get lastChild() { return this.children[this.children.length - 1] || null; },
  };
  Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + el.tagName + (el.id ? "#" + el.id : "") + ">", enumerable: false });
  el.classList = makeClassList(el);
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
};

// Pre-wire key elements
const tdDrawer = getEl("thread-drawer", "ASIDE");
tdDrawer.hidden = true;
const wdDrawer = getEl("worker-drawer", "ASIDE");
wdDrawer.hidden = true;
const fvPane = getEl("file-view", "ASIDE");
fvPane.hidden = true;
const tdRenameForm = getEl("td-rename-form", "FORM");
tdRenameForm.hidden = true;
const tdTopicBtn = getEl("td-topic-switch-btn", "BUTTON");
const tdTopicPop = getEl("td-topic-switch-pop", "DIV");
const tdTopicList = getEl("td-topic-switch-list", "DIV");
tdTopicPop.appendChild(tdTopicList);
const superScroller = makeEl("super-scroller", "DIV");
superScroller.appendChild(getEl("super-thread", "DIV"));
const sideEl = makeEl("side-nav", "ASIDE");
sideEl.classList.add("side");
const sideFullEl = makeEl("side-full", "DIV");
sideFullEl.classList.add("side-full");
const sideRailEl = makeEl("side-rail", "DIV");
sideRailEl.classList.add("side-rail");
sideEl.appendChild(sideFullEl);
sideEl.appendChild(sideRailEl);
const origSideQS = sideEl.querySelector.bind(sideEl);
sideEl.querySelector = (sel) => {
  if (sel === ".side-full") return sideFullEl;
  if (sel === ".side-rail") return sideRailEl;
  return origSideQS(sel);
};
const calicoHeadTitle = makeEl("calico-head-title", "DIV");
const calicoHeadActs = makeEl("calico-head-acts", "DIV");

const store = new Map();
const docListeners = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  activeElement: null,
  hidden: false,
  visibilityState: "visible",
  title: "Calico",
  hasFocus: () => true,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (!sel || sel === "dialog[open]") return null;
    if (sel === ".side") return sideEl;
    if (sel === ".side .side-full") return sideFullEl;
    if (sel === "#v-calico .d-head .d-title") return calicoHeadTitle;
    if (sel === "#v-calico .d-head-acts") return calicoHeadActs;
    if (sel === "#v-calico .viewer.chatbg") return superScroller;
    if (sel.startsWith("#")) return getEl(sel.slice(1));
    return null;
  },
  querySelectorAll: () => [],
  addEventListener(t, fn) {
    if (!docListeners.has(t)) docListeners.set(t, []);
    docListeners.get(t).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
    for (const fn of [...(docListeners.get(e.type) || [])]) fn(e);
    return e;
  },
  createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
  createDocumentFragment: () => makeEl("", "#FRAG"),
};

let mockNow = 1000;
let asyncMotion = false;
let reducedMotionMock = false;
let nextTimerId = 1;
const timers = new Map();
let nextRafId = 1;
const rafQueue = new Map();
function advanceClock(ms) {
  const target = mockNow + ms;
  while (mockNow < target) {
    const step = Math.min(16, target - mockNow);
    mockNow += step;
    for (const [id, fn] of [...rafQueue.entries()]) {
      rafQueue.delete(id);
      fn(mockNow);
    }
    for (const [id, t] of [...timers.entries()]) {
      if (t.at <= mockNow) {
        timers.delete(id);
        t.fn();
      }
    }
  }
}
const win = {
  document: doc,
  location: { hash: "#/calico", href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  navigator: { userAgent: "node", language: "zh-CN", languages: ["zh-CN"] },
  localStorage: {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: (k) => { store.delete(k); },
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({ matches: reducedMotionMock && String(q).includes("prefers-reduced-motion: reduce"), addEventListener() {}, removeEventListener() {} }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  setTimeout: (fn, delay = 0) => {
    const id = nextTimerId++;
    if (asyncMotion) timers.set(id, { at: mockNow + Math.max(0, Number(delay) || 0), fn });
    return id;
  },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {},
  queueMicrotask,
  requestAnimationFrame: (fn) => {
    const id = nextRafId++;
    if (asyncMotion) { rafQueue.set(id, fn); return id; }
    fn(mockNow);
    return id;
  },
  cancelAnimationFrame: (id) => { rafQueue.delete(id); },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: class {},
  EventSource: class { close() {} addEventListener() {} },
  AbortController,
  CSS: { escape: (s) => String(s), supports: () => true },
  performance: { now: () => mockNow },
  innerWidth: 1920,
  innerHeight: 1080,
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
};
win.window = win;
win.globalThis = win;
win.self = win;

const ctx = vm.createContext(win);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__N = {",
  "    setView: (v) => { view = v; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setSideCollapsed: (c, opts) => setSideCollapsed(c, opts),",
  "    setSidePanePref: (p) => { sidePanePref = p; },",
  "    getSidePanePref: () => sidePanePref,",
  "    getDrawerLeftSlot: () => drawerLeftSlot,",
  "    setDrawerLeftSlot: (v) => setDrawerLeftSlot(v),",
  "    syncNotebookVisibility: (opts) => syncNotebookVisibility(opts),",
  "    renderCalicoThreadsMenu: () => renderCalicoThreadsMenu(),",
  "    openThreadDrawer: (r, a, f, o) => openThreadDrawer(r, a, f, o),",
  "    closeThreadDrawer: (o) => closeThreadDrawer(o),",
  "    showFilePane: (o) => showFilePane(o),",
  "    closeFilePane: (o) => closeFilePane(o),",
  "    openWorkerDrawer: (o) => openWorkerDrawer(o),",
  "    closeWorkerDrawer: (o) => closeWorkerDrawer(o),",
  "    setFileWide: (w) => setUnifiedDrawerWide(w),",
  "    getNotesOpen: () => notesOpen,",
  "    getSideCollapsed: () => sideCollapsed,",
  "    getSidebarAutoCollapsedByNotes: () => sidebarAutoCollapsedByNotes,",
  "    getActiveThreadRoot: () => activeThreadRoot,",
  "    isLayoutGliding: () => isLayoutGliding(),",
  "    computeLeftNotesGutter: (w, c) => computeLeftNotesGutter(w, c),",
  "    leftNotesDockFootprint: (w, c) => leftNotesDockFootprint(w, c),",
  "    threadMetrics: (m, c, g, p) => threadMetrics(m, c, g, p),",
  "    NOTES_GUTTER_MIN,",
  "  };",
  "})();",
].join("\n");
assert.ok(appSrc.includes(marker), "expected boot marker in web/app.js");
vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });

const N = ctx.__N;
ctx.window.CalicoI18n.setLang("zh");
N.setView("calico");

// Seed 15 active topics + 3 historical topics
const nowMs = Date.now();
const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
const entries = [];
const topics = [];
for (let i = 1; i <= 15; i++) {
  const rId = "e" + (i * 10);
  const mId = "e" + (i * 10 + 1);
  const lId = "e" + (i * 10 + 2);
  const name = i % 2 === 0 ? ("API Perf Sprint " + i) : ("小本本话题 " + i);
  entries.push(
    { id: rId, role: "user", text: "启动 " + name, at: isoAgo(i + 2), topic: name },
    { id: mId, role: "calico", text: "正在推进 " + name, at: isoAgo(i + 1), re: { entry: rId }, topic: name },
    { id: lId, role: "user", text: "确认继续 " + name, at: isoAgo(i), re: { entry: mId }, topic: name },
  );
  topics.push({ root_id: rId, latest_id: lId, latest_role: "user", latest_at: isoAgo(i), total_count: 3, reply_count: 2, topic: name, title: name, entry_ids: [rId, mId, lId] });
}
for (let j = 1; j <= 3; j++) {
  const rId = "h" + j;
  const lId = "hl" + j;
  topics.push({ root_id: rId, latest_id: lId, latest_role: "calico", latest_at: isoAgo(300 + j), total_count: 3, reply_count: 2, topic: "历史话题 " + j, title: "历史话题 " + j, entry_ids: [rId, lId] });
}
N.setSup({ router: { status: "idle", alive: true }, entries, topics, workers: [], pending: [] });
N.syncNotebookVisibility({ immediate: true });
N.renderCalicoThreadsMenu();

// 1) Original active-topic list layout restored (no .np-th-active-scroll; +N fold pill preserved)
assert.equal(getEl("np-threads-cnt").textContent, "15", "badge counts 15 active topics");
assert.equal(getEl("np-threads-more").hidden, false, "compact active topics keeps original +N fold pill");
assert.equal(getEl("np-threads-more").textContent, "+12", "compact +N pill matches 3 primary + 12 folded");
const listHtml = getEl("calico-threads-list").innerHTML;
assert.ok(!listHtml.includes("np-th-active-scroll"), "must not wrap active topics in removed height-capped .np-th-active-scroll");
assert.ok(listHtml.includes("np-fold-more") && listHtml.includes("小本本话题 15"), "overflow active topics live in original .np-fold-more");
assert.ok(listHtml.includes("np-th-inactive-fold") && listHtml.includes('<span class="np-sub">3</span>'), "3 historical topics render in original .np-th-inactive-fold");

// 2) All 4 core chains across BOTH 1920px and 1440px:
//    ① Default state (no right drawer): Notebook sits on RIGHT (!notes-left) & NEVER auto-collapses sidebar!
//    ② Open right drawer: Notebook moves LEFT (notes-left) & auto-collapses expanded sidebar to 54px rail (without persisting); closed Notebook stays closed without collapsing sidebar!
//    ③ Manual expand sidebar while right drawer open: left-slot mutual exclusion auto-closes Notebook; top-bar toggle reopens left Notebook & collapses sidebar; × closes Notebook & restores sidebar!
//    ④ Close right drawer: Notebook returns RIGHT (!notes-left) & auto-restores expanded sidebar (manually collapsed sidebar stays collapsed)!
for (const vw of [1920, 1440]) {
  win.innerWidth = vw;
  store.delete("calico.sideCollapsed");
  store.delete("calico.drawerLeftSlot");
  N.setDrawerLeftSlot("notes");
  N.closeThreadDrawer({ immediate: true });
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  N.setSidePanePref("threads");
  N.syncNotebookVisibility({ immediate: true });

  // Chain ①: Default state — Notebook on RIGHT, sidebar stays EXPANDED, toggling sidebar never closes right Notebook or mutates drawerLeftSlot
  assert.equal(N.getNotesOpen(), true, vw + "px default state opens Notebook");
  assert.equal(getEl("v-calico").classList.contains("has-notes"), true, vw + "px default #v-calico has .has-notes");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px default state keeps Notebook on RIGHT (!notes-left)");
  assert.equal(N.getSideCollapsed(), false, vw + "px default state NEVER auto-collapses left sidebar");
  assert.equal(getEl("app").classList.contains("side-collapsed"), false, vw + "px default #app does not have .side-collapsed");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px default state keeps sidebarAutoCollapsedByNotes=false");
  assert.equal(N.getDrawerLeftSlot(), "notes", vw + "px default drawerLeftSlot is notes");
  // Manually collapsing then expanding sidebar in default state keeps right-docked Notebook open & leaves drawerLeftSlot untouched
  N.setSideCollapsed(true, { immediate: true });
  assert.equal(N.getNotesOpen(), true, vw + "px collapsing sidebar in default state keeps right Notebook open");
  assert.equal(N.getDrawerLeftSlot(), "notes", vw + "px normal-state collapse must not mutate drawerLeftSlot");
  N.setSideCollapsed(false, { immediate: true });
  assert.equal(N.getNotesOpen(), true, vw + "px expanding sidebar in default state keeps right Notebook open");
  assert.equal(N.getDrawerLeftSlot(), "notes", vw + "px normal-state expand must not mutate drawerLeftSlot");
  store.delete("calico.sideCollapsed");

  // Chain ①b: Entering in-place topic filter (no right drawer) keeps Notebook steady on RIGHT (!notes-left, zero sidebar collapse)!
  N.openThreadDrawer("e10", "e11", "e11", { immediate: true });
  assert.equal(N.getActiveThreadRoot(), "e10", vw + "px entered in-place topic filter e10");
  assert.equal(N.getNotesOpen(), true, vw + "px Notebook stays open during in-place topic filter");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px in-place topic filter keeps Notebook on RIGHT (dx=0)");
  assert.equal(N.getSideCollapsed(), false, vw + "px in-place topic filter does NOT auto-collapse sidebar");
  assert.equal(getEl("app").classList.contains("has-drawer"), false, vw + "px in-place topic filter does NOT set has-drawer");

  // Chain ②: Open right File drawer while topic filter active -> Notebook moves LEFT + auto-collapses expanded sidebar (no persist)
  N.showFilePane({ immediate: true });
  assert.equal(N.getActiveThreadRoot(), "e10", vw + "px opening right drawer preserves active topic filter e10");
  assert.equal(N.getNotesOpen(), true, vw + "px Notebook stays open in 3-col coexistence");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, vw + "px opening right drawer moves Notebook to LEFT (.notes-left)");
  assert.equal(N.getSideCollapsed(), true, vw + "px opening right drawer auto-collapses expanded sidebar to 54px rail");
  assert.equal(getEl("app").classList.contains("side-collapsed"), true, vw + "px #app gains .side-collapsed");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true, vw + "px records sidebarAutoCollapsedByNotes=true");
  assert.equal(store.get("calico.sideCollapsed"), undefined, vw + "px must NOT overwrite persisted sideCollapsed preference");

  // Widening right drawer never hides Notebook (600px gate removed)
  N.setFileWide(true);
  assert.equal(N.getNotesOpen(), true, vw + "px widened drawer still keeps left Notebook open");
  N.setFileWide(false);

  // 1-step topic switch from left Notebook switches center topic filter while keeping right drawer & left Notebook open!
  const pick2 = makeEl("pick2", "BUTTON");
  pick2.setAttribute("data-th-pick", "e20");
  pick2.setAttribute("data-th-latest", "e21");
  pick2.setAttribute("data-th-focus", "e21");
  getEl("calico-threads-list").dispatchEvent({ type: "click", target: pick2 });
  assert.equal(N.getActiveThreadRoot(), "e20", vw + "px 1-step click in left Notebook switches center topic filter directly");
  assert.equal(N.getNotesOpen(), true, vw + "px left Notebook stays open after 1-step switch");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, vw + "px left Notebook stays in left slot after switch");

  // Chain ④a: Close right drawer -> Notebook returns RIGHT + auto-restores expanded sidebar (topic filter remains active)!
  N.closeFilePane({ immediate: true });
  assert.equal(N.getActiveThreadRoot(), "e20", vw + "px closing right drawer preserves center topic filter");
  assert.equal(N.getNotesOpen(), true, vw + "px Notebook remains open after closing drawer");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px closing drawer moves Notebook back to RIGHT (!notes-left)");
  assert.equal(N.getSideCollapsed(), false, vw + "px closing drawer auto-restores expanded sidebar");
  assert.equal(getEl("app").classList.contains("side-collapsed"), false);
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px closing drawer resets sidebarAutoCollapsedByNotes=false");
  N.closeThreadDrawer({ immediate: true });

  // Chain ④b: Manually collapsed sidebar is respected across drawer open & close!
  N.setSideCollapsed(true, { immediate: true });
  assert.equal(store.get("calico.sideCollapsed"), "true", vw + "px manual collapse persists");
  N.showFilePane({ immediate: true });
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true);
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px already-collapsed sidebar must NOT set auto flag");
  N.closeFilePane({ immediate: true });
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px Notebook returns RIGHT on close");
  assert.equal(N.getSideCollapsed(), true, vw + "px closing drawer keeps manually collapsed sidebar collapsed");

  // Chain ②b: When Notebook is already CLOSED (sidePanePref === "none"), opening right drawer does NOT open Notebook or collapse sidebar!
  store.delete("calico.sideCollapsed");
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  N.setSidePanePref("none");
  N.syncNotebookVisibility({ immediate: true });
  assert.equal(N.getNotesOpen(), false);
  N.showFilePane({ immediate: true });
  assert.equal(N.getNotesOpen(), false, vw + "px closed Notebook stays closed when right drawer opens");
  assert.equal(N.getSideCollapsed(), false, vw + "px opening right drawer with closed Notebook keeps sidebar expanded");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false);

  // Chain ③a: While drawer open & Notebook closed & sidebar expanded, clicking top-bar #open-notes-btn opens left Notebook & auto-collapses sidebar (keeping drawer open)
  getEl("open-notes-btn").dispatchEvent({ type: "click" });
  assert.equal(getEl("app").classList.contains("has-file"), true, vw + "px right drawer stays open when opening Notebook from top bar");
  assert.equal(N.getNotesOpen(), true, vw + "px Notebook opens on LEFT");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true);
  assert.equal(N.getSideCollapsed(), true, vw + "px opening left Notebook while drawer open auto-collapses sidebar");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true);

  // Chain ③b: Clicking #np-close while drawer open closes Notebook & auto-restores sidebar (keeping drawer open)
  getEl("np-close").dispatchEvent({ type: "click" });
  assert.equal(N.getNotesOpen(), false, vw + "px #np-close hides left Notebook");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px #np-close clears auto flag");
  assert.equal(N.getSideCollapsed(), false, vw + "px #np-close auto-restores expanded sidebar");
  assert.equal(getEl("app").classList.contains("has-file"), true, vw + "px right drawer stays open after #np-close");

  // Chain ③c: Re-open left Notebook, then manually expand sidebar -> hides left Notebook, persists drawerLeftSlot="sidebar", preserves sidePanePref!
  getEl("open-notes-btn").dispatchEvent({ type: "click" });
  assert.equal(N.getNotesOpen(), true);
  assert.equal(N.getSideCollapsed(), true);
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true);
  assert.equal(N.getDrawerLeftSlot(), "notes");
  N.setSideCollapsed(false, { immediate: true });
  assert.equal(N.getSideCollapsed(), false, vw + "px sidebar expands to 300px");
  assert.equal(N.getNotesOpen(), false, vw + "px manually expanding sidebar hides left Notebook (NEVER 4 columns!)");
  assert.equal(getEl("notes-pane").classList.contains("is-hidden"), true);
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px hiding left Notebook clears .notes-left");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px manual expand clears auto flag");
  assert.equal(N.getDrawerLeftSlot(), "sidebar", vw + "px manual expand during drawer persists drawerLeftSlot=sidebar");
  assert.equal(store.get("calico.drawerLeftSlot"), '"sidebar"', vw + "px localStorage persists calico.drawerLeftSlot=sidebar");
  assert.equal(N.getSidePanePref(), "threads", vw + "px manual expand during drawer MUST NOT corrupt normal sidePanePref");
  assert.equal(getEl("app").classList.contains("has-file"), true, vw + "px right drawer stays open");

  // Chain ③d (Req 1): Close & re-open right drawer -> Notebook returns RIGHT on close, then reopening obeys drawerLeftSlot="sidebar" (NO auto-collapse)!
  N.closeFilePane({ immediate: true });
  assert.equal(N.getNotesOpen(), true, vw + "px closing drawer restores right-docked Notebook because sidePanePref was preserved");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px restored Notebook sits on RIGHT");
  assert.equal(N.getSideCollapsed(), false, vw + "px sidebar remains expanded after closing drawer");
  N.showFilePane({ immediate: true });
  assert.equal(N.getSideCollapsed(), false, vw + "px reopening drawer respects drawerLeftSlot=sidebar and does NOT auto-collapse sidebar");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px reopening drawer with sidebar pref keeps auto-collapse flag false");
  assert.equal(N.getNotesOpen(), false, vw + "px reopening drawer with sidebar pref hides Notebook while drawer is open");
  assert.equal(N.getSidePanePref(), "threads", vw + "px sidePanePref still preserved across drawer reopen");

  // Chain ③e (Req 2): While drawer open & sidebar expanded & sidePanePref!=="none", manually collapsing sidebar immediately recalls left Notebook & switches drawerLeftSlot back to "notes"!
  N.setSideCollapsed(true, { immediate: true });
  assert.equal(N.getSideCollapsed(), true, vw + "px manual collapse collapses sidebar to 54px rail");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, vw + "px manual collapse does not set auto-collapse flag");
  assert.equal(N.getNotesOpen(), true, vw + "px manual sidebar collapse during drawer IMMEDIATELY recalls left Notebook");
  assert.equal(getEl("notes-pane").classList.contains("is-hidden"), false);
  assert.equal(getEl("v-calico").classList.contains("has-notes"), true);
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, vw + "px recalled Notebook docks in LEFT slot");
  assert.equal(N.getDrawerLeftSlot(), "notes", vw + "px manual collapse switches drawerLeftSlot back to notes");
  assert.equal(store.get("calico.drawerLeftSlot"), '"notes"', vw + "px localStorage persists calico.drawerLeftSlot=notes");
  // Closing drawer after manual collapse keeps sidebar collapsed & returns Notebook to RIGHT
  N.closeFilePane({ immediate: true });
  assert.equal(N.getNotesOpen(), true, vw + "px Notebook stays open on RIGHT after drawer close");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, vw + "px Notebook returns RIGHT after drawer close");
  assert.equal(N.getSideCollapsed(), true, vw + "px closing drawer respects manual sidebar collapse");
  // Re-expand sidebar in normal state, then reopen drawer -> drawerLeftSlot="notes" now auto-collapses sidebar again!
  N.setSideCollapsed(false, { immediate: true });
  N.showFilePane({ immediate: true });
  assert.equal(N.getNotesOpen(), true, vw + "px reopening drawer after pref reset to notes opens left Notebook");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true);
  assert.equal(N.getSideCollapsed(), true, vw + "px reopening drawer with notes pref auto-collapses expanded sidebar");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true);
  N.closeFilePane({ immediate: true });
  assert.equal(N.getSideCollapsed(), false, vw + "px closing drawer auto-restores auto-collapsed sidebar");

  // Chain ③f (Req 2 edge): When sidePanePref==="none", manual collapse during drawer MUST NOT recall closed Notebook
  N.setSidePanePref("none");
  N.syncNotebookVisibility({ immediate: true });
  N.showFilePane({ immediate: true });
  N.setSideCollapsed(true, { immediate: true });
  assert.equal(N.getNotesOpen(), false, vw + "px manual collapse with sidePanePref=none must NOT reopen closed Notebook");
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  N.closeFilePane({ immediate: true });
}

// 2b) Req 3: Animated choreographed transitions (Right->Left, Left->Right, rapid reversal, sidebar expand/collapse, reduced motion) leave ZERO dirty classes!
{
  const SLOT_CLASSES = ["is-slot-exit-right", "is-slot-exit-left", "is-slot-enter-left", "is-slot-enter-right", "is-slot-delayed"];
  const assertCleanMotion = (label) => {
    const np = getEl("notes-pane");
    for (const cls of SLOT_CLASSES) {
      assert.equal(np.classList.contains(cls), false, label + ": no dirty " + cls);
    }
    assert.equal(np.style.getPropertyValue("--np-exit-dx"), "", label + ": --np-exit-dx cleared");
    assert.equal(sideEl.classList.contains("is-side-closing"), false, label + ": .side.is-side-closing cleared");
    assert.equal(getEl("app").classList.contains("is-side-opening"), false, label + ": #app.is-side-opening cleared");
    assert.equal(getEl("app").classList.contains("is-side-closing"), false, label + ": #app.is-side-closing cleared");
    assert.equal(N.isLayoutGliding(), false, label + ": glide settled");
  };

  win.innerWidth = 1920;
  N.closeFilePane({ immediate: true });
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  N.setSidePanePref("threads");
  N.setDrawerLeftSlot("notes");
  N.syncNotebookVisibility({ immediate: true });
  assertCleanMotion("baseline");

  asyncMotion = true;
  // Open drawer (Right -> Left): exit-right + synchronized .side.is-side-closing -> enter-left -> clean
  N.showFilePane();
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, "animated open toggles .notes-left synchronously");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-right"), true, "animated open begins smooth exit on right");
  assert.equal(sideEl.classList.contains("is-side-closing"), true, "animated open glides left sidebar synchronously");
  advanceClock(120);
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-right"), false, "exit-right completes before enter-left");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-enter-left"), true, "enter-left runs smoothly on target edge");
  advanceClock(400);
  assertCleanMotion("after animated open");

  // Close drawer (Left -> Right): exit-left with --np-exit-dx + #app.is-side-opening -> enter-right -> clean
  N.closeFilePane();
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, "animated close clears .notes-left synchronously");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-left"), true, "animated close begins smooth exit on left");
  const closeExitDx = parseInt(getEl("notes-pane").style.getPropertyValue("--np-exit-dx"), 10);
  assert.ok(closeExitDx < 0 && Math.abs((300 + 16 + closeExitDx) - (54 + N.computeLeftNotesGutter(1920 - 54 - 540, 880))) <= 1, "animated close anchors exit-left at exact 3-gutter viewport X, got dx=" + closeExitDx);
  assert.equal(getEl("app").classList.contains("is-side-opening"), true, "animated close glides left sidebar back open");
  advanceClock(120);
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-left"), false);
  assert.equal(getEl("notes-pane").classList.contains("is-slot-enter-right"), true, "enter-right glides smoothly back onto right edge");
  advanceClock(400);
  assertCleanMotion("after animated close");

  // Rapid reversal mid-exit (open then close after 40ms): skips opposite exit, enters right directly, settles clean
  N.showFilePane();
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-right"), true);
  advanceClock(40);
  N.closeFilePane();
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-left"), false, "rapid reversal skips left exit");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-enter-right"), true, "rapid reversal fades right back in on right");
  advanceClock(450);
  assertCleanMotion("after rapid reversal");

  // Animated manual expand & manual collapse while drawer open -> both settle cleanly
  N.showFilePane();
  advanceClock(500);
  assertCleanMotion("ready for sidebar expand");
  N.setSideCollapsed(false);
  assert.equal(getEl("notes-pane").classList.contains("is-slot-exit-left"), true, "animated manual expand fades left Notebook out in place");
  advanceClock(450);
  assertCleanMotion("after animated manual expand");
  assert.equal(N.getNotesOpen(), false);
  assert.equal(N.getDrawerLeftSlot(), "sidebar");

  N.setSideCollapsed(true);
  assert.equal(N.getNotesOpen(), true, "animated manual collapse recalls left Notebook immediately");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-enter-left"), true, "recalled left Notebook plays delayed enter-left");
  assert.equal(getEl("notes-pane").classList.contains("is-slot-delayed"), true);
  advanceClock(500);
  assertCleanMotion("after animated manual collapse recall");
  assert.equal(N.getDrawerLeftSlot(), "notes");

  // prefers-reduced-motion: reduce -> zero slot animation classes
  N.closeFilePane({ immediate: true });
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  reducedMotionMock = true;
  N.showFilePane();
  assertCleanMotion("reduced-motion open");
  N.closeFilePane();
  assertCleanMotion("reduced-motion close");
  reducedMotionMock = false;
  asyncMotion = false;

  // 2c) 3-gutter equal breathing geometry exact checks (1920+drawer, 1440+drawer, 1280+drawer, 2560+drawer, 1920 no-drawer)
  {
    const check3Gutter = (label, stageW, colW, wantA, wantB, wantChat) => {
      const a = N.computeLeftNotesGutter(stageW, colW);
      const dock = N.leftNotesDockFootprint(stageW, colW);
      const m = N.threadMetrics(Math.max(240, stageW - dock), colW, 0, N.NOTES_GUTTER_MIN);
      assert.ok(Math.abs(a - wantA) < 0.01, label + ": A=" + a + " want " + wantA);
      assert.ok(Math.abs(m.padLeft - wantB) < 0.01, label + ": B=" + m.padLeft + " want " + wantB);
      assert.ok(Math.abs(m.effColW - wantChat) < 0.01, label + ": chat=" + m.effColW + " want " + wantChat);
      const c = stageW - (dock + m.padLeft + m.effColW);
      assert.ok(Math.abs(c - wantB) < 0.01, label + ": C=" + c + " want " + wantB);
    };
    check3Gutter("1920+drawer", 1920 - 54 - 540, 880, 190 / 3, 190 / 3, 880);
    check3Gutter("1440+drawer", 1440 - 54 - 490, 780, 56 / 3, 56 / 3, 584);
    check3Gutter("1280+drawer", 1280 - 54 - 440, 780, 56 / 3, 56 / 3, 474);
    check3Gutter("2560+drawer", 2560 - 54 - 540, 880, 64, 383, 880);
    check3Gutter("1920+no-drawer-left", 1920 - 54, 880, 64, 333, 880);
  }
}

// 5) Cold-reload persistence check: fresh VM seeded with calico.drawerLeftSlot="sidebar" keeps sidebar expanded on right drawer open
{
  win.innerWidth = 1920;
  N.closeFilePane({ immediate: true });
  getEl("app").classList.remove("side-collapsed", "has-file", "has-drawer");
  const coldStore = new Map([["calico.drawerLeftSlot", '"sidebar"'], ["calico.sidePane", '"threads"']]);
  const coldWin = { ...win, localStorage: { getItem: (k) => (coldStore.has(k) ? coldStore.get(k) : null), setItem: (k, v) => coldStore.set(k, String(v)), removeItem: (k) => coldStore.delete(k) } };
  coldWin.window = coldWin; coldWin.globalThis = coldWin; coldWin.self = coldWin;
  const coldCtx = vm.createContext(coldWin);
  vm.runInContext(i18nSrc, coldCtx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, coldCtx, { filename: "web/cache.js" });
  vm.runInContext(appSrc.replace(marker, hook), coldCtx, { filename: "web/app.js" });
  const CN = coldCtx.__N;
  CN.setView("calico");
  CN.setSup({ router: { status: "idle", alive: true }, entries, topics, workers: [], pending: [] });
  CN.syncNotebookVisibility({ immediate: true });
  assert.equal(CN.getDrawerLeftSlot(), "sidebar", "cold boot reads persisted drawerLeftSlot=sidebar");
  assert.equal(CN.getNotesOpen(), true, "cold boot keeps right Notebook open in normal state");
  CN.showFilePane({ immediate: true });
  assert.equal(CN.getSideCollapsed(), false, "cold boot respects persisted sidebar pref on first drawer open");
  assert.equal(CN.getNotesOpen(), false, "cold boot hides Notebook during drawer when sidebar pref is persisted");
  assert.equal(CN.getSidePanePref(), "threads", "cold boot preserves sidePanePref");
}

// 6) File drawer across route leave + File/Worker !opts.immediate guards
{
  win.innerWidth = 1920;
  asyncMotion = false;
  reducedMotionMock = false;
  store.delete("calico.sideCollapsed");
  store.delete("calico.drawerLeftSlot");
  N.closeThreadDrawer({ immediate: true });
  N.closeWorkerDrawer({ immediate: true });
  N.closeFilePane({ immediate: true });
  N.setView("calico");
  N.setDrawerLeftSlot("notes");
  N.setSideCollapsed(false, { immediate: true, skipPersist: true });
  N.setSidePanePref("threads");
  N.syncNotebookVisibility({ immediate: true });

  // 6a) Open File drawer in calico view -> left-docks Notebook & auto-collapses sidebar
  N.showFilePane({ immediate: true });
  assert.equal(getEl("app").classList.contains("has-file"), true, "File drawer opened");
  assert.equal(N.getNotesOpen(), true, "Notebook stays open on left with File drawer");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, "Notebook docked left with File drawer");
  assert.equal(N.getSideCollapsed(), true, "opening File drawer auto-collapses sidebar");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true, "records sidebarAutoCollapsedByNotes=true");

  // Switch away from calico view (e.g. #/auto) while File drawer stays open on desktop:
  // sidebar MUST auto-restore (not remain stuck collapsed), #v-calico keeps parked DOM frozen
  // per v0.3.5 Item 11, and manual expand/collapse MUST NOT overwrite drawerLeftSlot!
  N.setView("auto");
  N.syncNotebookVisibility({ immediate: true });
  assert.equal(getEl("app").classList.contains("has-file"), true, "File drawer remains open across desktop route switch");
  assert.equal(N.getNotesOpen(), false, "Notebook closes outside calico view");
  assert.equal(getEl("v-calico").classList.contains("has-notes"), true, "parked #v-calico keeps .has-notes frozen (v0.3.5 Item 11)");
  assert.equal(getEl("notes-pane").classList.contains("is-hidden"), false, "parked #notes-pane stays frozen in-place (v0.3.5 Item 11)");
  assert.equal(doc.body.classList.contains("calico-has-notes"), false, "body drops calico-has-notes outside calico view");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), false, "leaving calico view clears auto-collapse flag even with File drawer open");
  assert.equal(N.getSideCollapsed(), false, "leaving calico view with File drawer open restores expanded sidebar");
  assert.equal(getEl("app").classList.contains("side-collapsed"), false, "#app drops .side-collapsed outside calico view");

  // Manually collapsing & re-expanding sidebar outside calico view while File drawer is open MUST NOT mutate drawerLeftSlot!
  N.setSideCollapsed(true, { immediate: true });
  N.setSideCollapsed(false, { immediate: true });
  assert.equal(N.getDrawerLeftSlot(), "notes", "manual sidebar expand outside calico view preserves drawerLeftSlot=notes");
  assert.notEqual(store.get("calico.drawerLeftSlot"), '"sidebar"', "localStorage.drawerLeftSlot is NOT overwritten outside calico view");
  store.delete("calico.sideCollapsed");

  // Returning to calico view while File drawer is still open re-docks Notebook on left & re-auto-collapses sidebar
  N.setView("calico");
  N.syncNotebookVisibility({ immediate: true });
  assert.equal(N.getNotesOpen(), true, "returning to calico view with File drawer open restores left Notebook");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), true, "restored Notebook docks on left");
  assert.equal(N.getSideCollapsed(), true, "returning to calico view re-auto-collapses sidebar");
  assert.equal(N.getSidebarAutoCollapsedByNotes(), true);
  N.closeFilePane({ immediate: true });
  assert.equal(N.getSideCollapsed(), false, "closing File drawer auto-restores sidebar");
  assert.equal(getEl("v-calico").classList.contains("notes-left"), false, "closing File drawer returns Notebook to right");

  // 6b) File & Worker drawers obey opts.immediate (zero desktop glide/stage/deferShift & zero mobile sheet/swap/willChange)
  asyncMotion = true;
  N.showFilePane({ immediate: true });
  assert.equal(N.isLayoutGliding(), false, "desktop showFilePane({ immediate: true }) must not start layout glide");
  assert.equal(getEl("app").classList.contains("is-drawer-opening"), false, "immediate File open must not leave is-drawer-opening");
  assert.equal(sideEl.classList.contains("is-side-closing"), false, "immediate File open must not animate sidebar");
  assert.equal(fvPane.classList.contains("is-entering"), false, "immediate File open must not play sd-enter");
  assert.equal(getEl("v-calico").classList.contains("is-calico-gliding"), false, "immediate File open settles shift without deferShift leak");
  N.closeFilePane({ immediate: true });

  N.openWorkerDrawer({ worker: "wk-imm", immediate: true });
  assert.equal(N.isLayoutGliding(), false, "desktop openWorkerDrawer({ immediate: true }) must not start layout glide");
  assert.equal(getEl("app").classList.contains("is-drawer-opening"), false, "immediate Worker open must not pre-stage is-drawer-opening");
  assert.equal(sideEl.classList.contains("is-side-closing"), false, "immediate Worker open must not animate sidebar");
  assert.equal(wdDrawer.classList.contains("is-entering"), false, "immediate Worker open must not play sd-enter");
  assert.equal(getEl("v-calico").classList.contains("is-calico-gliding"), false, "immediate Worker open settles shift without deferShift leak");
  N.closeWorkerDrawer({ immediate: true });

  win.innerWidth = 390;
  N.syncNotebookVisibility({ immediate: true });
  fvPane.style.willChange = "";
  N.showFilePane({ immediate: true, returnTo: { kind: "notes", tab: "threads" } });
  assert.equal(fvPane.classList.contains("is-sheet-opening"), false, "mobile immediate File open skips sheet-opening");
  assert.equal(fvPane.classList.contains("is-drill-in"), false, "mobile immediate File open skips mobileSwap drill-in");
  assert.equal(fvPane.style.willChange || "", "", "mobile immediate File open does not promote will-change");
  N.closeFilePane({ immediate: true });

  wdDrawer.style.willChange = "";
  N.openWorkerDrawer({ worker: "wk-imm-m", immediate: true, returnTo: { kind: "notes", tab: "threads" } });
  assert.equal(wdDrawer.classList.contains("is-sheet-opening"), false, "mobile immediate Worker open skips sheet-opening");
  assert.equal(wdDrawer.classList.contains("is-drill-in"), false, "mobile immediate Worker open skips mobileSwap drill-in");
  assert.equal(wdDrawer.style.willChange || "", "", "mobile immediate Worker open does not promote will-change");
  N.closeWorkerDrawer({ immediate: true });
  asyncMotion = false;
}

console.log("ALL_NOTEBOOK_LEFT_DRAWER_SWITCH_CONTRACTS_OK");
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("notebook left drawer switch contract test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ALL_NOTEBOOK_LEFT_DRAWER_SWITCH_CONTRACTS_OK") {
		t.Fatalf("expected completion marker, got:\n%s", out)
	}
}

// TestWebNotesLeftDockAndScrollAnchorZeroJump verifies both #t82089 & #t82271 invariants:
//  1. Left-docked Notebook uses the 3-gutter equal-breathing formula
//     (A = B = C = clamp(56px/3, (stageW - 256 - colW)/3, 64px)) consistently
//     across web/ and docs/demo/.
//  2. Opening or closing Notebook while a right drawer is open (via
//     syncNotebookVisibility or manual/auto setSideCollapsed, both animated
//     frame-0/settled and immediate=true) keeps the main-chat reading anchor
//     locked at 0px vertical shift (and preserves sticky-bottom at bottom).
func TestWebNotesLeftDockAndScrollAnchorZeroJump(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, []byte(inlinedAppJS(t)), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    add(...xs) { for (const x of xs) if (x) set.add(x); sync(); },
    remove(...xs) { for (const x of xs) set.delete(x); sync(); },
    toggle(x, force) {
      const on = force === undefined ? !set.has(x) : !!force;
      if (on) set.add(x); else set.delete(x);
      sync();
      return on;
    },
    contains(x) { return set.has(x); },
    _setFromString(s) {
      set.clear();
      for (const tok of String(s || "").trim().split(/\s+/)) if (tok) set.add(tok);
      sync();
    },
  };
}

function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const styleProps = new Map();
  const qsCache = new Map();
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, inert: false, isConnected: true,
    _className: "", textContent: "", value: "", innerHTML: "",
    dataset: {}, children: [], parentElement: null, parentNode: null,
    _scrollTop: 0, clientHeight: 734, clientWidth: 1140, offsetWidth: 1140, offsetHeight: 48,
    style: {
      transform: "", opacity: "", width: "", height: "", willChange: "", transformOrigin: "",
      containIntrinsicBlockSize: "",
      setProperty(k, v) { styleProps.set(k, String(v)); },
      removeProperty(k) { styleProps.delete(k); },
      getPropertyValue(k) { return styleProps.get(k) || ""; },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) {
      if (!listeners.has(t)) listeners.set(t, []);
      listeners.get(t).push(fn);
    },
    removeEventListener(t, fn) {
      const arr = listeners.get(t);
      if (!arr) return;
      const idx = arr.indexOf(fn);
      if (idx >= 0) arr.splice(idx, 1);
    },
    dispatchEvent(ev) {
      const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, target: el, currentTarget: el, ...ev };
      for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
      return e;
    },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
    prepend(...ns) { for (const n of ns.reverse()) if (n && typeof n === "object") el.children.unshift(n); },
    appendChild(c) { c.parentElement = el; c.parentNode = el; el.children.push(c); return c; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); c.parentElement = null; c.parentNode = null; return c; },
    insertBefore(c, ref) { c.parentElement = el; c.parentNode = el; const idx = ref ? el.children.indexOf(ref) : -1; if (idx >= 0) el.children.splice(idx, 0, c); else el.children.push(c); return c; },
    remove() { if (el.parentElement) el.parentElement.removeChild(el); },
    replaceWith() {},
    contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
    closest() { return null; },
    matches() { return false; },
    querySelector(s) { if (!qsCache.has(s)) qsCache.set(s, makeEl("", "DIV")); return qsCache.get(s); },
    querySelectorAll() { return []; },
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; },
    focus() {}, blur() {}, scrollTo(arg) { if (arg && typeof arg.top === "number") el.scrollTop = arg.top; },
    scrollIntoView() {},
  };
  el.classList = makeClassList(el);
  Object.defineProperty(el, "className", { get() { return el._className; }, set(v) { el.classList._setFromString(v); } });
  Object.defineProperty(el, "scrollTop", {
    get() { return el._scrollTop; },
    set(v) {
      const maxTop = Math.max(0, (el.scrollHeight || 0) - (el.clientHeight || 0));
      el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    },
  });
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
};

const appEl = getEl("app");
const colEl = getEl("v-calico");
const sideEl = makeEl("side", "ASIDE");
sideEl.classList.add("side");
const sideFullEl = makeEl("side-full", "DIV");
const sideRailEl = makeEl("side-rail", "DIV");
sideEl.appendChild(sideFullEl);
sideEl.appendChild(sideRailEl);
sideEl.querySelector = (s) => (s === ".side-full" ? sideFullEl : s === ".side-rail" ? sideRailEl : makeEl("", "DIV"));
sideEl.getBoundingClientRect = () => ({ top: 0, bottom: 900, left: 0, right: appEl.classList.contains("side-collapsed") ? 54 : 300, width: appEl.classList.contains("side-collapsed") ? 54 : 300, height: 900 });
appEl.getBoundingClientRect = () => ({ top: 0, bottom: 900, left: 0, right: 1440, width: 1440, height: 900 });

const scroller = makeEl("super-scroller", "DIV");
scroller.clientHeight = 734;
const superThread = getEl("super-thread");
scroller.appendChild(superThread);
colEl.appendChild(scroller);
appEl.appendChild(colEl);

const tdDrawer = getEl("thread-drawer", "ASIDE");
tdDrawer.hidden = true;
const tdBody = getEl("td-body");
tdBody.clientHeight = 700;
tdBody.appendChild(getEl("td-list"));
tdDrawer.appendChild(tdBody);

// Realistic 1440x900 dynamic column width & line-wrap height model:
// mainStage = 1440 - sideW - drawerW;
// leftNotes uses 3-gutter equal breathing: A = B = C = 56/3 (~18.67px), dock = 256 + 56/3,
// effColW = min(780, mainStage - dock - 2 * (56/3)) = min(780, mainStage - 312) = 584px.
const ROW_COUNT = 34;
const ROW_GAP = 28;
const TOP_PAD = 32;
const SCROLLER_TOP = 56;
function currentStageW() {
  const sideW = appEl.classList.contains("side-collapsed") ? 54 : 300;
  const drawerW = (appEl.classList.contains("has-drawer") && !appEl.classList.contains("is-drawer-opening")) ? 490 : 0;
  return Math.max(320, 1440 - sideW - drawerW);
}
function currentEffColW() {
  const stageW = currentStageW();
  const hasLeftNotes = appEl.classList.contains("has-drawer") && colEl.classList.contains("has-notes") && colEl.classList.contains("notes-left");
  if (hasLeftNotes) {
    const g = Math.max(56 / 3, Math.min(64, (stageW - 256 - 780) / 3));
    return Math.round(Math.min(780, Math.max(240, stageW - (256 + g) - 2 * (56 / 3))));
  }
  return Math.min(780, Math.max(240, stageW - 40));
}
function rowHeight(row) {
  if (row.classList.contains("is-layout-parked")) {
    return (parseFloat(row.style.containIntrinsicBlockSize) || 210) + 20;
  }
  return Math.round(210 * (780 / currentEffColW()));
}
function computeScrollHeight() {
  let h = TOP_PAD;
  for (let i = 0; i < superThread.children.length; i++) {
    h += rowHeight(superThread.children[i]);
    if (i < superThread.children.length - 1) h += ROW_GAP;
  }
  return h + 30;
}
function clampScrollTop() {
  const maxTop = Math.max(0, computeScrollHeight() - scroller.clientHeight);
  if (scroller._scrollTop > maxTop) scroller._scrollTop = maxTop;
}
Object.defineProperty(scroller, "scrollHeight", { get() { clampScrollTop(); return computeScrollHeight(); } });
Object.defineProperty(scroller, "clientWidth", { get() { return currentStageW(); } });
Object.defineProperty(scroller, "offsetWidth", { get() { return currentStageW(); } });
scroller.getBoundingClientRect = () => ({ top: SCROLLER_TOP, bottom: SCROLLER_TOP + scroller.clientHeight, left: 0, right: currentStageW(), width: currentStageW(), height: scroller.clientHeight });

const msgById = new Map();
const entries = [];
const topicIds = [];
for (let i = 1; i <= ROW_COUNT; i++) {
  const id = "e" + i;
  topicIds.push(id);
  entries.push({ id, role: "calico", topic: "Topic Alpha", text: "Message " + i + " wrapping body", at: "2026-12-22T10:00:00Z", ...(i > 1 ? { re: { entry: "e1", who: "Calico", text: "Root" } } : null) });
  const row = makeEl("row-" + id, "DIV");
  row.classList.add("say");
  const msg = makeEl("msg-" + id, "DIV");
  msg.classList.add("msg", "assistant");
  msg.dataset.id = id;
  row.appendChild(msg);
  Object.defineProperty(row, "offsetHeight", { get() { return rowHeight(row); } });
  const docTopOf = () => {
    let y = TOP_PAD;
    for (const ch of superThread.children) {
      if (ch === row) return y;
      y += rowHeight(ch) + ROW_GAP;
    }
    return y;
  };
  const rectFn = () => {
    clampScrollTop();
    const h = rowHeight(row);
    const top = SCROLLER_TOP + docTopOf() - scroller._scrollTop;
    return { top, bottom: top + h, left: 40, right: 40 + currentEffColW(), width: currentEffColW(), height: h };
  };
  row.getBoundingClientRect = rectFn;
  msg.getBoundingClientRect = rectFn;
  row.querySelector = (s) => (s.includes(".msg") ? msg : null);
  msg.closest = (s) => (s.includes(".say") ? row : null);
  superThread.appendChild(row);
  msgById.set(id, msg);
}
superThread.querySelector = (sel) => {
  const m = /data-id="([^"]+)"/.exec(String(sel || ""));
  return m ? (msgById.get(m[1]) || null) : null;
};
superThread.querySelectorAll = (sel) => (String(sel || "").includes(".msg[data-id]") ? [...msgById.values()] : []);
superThread.getBoundingClientRect = () => ({ top: SCROLLER_TOP - scroller._scrollTop, bottom: SCROLLER_TOP + computeScrollHeight() - scroller._scrollTop, left: 0, right: currentStageW(), width: currentStageW(), height: computeScrollHeight() });

let mockNow = 1000;
let nextTimerId = 1;
const timers = new Map();
let nextRafId = 1;
const rafQueue = new Map();
const idleQueue = [];
function drainMotion(ms = 600) {
  const target = mockNow + ms;
  while (mockNow < target) {
    mockNow += 16;
    for (const [id, fn] of [...rafQueue.entries()]) { rafQueue.delete(id); fn(mockNow); }
    for (const [id, t] of [...timers.entries()]) { if (t.at <= mockNow) { timers.delete(id); t.fn(); } }
    while (idleQueue.length) { idleQueue.shift()({ didTimeout: true, timeRemaining: () => 50 }); }
  }
}

const store = new Map();
const ctx = {
  console,
  setTimeout: (fn, delay = 0) => { const id = nextTimerId++; timers.set(id, { at: mockNow + Math.max(0, Number(delay) || 0), fn }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { const id = nextRafId++; rafQueue.set(id, fn); return id; },
  cancelAnimationFrame: (id) => { rafQueue.delete(id); },
  requestIdleCallback: (fn) => { idleQueue.push(fn); return idleQueue.length; },
  cancelIdleCallback() {},
  queueMicrotask, Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, RegExp, Error, Number, String, Array, Object,
  CSS: { escape: (s) => String(s), supports: () => true },
  performance: { now: () => mockNow },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 1, visualViewport: null,
  location: { href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "#/calico", protocol: "http:", host: "127.0.0.1" },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { getItem: (k) => (store.has(k) ? store.get(k) : null), setItem: (k, v) => { store.set(k, String(v)); }, removeItem: (k) => { store.delete(k); } },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({ matches: q.includes("min-width: 1281px") || q.includes("min-width: 1280px") || q.includes("min-width: 1px"), addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  EventSource: class { close() {} addEventListener() {} },
  AbortController,
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} }, HTMLElement: class {}, Element: class {}, Node: { ELEMENT_NODE: 1 },
  document: {
    documentElement: makeEl("html", "HTML"), body: makeEl("body", "BODY"), head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", activeElement: null,
    getElementById: (id) => getEl(id),
    querySelector: (sel) => {
      if (sel === ".side") return sideEl;
      if (sel === "#v-calico .viewer.chatbg") return scroller;
      if (sel === "dialog[open]") return null;
      if (sel && sel.startsWith("#") && !sel.includes(" ")) return getEl(sel.slice(1));
      return getEl(sel);
    },
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", String(tag).toUpperCase()),
    createDocumentFragment: () => makeEl("", "FRAG"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__S = {",
  "    setView: (v) => { view = v; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setUnreadAnchorApplied: (v) => { unreadAnchorApplied = !!v; },",
  "    setSideCollapsed: (c, o) => setSideCollapsed(c, o),",
  "    setSidePanePref: (p) => { sidePanePref = p; },",
  "    setDrawerLeftSlot: (v) => setDrawerLeftSlot(v),",
  "    syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
  "    showFilePane: (o) => showFilePane(o),",
  "    openThreadDrawer: (r, a, f, o) => openThreadDrawer(r, a, f, o),",
  "    captureCalicoPos: (sc, o) => captureCalicoPos(sc, o),",
  "    ScrollController,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

const S = ctx.__S;
S.setView("calico");
S.setUnreadAnchorApplied(true);
S.setSup({
  router: { alive: true, status: "idle" },
  entries,
  topics: [{ root_id: "e1", latest_id: "e34", entry_ids: topicIds, count: topicIds.length, topic: "Topic Alpha" }],
  workers: [], pending: [], pinned: [],
});

function pickVisibleAnchor() {
  const snap = S.captureCalicoPos(scroller, { pinScreen: true });
  assert.ok(snap && snap.anchorId, "captureCalicoPos must return an anchorId");
  return { id: snap.anchorId, top: msgById.get(snap.anchorId).getBoundingClientRect().top };
}

// Open right File drawer with sidebar manually collapsed and Notebook closed -> main chat is 780px wide
S.setSideCollapsed(true, { immediate: true });
S.setSidePanePref("none");
S.syncNotebookVisibility({ immediate: true });
S.showFilePane({ immediate: true });
drainMotion();
assert.equal(currentEffColW(), 780, "baseline collapsed + no notes has 780px col");

// Case 1: Pure syncNotebookVisibility toggle (#open-notes-btn / #np-close) while mid-scroll -> 0px vertical jump!
scroller.scrollTop = 3600;
S.ScrollController.setBottomStick(false);
S.ScrollController.rememberReadingPosition(scroller);
const anc1 = pickVisibleAnchor();
const sh1Before = scroller.scrollHeight;
getEl("open-notes-btn").dispatchEvent({ type: "click" });
assert.equal(colEl.classList.contains("notes-left"), true, "Case 1: open-notes-btn enables .notes-left");
assert.equal(currentEffColW(), 584, "Case 1: left-docked notes narrows 1440px col to 584px");
assert.ok(scroller.scrollHeight > sh1Before + 1000, "Case 1: column shrink significantly grows scrollHeight");
assert.equal(Math.abs(msgById.get(anc1.id).getBoundingClientRect().top - anc1.top), 0, "Case 1 sync open: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc1.id).getBoundingClientRect().top - anc1.top), 0, "Case 1 settled open: anchor stays at 0px shift");

getEl("np-close").dispatchEvent({ type: "click" });
assert.equal(colEl.classList.contains("notes-left"), false, "Case 1: np-close clears .notes-left");
assert.equal(Math.abs(msgById.get(anc1.id).getBoundingClientRect().top - anc1.top), 0, "Case 1 sync close: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc1.id).getBoundingClientRect().top - anc1.top), 0, "Case 1 settled close: anchor stays at 0px shift");

// Case 2: Pure syncNotebookVisibility toggle while scrolled at bottom -> stays pinned at bottom (never jumps up!)
scroller.scrollTop = scroller.scrollHeight;
S.ScrollController.setBottomStick(true);
getEl("open-notes-btn").dispatchEvent({ type: "click" });
assert.ok(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <= 1, "Case 2 sync open: stays at exact bottom");
drainMotion();
assert.ok(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <= 1, "Case 2 settled open: stays at exact bottom");
getEl("np-close").dispatchEvent({ type: "click" });
assert.ok(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <= 1, "Case 2 sync close: stays at exact bottom");
drainMotion();

// Case 3: Expanded sidebar + right drawer -> #open-notes-btn triggers autoCollapseSide (nextLeftNotesDocked) & #np-close triggers autoRestoreSide
S.setSideCollapsed(false, { immediate: true, skipPersist: true });
assert.equal(currentEffColW(), 610, "Case 3 baseline: expanded sidebar + drawer = 610px col");
scroller.scrollTop = 4200;
S.ScrollController.setBottomStick(false);
S.ScrollController.rememberReadingPosition(scroller);
const anc3 = pickVisibleAnchor();
getEl("open-notes-btn").dispatchEvent({ type: "click" });
// Frame 0 (BEFORE rAF runs!) MUST already hold 0px shift
assert.equal(Math.abs(msgById.get(anc3.id).getBoundingClientRect().top - anc3.top), 0, "Case 3 open frame 0: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc3.id).getBoundingClientRect().top - anc3.top), 0, "Case 3 open settled: anchor stays at 0px shift");
getEl("np-close").dispatchEvent({ type: "click" });
assert.equal(Math.abs(msgById.get(anc3.id).getBoundingClientRect().top - anc3.top), 0, "Case 3 close frame 0: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc3.id).getBoundingClientRect().top - anc3.top), 0, "Case 3 close settled: anchor stays at 0px shift");

// Case 4: Manual setSideCollapsed(true/false) animated while right drawer open (recalls/hides left Notebook, nextLeftNotesDocked frame 0!)
S.setSidePanePref("threads");
S.setDrawerLeftSlot("sidebar");
S.syncNotebookVisibility({ immediate: true });
scroller.scrollTop = 4200;
S.ScrollController.setBottomStick(false);
S.ScrollController.rememberReadingPosition(scroller);
const anc4 = pickVisibleAnchor();
S.setSideCollapsed(true); // animated recall of left Notebook (nextLeftNotesDocked = true)
assert.equal(colEl.classList.contains("notes-left"), true, "Case 4: manual collapse recalls left Notebook");
assert.equal(Math.abs(msgById.get(anc4.id).getBoundingClientRect().top - anc4.top), 0, "Case 4 animated collapse frame 0: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc4.id).getBoundingClientRect().top - anc4.top), 0, "Case 4 animated collapse settled: anchor stays at 0px shift");
S.setSideCollapsed(false); // animated hide of left Notebook
assert.equal(Math.abs(msgById.get(anc4.id).getBoundingClientRect().top - anc4.top), 0, "Case 4 animated expand frame 0: anchor stays at 0px shift");
drainMotion();
assert.equal(Math.abs(msgById.get(anc4.id).getBoundingClientRect().top - anc4.top), 0, "Case 4 animated expand settled: anchor stays at 0px shift");

// Case 5: setSideCollapsed(true/false, { immediate: true }) -> !canGlide immediate branch preserves anchor!
scroller.scrollTop = 4200;
S.ScrollController.setBottomStick(false);
S.ScrollController.rememberReadingPosition(scroller);
const anc5 = pickVisibleAnchor();
S.setSideCollapsed(true, { immediate: true });
assert.equal(colEl.classList.contains("notes-left"), true, "Case 5: immediate collapse recalls left Notebook");
assert.equal(Math.abs(msgById.get(anc5.id).getBoundingClientRect().top - anc5.top), 0, "Case 5 immediate collapse: anchor stays at 0px shift");
S.setSideCollapsed(false, { immediate: true });
assert.equal(colEl.classList.contains("notes-left"), false, "Case 5: immediate expand hides left Notebook");
assert.equal(Math.abs(msgById.get(anc5.id).getBoundingClientRect().top - anc5.top), 0, "Case 5 immediate expand: anchor stays at 0px shift");

console.log("ALL_NOTES_LEFT_SCROLL_ANCHOR_ZERO_JUMP_OK");
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("notes left scroll anchor zero-jump test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ALL_NOTES_LEFT_SCROLL_ANCHOR_ZERO_JUMP_OK") {
		t.Fatalf("expected completion marker, got:\n%s", out)
	}
}
