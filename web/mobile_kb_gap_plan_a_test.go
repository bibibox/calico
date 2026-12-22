package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestMobileKeyboardGapPlanACSS(t *testing.T) {
	t.Parallel()

	assembledCSS, err := AssembleAppCSS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppCSS: %v", err)
	}
	assembledJS, err := AssembleAppJS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppJS: %v", err)
	}

	mobileKbBlockRe := regexp.MustCompile(`(?s)@media\s*\(max-width:\s*760px\)\s*\{([^@]*?\.app\.is-kb-open\s+\.composer[^@]*?)\n\}`)
	shortTouchBlockRe := regexp.MustCompile(`(?s)@media\s*\(min-width:\s*761px\)\s+and\s+\(max-height:\s*700px\)\s+and\s+\(pointer:\s*coarse\)\s*\{([^@]*?)\n\}`)
	deadBoxRe := regexp.MustCompile(`\.composer\s+\.box\b`)

	for _, tc := range []struct {
		name string
		css  string
	}{
		{"web/app.css", string(assembledCSS)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noComments := stripCSSComments(tc.css)

			if deadBoxRe.MatchString(noComments) {
				t.Fatalf("%s still contains dead selector .composer .box", tc.name)
			}

			// 1. Mobile (<=760px) .app.is-kb-open block (P0-1, P0-3, P1 Plan A).
			mm := mobileKbBlockRe.FindStringSubmatch(noComments)
			if len(mm) < 2 {
				t.Fatalf("%s missing @media (max-width: 760px) .app.is-kb-open block", tc.name)
			}
			mobBlock := mm[1]
			for _, want := range []string{
				".app.is-kb-open .composer {",
				"padding-top: 4px;",
				"padding-bottom: 6px;",
				".app.is-kb-open .detail:not(.chat-mode) .composer,",
				".app.is-kb-open .td-foot,",
				".app.is-kb-open .wd-foot {",
				".app.is-kb-open #super-composer:has(.cbox :focus) #pending-wrap:not(.open) {",
				"display: none;",
				".app.is-kb-open .cbox {",
				"box-shadow: none;",
				".app.is-kb-open .composer textarea {",
				"min-height: 32px;",
				"max-height: min(120px, calc(var(--vh, 100dvh) * .26));",
				".app.is-kb-open .composer .cbar {",
				"padding: 2px 8px 4px;",
			} {
				if !strings.Contains(mobBlock, want) {
					t.Fatalf("%s mobile .app.is-kb-open block missing %q", tc.name, want)
				}
			}
			// Must keep 16px touch anti-zoom font-size untouched and preserve two-row .cbar / .dispatch-pill.
			for _, forbidden := range []string{"font-size:", ".dispatch-pill", ".cbar { display: none"} {
				if strings.Contains(mobBlock, forbidden) {
					t.Fatalf("%s mobile .app.is-kb-open block must not include %q", tc.name, forbidden)
				}
			}

			// 2. Wide-short coarse (iPad landscape / foldable) block: .box -> .cbox without header regression.
			sm := shortTouchBlockRe.FindStringSubmatch(noComments)
			if len(sm) < 2 {
				t.Fatalf("%s missing wide-short coarse-pointer media query", tc.name)
			}
			shortBlock := sm[1]
			for _, want := range []string{
				".app.is-kb-open .composer {",
				".app.is-kb-open .composer .cbox { box-shadow: none; }",
				".app.is-kb-open .composer .cbox textarea {",
				".app.is-kb-open .composer .cbox .cbar {",
				".app.is-kb-open .pending-bar {",
			} {
				if !strings.Contains(shortBlock, want) {
					t.Fatalf("%s wide-short coarse block missing %q", tc.name, want)
				}
			}
			for _, forbidden := range []string{"--head-h", ".calico-top", ".d-head", ".composer .box"} {
				if strings.Contains(shortBlock, forbidden) {
					t.Fatalf("%s wide-short coarse block must not include %q", tc.name, forbidden)
				}
			}
		})
	}

	for _, tc := range []struct {
		name string
		js   string
	}{
		{"web/app.js", string(assembledJS)},
	} {
		for _, want := range []string{"narrowBaseH = 0", "let nextNarrowBaseH = 0;", "nextNarrowBaseH - visH > 100"} {
			if !strings.Contains(tc.js, want) {
				t.Fatalf("%s missing narrow baseline keyboard tracking %q", tc.name, want)
			}
		}
	}
}

