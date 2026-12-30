package calico

import (
	"path/filepath"
	"testing"
)

// TestGentleMotionUnifiedContracts verifies the site-wide gentle micro-motion
// system across sidebar, notebook, automation, and main view routing:
//   - Static CSS/JS contracts
//   - Pure GPU compositor animations only (transform/opacity + light FLIP)
//   - Cold-start silence (no entrance animations on initial boot/hydration)
//   - Sidebar keyed add/remove/reorder FLIP + #recent-group non-doubled settle
//   - In-place subtitle swap throttling & high-frequency burst anti-jitter
//   - <details> collapse/expand reveal + sibling FLIP
//   - Notebook tab/refresh transitions, Automation tab/switch/keyed-list transitions
//   - Main view routing transitions & strict prefers-reduced-motion compliance
func TestGentleMotionUnifiedContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Static CSS/JS contracts ───
for (const token of ["const gmLive =", "function gmFlip(", "function gmKeyed(", "gmNotes", "is-gm-panel-in", "is-gm-item-in", "is-gm-swap"]) {
  assert.ok(appSrc.includes(token), "web/app.js must contain " + token);
}

const gmInKf = cssSrc.match(/@keyframes\s+gm-in\s*\{[^}]*\{([^}]*)\}/);
assert.ok(gmInKf, "must define @keyframes gm-in");
assert.ok(gmInKf[1].includes("opacity") && gmInKf[1].includes("translate3d("), "gm-in must animate pure GPU opacity + translate3d");
assert.ok(!/(height|width|margin|padding|top\s*:|left\s*:)/i.test(gmInKf[1]), "gm-in must not animate layout properties");

const gmSwapKf = cssSrc.match(/@keyframes\s+gm-swap\s*\{[^}]*\{([^}]*)\}/);
assert.ok(gmSwapKf, "must define @keyframes gm-swap");
assert.ok(gmSwapKf[1].includes("opacity"), "gm-swap must animate opacity");
assert.ok(!/(height|width|margin|padding|top\s*:|left\s*:)/i.test(gmSwapKf[1]), "gm-swap must not animate layout properties");

