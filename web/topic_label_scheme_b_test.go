package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTopicLabelSchemeBContractsAndRuntime verifies the unified borderless
// same-color soft-pill topic eyebrow hierarchy, 6-tone low-saturation Morandi
// dot/wash hashing, topic+quote unification, and topic-switch breathing space:
//   - Base .re.is-topic-bar is frameless (zero wash, zero pill, zero border)
//     so .is-topic-cont stays whisper-light and unbacked.
//   - Promoted pure topic switches render a borderless OKLab soft-pill
//     (7.5% light / 11.5% dark, +4% hover) with a 5.5px circular Morandi dot
//     (--topic-dot-0..5, deterministic topic-name hash via data-topic-tone="0..5")
//   - 12px medium (500) --fg-2 ink + subtle chevron ›.
//   - Topic switches that also carry a quote/snippet (.is-topic-with-quote)
//     render the exact same soft-pill (.re-topic-pill) inline alongside the
//     muted snippet (.re-snip) on one flex line with zero left hairline.
//   - Promoted topic-switch rows add +6-8px extra pure breathing whitespace above
//     the eyebrow and suppress horizontal hairlines (content: none).
//   - Intra-day same-topic continuation after a time separator gets .is-topic-cont
//     without data-topic-tone, dot, or pill wash; new days and topic switches
//     promote again.
//   - Same-topic internal cross-floor quotes retain a restrained 2px left
//     hairline without data-topic-tone, .is-topic-bar, or .re-topic-dot.
func TestTopicLabelSchemeBContractsAndRuntime(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");

function hexOklabChroma(hex) {
  const m = /^#([0-9a-f]{6})$/i.exec(hex.trim());
  assert.ok(m, "valid 6-digit hex color: " + hex);
  const toLin = (c) => (c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4));
  const r = toLin(parseInt(m[1].slice(0, 2), 16) / 255);
  const g = toLin(parseInt(m[1].slice(2, 4), 16) / 255);
  const b = toLin(parseInt(m[1].slice(4, 6), 16) / 255);
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const mm = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  const a = 1.9779984951 * l - 2.4285922050 * mm + 0.4505937099 * s;
  const bb = 0.0259040371 * l + 0.7827717662 * mm - 0.8086757660 * s;
  return Math.hypot(a, bb);
}

