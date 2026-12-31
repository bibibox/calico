package web

import (
	"testing"
)

func TestQuotaFallbackSelectionAndCalmVisuals(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const jsSrc = fs.readFileSync("quota.js", "utf8");
const cssSrc = fs.readFileSync("quota.css", "utf8");
const appCssSrc = require("../scripts/web-bundle.cjs").readWebAppCSS("..");
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

// 1. Static CSS guardrails: calm neutral fallback ring tokens across themes, no red/amber alarm,
// and red center dot explicitly gated off for .is-fallback.
assert.ok((appCssSrc.match(/--q-fallback-ring:/g) || []).length >= 3, "light + media dark + data-theme dark must define --q-fallback-ring");
assert.ok((appCssSrc.match(/--q-fallback-track:/g) || []).length >= 3, "light + media dark + data-theme dark must define --q-fallback-track");
const fbRule = cssSrc.match(/progress\.q-ring\.is-fallback\s*\{[^}]*\}/);
assert.ok(fbRule && !/danger|attn/i.test(fbRule[0]), "progress.q-ring.is-fallback must remain neutral gray without danger/attn");
assert.ok(cssSrc.includes(".q-ring-box:has(> progress.q-ring.is-exhausted:not(.is-fallback))::after"), "red center dot rule must exclude .is-fallback");

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => x && s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => {
      const on = f === undefined ? !s.has(x) : !!f;
      if (on) s.add(x);
      else s.delete(x);
      return on;
    },
    contains: (x) => s.has(x),
  };
}

function makeEl(id = "") {
  const attrs = new Map(), styles = new Map();
  let popOpen = false;
  return {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
    classList: makeClassList(),
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
    },
    addEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; },
    hidePopover() { popOpen = false; },
    getBoundingClientRect() { return { left: 12, right: 44, top: 700, bottom: 732, width: 32, height: 32 }; },
    focus() {},
    contains() { return false; },
  };
}

const nowMs = Date.parse("2026-12-07T08:00:00Z");
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}

