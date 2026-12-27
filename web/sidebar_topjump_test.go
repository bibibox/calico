package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSidebarCollapseTopJumpRegression verifies the two root-cause fixes for
// topbar & reading-line jumps when collapsing/expanding the desktop sidebar:
//  1. #v-calico > .calico-top stages to collapsed width on frame 0 via negative
//     marginLeft during stageCalicoClose while #topic-crumb glides smoothly in
//     sync with .d-head .d-title (preserving var(--tc-s, 0px) and clipping right
//     overflow against .d-head-acts), eliminating 123-236px single-frame teleports
//     on both collapse end and expand start.
//  2. setSideCollapsed captures scroll anchors with exactBottom (dist <= 2) and
//     releases bottom-stick when scrolled 3-36px above bottom so toggling the
//     sidebar never forcibly snaps scrollTop down and shoves visible top prose
//     into the topbar fade.
func TestSidebarCollapseTopJumpRegression(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	appCSS := string(AppCSS())
	for _, pair := range [][2]string{{"web/app.css", appCSS}} {
		if !strings.Contains(pair[1], ".app:is(.is-side-opening, .is-side-closing) #v-calico .topic-crumb,") {
			t.Fatalf("%s missing GPU will-change promotion for #topic-crumb during sidebar glide", pair[0])
		}
	}
	for _, pair := range [][2]string{{"web/app.js", appJS}} {
		if !strings.Contains(pair[1], "exactBottom: true") {
			t.Fatalf("%s missing exactBottom capture in setSideCollapsed", pair[0])
		}
		if !strings.Contains(pair[1], `formatVarTr("var(--tc-s, 0px)"`) {
			t.Fatalf("%s missing var(--tc-s, 0px)-preserving transform glide for #topic-crumb", pair[0])
		}
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, []byte(appJS), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
"use strict";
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
    toggle(x, f) { const on = f === undefined ? !set.has(x) : !!f; if (on) set.add(x); else set.delete(x); sync(); return on; },
    contains(x) { return set.has(x); },
    _setFromString(s) { set.clear(); for (const t of String(s || "").trim().split(/\s+/)) if (t) set.add(t); sync(); },
    toString() { return [...set].join(" "); },
  };
}

function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const styleProps = new Map();
  const styleObj = {
    transform: "", transformOrigin: "", opacity: "", transition: "", width: "",
    willChange: "", clipPath: "", marginLeft: "", containIntrinsicBlockSize: "",
    setProperty(k, v) { styleProps.set(k, String(v)); },
    getPropertyValue(k) { return styleProps.get(k) || ""; },
    removeProperty(k) { styleProps.delete(k); },
  };
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, isConnected: true,
    dataset: {}, children: [], parentElement: null, parentNode: null,
    clientWidth: 800, clientHeight: 600, offsetWidth: 800, offsetHeight: 60,
    _scrollTop: 0, _className: "", textContent: "", innerHTML: "",
    style: styleObj, _qs: {}, _qsa: {},
    get scrollTop() { return this._scrollTop; },
    set scrollTop(v) { this._scrollTop = Math.max(0, Number(v) || 0); },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    appendChild(ch) {
      if (!ch) return ch;
      if (ch.parentNode && ch.parentNode.removeChild) ch.parentNode.removeChild(ch);
      ch.parentElement = this; ch.parentNode = this; ch.isConnected = true;
      this.children.push(ch);
      return ch;
    },
    append(...xs) { for (const x of xs) if (x && typeof x === "object") this.appendChild(x); },
    removeChild(ch) {
      const i = this.children.indexOf(ch);
      if (i >= 0) { this.children.splice(i, 1); ch.parentElement = null; ch.parentNode = null; ch.isConnected = false; }
      return ch;
    },
    remove() { this.parentNode?.removeChild?.(this); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const a = listeners.get(t); if (!a) return; const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); },
    dispatchEvent(ev) {
      const e = { target: this, currentTarget: this, defaultPrevented: false, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
      return e;
    },
    querySelector(s) {
      if (Object.prototype.hasOwnProperty.call(this._qs, s)) return this._qs[s];
      if (s && s.startsWith("#") && !s.includes(" ")) return getEl(s.slice(1));
      return null;
    },
    querySelectorAll(s) { return this._qsa[s] || []; },
    closest() { return null; },
    matches() { return false; },
    contains(o) { for (let p = o; p; p = p.parentNode) if (p === this) return true; return false; },
    getBoundingClientRect() { return { top: 0, bottom: 60, left: 0, right: 800, width: 800, height: 60 }; },
    focus() {}, blur() {},
  };
  el.classList = makeClassList(el);
  return el;
}

