package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThemeSwitchAtomicTransitionAndInPlaceUI(t *testing.T) {
	t.Parallel()

	cssStr := string(AppCSS())

	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			":root.is-theme-switching *,",
			":root.is-theme-switching *::before,",
			":root.is-theme-switching *::after { transition: none !important; }",
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing transition-freeze rule %q", pair.label, needle)
			}
		}
	}

	tmpDir := t.TempDir()
	prefsPath := filepath.Join(tmpDir, "11b-prefs-ui.js")
	prefsBytes, err := os.ReadFile(filepath.Join("js", "11b-prefs-ui.js"))
	if err != nil {
		t.Fatalf("read js/11b-prefs-ui.js: %v", err)
	}
	if err := os.WriteFile(prefsPath, prefsBytes, 0o600); err != nil {
		t.Fatalf("write temp 11b-prefs-ui.js: %v", err)
	}
	panelPath := filepath.Join(tmpDir, "11p-prefs-panel.js")
	panelBytes, err := os.ReadFile(filepath.Join("js", "11p-prefs-panel.js"))
	if err != nil {
		t.Fatalf("read js/11p-prefs-panel.js: %v", err)
	}
	if err := os.WriteFile(panelPath, panelBytes, 0o600); err != nil {
		t.Fatalf("write temp 11p-prefs-panel.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const src = fs.readFileSync(process.argv[1], "utf8");
const panelSrc = fs.readFileSync(process.argv[2], "utf8");

function sliceBetween(text, startNeedle, endNeedle) {
  const s = text.indexOf(startNeedle);
  assert.ok(s >= 0, "missing start needle: " + startNeedle);
  const e = text.indexOf(endNeedle, s);
  assert.ok(e > s, "missing end needle: " + endNeedle);
  return text.slice(s, e);
}

const applyLookSrc = sliceBetween(src, "  let lookReady = 0, themeRAF = 0", "  darkMQ.addEventListener");
const syncCoatSrc = sliceBetween(src, "  function syncCoatPickerUI(", "  function syncDispatchBarSwitchUI()");
const selectCoatSrc = sliceBetween(src, "  function selectCoatPref(", "  }\n  applyLook();") + "  }\n";
const clickBranchSrc = sliceBetween(panelSrc, '      const key = b.closest("[data-pref]").dataset.pref, v = b.dataset.v;', "    }\n    renderPrefs();");

const events = [];
const classes = new Set();
let rafSeq = 0;
const rafQueue = new Map();
const cancelledRAFs = [];
let offsetHeightReads = 0;
let renderPrefsCalls = 0;
let sigSeq = 0;
const syncCalls = [];
const data = { theme: "system", coat: "border-calico", font: "sans", text: "normal" };

function makeBtn(v, extra = {}) {
  const cls = new Set();
  const attrs = new Map();
  return {
    dataset: { v },
    tabIndex: -1,
    classList: {
      toggle(name, on) {
        if (on === undefined) {
          if (cls.has(name)) { cls.delete(name); return false; }
          cls.add(name); return true;
        }
        if (on) cls.add(name); else cls.delete(name);
        return !!on;
      },
      contains(name) { return cls.has(name); },
    },
    setAttribute(k, val) { attrs.set(k, String(val)); },
    getAttribute(k) { return attrs.get(k); },
    focus() {},
    ...extra,
  };
}

const themeBtns = [makeBtn("system"), makeBtn("light"), makeBtn("dark")];
themeBtns[0].classList.toggle("on", true);
const coatBtns = [makeBtn("border-calico"), makeBtn("shiba"), makeBtn("husky")];
coatBtns[0].classList.toggle("on", true);

let hasThemeSeg = true;
let hasCoatPick = true;
let innerHTMLWrites = 0;
const prefsBody = {
  _prefsSig: "sig-0",
  set innerHTML(_v) { innerHTMLWrites++; },
  get innerHTML() { return ""; },
  querySelector(sel) {
    if (sel === '.seg[data-pref="theme"]') {
      return hasThemeSeg ? { querySelectorAll: () => themeBtns } : null;
    }
    if (sel === '.coat-pick[data-pref="coat"]') {
      return hasCoatPick ? { querySelectorAll: () => coatBtns } : null;
    }
    return null;
  },
};

const rootDataset = {};
const root = {
  dataset: rootDataset,
  style: {},
  classList: {
    add(c) { classes.add(c); events.push("add:" + c); },
    remove(c) { classes.delete(c); events.push("remove:" + c); },
    contains(c) { return classes.has(c); },
  },
  get offsetHeight() {
    offsetHeightReads++;
    events.push("flush:offsetHeight:frozen=" + classes.has("is-theme-switching"));
    return 900;
  },
};

const metaCS = { content: "", setAttribute(_k, v) { this.content = v; } };
const ctx = {
  document: {
    documentElement: root,
    body: { style: {} },
  },
  $: (sel) => {
    if (sel === 'meta[name="color-scheme"]') return metaCS;
    if (sel === "#prefs-body") return prefsBody;
    return null;
  },
  prefs: {
    theme: () => data.theme,
    coat: () => data.coat,
    font: () => data.font,
    text: () => data.text,
  },
  store: {
    set(k, v) { data[k] = v; events.push("store:" + k + "=" + v); },
    get(k, d) { return k in data ? data[k] : d; },
  },
  darkMQ: { matches: false },
  syncThemeColor(t, dark, c) {
    events.push("syncThemeColor:" + t + ":" + (dark ? "dark" : "light") + ":" + c + ":frozen=" + classes.has("is-theme-switching"));
  },
  dispatchEvent(ev) { events.push("event:" + ev.type); },
  Event: class Event { constructor(type) { this.type = type; } },
  requestAnimationFrame(cb) {
    const id = ++rafSeq;
    rafQueue.set(id, cb);
    return id;
  },
  cancelAnimationFrame(id) {
    cancelledRAFs.push(id);
    rafQueue.delete(id);
  },
  COAT_BY_ID: new Map([["border-calico", {}], ["shiba", {}], ["husky", {}]]),
  normalizeCoatPref: (v) => (["border-calico", "shiba", "husky"].includes(v) ? v : "border-calico"),
  computePrefsSig: () => "sig-" + (++sigSeq),
  renderPrefs: () => { renderPrefsCalls++; },
  syncUIPrefsPatch: (patch) => { syncCalls.push(patch); return Promise.resolve(); },
  syncThreadComposerHint: () => {},
  setMode: () => {},
  window: {},
  CSS: { escape: (s) => s },
};
vm.createContext(ctx);
vm.runInContext(
  applyLookSrc + "\n" +
  syncCoatSrc + "\n" +
  selectCoatSrc + "\n" +
  "function handlePrefClick(b) {\n" +
  clickBranchSrc + "\n" +
  "  renderPrefs();\n" +
  "}\n" +
  "this.__T = { applyLook, syncCoatPickerUI, selectCoatPref, handlePrefClick };\n",
  ctx
);

function flushOneRAF() {
  const entries = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, cb] of entries) cb();
}