const els = new Map();
const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
const ctx = {
  console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
  setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
  CSS: { supports: (q) => q === "position-area: block-start" },
  matchMedia: () => ({ matches: false }),
  localStorage: { getItem: () => "zh", setItem() {} },
  navigator: { language: "zh-CN" },
  document: {
    documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {} },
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
Q.init({ api: async () => ({ updated_at: "2026-12-07T08:00:00Z", agents: [] }), toast() {} });

const navBtn = getEl("#nav-quota");
const railBtn = getEl("#rail-quota");
const navRing = getEl("#nav-quota-ring");
const railRing = getEl("#rail-quota-ring");
const chpSub = getEl("#chp-quota-sub");

// 2. Highest remaining_pct wins over 0% and low engines; local-first beats higher remote; ties preserve order.
const multiSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  machines: [
    {
      machine: "node-b", name: "Workstation", local: false, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "agy", name: "Antigravity", status: "ok", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 98 }] }] },
      ],
    },
    {
      machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
        { kind: "zero-eng", name: "Zero Engine", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true, enforcing: true }] }] },
        { kind: "low-eng", name: "Low Engine", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 14 }] }] },
        { kind: "first-84", name: "First 84", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 84 }] }] },
        { kind: "second-84", name: "Second 84", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 84 }] }] },
      ],
    },
  ],
};
Q.onEvent(multiSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
Q.open(navBtn);
assert.equal(navBtn.hidden, false);
assert.equal(navRing.style.getPropertyValue("--q-val"), "84");
assert.equal(navRing.classList.contains("is-fallback"), true);
assert.equal(navRing.classList.contains("is-low"), false);
assert.equal(navRing.classList.contains("is-exhausted"), false);
assert.equal(railRing.classList.contains("is-fallback"), true);
assert.equal(railRing.classList.contains("is-exhausted"), false);
assert.equal(chpSub.classList.contains("is-fallback"), true);
assert.equal(chpSub.classList.contains("is-low"), false);
assert.equal(chpSub.classList.contains("is-exhausted"), false);
assert.ok(navBtn.title.includes("Hub/first-84") && navBtn.title.includes("84%"), "tooltip must identify local machine + first tied engine: " + navBtn.title);
assert.ok(getEl("#qp-body").innerHTML.includes("Hub/first-84") && getEl("#qp-body").innerHTML.includes("<b>First 84</b><small>兜底</small>"), "popover must show machine+engine fallback disclosure and 兜底 tag");

// 3. When local only has 0%, remote healthy engine wins over local 0%.
const localZeroRemoteOkSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  machines: [
    {
      machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
        { kind: "zero-eng", name: "Zero Engine", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true }] }] },
      ],
    },
    {
      machine: "node-b", name: "Workstation", local: false, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 15 }] }] },
      ],
    },
  ],
};
Q.onEvent(localZeroRemoteOkSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
assert.equal(navRing.style.getPropertyValue("--q-val"), "15");
assert.equal(navRing.classList.contains("is-fallback"), true);
assert.equal(navRing.classList.contains("is-low"), false, "15% fallback must NOT trigger amber is-low");
assert.equal(navRing.classList.contains("is-exhausted"), false, "15% fallback must NOT trigger red is-exhausted");
assert.ok(navBtn.title.includes("Workstation/codex") && navBtn.title.includes("15%"));

// 4. Only when EVERY valid engine is 0% does fallback degrade to 0% — still with calm is-fallback and zero red alert.
const allZeroSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  machines: [
    {
      machine: "node-b", name: "Workstation", local: false, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "remote-zero", name: "Remote Zero", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true }] }] },
      ],
    },
    {
      machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
        { kind: "local-zero", name: "Local Zero", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true, enforcing: true }] }] },
      ],
    },
  ],
};
Q.onEvent(allZeroSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
assert.equal(navBtn.hidden, false);
assert.equal(navRing.style.getPropertyValue("--q-val"), "0");
assert.equal(navRing.classList.contains("is-fallback"), true);
assert.equal(navRing.classList.contains("is-exhausted"), false, "0% fallback must NEVER trigger red is-exhausted");
assert.equal(navRing.classList.contains("is-low"), false);
assert.equal(railRing.classList.contains("is-fallback"), true);
assert.equal(railRing.classList.contains("is-exhausted"), false);
assert.equal(chpSub.classList.contains("is-exhausted"), false);
assert.ok(navBtn.title.includes("Hub/local-zero"), "all-0% fallback still prefers local machine: " + navBtn.title);

// 5. Direct primary engine hits keep original normal / low (amber) / exhausted (red) semantics unchanged.
Q.setContext({ kind: "local-zero", model: "", machine: "", source: "router" });
assert.equal(navRing.classList.contains("is-fallback"), false);
assert.equal(navRing.classList.contains("is-exhausted"), true, "direct primary 0% must keep red is-exhausted");
assert.equal(chpSub.classList.contains("is-exhausted"), true);

Q.onEvent(localZeroRemoteOkSnap);
Q.setContext({ kind: "codex", model: "", machine: "node-b", source: "pane" });
assert.equal(navRing.classList.contains("is-fallback"), false);
assert.equal(navRing.classList.contains("is-low"), true, "direct primary 15% must keep amber is-low");
assert.equal(navRing.classList.contains("is-exhausted"), false);

// 6. When NO engine has valid numeric data, footer/rail triggers stay hidden.
Q.onEvent({
  updated_at: "2026-12-07T08:00:00Z",
  agents: [{ kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" }],
  machines: [
    {
      machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [{ kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" }],
    },
  ],
});
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
assert.equal(navBtn.hidden, true);
assert.equal(railBtn.hidden, true);

console.log("web quota fallback calm tests ok");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("web quota fallback test failed: %v\n%s", err, string(out))
	}
}

func TestQuotaFallbackFrequentWorkerPriority(t *testing.T) {
	t.Parallel()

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
      if (on) s.add(x);
      else s.delete(x);
      return on;
    },
    contains: (x) => s.has(x),
  };
}

function makeEl(id = "") {
  const attrs = new Map(), styles = new Map();
  let popOpen = false;
  return {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
    classList: makeClassList(),
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
    },
    addEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; },
    hidePopover() { popOpen = false; },
    getBoundingClientRect() { return { left: 12, right: 44, top: 700, bottom: 732, width: 32, height: 32 }; },
    focus() {},
    contains() { return false; },
  };
}