const byId = new Map();
function getEl(id, tag = "DIV") {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
}

const appEl = getEl("app");
const sideEl = makeEl("side", "ASIDE");
sideEl.classList.add("side");
const sideFullEl = makeEl("side-full", "DIV");
sideFullEl.classList.add("side-full");
const sideRailEl = makeEl("side-rail", "NAV");
sideRailEl.classList.add("side-rail");
sideEl._qs[".side-full"] = sideFullEl;
sideEl._qs[".side-rail"] = sideRailEl;

const colEl = getEl("v-calico", "SECTION");
const calicoTopEl = makeEl("calico-top", "DIV");
calicoTopEl.classList.add("calico-top");
const dTitleEl = makeEl("d-title", "DIV");
dTitleEl.classList.add("d-title");
const dHeadActsEl = makeEl("d-head-acts", "DIV");
dHeadActsEl.classList.add("d-head-acts");
const tcEl = getEl("topic-crumb", "DIV");
tcEl.classList.add("topic-crumb");
tcEl.hidden = false;
colEl._qs[".d-head .d-title"] = dTitleEl;

const scroller = makeEl("super-scroller", "DIV");
scroller.classList.add("viewer", "chatbg");
scroller.clientHeight = 600;
scroller.clientWidth = 799;
const superThread = getEl("super-thread", "DIV");
superThread.classList.add("thread");
const superWorking = getEl("super-working", "DIV");
superWorking.hidden = true;
const superComposer = getEl("super-composer", "FORM");
scroller.append(superThread, superWorking);
colEl.append(calicoTopEl, scroller, superComposer);
appEl.append(sideEl, colEl);

let vpW = 1080;
const sideWFor = () => Math.max(268, Math.min(300, 108 + vpW * 0.16));
const isCalicoTopCollapsed = () => (
  appEl.classList.contains("side-collapsed")
  && (!appEl.classList.contains("is-side-closing") || !!calicoTopEl.style.marginLeft)
);
sideEl.getBoundingClientRect = () => {
  const w = appEl.classList.contains("side-collapsed") && !sideEl.classList.contains("is-side-closing") ? 54 : sideWFor();
  return { top: 0, bottom: 720, left: 0, right: w, width: w, height: 720 };
};
appEl.getBoundingClientRect = () => ({ top: 0, bottom: 720, left: 0, right: vpW, width: vpW, height: 720 });
dHeadActsEl.getBoundingClientRect = () => ({ top: 14, bottom: 46, left: vpW - 153.44, right: vpW - 16, width: 137.44, height: 32 });

function parseCalcTx(tr) {
  const s = String(tr || "");
  let m = s.match(/([+-])\s*([\d.]+)px\)/);
  if (m) return (m[1] === "-" ? -1 : 1) * parseFloat(m[2]);
  m = s.match(/translate3d\(([-\d.]+)px/);
  return m ? parseFloat(m[1]) : 0;
}
function tcLayoutRect() {
  if (vpW === 1080) {
    return isCalicoTopCollapsed()
      ? { top: 16, bottom: 44, left: 248.88, right: 886.95, width: 638.07, height: 28 }
      : { top: 16, bottom: 44, left: 475.67, right: 914.56, width: 438.89, height: 28 };
  }
  return isCalicoTopCollapsed()
    ? { top: 16, bottom: 44, left: 667.95, right: 1306.03, width: 638.08, height: 28 }
    : { top: 16, bottom: 44, left: 790.95, right: 1429.03, width: 638.08, height: 28 };
}
tcEl.getBoundingClientRect = () => {
  const base = tcLayoutRect();
  const dx = parseCalcTx(tcEl.style.transform);
  return { ...base, left: base.left + dx, right: base.right + dx };
};

