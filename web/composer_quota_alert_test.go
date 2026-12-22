package web

import (
	"os"
	"strings"
	"testing"
)

func TestComposerLowQuotaLightAlert(t *testing.T) {
	t.Parallel()

	indexBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	quotaCSSBytes, err := os.ReadFile("quota.css")
	if err != nil {
		t.Fatalf("read web/quota.css: %v", err)
	}
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}

	indexHTML := string(indexBytes)
	quotaCSS := string(quotaCSSBytes)
	i18nJS := string(i18nBytes)

	// 1. Static HTML / CSS / bilingual guardrails
	if !strings.Contains(indexHTML, `id="super-quota-alert" aria-controls="quota-popover" aria-expanded="false" hidden`) {
		t.Fatal("web/index.html missing hidden #super-quota-alert trigger inside #super-composer .cbar")
	}
	if !strings.Contains(indexHTML, `<div class="chips is-collapsed" id="t-bar" hidden>`) {
		t.Fatal("web/index.html must keep #t-bar hidden by default inside #super-composer .cbar")
	}
	if !strings.Contains(indexHTML, `id="t-quota" aria-controls="quota-popover" aria-expanded="false" hidden`) {
		t.Fatal("web/index.html missing hidden #t-quota trigger inside #t-bar")
	}
	for _, want := range []string{
		".cbar-quota-alert {",
		"height: 24px;",
		"border: 0;",
		"background: transparent;",
		"box-shadow: none;",
		"@starting-style {",
		".cbar-quota-alert:not([hidden]) {",
		"opacity: 0;",
		".cbar-quota-alert.is-exhausted {",
		"font-variant-numeric: tabular-nums;",
		"@media (orientation: landscape) and (min-width: 480px) and (max-width: 760px) and (max-height: 440px) and (pointer: coarse) {",
		"@media (min-width: 761px) and (max-height: 700px) and (pointer: coarse) {",
		".app.is-kb-open #super-composer .cbox > .cbar > .cbar-quota-alert {",
		"order: 3;",
	} {
		if !strings.Contains(quotaCSS, want) {
			t.Errorf("web/quota.css missing expected composer alert rule %q", want)
		}
	}
	for _, k := range []string{
		"quota.composerLow",
		"quota.composerExhausted",
		"quota.composerClickHint",
	} {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", k, n)
		}
	}

	// 2. Runtime Node VM behavioral contracts against real quota.js + i18n.js
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const jsSrc = fs.readFileSync("quota.js", "utf8");
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => x && s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => {
      const on = f === undefined ? !s.has(x) : !!f;
      if (on) s.add(x); else s.delete(x);
      return on;
    },
    contains: (x) => s.has(x),
  };
}

function makeEl(id = "") {
  const attrs = new Map(), styles = new Map(), listeners = new Map();
  let popOpen = false;
  let rect = { left: 72, right: 170, top: 740, bottom: 764, width: 98, height: 24 };
  const el = {
    id, textContent: "", innerHTML: "", title: "", hidden: id === "#super-quota-alert", disabled: false,
    isConnected: true, offsetParent: {},
    classList: makeClassList(),
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    dispatch(type, ev = {}) {
      for (const fn of (listeners.get(type) || []).slice()) {
        fn({ type, target: el, currentTarget: el, button: 0, isPrimary: true, pointerType: "mouse", preventDefault() {}, stopPropagation() {}, ...ev });
      }
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() {
      popOpen = true;
      el.dispatch("toggle", { newState: "open", oldState: "closed" });
    },
    hidePopover() {
      popOpen = false;
      el.dispatch("toggle", { newState: "closed", oldState: "open" });
    },
    getBoundingClientRect() { return el.hidden ? { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0 } : rect; },
    setRect(r) { rect = r; },
    focus() { focusedEl = el; },
    contains(t) { return t === el; },
    closest() { return null; },
    querySelector() { return null; },
  };
  return el;
}

const nowMs = Date.parse("2026-12-10T10:00:00Z");
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}

let lang = "zh";
let narrowViewport = false;
let focusedEl = null;
const els = new Map();
const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
const ctx = {
  console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
  setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
  CSS: { supports: (q) => q === "position-area: block-start" },
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") ? narrowViewport : false }),
  localStorage: { getItem: (k) => (k === "calico.lang" ? JSON.stringify(lang) : null), setItem() {} },
  navigator: { language: "zh-CN" },
  document: {
    documentElement: { lang: "zh-CN", dataset: { lang: "zh" }, setAttribute() {} },
    querySelector: getEl,
    querySelectorAll: () => [],
    createElement: makeEl,
    body: { append() {} },
    addEventListener() {},
  },
};
ctx.window = {
  innerWidth: 1280, innerHeight: 800,
  localStorage: ctx.localStorage,
  navigator: ctx.navigator,
  addEventListener() {},
};
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx);
vm.runInContext(jsSrc, ctx);

const Q = ctx.window.__calicoQuota;
Q.init({ api: async () => ({ updated_at: "2026-12-10T10:00:00Z", agents: [] }), toast() {} });

const alertBtn = getEl("#super-quota-alert");
const alertText = getEl("#super-quota-alert-text");
const pop = getEl("#quota-popover");
const navBtn = getEl("#nav-quota");

// A) Healthy active engine (>= 20%, including exact boundary 20%) stays completely hidden
const snap20 = {
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 20 }] }] },
  ],
};
Q.onEvent(snap20);
Q.setContext({ kind: "codex", model: "gpt-5.4", source: "router" });
assert.equal(alertBtn.hidden, true, "20% boundary must keep composer alert hidden");
assert.equal(alertText.textContent, "", "hidden composer alert text must be empty");