const nowMs = Date.parse("2026-12-07T08:00:00Z");
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}

function createHarness(lang = "zh", api = async () => ({ updated_at: "2026-12-07T08:00:00Z", agents: [] })) {
  const els = new Map();
  const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
  const ctx = {
    console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: (q) => q === "position-area: block-start" },
    matchMedia: () => ({ matches: false }),
    localStorage: { getItem: () => lang, setItem() {} },
    navigator: { language: lang === "en" ? "en-US" : "zh-CN" },
    document: {
      documentElement: { lang: lang === "en" ? "en-US" : "zh-CN", dataset: {}, setAttribute() {} },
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
  Q.init({ api, toast() {} });
  return { Q, getEl };
}

const { Q, getEl } = createHarness("zh");
const navBtn = getEl("#nav-quota");
const navRing = getEl("#nav-quota-ring");
const chpSub = getEl("#chp-quota-sub");

// 1. Frequent worker pool beats unused 100% idle pool; ring stays calm neutral gray.
const workerWindow = (kind, pool = 0, window = 0) => ({ kind, pool, window });
const idleHogSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    { kind: "agy", name: "Antigravity", status: "ok", display: {
      model_scoped: true, default: [workerWindow("agy", 0, 1)], models: {
        "gemini-4-neon": { scoped: true, windows: [workerWindow("agy", 0, 1)] },
      },
    }, pools: [
      { group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 88 }, { id: "weekly", label: "周额度", remaining_pct: 39 }] },
      { group: "Claude / GPT", compact_full: true, windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] },
    ] },
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 62 }] }] },
  ],
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 8, last_used_at: "2026-12-07T07:45:00Z" },
    { kind: "agy", model: "gemini-4-neon-xhigh", display: workerWindow("agy", 0, 1), count: 2, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
Q.onEvent(idleHogSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
Q.open(navBtn);
assert.equal(navBtn.hidden, false);
assert.equal(navRing.style.getPropertyValue("--q-val"), "62", "frequent codex (62%, 8 uses) must beat unused cursor (100%)");
assert.equal(navRing.classList.contains("is-fallback"), true);
assert.equal(navRing.classList.contains("is-low"), false);
assert.equal(navRing.classList.contains("is-exhausted"), false);
assert.ok(navBtn.title.includes("常用 Worker 兜底") && navBtn.title.includes("codex") && navBtn.title.includes("62%"), "tooltip: " + navBtn.title);
assert.ok(getEl("#qp-body").innerHTML.includes('data-quota-ctx-fallback-reason="recent_worker"'));
assert.ok(getEl("#qp-body").innerHTML.includes("<b>Codex</b><small>常用兜底</small>"), "the frequent worker's entry carries the tag");

// 2. Multi-pool exact sub-pool mapping + same-pool cross-model count aggregation:
//    5x gemini-4-neon-xhigh + 4x gemini-3-pro = 9 uses on agy/Gemini pool -> beats codex (6 uses)
//    and picks Gemini (39%) rather than unused Claude / GPT (100%).
const aggSnap = {
  ...idleHogSnap,
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 6, last_used_at: "2026-12-07T07:55:00Z" },
    { kind: "agy", model: "gemini-4-neon-xhigh", display: workerWindow("agy", 0, 1), count: 5, last_used_at: "2026-12-07T07:40:00Z" },
    { kind: "agy", model: "gemini-3-pro", display: workerWindow("agy", 0, 1), count: 4, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumAgg = Q.summarizeQuota(aggSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumAgg.fallback, true);
assert.equal(sumAgg.fallbackReason, "recent_worker");
assert.equal(sumAgg.fallbackWorkerCount, 9);
assert.equal(sumAgg.fallbackKind, "agy");
assert.equal(sumAgg.min, 39);
assert.equal(sumAgg.bottleneck.poolIndex, 0);
assert.equal(sumAgg.bottleneck.winIndex, 1);
assert.ok(sumAgg.tooltip.includes("agy · Gemini · 周额度 39%"), "tooltip: " + sumAgg.tooltip);

// 2b. Opposite sub-pool on same provider: 7x agy/claude-opus-4-6 maps to Claude / GPT compact pool (100%), not Gemini (39%).
const oppSubPoolSnap = {
  ...idleHogSnap,
  recent_worker_usage: [
    { kind: "agy", model: "claude-opus-4-6", display: workerWindow("agy", 1), count: 7, last_used_at: "2026-12-07T07:50:00Z" },
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 3, last_used_at: "2026-12-07T07:40:00Z" },
  ],
};
Q.onEvent(oppSubPoolSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
assert.equal(navRing.style.getPropertyValue("--q-val"), "100");
assert.ok(navBtn.title.includes("agy · Claude / GPT 100%"), "tooltip: " + navBtn.title);
assert.ok(getEl("#qp-body").innerHTML.includes("<small>Claude / GPT · 常用兜底</small>"), "the compact pool's entry carries the tag");

// 3. Codex default pool vs GPT-5.3-Codex-Spark sub-pool:
//    non-spark gpt-5.3-codex maps to default pool (65%) even when Spark sub-pool is 0% over;
//    explicit gpt-5.3-codex-spark maps to Spark sub-pool when healthy.
const codexSubSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    { kind: "codex", name: "Codex", status: "ok", pools: [
      { group: "", windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 65 }] },
      { group: "GPT-5.3-Codex-Spark", models: ["gpt-5.3-codex-spark"], windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 0, over: true }] },
    ] },
  ],
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.3-codex", display: workerWindow("codex"), count: 10, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumCodexMain = Q.summarizeQuota(codexSubSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumCodexMain.fallbackReason, "recent_worker");
assert.equal(sumCodexMain.fallbackKind, "codex");
assert.equal(sumCodexMain.min, 65, "gpt-5.3-codex must resolve to default codex pool (65%), not exhausted spark");
assert.equal(sumCodexMain.bottleneck.poolIndex, 0);