function checkCSS(src, label) {
  assert.equal(src.includes("data-topic-draft"), false, label + ": no draft-toggle selectors left behind");
  assert.equal(src.includes("data-topic-style"), false, label + ": no preview style-toggle selectors left behind");
  // Calico's project-page section heading (10-projects.css) keeps its own 590; topic labels must not use it.
  assert.equal(src.replace(".proj-home .sh h2 { margin: 0; font-size: 15px; font-weight: 590; letter-spacing: 0; }", "").includes("font-weight: 590"), false, label + ": no overly heavy 590 weight");
  assert.equal(src.includes("--topic-lead-weight"), false, label + ": retired bold lead-weight token removed");
  assert.equal(/--topic-dot-[6-9]/.test(src), false, label + ": capped at 6 Morandi dot tokens (0..5), no 7..8+");

  // Verify 6 low-saturation Morandi dot tokens across light, explicit dark, and prefers-color-scheme:dark
  const dotRe = /--topic-dot-([0-5]):\s*(#[0-9a-f]{6})\s*;/gi;
  const seen = new Map();
  let m;
  while ((m = dotRe.exec(src))) {
    const idx = m[1], hex = m[2].toLowerCase();
    const chroma = hexOklabChroma(hex);
    assert.ok(chroma >= 0.055 && chroma <= 0.105,
      label + ": --topic-dot-" + idx + " (" + hex + ") OKLab chroma " + chroma.toFixed(3) + " stays in restrained Morandi band [0.055, 0.105]");
    seen.set(idx, (seen.get(idx) || 0) + 1);
  }
  for (let i = 0; i < 6; i++) {
    assert.ok((seen.get(String(i)) || 0) >= 3, label + ": --topic-dot-" + i + " defined for light, [data-theme=dark], and prefers-color-scheme:dark");
    assert.ok(src.includes('#v-calico .re.is-topic-bar[data-topic-tone="' + i + '"] { --topic-dot: var(--topic-dot-' + i + '); }'),
      label + ": .re.is-topic-bar[data-topic-tone=" + i + "] binds --topic-dot only");
  }
  assert.ok(src.includes("--topic-dot-0: #529a7c;") && src.includes("--topic-dot-1: #5b84b8;") && src.includes("--topic-dot-2: #c08a53;"),
    label + ": approved sage/mist-blue/warm-ochre Morandi benchmark colors preserved");

  // Ensure data-topic-tone selectors are strictly scoped to .re.is-topic-bar (never tinting real quotes or text/chevron)
  const toneLines = src.split("\n").filter((ln) => ln.includes("data-topic-tone"));
  assert.equal(toneLines.length, 6, label + ": exactly 6 data-topic-tone rules (0..5)");
  for (const ln of toneLines) {
    assert.ok(ln.startsWith("#v-calico .re.is-topic-bar[data-topic-tone="),
      label + ": data-topic-tone strictly scoped to .re.is-topic-bar: " + ln);
    assert.equal(ln.includes(".re-topic") || ln.includes(".re-tail") || ln.includes("color:") || ln.includes("border"), false,
      label + ": data-topic-tone never styles topic text, chevron, or borders: " + ln);
  }

  // Verify unified --fg-2 --topic-ink and OKLab soft-pill tint tokens (light 7.5%/11.5%, dark 11.5%/15.5%)
  assert.ok(src.includes("--topic-ink: var(--fg-2);")
    && src.includes("--topic-pill-mix: 7.5%;")
    && src.includes("--topic-pill-hover-mix: 11.5%;")
    && src.includes("--topic-pill-mix: 11.5%;")
    && src.includes("--topic-pill-hover-mix: 15.5%;"),
    label + ": light/dark --topic-ink and soft-pill mix tokens defined");

  // Verify frameless base .re.is-topic-bar (zero wash, zero pill, zero border, zero left inset)
  assert.ok(
    src.includes("#v-calico .re.is-topic-bar {\n  height: auto;\n  min-block-size: 18px;\n  line-height: 1.45;\n  margin: 0 0 4px;\n  padding: 0;\n  padding-left: 0;\n  border: 0;\n  border-left: 0;\n  border-radius: 0;\n  background: transparent;\n  font-size: 12px;\n}"),
    label + ": base .re.is-topic-bar stays zero-pill, zero-wash, zero-border, 0px left-aligned with unitless line-height"
  );

  // Verify borderless soft-pill styling shared by pure topic switches and .re-topic-pill inside .is-topic-with-quote
  assert.ok(
    src.includes("#v-calico :where(.say:not(.is-same-topic)) .re.is-topic-bar:where(:not(.is-topic-cont):not(.is-topic-with-quote)),\n#v-calico .re.is-topic-bar.is-topic-with-quote .re-topic-pill {\n  display: inline-flex;\n  align-items: center;\n  gap: 5px;\n  width: fit-content;\n  max-width: 100%;\n  min-width: 0;\n  padding: 2px 8px 2px 7px;\n  border: 0;\n  border-radius: 999px;\n  background: color-mix(in oklab, var(--topic-dot, var(--topic-dot-0)) var(--topic-pill-mix), transparent);"),
    label + ": promoted pure topic switches and topic+quote inner pill share identical borderless soft-pill surface"
  );

  // Guard against shrink-wrap percentage truncation on .re-topic-pill when quote snippet is short (e.g. "111")
  assert.ok(
    src.includes("#v-calico .re.is-topic-bar.is-topic-with-quote .re-topic-pill {\n  flex: 0 0 auto;\n  max-width: 14em;\n}"),
    label + ": desktop .re-topic-pill stays non-shrinking with fixed 14em cap instead of parent-relative %"
  );
  assert.ok(
    src.includes("#v-calico .re.is-topic-bar.is-topic-with-quote .re-snip {\n  flex: 0 1 auto;")
      && src.includes("#v-calico .re-snip { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; }"),
    label + ": .re-snip absorbs overflow with ellipsis on long quotes while topic pill stays intact"
  );

  // Verify 5.5px circular dot only shows on promoted eyebrows and uses --topic-dot with --topic-dot-0 fallback
  assert.ok(src.includes("#v-calico .re-topic-dot { display: none; }"),
    label + ": .re-topic-dot hidden by default (including same-topic and is-topic-cont)");
  const dotBlock = "#v-calico :where(.say:not(.is-same-topic)) .re.is-topic-bar:where(:not(.is-topic-cont)) .re-topic-dot {\n"
    + "  display: inline-block;\n"
    + "  width: 5.5px;\n"
    + "  height: 5.5px;\n"
    + "  border-radius: 50%;\n"
    + "  flex: none;\n"
    + "  margin-right: 0;\n"
    + "  background: var(--topic-dot, var(--topic-dot-0));\n"
    + "  opacity: .94;";
  assert.ok(src.includes(dotBlock),
    label + ": promoted first/switch eyebrow renders 5.5px low-saturation Morandi circular dot");
  assert.equal(src.includes("width: 2px;\n  height: 11px;"), false,
    label + ": retired 2x11px vertical bookmark bar removed");
  assert.ok(src.includes("#v-calico :where(.say:not(.is-same-topic)) .re.is-topic-bar:where(:not(.is-topic-cont)) .re-topic {\n  color: var(--topic-ink);\n  font-weight: 500;\n  letter-spacing: .01em;\n}"),
    label + ": promoted eyebrow text uses medium 500 weight and unified --topic-ink");
  assert.ok(src.includes("#v-calico .re.is-topic-bar:is(:hover, :focus-visible, .active) .re-topic {\n  color: var(--fg);\n}")
    && src.includes("#v-calico .re.is-topic-bar:active .re-topic {\n  opacity: .76;\n}"),
    label + ": eyebrow provides clear hover/focus/active and press feedback");

  // Verify topic-switch +6-8px pure breathing whitespace (zero horizontal hairline)
  assert.ok(src.includes("#v-calico .thread > .say:not(.working-row) + .say.cont:not(.is-same-topic):has(> .msg.assistant > .re.is-topic-bar:not(.is-topic-cont)) {\n  --say-cont-pt: 0px;\n  margin-top: calc(41px - var(--thread-gap));\n  padding-top: 0;\n}"),
    label + ": consecutive Calico topic switch adds extra breathing whitespace above promoted eyebrow");
  assert.ok(src.includes("#v-calico .thread > .say:not(.working-row) + .say.cont:not(.is-same-topic):has(> .msg.assistant > .re.is-topic-bar:not(.is-topic-cont))::after {\n  content: none;\n}"),
    label + ": consecutive Calico topic switch suppresses horizontal hairline above promoted eyebrow");
  assert.ok(src.includes("#v-calico .thread > .mine + .say:not(.cont):not(.working-row):has(> .msg.assistant > .re.is-topic-bar:not(.is-topic-cont)) {\n  --say-cont-pt: 0px;\n  margin-top: calc(48px - var(--thread-gap));\n  padding-top: 0;\n}"),
    label + ": human-to-Calico promoted eyebrow adds extra breathing whitespace");
  assert.ok(src.includes("#v-calico .thread > :is(.mine, .say:not(.working-row)) + .say.is-topic-switch:not(.cont):has(> .msg.assistant > .re.is-topic-bar:not(.is-topic-cont))::after {\n  content: none;\n}"),
    label + ": non-cont topic switch suppresses horizontal hairline above promoted eyebrow");

  // Real same-topic quote bars stay intact with restrained left hairline
  assert.ok(src.includes("#v-calico .re:where(:not(.is-topic-bar):not(.is-excerpt):not(.is-ext-quote):not(.active)) {\n  border-left-color: color-mix(in oklab, var(--accent) 24%, var(--line-2));\n}"),
    label + ": real quote bars tint left border gently with skin --accent without overriding excerpt/ext-quote/active");

  // Forced-colors mode preserves circular dot and pill outline via system CanvasText/ButtonBorder/Highlight
  assert.ok(src.includes("#v-calico :where(.say:not(.is-same-topic)) .re.is-topic-bar:where(:not(.is-topic-cont)) .re-topic-dot { width: 5.5px; height: 5.5px; border: 2.75px solid CanvasText; background: transparent; opacity: 1; }"),
    label + ": forced-colors mode preserves 5.5px circular dot via system CanvasText border");
  assert.ok(src.includes("outline: 1px solid ButtonBorder;"),
    label + ": forced-colors mode preserves pill outline via system ButtonBorder");
}

checkCSS(cssSrc, "web/app.css");
assert.ok(appSrc.includes("function topicDotTone(") && appSrc.includes("data-topic-tone") && appSrc.includes("is-topic-cont") && appSrc.includes("hideSameTopicTitle"),
  "web/app.js includes deterministic topicDotTone, data-topic-tone, is-topic-cont, and hideSameTopicTitle");

// ─── Runtime checks: topicDotTone, pure topic bar vs same-topic continuation vs switch vs real quote ───
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeStubEl(id = "", tag = "DIV") {
  const qsCache = new Map();
  const el = {
    id, tagName: tag, hidden: false, className: "", textContent: "", value: "", innerHTML: "",
    dataset: {}, style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } },
    children: [],
    classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
    setAttribute() {}, getAttribute() { return null; }, removeAttribute() {},
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    querySelector(s) { if (!qsCache.has(s)) qsCache.set(s, makeStubEl("", "DIV")); return qsCache.get(s); },
    querySelectorAll() { return []; },
    closest() { return null; }, matches() { return false; }, contains() { return false; },
    append() {}, prepend() {}, appendChild(c) { return c; }, removeChild(c) { return c; },
    insertBefore(c) { return c; }, remove() {}, replaceWith() {},
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; },
    focus() {}, blur() {}, scrollTo() {}, scrollIntoView() {},
  };
  return el;
}