// 1. Cold boot: zero transition-freeze class, zero forced reflow, zero rAF.
ctx.__T.applyLook();
assert.equal(classes.has("is-theme-switching"), false, "cold boot must not add is-theme-switching");
assert.equal(offsetHeightReads, 0, "cold boot must not force layout flush");
assert.equal(rafQueue.size, 0, "cold boot must not schedule rAF");
assert.equal(events.some((e) => e.startsWith("add:")), false, "cold boot must not touch root classList");

// 2. Switching theme adds is-theme-switching before syncThemeColor, flushes offsetHeight while active,
//    clears on double rAF, and updates segmented buttons in place without renderPrefs().
events.length = 0;
ctx.__T.handlePrefClick({
  dataset: { v: "dark" },
  closest: () => ({ dataset: { pref: "theme" } }),
});
assert.equal(classes.has("is-theme-switching"), true, "theme switch must keep is-theme-switching active for first frame");
assert.equal(events.indexOf("add:is-theme-switching") < events.findIndex((e) => e.startsWith("syncThemeColor:")), true, "class must be added before theme/color mutations");
assert.equal(events.some((e) => e === "syncThemeColor:dark:dark:border-calico:frozen=true"), true, "syncThemeColor must run while transitions are frozen");
assert.equal(events.some((e) => e === "flush:offsetHeight:frozen=true"), true, "offsetHeight flush must run while transitions are frozen");
assert.equal(renderPrefsCalls, 0, "theme switch must not rebuild #prefs-body via renderPrefs");
assert.equal(innerHTMLWrites, 0, "theme switch must not rewrite #prefs-body.innerHTML");
assert.equal(themeBtns[0].classList.contains("on"), false);
assert.equal(themeBtns[1].classList.contains("on"), false);
assert.equal(themeBtns[2].classList.contains("on"), true);
assert.notEqual(prefsBody._prefsSig, "sig-0", "syncThemePickerUI must refresh _prefsSig");

// First rAF keeps class active; second rAF removes it.
flushOneRAF();
assert.equal(classes.has("is-theme-switching"), true, "class must stay active after 1st rAF");
flushOneRAF();
assert.equal(classes.has("is-theme-switching"), false, "class must be removed after 2nd rAF");

// 3. Rapid coat switches cancel the previous rAF and update coat picker in place.
ctx.__T.handlePrefClick({
  dataset: { v: "shiba" },
  closest: () => ({ dataset: { pref: "coat" } }),
});
const firstQueuedId = [...rafQueue.keys()][0];
assert.ok(firstQueuedId > 0);
ctx.__T.handlePrefClick({
  dataset: { v: "husky" },
  closest: () => ({ dataset: { pref: "coat" } }),
});
assert.equal(cancelledRAFs.includes(firstQueuedId), true, "rapid coat switch must cancel previous rAF");
assert.equal(classes.has("is-theme-switching"), true);
assert.equal(renderPrefsCalls, 0, "coat switch must not rebuild #prefs-body via renderPrefs");
assert.equal(coatBtns[2].classList.contains("on"), true);
assert.equal(coatBtns[2].getAttribute("aria-checked"), "true");
assert.equal(coatBtns[0].classList.contains("on"), false);
flushOneRAF();
assert.equal(classes.has("is-theme-switching"), true);
flushOneRAF();
assert.equal(classes.has("is-theme-switching"), false);

// 4. Fallback when .seg[data-pref="theme"] is absent still triggers renderPrefs().
hasThemeSeg = false;
ctx.__T.handlePrefClick({
  dataset: { v: "light" },
  closest: () => ({ dataset: { pref: "theme" } }),
});
assert.equal(renderPrefsCalls, 1, "missing theme seg must fall back to renderPrefs()");
`

	if out, err := runNodeScript(t, tmpDir, script, prefsPath, panelPath); err != nil {
		t.Fatalf("theme switch regression failed: %v\n%s", err, string(out))
	}
}