// Build 40 rows where collapsing at 1080px narrows height by 20px per row above viewport
const rows = [];
const msgById = new Map();
const SC_TOP = 60;
const isScrollerWide = () => appEl.classList.contains("side-collapsed") && !appEl.classList.contains("is-side-closing");
function rowH(r) {
  if (r.classList.contains("is-layout-parked")) return parseFloat(r.style.containIntrinsicBlockSize) || 120;
  return (isScrollerWide() && r._shrinkOnWide) ? 100 : 120;
}
function totalH() {
  let h = 32;
  for (let i = 0; i < superThread.children.length; i++) h += rowH(superThread.children[i]) + (i ? 28 : 0);
  return h + 30;
}
function docTop(target) {
  let y = 32;
  for (const ch of superThread.children) { if (ch === target) return y; y += rowH(ch) + 28; }
  return y;
}
Object.defineProperty(scroller, "scrollHeight", { get: totalH });
Object.defineProperty(scroller, "scrollTop", {
  get() { return this._scrollTop; },
  set(v) { this._scrollTop = Math.max(0, Math.min(Math.max(0, totalH() - this.clientHeight), Number(v) || 0)); },
});
scroller.getBoundingClientRect = () => ({ top: SC_TOP, bottom: SC_TOP + scroller.clientHeight, left: 54, right: vpW, width: vpW - 54, height: scroller.clientHeight });

for (let i = 1; i <= 40; i++) {
  const id = "m" + i;
  const row = makeEl("row-" + id, "DIV");
  row.classList.add("say");
  row._shrinkOnWide = i <= 35;
  Object.defineProperty(row, "offsetHeight", { get: () => rowH(row) });
  const msg = makeEl("msg-" + id, "DIV");
  msg.classList.add("msg", "assistant");
  msg.dataset.id = id;
  const p = makeEl("p-" + id, "P");
  msg.appendChild(p);
  row.appendChild(msg);
  const rr = () => {
    const h = rowH(row);
    const top = SC_TOP + docTop(row) - scroller._scrollTop;
    return { top, bottom: top + h, left: 74, right: 854, width: 780, height: h };
  };
  row.getBoundingClientRect = rr;
  msg.getBoundingClientRect = rr;
  p.getBoundingClientRect = rr;
  row._qs[".msg"] = msg;
  msg.closest = (s) => (s.includes(".say") ? row : (s.includes(".msg") ? msg : (s.includes("#super-thread") ? superThread : null)));
  superThread.appendChild(row);
  rows.push(row);
  msgById.set(id, msg);
}
superThread.querySelector = (s) => {
  const m = /data-id="([^"]+)"/.exec(String(s || ""));
  return m ? (msgById.get(m[1]) || null) : null;
};
superThread.querySelectorAll = (s) => (String(s || "").includes(".msg[data-id]") ? [...msgById.values()] : []);

let mockNow = 1000, rafSeq = 0, timerSeq = 0, idleSeq = 0;
let rafQ = [], timerQ = [], idleQ = [];
function stepFrames(n = 20, dt = 20) {
  for (let i = 0; i < n; i++) {
    mockNow += dt;
    const rs = rafQ.splice(0, rafQ.length);
    for (const r of rs) if (!r.c) r.fn(mockNow);
    const ts = timerQ.filter((t) => !t.c && t.at <= mockNow);
    timerQ = timerQ.filter((t) => !t.c && t.at > mockNow);
    for (const t of ts) t.fn();
    const is = idleQ.splice(0, idleQ.length);
    for (const id of is) if (!id.c) id.fn({ didTimeout: true, timeRemaining: () => 50 });
  }
}