const noPrefRe = /@media\s*\(prefers-reduced-motion:\s*no-preference\)\s*\{[\s\S]*?#auto-body\.is-gm-panel-in\s*>\s*\*,\s*\.is-gm-in[\s\S]*?\.is-gm-item-in[\s\S]*?\.is-gm-swap[\s\S]*?\}/;
assert.ok(noPrefRe.test(cssSrc), "spatial/entrance motion classes must opt in inside prefers-reduced-motion: no-preference");
assert.ok(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{\s*\.switch::after\s*\{\s*transition:\s*none;\s*\}\s*\}/.test(cssSrc), "switch thumb motion must disable under prefers-reduced-motion: reduce");
assert.ok(!/details\.mem-fold\[open\][\s\S]{0,80}animation\s*:/i.test(cssSrc), "must never attach static cold-start animation on pre-opened details.mem-fold[open]");

// ─── 2. Minimal DOM harness + Node VM runtime verification ───
function makeClassList(owner) {
  const set = new Set();
  const sync = () => { owner._className = [...set].join(" "); };
  return {
    add(...cs) { for (const c of cs) if (c) set.add(c); sync(); },
    remove(...cs) { for (const c of cs) set.delete(c); sync(); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    _setFromString(str) { set.clear(); for (const c of String(str || "").trim().split(/\s+/)) if (c) set.add(c); owner._className = [...set].join(" "); },
    toString: () => [...set].join(" "),
  };
}

let rectTopByEl = new WeakMap();
let rectHeightByEl = new WeakMap();

function matchSimple(el, sel) {
  if (!el || !sel) return false;
  for (const part of String(sel).split(",").map((s) => s.trim()).filter(Boolean)) {
    const segs = part.split(/\s+/);
    const tail = segs[segs.length - 1];
    let ok = true;
    const tagM = tail.match(/^[a-zA-Z0-9_-]+/);
    if (tagM && el.tagName.toLowerCase() !== tagM[0].toLowerCase()) ok = false;
    const idM = tail.match(/#([a-zA-Z0-9_-]+)/);
    if (idM && el.id !== idM[1]) ok = false;
    for (const cm of tail.matchAll(/\.([a-zA-Z0-9_-]+)/g)) {
      if (!el.classList.contains(cm[1])) { ok = false; break; }
    }
    for (const am of tail.matchAll(/\[([^\]=]+)(?:="([^"]*)")?\]/g)) {
      const has = el.hasAttribute(am[1]);
      if (!has || (am[2] !== undefined && el.getAttribute(am[1]) !== am[2])) { ok = false; break; }
    }
    if (ok) return true;
  }
  return false;
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  let _textContent = "";
  const el = {
    nodeType: 1,
    id, tagName: tagName.toUpperCase(),
    value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    title: "", href: "", _className: "",
    style: {
      _transition: "", _transform: "", opacity: "", width: "",
      _history: [],
      get transition() { return this._transition; },
      set transition(v) { this._transition = String(v); this._history.push(["transition", this._transition]); },
      get transform() { return this._transform; },
      set transform(v) { this._transform = String(v); this._history.push(["transform", this._transform]); },
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, children: [], selectedOptions: [], options: [],
    parentNode: null, parentElement: null,
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 320, clientWidth: 320,
    offsetWidth: 320, offsetHeight: 44, isConnected: true,
    _qs: {}, _qsa: {},
    get className() { return el._className; },
    set className(v) { el.classList._setFromString(v); },
    get textContent() { return _textContent || el.children.map((c) => c.textContent).join(""); },
    set textContent(v) { _textContent = String(v); _innerHTML = String(v); },
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) {
      _innerHTML = String(v);
      if (_innerHTML === "") { for (const c of el.children) { c.parentNode = c.parentElement = null; c.isConnected = false; } el.children = []; }
    },
    get firstElementChild() { return el.children[0] || null; },
    get nextElementSibling() {
      const p = el.parentElement || el.parentNode;
      if (!p) return null;
      const i = p.children.indexOf(el);
      return i >= 0 ? (p.children[i + 1] || null) : null;
    },
    addEventListener(type, fn, cap) {
      const k = type + (cap ? ":cap" : "");
      if (!listeners.has(k)) listeners.set(k, []);
      listeners.get(k).push(fn);
    },
    removeEventListener(type, fn, cap) {
      const k = type + (cap ? ":cap" : "");
      const l = listeners.get(k); if (!l) return;
      const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}, cap = false) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type + (cap ? ":cap" : "")) || [])]) fn(e);
      return e;
    },
    matches(sel) { return matchSimple(el, sel); },
    closest(sel) {
      let cur = el;
      while (cur) { if (cur.matches?.(sel)) return cur; cur = cur.parentElement || cur.parentNode; }
      return null;
    },
    contains(other) {
      let cur = other;
      while (cur) { if (cur === el) return true; cur = cur.parentElement || cur.parentNode; }
      return false;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const all = el.querySelectorAll(sel);
      if (all[0]) return all[0];
      if (el._strictQS) return null;
      const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c;
    },
    querySelectorAll(sel) {
      if (el._qsa[sel]) return el._qsa[sel];
      const out = [];
      const walk = (n) => {
        for (const c of n.children || []) {
          if (matchSimple(c, sel)) out.push(c);
          walk(c);
        }
      };
      walk(el);
      return out;
    },
    setAttribute(k, v) {
      attrs.set(k, String(v));
      if (k === "id") el.id = String(v);
      if (k === "class") el.className = String(v);
      if (k.startsWith("data-")) {
        const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        el.dataset[camel] = String(v);
      }
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    appendChild(c) {
      if (c.parentNode && c.parentNode !== el) c.parentNode.removeChild(c);
      else if (c.parentNode === el) { const idx = el.children.indexOf(c); if (idx >= 0) el.children.splice(idx, 1); }
      c.parentNode = c.parentElement = el; c.isConnected = el.isConnected;
      el.children.push(c);
      return c;
    },
    insertBefore(c, ref) {
      if (!ref) return el.appendChild(c);
      if (c.parentNode && c.parentNode !== el) c.parentNode.removeChild(c);
      else if (c.parentNode === el) { const old = el.children.indexOf(c); if (old >= 0) el.children.splice(old, 1); }
      const i = el.children.indexOf(ref);
      c.parentNode = c.parentElement = el; c.isConnected = el.isConnected;
      if (i >= 0) el.children.splice(i, 0, c);
      else el.children.push(c);
      return c;
    },
    removeChild(c) {
      const i = el.children.indexOf(c);
      if (i >= 0) el.children.splice(i, 1);
      c.parentNode = c.parentElement = null; c.isConnected = false;
      return c;
    },
    replaceChild(fresh, old) {
      const i = el.children.indexOf(old);
      if (i >= 0) {
        old.parentNode = old.parentElement = null; old.isConnected = false;
        fresh.parentNode = fresh.parentElement = el; fresh.isConnected = el.isConnected;
        el.children[i] = fresh;
      }
      return old;
    },
    append(...cs) { for (const c of cs) if (c && typeof c === "object") el.appendChild(c); },
    after() {},
    remove() { if (el.parentNode) el.parentNode.removeChild(el); },
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {}, hidePopover() {},
    getBoundingClientRect() {
      const top = rectTopByEl.has(el) ? rectTopByEl.get(el) : 0;
      const h = rectHeightByEl.has(el) ? rectHeightByEl.get(el) : (el.offsetHeight || 44);
      return { top, bottom: top + h, left: 0, right: el.offsetWidth || 320, width: el.offsetWidth || 320, height: h };
    },
  };
  el.classList = makeClassList(el);
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel, tag = "DIV") {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : "";
    const el = makeEl(id, tag);
    if (sel.startsWith(".")) el.classList.add(sel.slice(1));
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

// Build sidebar & automation DOM structure
const sideScroll = getEl(".side-scroll");
rectTopByEl.set(sideScroll, 0); rectHeightByEl.set(sideScroll, 700);
const liveGroup = getEl("#live-group", "DETAILS");
liveGroup.open = true;
const liveSummary = makeEl("", "SUMMARY");
const liveList = getEl("#live-list", "UL");
liveGroup.appendChild(liveSummary);
liveGroup.appendChild(liveList);

const shellGroup = getEl("#shell-group", "DETAILS");
shellGroup.hidden = true;
const shellsList = getEl("#shells", "UL");
shellGroup.appendChild(makeEl("", "SUMMARY"));
shellGroup.appendChild(shellsList);

const recentGroup = getEl("#recent-group", "SECTION");
const recentList = getEl("#recent-list", "UL");
recentGroup.appendChild(recentList);

sideScroll.appendChild(liveGroup);
sideScroll.appendChild(shellGroup);
sideScroll.appendChild(recentGroup);

const autoBody = getEl("#auto-body");
rectTopByEl.set(autoBody, 0); rectHeightByEl.set(autoBody, 700);

// Notebook DOM structure
const notesPane = getEl("#notes-pane");
const npBody = getEl("#np-body");
rectTopByEl.set(npBody, 0); rectHeightByEl.set(npBody, 600);
const npPanelTasks = getEl("#np-panel-tasks");
const npPanelThreads = getEl("#np-panel-threads");
const npTasksList = getEl("#np-tasks-list", "UL"); npTasksList.classList.add("np-list");
const npSecPlans = getEl("#np-sec-plans", "SECTION");
const npPlansList = getEl("#np-plans-list", "UL"); npPlansList.classList.add("np-list");
const npPlansTree = getEl("#np-plans-tree");
const npPlansGroups = getEl("#np-plans-groups"); npPlansGroups.classList.add("np-plans-groups");
const npPlansCount = getEl("#np-plans-count", "SPAN");
const npSecFiles = getEl("#np-sec-files", "SECTION");
const npFilesList = getEl("#np-files-list", "UL"); npFilesList.classList.add("np-list");
const npSecTimers = getEl("#np-sec-timers", "SECTION");
const npTimersList = getEl("#np-timers-list", "UL"); npTimersList.classList.add("np-list");
const thPopList = getEl("#calico-threads-list");
npBody.appendChild(npPanelTasks); npPanelTasks.appendChild(npTasksList);
npBody.appendChild(npPanelThreads); npPanelThreads.appendChild(thPopList);
npBody.appendChild(npSecPlans); npSecPlans.appendChild(npPlansCount); npSecPlans.appendChild(npPlansList); npSecPlans.appendChild(npPlansTree); npPlansTree.appendChild(npPlansGroups);
npBody.appendChild(npSecFiles); npSecFiles.appendChild(npFilesList);
npBody.appendChild(npSecTimers); npSecTimers.appendChild(npTimersList);

// Ensure #v-calico, #v-auto, #detail, .side exist
const vCalico = getEl("#v-calico");
const vAuto = getEl("#v-auto");
const vDetail = getEl("#detail");
const sideEl = getEl(".side");
getEl("#super-thread").parentElement = getEl("#v-calico .viewer.chatbg");
getEl("#worker-drawer").hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;

let nowMs = 1000;
let reducedMotion = false;
let timers = [];
let nextTimerId = 1;
const storage = new Map();

function flushTimers(advanceMs) {
  nowMs += advanceMs;
  for (let i = 0; i < timers.length; i++) {
    const t = timers[i];
    if (!t.cleared && t.at <= nowMs) {
      t.cleared = true;
      t.fn();
    }
  }
  timers = timers.filter((t) => !t.cleared);
}

// Parse simple item HTML into DOM nodes for patchKeyedList / parseSuperNode
function buildLiFromHtml(html) {
  const mKey = String(html).match(/data-k="([^"]+)"/);
  const mSub = String(html).match(/class="sub[^"]*">([^<]*)</);
  const li = makeEl("", "LI");
  li._strictQS = true;
  const a = makeEl("", "A"); a.className = "item"; a._strictQS = true; a.href = "#/p/" + (mKey ? mKey[1] : "x");
  const dot = makeEl("", "SPAN"); dot.className = "dot working";
  const body = makeEl("", "DIV"); body.className = "body";
  const name = makeEl("", "DIV"); name.className = "name"; name._strictQS = true;
  const nm = makeEl("", "SPAN"); nm.className = "nm"; nm.textContent = mKey ? mKey[1] : "row";
  const sub = makeEl("", "DIV"); sub.className = "sub"; sub.textContent = mSub ? mSub[1] : "running";
  name.appendChild(nm); body.appendChild(name); body.appendChild(sub);
  a.appendChild(dot); a.appendChild(body);
  li.appendChild(a);
  li._rawHtml = html;
  return li;
}

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  activeElement: null,
  hasFocus: () => true,
  createElement(tag) {
    const el = makeEl("", tag);
    if (tag.toLowerCase() === "template") {
      el.content = { firstElementChild: null };
      Object.defineProperty(el, "innerHTML", {
        set(v) {
          const node = buildLiFromHtml(v);
          el.content = { firstElementChild: node };
        },
        get() { return ""; },
      });
    }
    return el;
  },
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel === ".view:not([hidden]):not(.is-parked)") return vCalico;
    return getEl(sel);
  },
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout(fn, ms = 0) { const id = nextTimerId++; timers.push({ id, fn, at: nowMs + ms, cleared: false }); return id; },
  clearTimeout(id) { const t = timers.find((x) => x.id === id); if (t) t.cleared = true; },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", userAgent: "Chrome" },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "gm-test-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => {
    if (q.includes("prefers-reduced-motion: reduce")) return { matches: reducedMotion, addEventListener() {} };
    if (q.includes("max-width: 760px")) return { matches: ctx.innerWidth <= 760, addEventListener() {} };
    if (q.includes("max-width: 1000px")) return { matches: ctx.innerWidth <= 1000, addEventListener() {} };
    if (q.includes("min-width: 1360px")) return { matches: ctx.innerWidth >= 1360, addEventListener() {} };
    return { matches: false, addEventListener() {} };
  },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx; ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__gm = {",
  "    gmLive, gmSw, gmIn, gmStop, gmSnap, gmFlip, gmKeyed, patchKeyedList, applyAutoBodyMode, gmNotes, route,",
  "    nc, ncDrafts, ncTurns, launchStubs,",
  "    setBooted: (v) => { booted = !!v; },",
  "    setCachePreAuth: (v) => { cachePreAuth = !!v; },",
  "    setStateOk: (v) => { state.ok = !!v; },",
  "    setNotesOpen: (v) => { notesOpen = !!v; },",
  "    setView: (v) => { view = v; },",
  "    getView: () => view,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const G = ctx.__gm;

function makeItem(key, sub = "working") {
  return {
    key,
    sig: key + "|" + sub,
    html: '<li data-k="' + key + '"><span class="sub">' + sub + '</span></li>',
    patch: {
      itemCls: "item", href: "#/p/" + key, cardTitle: key,
      label: key, nmTitle: key, status: "working", statusTitle: "working",
      sub, subText: sub, linked: null, canClose: false, hasStBadge: false,
    },
  };
}

(async () => {
  // ─── Scenario 1: Cold-start silence ───
  G.setBooted(false);
  G.setCachePreAuth(false);
  G.setStateOk(false);
  assert.equal(G.gmLive(), false, "cold start before boot must keep gmLive() false");
  G.route(); // cold route
  assert.equal(vCalico.classList.contains("is-gm-in"), false, "cold initial route must not animate #v-calico");

  G.setBooted(true);
  assert.equal(G.gmLive(), true, "after boot gmLive() becomes true");

  // First render before state.ok -> silent
  G.patchKeyedList(liveList, [makeItem("__live_empty__", "empty")], 2);
  assert.equal(liveList.children[0].classList.contains("is-gm-item-in"), false, "pre-ok placeholder must not animate");
  // First hydration with state.ok = true -> still silent!
  G.setStateOk(true);
  G.patchKeyedList(liveList, [makeItem("w:1", "step 1")], 2);
  assert.equal(liveList.children[0].classList.contains("is-gm-item-in"), false, "initial state.ok hydration must not animate");
  assert.equal(liveList._kF, 0, "initial hydration must not produce FLIP snapshot");

  // #recent-list first empty then first real hydration -> still silent!
  G.patchKeyedList(recentList, [], 3);
  G.patchKeyedList(recentList, [makeItem("h:1", "done")], 3);
  assert.equal(recentList.children[0].classList.contains("is-gm-item-in"), false, "initial recent hydration must not animate");

  // ─── Scenario 2: Sidebar live add/remove/reorder FLIP + non-doubled #recent-group settle ───
  recentGroup.hidden = false;
  const row1 = liveList.children[0];
  const recRow1 = recentList.children[0];
  rectTopByEl.set(row1, 100);
  rectTopByEl.set(recentGroup, 200);
  rectTopByEl.set(recRow1, 240);

  const grpBefore = G.gmSnap([recentGroup, shellGroup]);
  G.patchKeyedList(liveList, [makeItem("w:2", "new task"), makeItem("w:1", "step 1")], 2);
  const newRow = liveList.children[0];
  assert.equal(newRow.classList.contains("is-gm-item-in"), true, "newly inserted live worker must gently fade/slide in");
  assert.equal(row1.classList.contains("is-gm-item-in"), false, "surviving worker must not replay item-in");
  assert.ok(liveList._kF instanceof Map && liveList._kF.get(row1) === 100, "liveList._kF records surviving row pre-mutation top");

  // Simulate post-mutation layout: row1 moved down +54px, recentGroup moved down +54px, recRow1 moved down +54px
  rectTopByEl.set(newRow, 100);
  rectTopByEl.set(row1, 154);
  rectTopByEl.set(recentGroup, 254);
  rectTopByEl.set(recRow1, 294);
  const fl = [...grpBefore, ...liveList._kF, [recRow1, 240, recentGroup]];
  const flipped = G.gmFlip(fl, sideScroll);
  assert.equal(flipped, 2, "only row1 and recentGroup should FLIP; recRow1 deducts parent recentGroup dy (zero double-transform)");
  assert.ok(row1.style._history.some(([k, v]) => k === "transform" && v === "translate3d(0,-54px,0)"), "row1 inverts by -54px");
  assert.equal(row1.style.transition, "transform 200ms var(--ease-out-expo)", "row1 plays smooth 200ms expo settle");
  assert.equal(row1.style.transform, "translate3d(0,0,0)", "row1 settles to translate3d(0,0,0)");
  assert.ok(recentGroup.style._history.some(([k, v]) => k === "transform" && v === "translate3d(0,-54px,0)"), "recentGroup inverts by -54px");
  assert.equal(recRow1.style.transform, "", "recRow1 must NOT double-transform");

  // Cleanup after timeout
  flushTimers(260);
  assert.equal(newRow.classList.contains("is-gm-item-in"), false, "item-in class cleans up after timeout");
  assert.equal(row1.style.transform, "", "FLIP transform cleans up after settle");
  assert.equal(row1.style.transition, "", "FLIP transition cleans up after settle");

  // ─── Scenario 3: In-place subtitle swap + 220ms throttle + zero FLIP restart ───
  const sub1 = row1.querySelector(".sub");
  G.patchKeyedList(liveList, [makeItem("w:2", "new task"), makeItem("w:1", "step 2")], 2);
  assert.equal(sub1.classList.contains("is-gm-swap"), true, "subtitle change applies soft is-gm-swap");
  assert.equal(liveList._kF, 0, "pure in-place subtitle update must not trigger structural FLIP");

  // Consecutive update within 100ms is throttled (no class re-trigger)
  flushTimers(100);
  sub1.classList.remove("is-gm-swap");
  G.patchKeyedList(liveList, [makeItem("w:2", "new task"), makeItem("w:1", "step 3")], 2);
  assert.equal(sub1.classList.contains("is-gm-swap"), false, "streaming subtitle updates within 220ms must be throttled");

  // After >220ms, subtitle swap triggers cleanly again
  flushTimers(200);
  G.patchKeyedList(liveList, [makeItem("w:2", "new task"), makeItem("w:1", "step 4")], 2);
  assert.equal(sub1.classList.contains("is-gm-swap"), true, "subtitle swap resumes cleanly after 220ms throttle window");

  // ─── Scenario 4: High-frequency burst anti-jitter (<200ms retarget + >=3 suppress) ───
  flushTimers(300);
  rectTopByEl.set(row1, 120);
  assert.equal(G.gmFlip([[row1, 100]], sideScroll), 1, "first shift animates at 200ms");
  assert.equal(row1.style.transition, "transform 200ms var(--ease-out-expo)");

  nowMs += 60; // within 200ms -> hot retarget at 165ms (b=1)
  rectTopByEl.set(row1, 140);
  assert.equal(G.gmFlip([[row1, 120]], sideScroll), 1, "second rapid shift retargets smoothly");
  assert.equal(row1.style.transition, "transform 165ms var(--ease-out-expo)", "hot retarget uses crisp 165ms duration");

  nowMs += 60; // b=2
  rectTopByEl.set(row1, 160);
  assert.equal(G.gmFlip([[row1, 140]], sideScroll), 1);

  nowMs += 60; // b=3 -> burst suppressed to eliminate jitter!
  rectTopByEl.set(row1, 180);
  assert.equal(G.gmFlip([[row1, 160]], sideScroll), 0, "rapid burst >=3 within 200ms must suppress FLIP to prevent jitter");
  assert.equal(row1.style.transform, "", "suppressed burst leaves zero stale transform");

  flushTimers(260); // cooldown resets burst
  rectTopByEl.set(row1, 200);
  assert.equal(G.gmFlip([[row1, 180]], sideScroll), 1, "FLIP resumes normally after cooldown");
  flushTimers(260);

  // ─── Scenario 5: Sidebar <details id="live-group"> collapse & expand ───
  rectTopByEl.set(recentGroup, 260);
  liveGroup.open = true;
  sideScroll.dispatch("click", { target: liveSummary });
  liveGroup.open = false;
  rectTopByEl.set(recentGroup, 140); // moved up 120px on collapse
  await Promise.resolve(); // flush queueMicrotask
  sideScroll.dispatch("toggle", { target: liveGroup }, true); // trailing toggle after microtask must be a clean no-op
  assert.equal(recentGroup.style.transition, "transform 200ms var(--ease-out-expo)", "collapsing live-group FLIPs recentGroup smoothly");
  assert.ok(recentGroup.style._history.some(([k, v]) => k === "transform" && v === "translate3d(0,120px,0)"), "recentGroup inverts +120px on collapse");
  flushTimers(260);

  // Now expand live-group
  sideScroll.dispatch("click", { target: liveSummary });
  liveGroup.open = true;
  rectTopByEl.set(recentGroup, 260); // moved down 120px on expand
  await Promise.resolve();
  assert.equal(liveList.classList.contains("is-gm-item-in"), true, "expanding live-group gently reveals #live-list");
  assert.equal(recentGroup.style.transition, "transform 200ms var(--ease-out-expo)", "expanding live-group FLIPs recentGroup smoothly");
  flushTimers(260);

  // ─── Scenario 6: Notebook (#notes-pane) refresh & section FLIP ───
  G.setNotesOpen(true);
  npSecPlans.hidden = npSecFiles.hidden = npSecTimers.hidden = false;
  npTasksList.innerHTML = "<li>task A</li>";
  npFilesList.innerHTML = "<li>file A</li>";
  rectTopByEl.set(npSecPlans, 180);
  rectTopByEl.set(npSecFiles, 260);
  rectTopByEl.set(npSecTimers, 340);
  const doneNotes = G.gmNotes(".np-list,.np-plans-groups,#np-plans-count");
  npTasksList.innerHTML = "<li>task A</li><li>task B</li>"; // changed
  // npFilesList unchanged
  rectTopByEl.set(npSecPlans, 210); // shifted down 30px
  rectTopByEl.set(npSecFiles, 290);
  rectTopByEl.set(npSecTimers, 370);
  doneNotes();
  assert.equal(npTasksList.classList.contains("is-gm-swap"), false, "background notebook list update stays at opacity 1 without is-gm-swap flash");
  assert.equal(npFilesList.classList.contains("is-gm-swap"), false, "unchanged notebook list must not flash");
  assert.equal(npSecPlans.style.transition, "transform 190ms var(--ease-out-expo)", "lower notebook sections smoothly FLIP");
  flushTimers(260);

  // ─── Scenario 7: Automation (#v-auto) tab swap, optimistic switches, <details>, gmKeyed ───
  autoBody._renderedTab = undefined;
  G.applyAutoBodyMode(autoBody, "memory");
  assert.equal(autoBody.classList.contains("is-gm-panel-in"), false, "initial auto render must not play tab-swap animation");

  autoBody._renderedTab = "memory";
  G.applyAutoBodyMode(autoBody, "integrations");
  assert.equal(autoBody.classList.contains("is-gm-panel-in"), true, "switching auto tab plays is-gm-panel-in");
  flushTimers(260);

  // Optimistic switch helper
  const swBtn = makeEl("sw1", "BUTTON");
  swBtn.setAttribute("aria-checked", "false");
  G.gmSw(swBtn, true, 1);
  assert.equal(swBtn.getAttribute("aria-checked"), "true");
  assert.equal(swBtn.disabled, true);
  G.gmSw(swBtn, false, 0);
  assert.equal(swBtn.getAttribute("aria-checked"), "false");
  assert.equal(swBtn.disabled, false);

  // Automation <details> inside .card FLIPs next sibling .card
  autoBody.innerHTML = "";
  const card1 = makeEl("c1", "DIV"); card1.classList.add("card");
  const det = makeEl("d1", "DETAILS"); det.open = false;
  const detSum = makeEl("", "SUMMARY"); const detBody = makeEl("", "DIV");
  det.appendChild(detSum); det.appendChild(detBody); card1.appendChild(det);
  const card2 = makeEl("c2", "DIV"); card2.classList.add("card");
  autoBody.appendChild(card1); autoBody.appendChild(card2);
  rectTopByEl.set(card2, 160);
  autoBody.dispatch("click", { target: detSum });
  det.open = true;
  rectTopByEl.set(card2, 260);
  await Promise.resolve();
  assert.equal(detBody.classList.contains("is-gm-item-in"), true, "opening automation details reveals body");
  assert.equal(card2.style.transition, "transform 200ms var(--ease-out-expo)", "sibling card below details smoothly FLIPs");
  flushTimers(260);

  // gmKeyed on integration cards: add + status change + FLIP
  autoBody.innerHTML = "";
  function mkIntCard(title, st, footText) {
    const art = makeEl("", "ARTICLE"); art.classList.add("int-card"); art._strictQS = true;
    const h3 = makeEl("", "H3"); h3.classList.add("int-title"); h3.textContent = title;
    const foot = makeEl("", "DIV"); foot.classList.add("int-foot");
    const dot = makeEl("", "SPAN"); dot.className = "sdot " + st;
    const txt = makeEl("", "SPAN"); txt.textContent = footText;
    foot.appendChild(dot); foot.appendChild(txt);
    art.appendChild(h3); art.appendChild(foot);
    return art;
  }
  const intA1 = mkIntCard("Lark", "ready", "Connected");
  rectTopByEl.set(intA1, 100);
  autoBody.appendChild(intA1);
  let intNew, intA2;
  G.gmKeyed(autoBody, ".int-card", () => {
    autoBody.innerHTML = "";
    intNew = mkIntCard("Slack", "ready", "Connected");
    intA2 = mkIntCard("Lark", "error", "Auth expired");
    rectTopByEl.set(intNew, 100);
    rectTopByEl.set(intA2, 220);
    autoBody.appendChild(intNew);
    autoBody.appendChild(intA2);
  }, true, ".int-foot");
  assert.equal(intNew.classList.contains("is-gm-item-in"), true, "newly added card gently fades/slides in");
  assert.equal(intA2.querySelector(".int-foot").classList.contains("is-gm-swap"), true, "card whose status changed gently swaps its footer");
  assert.equal(intA2.style.transition, "transform 195ms var(--ease-out-expo)", "shifted existing card smoothly FLIPs");
  flushTimers(260);

  // ─── Scenario 8: Main view switch (route()) ───
  G.setView("calico");
  ctx.location.hash = "#/auto";
  G.route();
  assert.equal(vAuto.classList.contains("is-gm-in"), true, "switching main view to #/auto applies gentle is-gm-in");
  flushTimers(260);

  ctx.innerWidth = 390; // narrow mobile
  ctx.location.hash = "#/";
  G.route();
  assert.equal(sideEl.classList.contains("is-gm-in"), true, "returning to mobile sidebar home applies gentle is-gm-in");
  flushTimers(260);
  ctx.innerWidth = 1440;

  // A new chat fades in once: getting its pane, the same page goes on; another session is another page.
  const detail = ctx.document.querySelector("#detail"), opening = { msg: { kind: "user", text: "hi", turn_id: "opening" } };
  const show = (id, hash) => {
    G.ncTurns.set(id, opening);
    G.launchStubs.set(id, { pane_id: id, unbound: id === "new:1", is_agent: true, kind: "claude", status: "working", actions: { read: true } });
    ctx.location.hash = hash; G.route();
    const fades = detail.classList.contains("is-gm-in");
    flushTimers(260);
    return fades;
  };
  G.ncDrafts.set("k", { opening: "new:1", kind: "claude", machine: "" }); G.nc.key = "k";
  assert.equal(show("new:1", "#/new"), true, "a page of its own");
  G.ncDrafts.clear();
  assert.equal(show("w:p1", "#/p/w%3Ap1"), false, "its pane named, the page on screen stays as it is");
  G.ncTurns.clear();
  ctx.location.hash = "#/p/w%3Ap2"; G.route();
  assert.equal(detail.classList.contains("is-gm-in"), true, "another session");
  flushTimers(260);

  // ─── Scenario 9: prefers-reduced-motion: reduce & document.hidden suppression ───
  reducedMotion = true;
  assert.equal(G.gmLive(), false, "prefers-reduced-motion: reduce must disable gmLive()");
  G.gmIn(vAuto, "is-gm-in", 1);
  assert.equal(vAuto.classList.contains("is-gm-in"), false, "reduced motion must suppress gmIn");
  rectTopByEl.set(row1, 300);
  assert.equal(G.gmFlip([[row1, 100]], sideScroll), 0, "reduced motion must suppress gmFlip");
  assert.equal(row1.style.transform, "", "reduced motion writes zero transforms");

  reducedMotion = false;
  doc.hidden = true;
  assert.equal(G.gmLive(), false, "document.hidden must disable gmLive()");
  G.gmIn(vAuto, "is-gm-in", 1);
  assert.equal(vAuto.classList.contains("is-gm-in"), false, "hidden tab must suppress gmIn");
  assert.equal(G.gmFlip([[row1, 100]], sideScroll), 0, "hidden tab must suppress gmFlip");

  console.log("OK: All 9 gentle micro-motion scenarios passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	root := filepath.Join("..", "..")
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("gentle motion contracts failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
