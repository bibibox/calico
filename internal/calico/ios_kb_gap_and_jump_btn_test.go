package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebIOSKeyboardBottomGapAndJumpButtonRegression guards against the two real
// iPhone iOS Safari / PWA regressions captured before v0.3.36:
//  1. Composer & pending bar floating ~35-39% above the bottom with a pure black
//     void when visualViewport.height remains stale after keyboard dismiss,
//     photo/file picker return, background->foreground resume, or route change.
//  2. The floating #super-jump button overlapping bottom .reply-opt option pill
//     text on mobile viewports or falsely appearing near a trailing single-screen
//     unread decision card / while #pending-wrap is expanded.
func TestWebIOSKeyboardBottomGapAndJumpButtonRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);

// ─── 1. Static CSS / JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    src.includes("@media (min-width: 761px) {\n  .app { position: relative; height: 100%; grid-template-rows: minmax(0, 100%); overflow: hidden; overflow: clip; }"),
    name + " must preserve iPadOS #app height: 100% overflow: clip red line",
  );
  assert.ok(
    /@media\s*\(max-width:\s*760px\)\s*\{[^}]*#v-calico\s*\{\s*top:\s*0;\s*bottom:\s*0;\s*\}/.test(src),
    name + " must pin #v-calico top:0 bottom:0 on <=760px so stale wide --kb-inset can never lift composer",
  );
  assert.ok(
    /@media\s*\(max-width:\s*760px\)\s*\{\s*\.super-jump\s*\{\s*left:\s*50%;\s*right:\s*auto;\s*bottom:\s*calc\(100%\s*\+\s*10px\);\s*translate:\s*-50%\s+0;/.test(src),
    name + " must keep .super-jump horizontally centered above bottom composer on <=760px",
  );
  assert.equal(
    src.includes("#v-calico:has("),
    false,
    name + " must not attach :has() to root #v-calico (invalidates full view subtree on unrelated DOM mutations)",
  );
  assert.ok(
    src.includes("@supports (-webkit-touch-callout: none)") &&
      src.includes("#v-calico .viewer.chatbg { contain: style; will-change: auto; }"),
    name + " must disable contain:layout & will-change:scroll-position on iOS/iPadOS WebKit to prevent scroll-clip cutoff",
  );
  assert.ok(
    src.includes("#super-composer:has(.pending-wrap.open) .super-jump { display: none; transition: none; }"),
    name + " must hide .super-jump when .pending-wrap is expanded",
  );
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function isKeyboardEditableEl("), name + " must define isKeyboardEditableEl excluding non-keyboard inputs");
  assert.ok(src.includes("function forceResetStuckViewport("), name + " must define forceResetStuckViewport");
  assert.ok(src.includes("SUPER_JUMP_DIST_MOBILE = 180"), name + " must define SUPER_JUMP_DIST_MOBILE = 180");
  assert.ok(src.includes('picker.addEventListener("cancel"'), name + " must reconcile viewport on file picker cancel");
  assert.ok(src.includes('addEventListener("focus"'), name + " must reconcile stuck viewport on window focus return");
}

// ─── 2. Runtime VM Verification ───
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

let nowMs = 5000;
let timerSeq = 1;
const timers = new Map();
const rafs = [];
const docListeners = new Map();
const winListeners = new Map();
const scrollToCalls = [];

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _height = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    type: tagName === "INPUT" ? "text" : "",
    hidden: false, inert: false, disabled: false, readOnly: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 2000, clientHeight: 600, scrollWidth: 420, clientWidth: 420,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    _qs: {}, _qsa: {},
    style: {
      transform: "", opacity: "", transition: "", width: "", marginBottom: "", willChange: "",
      get height() { return _height; },
      set height(v) { _height = String(v); },
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(s) { return el._qs[s] || getEl(s); },
    querySelectorAll(s) { return el._qsa[s] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches(s) {
      if (tagName === "TEXTAREA") return /textarea/i.test(s);
      if (tagName === "INPUT") return /input/i.test(s);
      return false;
    },
    focus() { doc.activeElement = el; },
    blur() { if (doc.activeElement === el) doc.activeElement = bodyEl; },
    append() {}, appendChild(c) { el.children.push(c); c.parentElement = el; return c; },
    removeChild(c) { return c; },
    replaceChildren() {},
    getAnimations() { return []; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 420, bottom: 600, width: 420, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const tag = id.endsWith("-input") || id === "input" ? "TEXTAREA" : "DIV";
    const el = makeEl(id, tag);
    el.parentElement = makeEl(id + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

for (const sel of [
  "#app", ".side", "#side-full", "#side-rail", "#side-scrim", ".main", "#v-calico",
  "#super-thread", "#super-composer", "#super-input", "#super-jump", "#super-jump-badge",
  "#pending-wrap", "#pending-bar", "#pending-list", "#file-view", "#thread-drawer",
  "#worker-drawer", "#notes-pane", "#super-search", "#quota-popover", "#login", "#toasts",
]) getEl(sel);

const appEl = getEl("#app");
const mainEl = getEl(".main");
const colEl = getEl("#v-calico");
const superInput = getEl("#super-input");
const superJump = getEl("#super-jump");
const superJumpBadge = getEl("#super-jump-badge");
superJump._qs["#super-jump-badge"] = superJumpBadge;
superJump.hidden = true;
superJumpBadge.hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#super-search").hidden = true;

// Wire file picker input on #super-composer
const filePicker = makeEl("super-file-picker", "INPUT");
filePicker.type = "file";
filePicker.setAttribute("type", "file");
filePicker.files = [];
getEl("#super-composer")._qs['input[type="file"]'] = filePicker;
getEl("#super-composer")._qs[".file-picker-input"] = filePicker;
getEl("#super-composer")._qs[".files"] = makeEl("super-files", "DIV");
getEl("#super-composer")._qs[".send"] = makeEl("super-send", "BUTTON");
getEl("#super-composer")._qs[".attach"] = makeEl("super-attach", "BUTTON");

const scroller = getEl("#super-thread").parentElement;
scroller.clientHeight = 620;
scroller.scrollHeight = 1600;
scroller.scrollTop = 980;
scroller.getBoundingClientRect = () => ({ top: 100, bottom: 720, left: 0, right: 420, width: 420, height: 620 });

let mockAnchorTop = 580;
const unreadRow = makeEl("unread-row", "DIV");
unreadRow.getBoundingClientRect = () => ({ top: mockAnchorTop, bottom: mockAnchorTop + 120, left: 16, right: 404, width: 388, height: 120 });
getEl("#super-thread")._qs["#unread-sep"] = unreadRow;
getEl("#super-thread").querySelector = (s) => {
  if (s === "#unread-sep" || s.includes('data-id="e2"')) return unreadRow;
  return null;
};

const fakeVV = {
  width: 420, height: 912, offsetTop: 0, scale: 1,
  _l: new Map(),
  addEventListener(t, fn) { if (!this._l.has(t)) this._l.set(t, []); this._l.get(t).push(fn); },
  dispatch(t) { for (const fn of [...(this._l.get(t) || [])]) fn({ type: t }); },
};

const rootEl = makeEl("html", "HTML");
const bodyEl = makeEl("body", "BODY");
rootEl.clientWidth = 420; rootEl.clientHeight = 912;

const doc = {
  documentElement: rootEl, body: bodyEl, hidden: false, activeElement: bodyEl, visibilityState: "visible",
  hasFocus: () => true,
  querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createElement: (t) => makeEl("", t.toUpperCase()),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
  addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: () => {},
  dispatch: (t, ev = {}) => { for (const fn of [...(docListeners.get(t) || [])]) fn({ type: t, target: doc.activeElement || bodyEl, ...ev }); },
};

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  innerWidth: 420, innerHeight: 912, scrollY: 0, scrollX: 0, pageYOffset: 0, devicePixelRatio: 3,
  visualViewport: fakeVV,
  navigator: { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1", platform: "iPhone", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    matches: (q.includes("pointer: coarse") || q.includes("hover: none")) ? true
      : q.includes("max-width: 760px") ? ctx.innerWidth <= 760
      : q.includes("max-width: 1000px") ? ctx.innerWidth <= 1000
      : false,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px", paddingLeft: "0", paddingRight: "0" }),
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { const id = timerSeq++; rafs.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, ms) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => timerSeq++, clearInterval: () => {},
  addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: (ev) => { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
  scrollTo: (x, y) => { scrollToCalls.push([x, y]); ctx.scrollX = x; ctx.scrollY = y; },
  fetch: () => new Promise(() => {}),
  EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s), supports: () => false },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

const probe =
  "\nwindow.__IOS_FIX = {\n" +
  "  setVH, isKeyboardEditableEl, isEditableFocused, forceResetStuckViewport,\n" +
  "  reconcileMobileViewportAfterReturn, resetWideKeyboardInsetsOnRoute,\n" +
  "  updateSuperJump, setView: (v) => { view = v; },\n" +
  "  setPendingOpen: (v) => { pendingOpen = !!v; },\n" +
  "  setSup: (s) => { sup = normSup(s); },\n" +
  "  setReadCursor: (id) => { readCursorId = id; serverReadCursorId = id; },\n" +
  "};\n";
const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
vm.runInNewContext(patched, ctx, { filename: "web/app.js" });
const T = ctx.__IOS_FIX;

function flushRAF(dt = 16) { nowMs += dt; const batch = rafs.splice(0); for (const r of batch) r.fn(nowMs); }
function advanceTimers(ms) {
  const end = nowMs + ms;
  while (true) {
    let next = null;
    for (const [id, t] of timers) if (t.due <= end && (!next || t.due < next.due)) next = { id, ...t };
    if (!next) break;
    nowMs = next.due;
    timers.delete(next.id);
    next.fn();
  }
  nowMs = end;
}

// ─── Scenario 1: <input type="file"> is NOT keyboard-editable & photo picker return heals stuck 556px gap ───
assert.equal(T.isKeyboardEditableEl(superInput), true, "textarea is keyboard-editable");
assert.equal(T.isKeyboardEditableEl(filePicker), false, "<input type=file> must NOT count as keyboard-editable");
const checkbox = makeEl("cb", "INPUT"); checkbox.type = "checkbox";
assert.equal(T.isKeyboardEditableEl(checkbox), false, "checkbox must NOT count as keyboard-editable");

T.setView("calico");
superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556; // 356px iPhone keyboard open
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.style.height, "556px", "narrow iPhone shrinks #app to 556px while keyboard is open");
assert.equal(appEl.classList.contains("is-kb-open"), true);

// User taps '+' -> superInput blurs, file picker activates & stays activeElement while vv.height stays STUCK at 556px
superInput.blur();
doc.dispatch("focusout", { target: superInput });
filePicker.focus();
doc.dispatch("focusin", { target: filePicker });
assert.equal(T.isEditableFocused(), false, "focused <input type=file> must keep isEditableFocused() === false");

// User cancels or finishes photo picker (window.focus / cancel event) while iOS leaves vv.height stuck at 556px!
filePicker.dispatch("cancel");
flushRAF();
assert.equal(appEl.style.height, "912px", "file picker return must immediately snap #app back to full 912px");
assert.equal(appEl.style.getPropertyValue("--vtop"), "0px");
assert.equal(appEl.classList.contains("is-kb-open"), false);
assert.notEqual(doc.activeElement, filePicker, "file picker blurred on return");

// Follow-up bogus vv.resize(556) while unfocused must stay ignored at 912px!
fakeVV.height = 556;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.style.height, "912px", "staleVVUntilNextFocus blocks post-return 556px black gap");

// ─── Scenario 2: Background -> foreground (visibilitychange / pageshow / window.focus) heals stuck vv.height + offsetTop ───
fakeVV.height = 912; fakeVV.offsetTop = 0; fakeVV.dispatch("resize"); flushRAF();
superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556; fakeVV.offsetTop = 28; fakeVV.dispatch("resize"); flushRAF();
assert.equal(appEl.style.height, "556px");

// App backgrounded, iOS clears focus silently without focusout; returns to foreground with vv STUCK at 556 / offsetTop 28
doc.hidden = true;
doc.dispatch("visibilitychange");
doc.activeElement = bodyEl;
ctx.scrollY = 42;
scrollToCalls.length = 0;
doc.hidden = false;
doc.dispatch("visibilitychange");
flushRAF();
assert.equal(appEl.style.height, "912px", "visibilitychange return heals stuck 556px height to full 912px");
assert.equal(appEl.style.getPropertyValue("--vtop"), "0px", "visibilitychange return clears stuck --vtop");
assert.equal(appEl.classList.contains("is-kb-open"), false);
assert.ok(scrollToCalls.some(([x, y]) => x === 0 && y === 0), "visibilitychange return resets stale scrollY");

// pageshow also heals if vv stays stuck
fakeVV.height = 912; fakeVV.offsetTop = 0; fakeVV.dispatch("resize"); flushRAF();
superInput.focus(); doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556; fakeVV.dispatch("resize"); flushRAF();
doc.activeElement = bodyEl;
ctx.dispatchEvent({ type: "pageshow" });
flushRAF();
assert.equal(appEl.style.height, "912px", "pageshow return heals stuck 556px height to full 912px");

// ─── Scenario 3: Narrow iPhone post-blur shrink rejection + 380ms watchdog + 750ms trailing guard ───
fakeVV.height = 912; fakeVV.dispatch("resize"); flushRAF();
superInput.focus(); doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556; fakeVV.dispatch("resize"); flushRAF();
assert.equal(appEl.style.height, "556px");

superInput.blur();
doc.dispatch("focusout", { target: superInput });
// Anomalous iOS teardown glitch tries to shrink further to 410px while unfocused -> rejected!
fakeVV.height = 410;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.style.height, "556px", "narrow post-blur shrink guard rejects further drop below 556px");

// 380ms watchdog snaps back to 912px even though vv stays stuck at 410px
advanceTimers(400);
flushRAF();
assert.equal(appEl.style.height, "912px", "380ms blur watchdog snaps stuck narrow #app back to 912px");

// ─── Scenario 4: Missing focusout (removed/hidden input) self-heals via 600ms watchdog + wide->narrow clears --kb-inset ───
fakeVV.height = 912; fakeVV.dispatch("resize"); flushRAF();
superInput.focus(); doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556; fakeVV.dispatch("resize"); flushRAF();
doc.activeElement = bodyEl; // no focusout fired!
fakeVV.height = 558; fakeVV.dispatch("resize"); flushRAF();
advanceTimers(650);
flushRAF();
assert.equal(appEl.style.height, "912px", "unfocused 600ms self-heal watchdog recovers stuck narrow viewport even without focusout");

// Rotate wide landscape (912x420 with --kb-inset) -> portrait narrow (420x912) must clear --kb-inset to 0px
ctx.innerWidth = 912; ctx.innerHeight = 420; fakeVV.width = 912; fakeVV.height = 420; fakeVV.offsetTop = 0;
T.setVH();
superInput.focus(); doc.dispatch("focusin", { target: superInput });
fakeVV.height = 210; fakeVV.dispatch("resize"); flushRAF();
assert.ok(parseFloat(colEl.style.getPropertyValue("--kb-inset") || "0") > 150, "landscape wide mode applies --kb-inset");
superInput.blur(); doc.activeElement = bodyEl;
ctx.innerWidth = 420; ctx.innerHeight = 912; fakeVV.width = 420; fakeVV.height = 912;
T.setVH();
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px", "rotating wide->narrow clears #v-calico --kb-inset to 0px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "rotating wide->narrow clears .main --kb-inset to 0px");
assert.equal(appEl.style.height, "912px", "portrait narrow lands at full 912px");

// ─── Scenario 5: iPadOS 1194x834 red-line preserved (both vv-only & layout-shrink) + visibilitychange heal ───
ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0;
appEl.clientHeight = 834;
T.setVH();
assert.equal(appEl.style.height, "", "iPad wide mode never sets inline #app.style.height");
superInput.focus(); doc.dispatch("focusin", { target: superInput });
// 5a) vv-only shrink
fakeVV.height = 494; fakeVV.dispatch("resize"); flushRAF();
assert.equal(appEl.style.height, "", "iPad vv-only keeps #app height unlocked");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "340px", "iPad vv-only sets --kb-inset = 340px");
// 5b) layout-shrink (innerHeight & #app shrink alongside vv)
ctx.innerHeight = 494; appEl.clientHeight = 494; fakeVV.dispatch("resize"); flushRAF();
assert.equal(appEl.style.height, "", "iPad layout-shrink keeps #app height unlocked");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "iPad layout-shrink drops --kb-inset to 0px (zero double-shrink)");
// 5c) restore + stuck vv on visibilitychange return
ctx.innerHeight = 834; appEl.clientHeight = 834; fakeVV.height = 494; fakeVV.dispatch("resize"); flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "340px");
doc.activeElement = bodyEl;
doc.hidden = false;
doc.dispatch("visibilitychange");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "iPad visibilitychange return clears stuck --kb-inset");
assert.equal(appEl.style.height, "", "iPad visibilitychange return never writes #app.style.height");