const codexSparkHealthySnap = {
  ...codexSubSnap,
  agents: [
    codexSubSnap.agents[0],
    codexSubSnap.agents[1],
    { kind: "codex", name: "Codex", status: "ok", pools: [
      { group: "", windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 90 }] },
      { group: "GPT-5.3-Codex-Spark", models: ["gpt-5.3-codex-spark"], windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 28 }] },
    ] },
  ],
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.3-codex-spark", display: workerWindow("codex", 1), count: 10, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumCodexSpark = Q.summarizeQuota(codexSparkHealthySnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumCodexSpark.fallbackReason, "recent_worker");
assert.equal(sumCodexSpark.min, 28);
assert.equal(sumCodexSpark.bottleneck.poolIndex, 1);

// 4. Equal frequency tie-break by last_used_at descending.
const tieRecencySnap = {
  ...idleHogSnap,
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 5, last_used_at: "2026-12-07T07:00:00Z" },
    { kind: "agy", model: "gemini-4-neon", display: workerWindow("agy", 0, 1), count: 5, last_used_at: "2026-12-07T07:55:00Z" },
  ],
};
const sumTie = Q.summarizeQuota(tieRecencySnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumTie.fallbackKind, "agy");
assert.equal(sumTie.min, 39);

// 5. Exhausted #1 worker pool skips to healthy #2 worker pool (still calm neutral gray even when <20%).
const exhaustedTopSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true, enforcing: true }] }] },
    { kind: "agy", name: "Antigravity", status: "ok", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 14 }] }] },
  ],
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 20, last_used_at: "2026-12-07T07:58:00Z" },
    { kind: "agy", model: "gemini-4-neon", display: workerWindow("agy"), count: 3, last_used_at: "2026-12-07T07:30:00Z" },
  ],
};
Q.onEvent(exhaustedTopSnap);
Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
assert.equal(navRing.style.getPropertyValue("--q-val"), "14");
assert.equal(navRing.classList.contains("is-fallback"), true);
assert.equal(navRing.classList.contains("is-low"), false, "14% frequent worker fallback must stay calm neutral gray");
assert.equal(navRing.classList.contains("is-exhausted"), false);
assert.equal(chpSub.classList.contains("is-low"), false);
assert.ok(navBtn.title.includes("常用 Worker 兜底偏低") && navBtn.title.includes("agy") && navBtn.title.includes("14%"), "tooltip: " + navBtn.title);