const byId = new Map();
const getEl = (id) => {
  if (!byId.has(id)) byId.set(id, makeStubEl(id));
  return byId.get(id);
};
const ctx = {
  console, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  queueMicrotask, Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, RegExp, Error, Number, String, Array, Object,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  performance: { now: () => 0 },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2, visualViewport: null,
  location: { href: "http://127.0.0.1/", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "#/calico", protocol: "http:", host: "127.0.0.1" },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { _m: new Map(), getItem(k) { return this._m.has(k) ? this._m.get(k) : null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  sessionStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue() { return ""; } }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({}), text: async () => "{}" }),
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  EventSource: class { close() {} addEventListener() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: class {},
  Element: class {},
  Node: { ELEMENT_NODE: 1 },
  document: {
    documentElement: makeStubEl("html", "HTML"),
    body: makeStubEl("body", "BODY"),
    head: makeStubEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", activeElement: null,
    getElementById: (id) => getEl(id),
    querySelector: (s) => getEl(s),
    querySelectorAll: () => [],
    createElement: (tag) => makeStubEl("", String(tag).toUpperCase()),
    createDocumentFragment: () => makeStubEl("", "FRAG"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  },
};
ctx.window = ctx;
ctx.self = ctx;
ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__T = {",
  "    topicDotTone,",
  "    buildSuperThreadItems,",
  "    computeReplyThreads,",
  "    setSup: (s) => { sup = s; },",
  "  };",
  "})();",
].join("\n");
assert.ok(appSrc.includes(marker), "boot marker exists");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });

