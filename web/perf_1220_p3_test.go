package web

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPerf1220P3LazyPrefsBudgetThemeAndCoatFix verifies all three P3 items:
//  1. First-screen gzip budget (both BestCompression and DefaultCompression/wire)
//     stays within firstScreenGzipBudgetKiB after moving settings & plugin panels into
//     lazy /app-panels.js, and cold boot never eagerly loads /app-panels.js.
//  2. Theme switching reduces full-tree style recalc spikes by parking offscreen
//     chat rows via _themeSwitchParkFn/_themeSwitchUnparkFn, skipping parked/hidden
//     Mermaid re-renders in onRichVisualThemeChange, coalescing rapid toggles via rAF,
//     reconciling Mermaid cards on return via syncHtmlCardsOnShow, and isolating
//     settings cards & hidden notebook via CSS containment / content-visibility.
//  3. Coat palette cards reserve full title width for the default coat name without
//     truncation by positioning .coat-chk cleanly at bottom-right with tone clearance
//     and stepping down to 2 columns below 540px.
func TestPerf1220P3LazyPrefsBudgetThemeAndCoatFix(t *testing.T) {
	t.Parallel()

	// 1. First-screen gzip budget (firstScreenGzipBudgetKiB) for both gz9 (Best) and wire (Default).
	gzLen := func(b []byte, level int) int {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, level)
		if err != nil {
			t.Fatalf("NewWriterLevel(%d): %v", level, err)
		}
		_, _ = zw.Write(b)
		_ = zw.Close()
		return buf.Len()
	}
	var totalBest, totalDef int
	for _, name := range firstScreenFiles {
		b, err := ReadServed(FS, name)
		if err != nil {
			t.Fatalf("ReadServed(%s): %v", name, err)
		}
		totalBest += gzLen(b, gzip.BestCompression)
		totalDef += gzLen(b, gzip.DefaultCompression)
	}
	t.Logf("P3 first-screen total: gzBest=%.2f KiB (headroom %+.2f KiB) | gzDef(wire)=%.2f KiB (headroom %+.2f KiB)",
		float64(totalBest)/1024, firstScreenGzipBudgetKiB-float64(totalBest)/1024,
		float64(totalDef)/1024, firstScreenGzipBudgetKiB-float64(totalDef)/1024)
	if totalBest > firstScreenGzipBudgetKiB*1024 {
		t.Fatalf("first-screen gzBest = %.2f KiB, want <= %d KiB", float64(totalBest)/1024, firstScreenGzipBudgetKiB)
	}
	if totalDef > firstScreenGzipBudgetKiB*1024 {
		t.Fatalf("first-screen gzDef(wire) = %.2f KiB, want <= %d KiB", float64(totalDef)/1024, firstScreenGzipBudgetKiB)
	}

	// 2. CSS containment + Coat palette non-truncation rules in web/.
	cssStr := string(AppCSS())
	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			".prefs > .card { contain: layout style; }",
			".is-theme-settle,",
			".coat-opt.on .coat-tone { padding-right: 18px; }",
			"position: absolute; right: 8px; bottom: 8px;",
			"@container coat-pick (inline-size < 540px)",
			"@container coat-pick (inline-size < 360px)",
			".notepane.is-hidden:not(.is-dragging):not(.is-drag-dismissing)",
			"content-visibility: hidden;",
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing P3 CSS rule %q", pair.label, needle)
			}
		}
	}

	// 3. Runtime VM verification:
	//    - cold boot does NOT load app-panels.js;
	//    - openPrefs() lazy-loads app-panels.js, handles offline error + retry, and renders settings;
	//    - onRichVisualThemeChange skips parked Mermaid cards, coalesces rapid toggles, and
	//      syncHtmlCardsOnShow reconciles stale Mermaid cards on return.
	tmpDir := t.TempDir()
	appPath := filepath.Join(tmpDir, "app.js")
	panelsPath := filepath.Join(tmpDir, "app-panels.js")
	i18nPath := filepath.Join(tmpDir, "i18n.js")
	if err := os.WriteFile(appPath, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(panelsPath, AppPanelsJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	i18nBytes, err := rawFS.ReadFile("i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(i18nPath, i18nBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const panelsSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(process.argv[3], "utf8");

function makeClassList(initial = []) {
  const s = new Set(initial);
  return {
    add(...cs) { cs.forEach((c) => c && s.add(c)); },
    remove(...cs) { cs.forEach((c) => s.delete(c)); },
    toggle(c, f) { const on = f === undefined ? !s.has(c) : !!f; if (on) s.add(c); else s.delete(c); return on; },
    contains(c) { return s.has(c); },
  };
}

const bySel = new Map();
const injectedScripts = [];
function makeEl(id = "", tagName = "DIV", initialClasses = []) {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    innerHTML: "", textContent: "", value: "", hidden: false, disabled: false,
    dataset: {}, children: [], style: { setProperty() {}, removeProperty() {} },
    classList: makeClassList(initialClasses),
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) { for (const fn of (listeners.get(t) || [])) fn({ target: el, preventDefault() {}, ...ev }); },
    querySelector(sel) {
      if (sel.includes("[open]")) return null;
      return getEl(sel);
    },
    querySelectorAll: () => [],
    closest: () => null,
    append() {},
    appendChild(child) {
      if (child.tagName === "SCRIPT") injectedScripts.push(child);
      return child;
    },
    removeChild() {},
    remove() {},
    contains() { return false; },
    focus() {},
    blur() {},
    get offsetHeight() { return 800; },
  };
  return el;
}

const getEl = (sel) => {
  if (!bySel.has(sel)) bySel.set(sel, makeEl(sel.replace(/^#/, "")));
  return bySel.get(sel);
};
const appScriptEl = makeEl("", "SCRIPT");
appScriptEl.setAttribute("src", "/app.js?v=perf1220");

const rootEl = makeEl("html", "HTML");
const headEl = makeEl("head", "HEAD");
const bodyEl = makeEl("body", "BODY");
const prefsBody = getEl("#prefs-body");
const calicoView = getEl("#v-calico");

const mermaidCards = [];
let winListeners = new Map();
let rafSeq = 0;
const rafQueue = new Map();
const storage = new Map();

const doc = {
  hidden: false, visibilityState: "visible", hasFocus: () => true,
  documentElement: rootEl, head: headEl, body: bodyEl,
  getElementById: (id) => getEl("#" + id),
  querySelector(sel) {
    if (sel === 'script[src*="app.js"]') return appScriptEl;
    if (sel.includes("[open]")) return null;
    return getEl(sel);
  },
  querySelectorAll(sel) {
    if (sel === ".rv-mermaid.is-ready") return mermaidCards;
    return [];
  },
  createElement(tag) { return makeEl("", tag.toUpperCase()); },
  addEventListener() {}, removeEventListener() {},
};

const ctx = {
  console, setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {}, URL, URLSearchParams,
  innerWidth: 1440, innerHeight: 900,
  performance: { now: () => 10 },
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
  history: { replaceState() {}, pushState() {} },
  navigator: { platform: "MacIntel", userAgent: "node", language: "en-US", languages: ["en-US"] },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  requestAnimationFrame(cb) { const id = ++rafSeq; rafQueue.set(id, cb); return id; },
  cancelAnimationFrame(id) { rafQueue.delete(id); },
  addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) { for (const fn of (winListeners.get(ev.type) || [])) fn(ev); },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  HTMLDialogElement: class HTMLDialogElement {},
  CSS: { escape: (s) => s, supports: () => true },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; },
  fetch: async () => ({ ok: true, status: 200, text: async () => "{}", json: async () => ({}) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
const hook = [
  "  globalThis.__P3 = {",
  "    isAppPanelsLoaded, openPrefs, renderPrefs, applyLook, store,",
  "    setView: (v) => { view = v; },",
  "    setThemeParkHooks: (parkFn, unparkFn) => { _themeSwitchParkFn = parkFn; _themeSwitchUnparkFn = unparkFn; },",
  "    onRichVisualThemeChange, syncHtmlCardsOnShow,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "app.js" });
const P3 = ctx.__P3;

function flushOneRAF() {
  const entries = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, cb] of entries) cb();
}

(async () => {
  // 3a) Cold boot keeps app-panels.js unloaded with zero injected script tags.
  assert.equal(P3.isAppPanelsLoaded(), false, "cold boot must not load app-panels.js");
  assert.equal(injectedScripts.length, 0, "cold boot must not inject lazy panels script");

  // 3b) openPrefs() injects /app-panels.js?v=perf1220; offline failure shows retry; retry mounts & renders.
  P3.setView("prefs");
  P3.openPrefs();
  assert.equal(injectedScripts.length, 1, "openPrefs must inject app-panels.js on demand");
  assert.equal(injectedScripts[0].src, "/app-panels.js?v=perf1220", "app-panels.js inherits ?v= cache buster");
  assert.ok(prefsBody.innerHTML.includes("panel-intro"), "loading placeholder shown while fetching app-panels.js");

  // Simulate network failure on first load -> retry card rendered
  injectedScripts[0].dispatch("error");
  await new Promise((r) => setImmediate(r));
  assert.equal(P3.isAppPanelsLoaded(), false);
  assert.ok(prefsBody.innerHTML.includes('data-act="retry-prefs-panels"'), "offline failure must show retry button");

  // Retry succeeds -> mounts app-panels.js & renders full appearance tab with the default Calico coat
  P3.openPrefs();
  assert.equal(injectedScripts.length, 2, "retry injects fresh app-panels.js script tag");
  vm.runInContext(panelsSrc, ctx, { filename: "app-panels.js" });
  injectedScripts[1].dispatch("load");
  await new Promise((r) => setImmediate(r));
  assert.equal(P3.isAppPanelsLoaded(), true, "retry must register app-panels.js");
  assert.ok(prefsBody.innerHTML.includes('data-pref="coat"'), "loaded settings panel must render coat palette");
  assert.ok(prefsBody.innerHTML.includes('<span>Calico</span><span class="coat-def">'), "English coat palette renders the default Calico coat");

  // 3c) Theme switch calls _themeSwitchParkFn before freezing and _themeSwitchUnparkFn after 2nd rAF.
  let parkCalls = 0, unparkCalls = 0;
  const fakeSc = { id: "calico-scroller" };
  P3.setThemeParkHooks(
    () => { parkCalls++; return fakeSc; },
    (sc) => { assert.equal(sc, fakeSc); unparkCalls++; }
  );
  P3.store.set("theme", "dark");
  P3.applyLook();
  assert.equal(parkCalls, 1, "theme switch must invoke offscreen row park hook");
  assert.equal(unparkCalls, 0, "unpark waits until transition-freeze ends");
  flushOneRAF();
  assert.equal(unparkCalls, 0, "unpark still waits on 1st rAF");
  flushOneRAF();
  assert.equal(unparkCalls, 1, "unpark runs cleanly after 2nd rAF");

  // 3d) Parked Mermaid card is skipped during theme switches and reconciled only on syncHtmlCardsOnShow.
  let parkedCardQueried = 0;
  let parkedFlag = true;
  const fakeCard = {
    dataset: { rvKind: "mermaid", rvHash: "h1", rvTheme: "light", rvRendered: "light:d:h1" },
    classList: makeClassList(["rv-card", "rv-mermaid", "is-ready"]),
    isConnected: true,
    closest(sel) { return parkedFlag && sel.includes(".is-parked") ? calicoView : null; },
    querySelector(sel) {
      if (sel === ".rv-source code") { parkedCardQueried++; return { textContent: "" }; }
      return null;
    },
  };
  mermaidCards.push(fakeCard);
  calicoView.querySelectorAll = (sel) => (sel === ".rv-mermaid.is-ready" ? mermaidCards : []);

  P3.store.set("theme", "light");
  P3.applyLook();
  P3.store.set("theme", "dark");
  P3.applyLook();
  flushOneRAF();
  flushOneRAF();
  assert.equal(parkedCardQueried, 0, "parked Mermaid card must NOT re-render while theme toggles in Settings");

  // Returning to #/calico (unparked) reconciles the stale Mermaid card once with the final theme.
  parkedFlag = false;
  P3.syncHtmlCardsOnShow(calicoView);
  assert.equal(parkedCardQueried, 1, "returning to #/calico must reconcile stale Mermaid card");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, tmpDir, script, appPath, panelsPath, i18nPath); err != nil {
		t.Fatalf("P3 VM verification failed: %v\n%s", err, string(out))
	}
}