// 5b. When ALL recently used worker pools are exhausted (0%), degrade cleanly to Priority 2 (healthiest unused pool).
const allWorkersZeroSnap = {
  ...exhaustedTopSnap,
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 20, last_used_at: "2026-12-07T07:58:00Z" },
  ],
};
const sumAllWorkersZero = Q.summarizeQuota(allWorkersZeroSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumAllWorkersZero.fallbackReason, "healthiest");
assert.equal(sumAllWorkersZero.fallbackKind, "cursor");
assert.equal(sumAllWorkersZero.min, 100);

// 6. Mid-refresh partial-stale stability: higher 7d usage stays locked as fallback even when temporarily stale
//    while a lower-usage engine finishes syncing first; freshness still breaks exact count+recency ties;
//    and a lone stale worker pool still beats an unused 100% pool.
const midRefreshPartialStaleSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  refreshing: true,
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", updated_at: "2026-12-07T07:59:50Z", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    { kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-12-07T07:49:00Z", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 55 }] }] },
    { kind: "codex", name: "Codex", status: "ok", updated_at: "2026-12-07T07:59:55Z", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 60 }] }] },
  ],
  recent_worker_usage: [
    { kind: "agy", model: "gemini-4-neon", display: workerWindow("agy"), count: 315, last_used_at: "2026-12-07T07:55:00Z" },
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 115, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumMidRefresh = Q.summarizeQuota(midRefreshPartialStaleSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumMidRefresh.fallbackReason, "recent_worker");
assert.equal(sumMidRefresh.fallbackKind, "agy", "dominant 7d worker pool must not jump to lower-usage engine when partially stale mid-refresh");
assert.equal(sumMidRefresh.stale, true);
assert.ok(sumMidRefresh.tooltip.includes("滞后"), "stale dominant fallback must honestly disclose staleness in tooltip: " + sumMidRefresh.tooltip);

// Once the dominant pool finishes refreshing, fallback remains identically anchored on agy.
const afterRefreshSnap = {
  ...midRefreshPartialStaleSnap,
  refreshing: false,
  agents: midRefreshPartialStaleSnap.agents.map((ag) => (
    ag.kind === "agy" ? { ...ag, updated_at: "2026-12-07T08:00:00Z", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 52 }] }] } : ag
  )),
};
const sumAfterRefresh = Q.summarizeQuota(afterRefreshSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumAfterRefresh.fallbackReason, "recent_worker");
assert.equal(sumAfterRefresh.fallbackKind, "agy");
assert.equal(sumAfterRefresh.stale, false);
assert.equal(sumAfterRefresh.min, 52);