const doc = {
  documentElement: makeEl("html", "HTML"), body: makeEl("body", "BODY"), head: makeEl("head", "HEAD"),
  hidden: false, visibilityState: "visible", activeElement: null,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (sel === ".side") return sideEl;
    if (sel === "#v-calico > .calico-top" || sel === "#v-calico .calico-top") return calicoTopEl;
    if (sel === "#v-calico .d-head-acts") return dHeadActsEl;
    if (sel === "#v-calico .d-head .d-title") return dTitleEl;
    if (sel === "#v-calico .viewer.chatbg" || sel === "#v-calico > .viewer") return scroller;
    if (sel === ".view:not([hidden]):not(.is-parked)") return colEl;
    if (sel === "dialog[open]") return null;
    if (sel && sel.startsWith("#") && !sel.includes(" ")) return getEl(sel.slice(1));
    return getEl(sel);
  },
  querySelectorAll: () => [],
  createElement: (tag) => makeEl("", String(tag).toUpperCase()),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
  createDocumentFragment: () => makeEl("", "FRAG"),
  addEventListener() {}, removeEventListener() {},
};

const ls = new Map();
const ctx = {
  console, Math, Date, JSON, Map, Set, RegExp, Error, Number, String, Array, Object, Promise, URL, URLSearchParams, queueMicrotask,
  setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timerQ.push({ id, fn, at: mockNow + Math.max(0, Number(ms) || 0), c: false }); return id; },
  clearTimeout: (id) => { const t = timerQ.find((x) => x.id === id); if (t) t.c = true; },
  setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQ.push({ id, fn, c: false }); return id; },
  cancelAnimationFrame: (id) => { const r = rafQ.find((x) => x.id === id); if (r) r.c = true; },
  requestIdleCallback: (fn) => { const id = ++idleSeq; idleQ.push({ id, fn, c: false }); return id; },
  cancelIdleCallback: (id) => { const r = idleQ.find((x) => x.id === id); if (r) r.c = true; },
  CSS: { escape: (s) => String(s), supports: (p) => p === "content-visibility" || p === "contain-intrinsic-block-size" },
  performance: { now: () => mockNow },
  get innerWidth() { return vpW; },
  innerHeight: 720, devicePixelRatio: 2, visualViewport: null,
  location: { href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "#/calico", protocol: "http:", host: "127.0.0.1" },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    get matches() {
      if (q.includes("prefers-reduced-motion: reduce")) return false;
      if (q.includes("max-width: 1000px")) return vpW <= 1000;
      if (q.includes("max-width: 760px")) return vpW <= 760;
      if (q.includes("min-width: 1280px")) return vpW >= 1280;
      if (q.includes("min-width: 1281px")) return vpW >= 1281;
      return false;
    },
    addEventListener() {}, removeEventListener() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  EventSource: class { close() {} addEventListener() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} }, HTMLElement: class {}, Element: class {}, Node: { ELEMENT_NODE: 1 },
  document: doc,
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__T = {",
  "    setView: (v) => { view = v; },",
  "    setSideCollapsed: (v, o) => setSideCollapsed(v, o),",
  "    ScrollController,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__T;
T.setView("calico");

// ── Case 1: 1080px collapse stages .calico-top marginLeft, glides #topic-crumb from 475.67->248.88 with right clip-path & 0px start/end jump ──
vpW = 1080;
scroller._scrollTop = totalH() - scroller.clientHeight - 20; // dist = 20px (<= AT_BOTTOM_PX=36, NOT at exact bottom!)
T.ScrollController.setBottomStick(true);
const topMsg = msgById.get("m37");
const topMsgYBefore = topMsg.getBoundingClientRect().top;
const tcLeftBefore = tcEl.getBoundingClientRect().left;
assert.equal(tcLeftBefore, 475.67);

T.setSideCollapsed(true);
assert.equal(appEl.classList.contains("is-side-closing"), true, "1080px collapse enters stageCalicoClose");
assert.equal(calicoTopEl.style.marginLeft, "-226.8px", ".calico-top stages to collapsed width on frame 0");
assert.ok(tcEl.style.transform.includes("var(--tc-s, 0px)"), "#topic-crumb transform preserves var(--tc-s, 0px)");
assert.ok(Math.abs(tcEl.getBoundingClientRect().left - tcLeftBefore) < 0.05, "frame 0 #topic-crumb visual left has 0px jump");
assert.ok(tcEl.style.clipPath.startsWith("inset(0 "), "widened #topic-crumb applies right clip-path on frame 0 so it never overlaps .d-head-acts");
assert.ok(dTitleEl.style.transform.includes("226.80px"), ".d-title starts aligned to expanded sidebar edge");
assert.ok(Math.abs(topMsg.getBoundingClientRect().top - topMsgYBefore) <= 0.5, "near-bottom dist=20px has 0px vertical jump on frame 0");

// Mid-glide monotonic progress
stepFrames(2, 16);
const midLeft = tcEl.getBoundingClientRect().left;
assert.ok(midLeft < tcLeftBefore && midLeft > 248.88, "mid-glide #topic-crumb moves monotonically leftward");

// Settle + idle unpark
stepFrames(25, 20);
assert.equal(appEl.classList.contains("is-side-closing"), false);
assert.equal(calicoTopEl.style.marginLeft, "", "cleanup clears .calico-top marginLeft");
assert.equal(tcEl.style.transform, "", "cleanup clears #topic-crumb inline transform");
assert.equal(tcEl.style.clipPath, "", "cleanup clears #topic-crumb clip-path");
assert.equal(tcEl.getBoundingClientRect().left, 248.88, "settled #topic-crumb lands at exact collapsed left");
assert.ok(Math.abs(topMsg.getBoundingClientRect().top - topMsgYBefore) <= 0.5, "near-bottom dist=20px stays anchored with 0px vertical jump after settle & unpark");

// ── Case 2: 1080px expand glides #topic-crumb smoothly from 248.88->475.67 with 0px start/end jump ──
T.setSideCollapsed(false);
assert.ok(Math.abs(tcEl.getBoundingClientRect().left - 248.88) < 0.05, "expand frame 0 #topic-crumb starts at collapsed left (0px jump)");
assert.equal(tcEl.style.clipPath, "", "expand needs no right clip-path");
stepFrames(25, 20);
assert.equal(tcEl.style.transform, "");
assert.equal(tcEl.getBoundingClientRect().left, 475.67, "expand settles cleanly at 475.67");
assert.ok(Math.abs(topMsg.getBoundingClientRect().top - topMsgYBefore) <= 0.5, "expand keeps 0px vertical jump");

// ── Case 3: Rapid mid-glide interrupt leaves zero dirty inline styles ──
T.setSideCollapsed(true);
stepFrames(2, 16);
assert.notEqual(calicoTopEl.style.marginLeft, "");
T.setSideCollapsed(false);
assert.equal(calicoTopEl.style.marginLeft, "", "rapid interrupt clears staged .calico-top marginLeft immediately");
stepFrames(25, 20);
assert.equal(tcEl.style.transform, "");
assert.equal(tcEl.style.clipPath, "");

// ── Case 4: Exact bottom (dist=0) remains pinned to bottom across collapse ──
scroller._scrollTop = totalH() - scroller.clientHeight;
T.ScrollController.setBottomStick(true);
T.setSideCollapsed(true);
stepFrames(25, 20);
assert.ok((totalH() - scroller._scrollTop - scroller.clientHeight) <= 1, "exact bottom stays pinned to bottom");

console.log("ALL_SIDEBAR_COLLAPSE_TOPJUMP_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("sidebar collapse topjump regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_SIDEBAR_COLLAPSE_TOPJUMP_TESTS_OK") {
		t.Fatalf("expected completion marker, got:\n%s", string(out))
	}
}