const T = ctx.__T;

// 1. Deterministic hash tone 0..5 with case/space normalization and full 6-tone coverage
const toneA = T.topicDotTone("Release Checklist");
const toneA2 = T.topicDotTone("  release   checklist ");
assert.ok(/^[0-5]$/.test(toneA), "topicDotTone returns string in 0..5");
assert.equal(toneA, toneA2, "topicDotTone normalizes case and whitespace");
assert.equal(T.topicDotTone(""), "", "empty topic returns empty tone");
assert.equal(T.topicDotTone("   "), "", "whitespace-only topic returns empty tone");
const toneSpread = new Set([
  "话题眉标打磨", "性能优化", "发布窗口", "端到端回归", "移动端手势",
  "暗色主题", "插件巡检", "夜间构建", "缓存命中率", "文档同步",
  "Build Pipeline", "Mobile Gestures", "Release Checklist", "Thread Drawer",
].map((t) => T.topicDotTone(t)));
assert.equal(toneSpread.size, 6, "topicDotTone covers all 6 Morandi buckets (0..5) across realistic topic names");

// 2. First appearance, same-topic contiguous suppression, intra-day time-sep continuation, topic switch, real quote, and next-day reset
const entries = [
  { id: "e1", role: "calico", topic: "Build Pipeline", text: "First update on build pipeline.", at: "2026-12-17T09:00:00.000Z" },
  { id: "e2", role: "calico", topic: "Build Pipeline", text: "Immediate follow-up same topic.", at: "2026-12-17T09:02:00.000Z" },
  // 20 minutes later -> triggers intra-day time-sep; still same topic -> lightweight .is-topic-cont (no dot / no tone)
  { id: "e3", role: "calico", topic: "Build Pipeline", text: "Update after 20 min gap on same topic.", at: "2026-12-17T09:22:00.000Z" },
  // User starts a new topic (no quote bar on user bubble), then Calico replies -> promoted topic bar
  { id: "e4", role: "user", topic: "Mobile Gestures", text: "Can we check swipe back on 390px?", at: "2026-12-17T09:24:00.000Z" },
  { id: "e5", role: "calico", topic: "Mobile Gestures", text: "Checked swipe back on 390px.", at: "2026-12-17T09:25:00.000Z", re: { entry: "e4", who: "You", text: "Can we check swipe back on 390px?" } },
  // Direct switch back to Build Pipeline -> promoted (NOT is-topic-cont), keeps deterministic tone matching e1
  { id: "e6", role: "calico", topic: "Build Pipeline", text: "Switching back to build pipeline.", at: "2026-12-17T09:26:00.000Z" },
  // Topic switch WITH quote snippet -> unified soft-pill (.is-topic-with-quote + .re-topic-pill) alongside muted .re-snip
  { id: "e7", role: "calico", topic: "Mobile Gestures", text: "Extra note on swipe gesture.", at: "2026-12-17T09:27:00.000Z", re: { entry: "e4", who: "You", text: "Can we check swipe back on 390px?" } },
  // Intermediate user message in the same topic so e7b becomes a genuine cross-floor quote back to e4
  { id: "e7u", role: "user", topic: "Mobile Gestures", text: "Does renaming break it?", at: "2026-12-17T09:27:30.000Z" },
  // Same-topic internal cross-floor quote referencing earlier message e4 in Mobile Gestures -> NO data-topic-tone, NO .is-topic-bar, NO .re-topic-dot, NO duplicate .re-topic
  { id: "e7b", role: "calico", topic: "Mobile Gestures", text: "One more same-topic note referencing e4.", at: "2026-12-17T09:28:00.000Z", re: { entry: "e4", who: "You", text: "Can we check swipe back on 390px?" } },
  // Next day, continuing Mobile Gestures -> day-sep resets lastDayShownTopicId, so promoted again with deterministic tone!
  { id: "e8", role: "calico", topic: "Mobile Gestures", text: "Fresh morning check on gestures.", at: "2026-12-18T09:00:00.000Z" },
];