// Freshness still breaks exact count + last_used_at ties.
const tieStaleVsFreshSnap = {
  ...midRefreshPartialStaleSnap,
  refreshing: false,
  recent_worker_usage: [
    { kind: "agy", model: "gemini-4-neon", display: workerWindow("agy"), count: 10, last_used_at: "2026-12-07T07:55:00Z" },
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 10, last_used_at: "2026-12-07T07:55:00Z" },
  ],
};
const sumTieFresh = Q.summarizeQuota(tieStaleVsFreshSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumTieFresh.fallbackReason, "recent_worker");
assert.equal(sumTieFresh.fallbackKind, "codex", "fresh worker pool must win when count and recency are tied");

const loneStaleWorkerSnap = {
  ...midRefreshPartialStaleSnap,
  refreshing: false,
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", updated_at: "2026-12-07T07:59:00Z", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    { kind: "codex", name: "Codex", status: "ok", stale: true, updated_at: "2026-12-07T07:20:00Z", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 60 }] }] },
  ],
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 15, last_used_at: "2026-12-07T07:55:00Z" },
  ],
};
const sumLoneStale = Q.summarizeQuota(loneStaleWorkerSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumLoneStale.fallbackReason, "recent_worker");
assert.equal(sumLoneStale.fallbackKind, "codex", "stale recent worker pool must still beat unused 100% pool");
assert.equal(sumLoneStale.stale, true);
assert.ok(sumLoneStale.tooltip.includes("滞后"));

// 7. Multi-machine: most frequent healthy remote worker pool wins directly; equal tie prefers local; offline remote ignored.
const multiMachWorkerSnap = {
  updated_at: "2026-12-07T08:00:00Z",
  machines: [
    {
      machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
        { kind: "agy", name: "Antigravity", status: "ok", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 92 }] }] },
        { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 70 }] }] },
      ],
    },
    {
      machine: "node-b", name: "Workstation", local: false, online: true, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 58 }] }] },
      ],
    },
    {
      machine: "node-off", name: "OfflineBox", local: false, online: false, updated_at: "2026-12-07T08:00:00Z",
      agents: [
        { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 99 }] }] },
      ],
    },
  ],
  recent_worker_usage: [
    { kind: "codex", machine: "node-off", model: "gpt-5.4", display: workerWindow("codex"), count: 50, last_used_at: "2026-12-07T07:59:00Z" },
    { kind: "codex", machine: "node-b", model: "gpt-5.4", display: workerWindow("codex"), count: 12, last_used_at: "2026-12-07T07:55:00Z" },
    { kind: "agy", machine: "", model: "gemini-4-neon", display: workerWindow("agy"), count: 2, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumRemoteFrequent = Q.summarizeQuota(multiMachWorkerSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumRemoteFrequent.fallbackReason, "recent_worker");
assert.equal(sumRemoteFrequent.fallbackMachine, "node-b", "most frequent healthy remote worker must win directly over less-used local, ignoring offline node");
assert.equal(sumRemoteFrequent.min, 58);
assert.ok(sumRemoteFrequent.tooltip.includes("Workstation/codex"));

// Equal count & recency between local and remote prefers local.
const tieMachSnap = {
  ...multiMachWorkerSnap,
  recent_worker_usage: [
    { kind: "codex", machine: "node-b", model: "gpt-5.4", display: workerWindow("codex"), count: 5, last_used_at: "2026-12-07T07:50:00Z" },
    { kind: "codex", machine: "", model: "gpt-5.4", display: workerWindow("codex"), count: 5, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumTieMach = Q.summarizeQuota(tieMachSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumTieMach.fallbackMachine, "", "tied count+recency must prefer local machine");
assert.equal(sumTieMach.min, 70);

// Local SSE merge preserves recent_worker_usage when omitted and updates when provided.
Q.onEvent(multiMachWorkerSnap);
Q.onEvent({
  updated_at: "2026-12-07T08:01:00Z",
  agents: multiMachWorkerSnap.machines[0].agents,
});
assert.equal(Q.getSnapshot().recent_worker_usage.length, 3, "mergeLocalOnly without recent_worker_usage must retain existing usage list");

// 8. Shared gateway plugin quota_kind & sub-pool mapping.
const gatewaySnap = {
  updated_at: "2026-12-07T08:00:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", status: "degraded", note: "API mode" },
    { kind: "cursor", name: "Cursor", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] }] },
    {
      kind: "shared-gw", name: "Shared Gateway", status: "ok", agent_kinds: ["my-proxy"],
      pools: [
        { group: "Sonnet", models: ["claude-sonnet-4-6"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 44 }] },
        { group: "Opus", models: ["claude-opus-4-6"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] },
      ],
    },
  ],
  recent_worker_usage: [
    { kind: "my-proxy", quota_kind: "shared-gw", model: "claude-sonnet-4-6[1m]", display: workerWindow("shared-gw"), count: 8, last_used_at: "2026-12-07T07:50:00Z" },
  ],
};
const sumGw = Q.summarizeQuota(gatewaySnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumGw.fallbackReason, "recent_worker");
assert.equal(sumGw.fallbackKind, "shared-gw");
assert.equal(sumGw.min, 44);
assert.equal(sumGw.bottleneck.poolIndex, 0);