// B) Unscoped empty active context with another engine at 5% MUST stay hidden (no global false alarm)
const snapGlobalLow = {
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 5 }] }] },
  ],
};
Q.onEvent(snapGlobalLow);
Q.setContext({ kind: "", model: "", source: "" });
assert.equal(alertBtn.hidden, true, "empty active context must not flash global low quota in composer");

// C) Fallback engine at 10% or 0% while active engine has no rolling quota MUST stay hidden
const snapFallbackLow = {
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 10 }] }] },
  ],
};
Q.onEvent(snapFallbackLow);
Q.setContext({ kind: "claude", model: "claude-sonnet-4-6", source: "router" });
assert.equal(alertBtn.hidden, true, "fallback engine low quota must NEVER light up composer alert");

// D) Multi-pool isolation: active model healthy (82%) while sibling pool exhausted (0%) stays hidden;
//    switching active model to exhausted pool lights up immediately.
const snapMultiPool = {
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    {
      kind: "agy", name: "Antigravity", status: "ok",
      display: { model_scoped: true, default: [{ pool: 1, window: 0 }], models: {
        "gemini-4-neon": { scoped: true, windows: [{ pool: 0, window: 0 }] },
        "claude-sonnet-4-6": { scoped: true, windows: [{ pool: 1, window: 0 }] },
      } },
      pools: [
        { group: "Gemini", models: ["gemini-4-neon"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 82 }] },
        { group: "Claude", models: ["claude-sonnet-4-6"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true, enforcing: true }] },
      ],
    },
  ],
};
Q.onEvent(snapMultiPool);
Q.setContext({ kind: "agy", model: "gemini-4-neon", source: "router" });
assert.equal(alertBtn.hidden, true, "healthy active model pool must keep composer alert hidden even when sibling pool is 0%");

Q.setContext({ kind: "agy", model: "claude-sonnet-4-6", source: "router" });
assert.equal(alertBtn.hidden, false, "exhausted active model pool must show composer alert");
assert.equal(alertBtn.classList.contains("is-exhausted"), true, "exhausted alert carries .is-exhausted");
assert.equal(alertBtn.classList.contains("is-low"), false, "exhausted alert does not carry .is-low");
assert.equal(alertText.textContent, "额度已触限", "zh exhausted copy");
assert.ok(alertBtn.title.includes("额度已用尽") && alertBtn.title.includes("点击查看订阅额度"), "tooltip carries detail + click hint: " + alertBtn.title);

// E) Low (<20%, e.g. 12%) active engine/model lights up .is-low with crisp percentage
const snapLow12 = {
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 12 }] }] },
  ],
};
Q.onEvent(snapLow12);
Q.setContext({ kind: "codex", model: "gpt-5.4", source: "router" });
assert.equal(alertBtn.hidden, false, "12% active engine must show composer alert");
assert.equal(alertBtn.classList.contains("is-low"), true, "12% alert carries .is-low");
assert.equal(alertBtn.classList.contains("is-exhausted"), false, "12% alert does not carry .is-exhausted");
assert.equal(alertText.textContent, "额度仅剩 12%", "zh low quota copy");

// F) Clicking composer alert opens existing quota popover cleanly above trigger on desktop
alertBtn.dispatch("pointerdown");
alertBtn.dispatch("click");
assert.equal(pop.matches(":popover-open"), true, "clicking composer alert must open #quota-popover");
assert.equal(alertBtn.getAttribute("aria-expanded"), "true", "composer alert sets aria-expanded=true");
assert.equal(navBtn.getAttribute("aria-expanded"), "false", "sidebar quota ring keeps aria-expanded=false");
assert.equal(pop.classList.contains("pos-manual"), true, "desktop composer alert uses clamped manual positioning above composer");
assert.ok(pop.style.bottom && pop.style.left, "desktop popover positioned above alert trigger");

// Re-clicking with pointerdown light-dismiss (Safari/Chrome native popover="auto" behavior) toggles closed instead of reopening
alertBtn.dispatch("pointerdown");
pop.hidePopover(); // simulates browser native light-dismiss before click
alertBtn.dispatch("click");
assert.equal(pop.matches(":popover-open"), false, "re-clicking composer alert must stay closed after native light-dismiss");
assert.equal(alertBtn.getAttribute("aria-expanded"), "false");

// Mobile narrow viewport opens bottom sheet
narrowViewport = true;
ctx.window.innerWidth = 390;
ctx.window.innerHeight = 844;
alertBtn.dispatch("pointerdown");
alertBtn.dispatch("click");
assert.equal(pop.matches(":popover-open"), true, "mobile tap opens quota sheet");
assert.equal(pop.classList.contains("is-sheet"), true, "mobile quota panel opens as bottom sheet");
Q.close();

// G) Bilingual English switch updates copy cleanly
ctx.window.CalicoI18n.setLang("en");
Q.onLangChange();
assert.equal(alertText.textContent, "Quota 12% left", "en low quota copy");
Q.onEvent({
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5h", remaining_pct: 0, over: true }] }] },
  ],
});
assert.equal(alertText.textContent, "Quota limit hit", "en exhausted copy");

// H) Recovery (>=20%) or expired window immediately hides composer alert
Q.onEvent({
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5h", remaining_pct: 64 }] }] },
  ],
});
assert.equal(alertBtn.hidden, true, "recovery to 64% hides composer alert");
assert.equal(alertText.textContent, "", "recovery clears composer alert text");

Q.onEvent({
  updated_at: "2026-12-10T10:00:00Z",
  agents: [
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5h", remaining_pct: 5, resets_at: "2026-12-10T09:00:00Z" }] }] },
  ],
});
assert.equal(alertBtn.hidden, true, "expired low window stays hidden");
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("composer low-quota alert contract failed: %v\n%s", err, string(out))
	}
}