// ─── Scenario 6: Mobile #super-jump threshold avoids bottom option pills + hides immediately when pending tray opens ───
ctx.innerWidth = 390; ctx.innerHeight = 844; fakeVV.width = 390; fakeVV.height = 844; fakeVV.offsetTop = 0;
T.setVH();
T.setView("calico");
T.setPendingOpen(false);
T.setReadCursor("e1");
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    { id: "e1", role: "user", text: "发版前帮我确认", at: "2026-12-03T10:00:00Z" },
    { id: "e2", role: "calico", text: "你要先实机体验会儿，还是直接发 v0.3.36 正式版？", options: ["先自用体验，满意再发 v0.3.36", "直接发 v0.3.36"], at: "2026-12-03T10:01:00Z" },
  ],
  workers: [],
  pending: [{ id: "e2", summary: "v0.3.36 发版选择", options: ["先自用体验，满意再发 v0.3.36", "直接发 v0.3.36"] }],
  pinned: [],
  last_read_entry_id: "e1",
});

// Single trailing unread decision card (fitsAtBottom === true): at dist=90px and dist=150px (<= 180px), #super-jump MUST stay hidden!
scroller.scrollHeight = 1600;
scroller.clientHeight = 620;
scroller.scrollTop = 890; // dist = 90px
mockAnchorTop = 580; // rawTop = 890 + 480 = 1370 >= maxTop(980) - 24 -> fitsAtBottom = true!
T.updateSuperJump();
assert.equal(superJump.hidden, true, "mobile dist=90px near trailing unread option card must NOT pop #super-jump onto options");