func TestMobileKeyboardNarrowBaseHRuntimeJS(t *testing.T) {
	t.Parallel()

	jsTest := `
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);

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

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _height = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    type: tagName === "INPUT" ? "text" : "",
    hidden: false, inert: false, disabled: false, readOnly: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 1600, clientHeight: 620, scrollWidth: 412, clientWidth: 412,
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
    getBoundingClientRect() { return { top: 0, left: 0, right: 412, bottom: 620, width: 412, height: 620 }; },
  };
  for (const k of ["parentNode", "parentElement"]) {
    Object.defineProperty(el, k, Object.prototype.hasOwnProperty.call(el, k)
      ? { enumerable: false }
      : { value: null, writable: true, enumerable: false, configurable: true });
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
const superInput = getEl("#super-input");
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#super-search").hidden = true;

const fakeVV = {
  width: 412, height: 915, offsetTop: 0, scale: 1,
  _l: new Map(),
  addEventListener(t, fn) { if (!this._l.has(t)) this._l.set(t, []); this._l.get(t).push(fn); },
  dispatch(t) { for (const fn of [...(this._l.get(t) || [])]) fn({ type: t }); },
};

const rootEl = makeEl("html", "HTML");
const bodyEl = makeEl("body", "BODY");
rootEl.clientWidth = 412; rootEl.clientHeight = 915;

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
  innerWidth: 412, innerHeight: 915, scrollY: 0, scrollX: 0, pageYOffset: 0, devicePixelRatio: 2.625,
  visualViewport: fakeVV,
  navigator: { userAgent: "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/135.0.0.0 Mobile Safari/537.36", platform: "Linux armv8l", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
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
  scrollTo: (x, y) => { ctx.scrollX = x; ctx.scrollY = y; },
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
  "\nwindow.__KB_TEST = {\n" +
  "  setVH,\n" +
  "  getNarrowBaseH: () => narrowBaseH,\n" +
  "  getLastIsKbOpen: () => lastIsKbOpen,\n" +
  "  setView: (v) => { view = v; },\n" +
  "};\n";
const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
vm.runInNewContext(patched, ctx, { filename: "web/app.js" });
const T = ctx.__KB_TEST;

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

T.setView("calico");

// 1) Initial Android Chrome narrow viewport records baseline without triggering is-kb-open.
assert.equal(T.getNarrowBaseH(), 915, "initial narrowBaseH matches 915");
assert.equal(appEl.classList.contains("is-kb-open"), false, "initial load is not kb-open");

// 2) Android Chrome interactive-widget=resizes-content shrinks innerHeight & visualViewport.height together.
superInput.focus();
doc.dispatch("focusin", { target: superInput });
ctx.innerHeight = 605;
fakeVV.height = 605;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 915, "narrowBaseH stays 915 while Android keyboard is open");
assert.equal(appEl.classList.contains("is-kb-open"), true, "Android resizes-content shrink triggers .is-kb-open");
assert.equal(appEl.style.height, "605px", "#app height tracks shrunk Android viewport");

// 3) IME candidate bar shift while typing keeps narrowBaseH and is-kb-open.
ctx.innerHeight = 585;
fakeVV.height = 585;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 915, "IME height jitter preserves narrowBaseH");
assert.equal(appEl.classList.contains("is-kb-open"), true, "IME jitter keeps .is-kb-open");

// 4) Android Back button dismisses keyboard while textarea remains focused.
ctx.innerHeight = 915;
fakeVV.height = 915;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 915, "narrowBaseH remains 915 on restore");
assert.equal(appEl.classList.contains("is-kb-open"), false, "Android Back dismiss clears .is-kb-open even while focused");

// 5) Reopen keyboard, then blur and dismiss to URL-bar-visible height (859px, 56px below 915px).
ctx.innerHeight = 605;
fakeVV.height = 605;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), true, "reopening Android keyboard re-enables .is-kb-open");

superInput.blur();
doc.dispatch("focusout", { target: superInput });
// Mid-dismiss frame (740px, still >100px below 915px): keeps baseline & is-kb-open.
ctx.innerHeight = 740;
fakeVV.height = 740;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 915, "mid-dismiss keeps narrowBaseH");
assert.equal(appEl.classList.contains("is-kb-open"), true, "mid-dismiss keeps .is-kb-open");

// Final dismiss frame with address bar shown (859px, drop 56px < 100px): clears is-kb-open and refreshes baseline.
ctx.innerHeight = 859;
fakeVV.height = 859;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), false, "address-bar recovery clears .is-kb-open");
assert.equal(T.getNarrowBaseH(), 859, "unfocused address-bar recovery updates narrowBaseH to 859");

// Address bar collapses again on scroll (859 -> 915): baseline rises to 915.
ctx.innerHeight = 915;
fakeVV.height = 915;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 915, "viewport growth raises narrowBaseH back to 915");
assert.equal(appEl.classList.contains("is-kb-open"), false, "viewport growth never triggers .is-kb-open");

// 6) Unfocused narrow resize (e.g. Android split-screen or desktop narrow window drag) must NOT falsely trigger .is-kb-open.
advanceTimers(800);
ctx.innerHeight = 450;
fakeVV.height = 450;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(T.getNarrowBaseH(), 450, "unfocused narrow shrink refreshes narrowBaseH");
assert.equal(appEl.classList.contains("is-kb-open"), false, "unfocused narrow shrink does not falsely set .is-kb-open");

// 7) Blur into Android split-screen: 380ms blur watchdog heals is-kb-open and refreshes narrowBaseH so follow-up setVH stays clean.
ctx.innerHeight = 915;
fakeVV.height = 915;
fakeVV.dispatch("resize");
flushRAF();
superInput.focus();
doc.dispatch("focusin", { target: superInput });
ctx.innerHeight = 605;
fakeVV.height = 605;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), true, "keyboard open before split-screen transition");
superInput.blur();
doc.dispatch("focusout", { target: superInput });
ctx.innerHeight = 450;
fakeVV.height = 450;
fakeVV.dispatch("resize");
flushRAF();
advanceTimers(420);
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), false, "blur watchdog clears .is-kb-open on split-screen shrink");
assert.equal(T.getNarrowBaseH(), 450, "blur watchdog refreshes narrowBaseH to current innerHeight");
T.setVH();
assert.equal(appEl.classList.contains("is-kb-open"), false, "follow-up setVH stays false after split-screen watchdog reset");

// 8) Narrow-to-narrow rotation (375x667 <-> 667x375) updates narrowBaseH and detects landscape keyboard.
ctx.innerWidth = 375; ctx.innerHeight = 667; fakeVV.width = 375; fakeVV.height = 667;
T.setVH();
assert.equal(T.getNarrowBaseH(), 667, "portrait 375x667 sets narrowBaseH=667");
assert.equal(appEl.classList.contains("is-kb-open"), false);

ctx.dispatchEvent({ type: "orientationchange" });
ctx.innerWidth = 667; ctx.innerHeight = 375; fakeVV.width = 667; fakeVV.height = 375;
flushRAF();
assert.equal(T.getNarrowBaseH(), 375, "narrow landscape rotation resets narrowBaseH=375");
assert.equal(appEl.classList.contains("is-kb-open"), false, "narrow landscape rotation does not falsely set .is-kb-open");

superInput.focus();
doc.dispatch("focusin", { target: superInput });
ctx.innerHeight = 200; fakeVV.height = 200;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), true, "narrow landscape keyboard triggers .is-kb-open");
superInput.blur();
doc.dispatch("focusout", { target: superInput });
advanceTimers(800);

// 9) Narrow <-> Wide (iPadOS 1194x834) clears narrowBaseH in wide mode and preserves iPad keyboard contract.
ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0;
appEl.clientHeight = 834;
T.setVH();
assert.equal(T.getNarrowBaseH(), 0, "wide mode clears narrowBaseH");
assert.equal(appEl.style.height, "", "iPad wide mode never locks #app.style.height");

superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 494;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), true, "iPad vv-only shrink sets .is-kb-open");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "340px", "iPad vv-only sets --kb-inset=340px");

ctx.innerHeight = 494; appEl.clientHeight = 494;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "iPad layout-shrink keeps --kb-inset=0px");
assert.equal(appEl.classList.contains("is-kb-open"), true, "iPad layout-shrink still sets .is-kb-open via lastBaseH");

superInput.blur();
doc.dispatch("focusout", { target: superInput });
ctx.innerHeight = 834; appEl.clientHeight = 834; fakeVV.height = 834;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), false, "iPad restore clears .is-kb-open");

// Return to narrow iPhone Safari (vv-only shrink) verifies iOS path stays intact.
ctx.innerWidth = 420; ctx.innerHeight = 912; fakeVV.width = 420; fakeVV.height = 912; fakeVV.offsetTop = 0;
T.setVH();
assert.equal(T.getNarrowBaseH(), 912, "returning to narrow restores narrowBaseH=912");
superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 556;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(appEl.classList.contains("is-kb-open"), true, "iOS Safari vv-only shrink sets .is-kb-open");
assert.equal(appEl.style.height, "556px", "iOS Safari vv-only sets #app height=556px");

console.log("OK: mobile keyboard narrowBaseH & iPad regression verified");
`

	out, err := runNodeScript(t, "..", jsTest, ".")
	if err != nil {
		t.Fatalf("mobile keyboard narrowBaseH runtime test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: mobile keyboard narrowBaseH & iPad regression verified") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