const s = { router: { alive: true, status: "idle" }, entries, workers: [], pending: [], pinned: [] };
T.setSup(s);
const thInfo = T.computeReplyThreads(entries);
const items = T.buildSuperThreadItems({
  r: s.router,
  allEntries: entries,
  knownEntries: entries,
  onbActiveNow: false,
  isEmptyChat: false,
  curThreadInfo: thInfo,
  knownThreadInfo: thInfo,
  pendList: [],
  pinList: [],
  curDayStamp: "2026-12-18",
  msgCtx: { msgStates: {}, recentAck: new Set() },
  routerAuthErr: null,
  routerRegionErr: null,
});
const byEntryId = new Map(items.filter((it) => it.entryId).map((it) => [it.entryId, it]));

const toneBP = T.topicDotTone("Build Pipeline");
const toneMG = T.topicDotTone("Mobile Gestures");

const q1 = byEntryId.get("e1").renderQuote();
assert.ok(q1.includes('class="re is-topic-bar"') && !q1.includes("is-topic-cont"), "e1 first appearance: promoted pure topic bar");
assert.ok(q1.includes('data-topic-tone="' + toneBP + '"') && q1.includes('<span class="re-topic-dot" aria-hidden="true"></span>'),
  "e1 renders Morandi dot span with deterministic data-topic-tone");