// 9. Usage older than 7 days expires and falls through to Priority 2; direct primary router hit is never overridden.
const expiredUsageSnap = {
  ...idleHogSnap,
  recent_worker_usage: [
    { kind: "codex", model: "gpt-5.4", display: workerWindow("codex"), count: 99, last_used_at: "2026-11-29T07:59:59Z" },
  ],
};
const sumExpiredUsage = Q.summarizeQuota(expiredUsageSnap, nowMs, { kind: "claude", model: "sonnet", source: "router" });
assert.equal(sumExpiredUsage.fallbackReason, "healthiest", "usage >7d old must fall through to Priority 2");
assert.equal(sumExpiredUsage.fallbackKind, "cursor");
assert.equal(sumExpiredUsage.min, 100);

const sumDirectRouter = Q.summarizeQuota(idleHogSnap, nowMs, { kind: "agy", model: "gemini-4-neon", source: "router" });
assert.equal(sumDirectRouter.fallback, false, "router with its own live quota must NEVER enter fallback");
assert.equal(sumDirectRouter.min, 39);

// 10. English i18n copy check for frequent-worker fallback.
const enH = createHarness("en");
enH.Q.onEvent(idleHogSnap);
enH.Q.setContext({ kind: "claude", model: "sonnet", source: "router" });
enH.Q.open(enH.getEl("#nav-quota"));
assert.ok(enH.getEl("#nav-quota").title.includes("Frequent worker fallback:") && enH.getEl("#nav-quota").title.includes("codex"), "en tooltip: " + enH.getEl("#nav-quota").title);
assert.ok(enH.getEl("#qp-body").innerHTML.includes("<b>Codex</b><small>Frequent</small>"), "en popover must render Frequent tag");