scroller.scrollTop = 830; // dist = 150px (<= 180px mobile threshold)
T.updateSuperJump();
assert.equal(superJump.hidden, true, "mobile dist=150px near trailing unread option card must keep #super-jump hidden");

// Scroll genuinely up (> 180px): #super-jump appears
scroller.scrollTop = 720; // dist = 260px > 180px
T.updateSuperJump();
assert.equal(superJump.hidden, false, "mobile dist=260px (> 180px) shows #super-jump");

// Expanding #pending-wrap hides #super-jump immediately without lingering data-closing
T.setPendingOpen(true);
T.updateSuperJump();
assert.equal(superJump.hidden, true, "expanded pending tray hides #super-jump immediately");
assert.equal(superJump.hasAttribute("data-closing"), false, "expanded pending tray skips lingering exit animation");

// Multi-screen unread backlog (fitsAtBottom === false) still shows #super-jump at dist=60px (> AT_BOTTOM_PX)
T.setPendingOpen(false);
scroller.scrollTop = 920; // dist = 60px
mockAnchorTop = -200; // rawTop = 920 + (-300) = 620 < maxTop(980) - 24 -> fitsAtBottom = false!
T.updateSuperJump();
assert.equal(superJump.hidden, false, "multi-screen unread backlog (fitsAtBottom=false) still shows #super-jump at dist=60px");

console.log("OK: iOS keyboard bottom gap & mobile #super-jump regression verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("iOS keyboard bottom gap & jump button test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: iOS keyboard bottom gap & mobile #super-jump regression verified") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