assert.equal(byEntryId.get("e2").renderQuote(), "", "e2 contiguous same topic: omits duplicate topic bar");
assert.equal(byEntryId.get("e2").sameTopic, true, "e2 gets sameTopic rhythm");

const q3 = byEntryId.get("e3").renderQuote();
assert.ok(q3.includes('class="re is-topic-bar is-topic-cont"') && !q3.includes("re-topic-dot") && !q3.includes("data-topic-tone"),
  "e3 intra-day post-time-sep same-topic continuation gets lightweight is-topic-cont without dot or data-topic-tone");
assert.ok(byEntryId.get("e3").quoteSig.includes("|tc:1"), "e3 quoteSig encodes topicCont so DOM patch reacts to prepends");

const q5 = byEntryId.get("e5").renderQuote();
assert.ok(q5.includes('class="re is-topic-bar"') && !q5.includes("is-topic-cont")
  && q5.includes('data-topic-tone="' + toneMG + '"') && q5.includes('<span class="re-topic-dot" aria-hidden="true"></span>'),
  "e5 switching to Mobile Gestures promotes topic bar with deterministic Mobile Gestures dot tone");

const q6 = byEntryId.get("e6").renderQuote();
assert.ok(q6.includes('class="re is-topic-bar"') && !q6.includes("is-topic-cont")
  && q6.includes('data-topic-tone="' + toneBP + '"') && q6.includes('<span class="re-topic-dot" aria-hidden="true"></span>'),
  "e6 switching back to Build Pipeline promotes topic bar with same Build Pipeline dot tone as e1");

const q7 = byEntryId.get("e7").renderQuote();
assert.ok(q7.includes('class="re is-topic-bar is-topic-with-quote"')
  && q7.includes('data-topic-tone="' + toneMG + '"')
  && q7.includes('<span class="re-topic-pill"><span class="re-topic-dot" aria-hidden="true"></span><span class="re-topic">Mobile Gestures</span></span>')
  && q7.includes('<span class="re-snip">'),
  "e7 topic-switch with quote renders unified soft-pill (.re-topic-pill) inline with muted .re-snip");
assert.ok(byEntryId.get("e7").quoteSig.includes("|tp:1"), "e7 quoteSig encodes topicPill so DOM patch reacts to prepends");

const q7b = byEntryId.get("e7b").renderQuote();
assert.ok(!q7b.includes("data-topic-tone") && !q7b.includes("is-topic-bar") && !q7b.includes("re-topic-dot") && !q7b.includes("re-topic-pill"),
  "e7b same-topic internal cross-floor quote carries restrained gray hairline without soft-pill, data-topic-tone, .is-topic-bar, or .re-topic-dot");
assert.ok(!q7b.includes('class="re-topic"') && !q7b.includes(">Mobile Gestures<")
  && q7b.includes('<span class="re-snip">Can we check swipe back on 390px?</span>')
  && q7b.includes('title="Mobile Gestures · Can we check swipe back on 390px?"'),
  "e7b same-topic internal cross-floor quote omits duplicate topicTitle while keeping pure snippet and full tooltip, got: " + q7b);
assert.ok(byEntryId.get("e7b").quoteSig.includes("|ht:1"), "e7b quoteSig encodes hideTopicTitle so DOM patch reacts to prepends");

const q8 = byEntryId.get("e8").renderQuote();
assert.ok(q8.includes('class="re is-topic-bar"') && !q8.includes("is-topic-cont")
  && q8.includes('data-topic-tone="' + toneMG + '"') && q8.includes('<span class="re-topic-dot" aria-hidden="true"></span>'),
  "e8 new day promotes topic bar cleanly with deterministic Mobile Gestures dot tone");

console.log("ALL_TOPIC_LABEL_SCHEME_B_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("topic label scheme B test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