// 11. Model changes query the server, and local SSE can replace quota while a
// read is pending. The older response must not replace the updated windows.
(async () => {
  const requests = [];
  const h = createHarness("zh", (path) => new Promise((resolve) => requests.push({ path, resolve })));
  const flush = () => new Promise((resolve) => setImmediate(resolve));
  const model = "provider/model-new[effort=high]";
  const snapshot = (pct, withModel) => ({
    updated_at: "2026-12-07T08:00:00Z",
    agents: [{
      kind: "agy", status: "ok",
      pools: [
        { group: "default pool", windows: [{ id: "5h", remaining_pct: 75 }] },
        { group: "model pool", windows: [{ id: "5h", remaining_pct: pct }] },
      ],
      display: {
        model_scoped: true,
        default: [{ pool: 0, window: 0 }],
        ...(withModel ? { models: { [model]: { windows: [{ pool: 1, window: 0 }], scoped: true } } } : {}),
      },
    }],
  });
  requests[0].resolve(snapshot(12, false));
  await flush();
  h.Q.setContext({ kind: "agy", model });
  assert.equal(requests[1].path, "/api/quota?model=" + encodeURIComponent(model));
  assert.equal(h.getEl("#super-quota-alert").hidden, true);

  h.Q.onEvent(snapshot(14, false));
  requests[1].resolve(snapshot(12, true));
  await flush();
  assert.equal(h.Q.getSnapshot().agents[0].pools[1].windows[0].remaining_pct, 14);
  requests[2].resolve(snapshot(14, true));
  await flush();
  assert.equal(h.getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "14");
  assert.equal(h.getEl("#super-quota-alert").hidden, false);

  h.Q.onEvent(snapshot(14, false));
  assert.equal(requests.length, 3, "usage-only SSE must retain the resolved model");
  assert.equal(h.getEl("#super-quota-alert").hidden, false);

  // 12. First-screen init stays local-only (/api/quota); remote fan-out (?machine=all)
  // triggers only on popover open, remote machine context switch, or manual refresh.
  const calls12 = [];
  const h12 = createHarness("zh", (path, opts) => new Promise((resolve) => calls12.push({ path, method: opts?.method || "GET", resolve })));
  assert.equal(calls12.length, 1, "init triggers one quota fetch");
  assert.equal(calls12[0].path, "/api/quota", "init must fetch local /api/quota without machine=all");

  // Opening popover while initial local read is in-flight queues ?machine=all instead of dropping it.
  h12.Q.open(h12.getEl("#nav-quota"));
  calls12[0].resolve({ updated_at: "2026-12-07T08:00:00Z", agents: [] });
  await flush();
  assert.equal(calls12.length, 2, "open during in-flight local init must queue ?machine=all");
  assert.equal(calls12[1].path, "/api/quota?machine=all");
  calls12[1].resolve({
    updated_at: "2026-12-07T08:00:00Z",
    agents: [],
    machines: [
      { machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z", agents: [] },
      { machine: "mac", name: "Mac", local: false, online: true, updated_at: "2026-12-07T08:00:00Z", agents: [] },
    ],
  });
  await flush();

  // Remote context switch on a fresh local-only harness immediately triggers ?machine=all.
  const calls13 = [];
  const h13 = createHarness("zh", (path, opts) => new Promise((resolve) => calls13.push({ path, method: opts?.method || "GET", resolve })));
  assert.equal(calls13[0].path, "/api/quota");
  calls13[0].resolve({ updated_at: "2026-12-07T08:00:00Z", agents: [] });
  await flush();
  h13.Q.setDispatchContext({ enabled: true, kind: "codex", machine: "mac" });
  assert.equal(calls13.length, 2, "switching dispatch target to remote machine must trigger ?machine=all");
  assert.equal(calls13[1].path, "/api/quota?machine=all");
  calls13[1].resolve({
    updated_at: "2026-12-07T08:00:00Z",
    agents: [],
    machines: [
      { machine: "", name: "Hub", local: true, online: true, updated_at: "2026-12-07T08:00:00Z", agents: [] },
      { machine: "mac", name: "Mac", local: false, online: true, updated_at: "2026-12-07T08:00:00Z", agents: [] },
    ],
  });
  await flush();

  // Manual refresh triggers POST /api/quota/refresh?machine=all.
  const refreshPromise = h13.Q.refresh();
  assert.equal(calls13.length, 3);
  assert.equal(calls13[2].method, "POST");
  assert.equal(calls13[2].path, "/api/quota/refresh?machine=all");
  calls13[2].resolve({ updated_at: "2026-12-07T08:00:00Z", agents: [], machines: [], refresh_cooldown_sec: 30 });
  await refreshPromise;
})().then(() => console.log("web quota frequent worker fallback tests ok")).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("web quota frequent worker fallback test failed: %v\n%s", err, string(out))
	}
}
