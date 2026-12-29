package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAuto5TabsV3StaticContracts pins the restored lightweight 770dbf2 Automation
// 5-tab chassis + softened typography (#t24675 / #t24677) in web/:
//  1. Left-aligned 52px #v-auto .d-head + minimal 4-line capsule .tabs (no .auto-tabs-bar).
//  2. Centered 820px .auto-body (960px .is-integrations) + unified 14px white .card.
//  3. Restrained 500/400 font weights and 13px-13.5px sizing across all 5 tabs.
//  4. Zero leftover 09-automation-v3.css heavy override shells (.auto-seg, .set-box, #mem-shell).
//  5. Lossless preservation of OKR card, Proactive Check-in, Router quota fallback,
//     local plugins web_url, and Pals timeline.
func TestAuto5TabsV3StaticContracts(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	contains := func(haystack, needle, msg string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("missing contract %q: %s", needle, msg)
		}
	}
	notContains := func(haystack, needle, msg string) {
		t.Helper()
		if strings.Contains(haystack, needle) {
			t.Errorf("unexpected leftover v3 bloat %q: %s", needle, msg)
		}
	}

	prefix := "web"
	html := read(filepath.Join(prefix, "index.html"))
	css := read(filepath.Join(prefix, "app.css"))
	appBytes, err := readWebAllAppJS(filepath.Join(root, prefix))
	if err != nil {
		t.Fatalf("read %s app+panels: %v", prefix, err)
	}
	app := string(appBytes)

	// 1. HTML shell: one shared #prefs-tabs bar with 4 tabs (memory · timers · inbox · integrations).
	contains(html, `<div class="tabs" id="prefs-tabs" role="tablist"`, prefix+" keeps one shared #prefs-tabs bar")
	for _, tab := range []string{"memory", "timers", "inbox", "integrations"} {
		contains(html, `role="tab" data-tab="`+tab+`"`, prefix+" tab "+tab+" carries role=tab")
	}
	for _, removedTab := range []string{"settings"} {
		notContains(html, `role="tab" data-tab="`+removedTab+`"`, prefix+" automation tabs must omit "+removedTab)
	}
	notContains(html, `<div class="auto-tabs-bar">`, prefix+" must not wrap #auto-tabs in removed .auto-tabs-bar")
	notContains(html, `id="auto-tab-inbox-cnt"`, prefix+" must not carry removed #auto-tab-inbox-cnt badge")
	notContains(html, `id="mem-reader-dialog"`, prefix+" must not carry removed #mem-reader-dialog")

	// 2. CSS: 770dbf2 lightweight chassis + softened 500/400 typography + preserved feature styles.
	for _, needle := range []string{
		"#v-auto .d-head { min-height: 52px; flex: none; }",
		"#v-auto .d-head .d-name { font-size: 13.5px; font-weight: 500; }",
		".tabs button { flex: none; border: 0; background: transparent; padding: 6px 12px; border-radius: 8px; color: var(--fg-2); font-size: 13px; white-space: nowrap; }",
		".tabs button.on { background: var(--st-tint-strong); color: var(--fg); font-weight: 550; }",
		"calc((100% - 820px) / 2)",
		".card { border: 1px solid var(--line); border-radius: 14px; background: var(--bg);",
		".card-h { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 12px 16px; border-bottom: 1px solid var(--line); font-weight: 500; font-size: 13px; }",
		".set-sec header h4 { margin: 0; font-size: 13.5px; font-weight: 500; }",
		".set-sec label { display: grid; gap: 6px; align-content: start; font-size: 12.5px; font-weight: 400;",
		".set-grid.three {",
		".set-fallback-row {",
		".chp-fallback-bar {",
		".mem-chev {",
		".mem-mod {",
		".int-web-link",
		"@media (forced-colors: active)",
	} {
		contains(css, needle, prefix+" app.css restored 770dbf2 contract")
	}
	for _, removed := range []string{
		"--auto-col: 792px;",
		"#v-auto .auto-tabs-bar",
		".auto-seg {",
		"#v-auto .set-box {",
		"#v-auto .mem-shell {",
		"dialog.mem-reader-dialog {",
		".mem-okr-row {",
		"#v-auto .int-grid.is-two {",
	} {
		notContains(css, removed, prefix+" app.css must strip removed 09-automation-v3.css bloat")
	}

	// 3. JS: keeps all post-770dbf2 features cleanly wired while removing v3 segmented/reader bloat.
	for _, needle := range []string{
		"function syncAutoTabsUI(activeTab)",
		"function routerFallbackFieldHTML(s)",
		"function pluginCanOpenWeb(p)",
		"proactive_checkin",
		`class="set-grid three"`,
		`input type="checkbox" switch class="set-switch"`,
	} {
		contains(app, needle, prefix+" app.js preserved feature contract")
	}
	for _, removed := range []string{
		"function pickShouldUseSeg(sel)",
		"function ensureAutoSeg(sel, b)",
		"function openMemoryReader(",
		"function parseOkrSummary(",
		"function okrPreviewHTML(",
		`class="set-box"`,
		`class="int-grid is-two"`,
	} {
		notContains(app, removed, prefix+" app.js must strip removed v3 shell code")
	}
}

// TestAuto5TabsV3SelectorBehaviorJS exercises the restored lightweight enhance/syncPick
// select helpers and syncAutoTabsUI from web/app.js inside a Node VM sandbox.
func TestAuto5TabsV3SelectorBehaviorJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const root = process.argv[1];
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppJS(root);

function extractFn(src, name) {
  const start = src.indexOf("function " + name + "(");
  assert.ok(start >= 0, "missing function " + name);
  let i = src.indexOf("{", start);
  let depth = 0;
  let inStr = null;
  let esc = false;
  for (; i < src.length; i++) {
    const ch = src[i];
    if (inStr) {
      if (esc) { esc = false; continue; }
      if (ch === "\\") { esc = true; continue; }
      if (ch === inStr) inStr = null;
      continue;
    }
    if (ch === "'" || ch === '"' || ch === String.fromCharCode(96)) { inStr = ch; continue; }
    if (ch === "{") depth++;
    else if (ch === "}") {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error("unterminated function " + name);
}

const fns = [
  extractFn(appSrc, "syncPick"),
  extractFn(appSrc, "enhance"),
  extractFn(appSrc, "syncSettingsTabs"),
  extractFn(appSrc, "syncAutoTabsUI"),
].join("\n\n");

function makeEl(tag) {
  const attrs = new Map();
  const listeners = new Map();
  const cls = new Set();
  const el = {
    tagName: tag.toUpperCase(),
    type: "",
    className: "",
    title: "",
    hidden: false,
    disabled: false,
    tabIndex: 0,
    dataset: {},
    _innerHTML: "",
    _siblings: [],
    classList: {
      add: (...c) => c.forEach((x) => x && cls.add(x)),
      remove: (...c) => c.forEach((x) => cls.delete(x)),
      toggle: (c, f) => { const on = f === undefined ? !cls.has(c) : !!f; if (on) cls.add(c); else cls.delete(c); return on; },
      contains: (c) => cls.has(c),
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    after(node) { el._siblings.push(node); },
    querySelector(sel) {
      if (sel === ".pv") {
        if (!el._pv) el._pv = makeEl("span");
        return el._pv;
      }
      return null;
    },
  };
  Object.defineProperty(el, "innerHTML", {
    get() { return el._innerHTML; },
    set(html) { el._innerHTML = String(html); },
  });
  return el;
}

function makeSelect(opts, dataset = {}, value) {
  const sel = makeEl("select");
  sel.dataset = { ...dataset };
  sel.options = opts.map((o) => ({
    value: o.value,
    textContent: o.label,
    disabled: !!o.disabled,
    dataset: o.dataset || {},
  }));
  sel.value = value !== undefined ? value : (opts[0]?.value ?? "");
  Object.defineProperty(sel, "selectedOptions", {
    get() {
      const hit = sel.options.find((o) => o.value === sel.value);
      return hit ? [hit] : [];
    },
  });
  return sel;
}

const tabBtns = ["memory", "timers", "inbox", "integrations"].map((tab) => {
  const b = makeEl("button");
  b.dataset.tab = tab;
  return b;
});
const pref = makeEl("button");
pref.dataset.prefsTab = "notify";
tabBtns.push(pref);

const sandbox = {
  document: {
    activeElement: null,
    createElement: (t) => makeEl(t),
  },
  view: "auto", prefsTabsEl: {}, focusSettingsTab: false, $: () => null,
  $$: (sel) => (sel === "#prefs-tabs button" ? tabBtns : []),
  esc: (s) => String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"),
  optIcon: () => "",
  pickOpen: null,
  closePick: () => {},
  openPick: () => {},
};

vm.runInNewContext(fns + "\n;globalThis.__exp = { syncPick, enhance, syncAutoTabsUI };", sandbox);
const { syncPick, enhance, syncAutoTabsUI } = sandbox.__exp;

// 1. Compact select uses clean 770dbf2 single-chevron dropdown without segmented-control bloat.
const modelSel = makeSelect([
  { value: "sonnet", label: "Sonnet" },
  { value: "opus", label: "Opus" },
  { value: "haiku", label: "Haiku" },
], { pick: "compact" }, "sonnet");
enhance(modelSel);
assert.equal(modelSel._pick.hidden, false);
assert.equal(modelSel._seg, undefined);
assert.doesNotMatch(modelSel._pick.innerHTML, /pc-ud/, "restored select uses clean single chevron");
assert.equal(modelSel._pick._pv.innerHTML, '<span class="pt">Sonnet</span>');

modelSel.value = "opus";
modelSel.disabled = true;
syncPick(modelSel);
assert.equal(modelSel._pick._pv.innerHTML, '<span class="pt">Opus</span>');
assert.equal(modelSel._pick.disabled, true);

// 2. Composer chip keeps compact chip styling.
const chipSel = makeSelect([{ value: "a", label: "A" }, { value: "b", label: "B" }], { pick: "chip" }, "a");
enhance(chipSel);
assert.match(chipSel._pick.className, /\bpick\b.*\bchip\b/);

// 3. syncAutoTabsUI toggles .on, aria-selected, and roving tabIndex across all 5 tabs.
syncAutoTabsUI("integrations");
for (const b of tabBtns) {
  const isInt = b.dataset.tab === "integrations";
  assert.equal(b.classList.contains("on"), isInt);
  assert.equal(b.getAttribute("aria-selected"), isInt ? "true" : "false");
  assert.equal(b.tabIndex, isInt ? 0 : -1);
}
`
	if out, err := runNodeScript(t, jsTest, root); err != nil {
		t.Fatalf("selector behavior contract failed: %v\n%s", err, string(out))
	}
}
