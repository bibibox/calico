package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebEngineSwitchContracts is the node-side frontend contract for the
// header engine switcher (#t16563 original segmented pills; #t16729 redesign
// into a minimal lightweight dropdown) and the strictly concentric Plan-B
// thinking ring (#t16566/#t16571). The Go HTTP/behavior contract lives in
// engine_switch_test.go; this test pins the web/CSS/i18n wiring and
// table-tests the extracted dropdown renderer (0/1/3/5 engines, open/closed,
// current/preview states) that the browser matrix then exercises end to end.
func TestWebEngineSwitchContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const bundle = require("./scripts/web-bundle.cjs");
const app = bundle.readWebAllAppJS();
const css = bundle.readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const engGo = fs.readFileSync("internal/calico/engine_switch.go", "utf8");
const apiGo = fs.readFileSync("internal/calico/superapi.go", "utf8");
const srvGo = fs.readFileSync("internal/calico/server.go", "utf8");

const WARN_ZH = "切换引擎将交接并重启新会话（记忆自动保留）";
const NEW_KEYS = [
  "calico.head.engineSwitchAria",
  "calico.head.engineTriggerAria",
  "calico.head.enginePreviewTitle",
  "calico.head.enginePreviewSection",
  "calico.head.enginePreviewAria",
  "calico.head.engineSwitchConfirm",
  "calico.head.engineCancel",
  "calico.head.engineConfirm",
  "calico.head.engineSwitching",
  "calico.head.engineSwitched",
  "calico.head.engineForceConfirm",
  "calico.head.engineForceHint",
  "calico.head.engineForceSwitched",
  "calico.head.engineQueuedTitle",
  "calico.head.engineQueuedTarget",
  "calico.head.engineQueuedToast",
  "calico.head.engineQueuedSub",
  "calico.head.engineQueueCancel",
  "calico.head.engineQueueCanceling",
  "calico.head.engineQueueCanceled",
  "calico.head.engineQueueCancelFailed",
  "calico.head.engineSwitchFailed",
  "calico.head.engineErrInvalid",
  "calico.head.engineErrNotInstalled",
  "calico.head.engineErrConfirm",
];

// ─── 1. Frontend API contract (unchanged by the dropdown redesign) ──────
assert.ok(app.includes('api("/api/super/engines")'), "ensureChpEngines must GET /api/super/engines");
assert.ok(app.includes('api("/api/super/router/engine", {'), "chpConfirmEngineSwitch must POST /api/super/router/engine");
assert.ok(app.includes('{ kind, model, effort, confirm: true }'), "switch POST must send kind/model/effort and explicit confirm:true");
assert.ok(app.includes('if (explicitDefault) body.effort_explicit = true;'), "explicit default preview effort must send effort_explicit:true");
assert.ok(app.includes('if (force) body.force = true;'), "forced switch POST must attach force:true alongside confirm:true");
assert.ok(app.includes(WARN_ZH), "app.js inline default must carry the exact mandated Chinese warning");
assert.ok(i18nSrc.includes('"calico.head.engineSwitchConfirm": "' + WARN_ZH + '"'), "zh i18n must carry the exact mandated warning wording");

// ─── 2. Dropdown DOM hooks, state machine and safety gates (#t16729) ────
for (const hook of [
  "data-engine-dd",
  "data-engine-menu-toggle",
  "data-engine-menu",
  "data-engine-opt",
  "data-preview-model",
  "data-preview-effort",
  "data-engine-confirm",
  "data-engine-cancel",
  "data-engine-queue-cancel",
  "data-engine-queue-force",
]) {
  assert.ok(app.includes(hook), "missing dropdown DOM hook " + hook);
}
for (const fn of [
  "async function ensureChpEngines",
  "function chpEngineLabel",
  "function chpCurrentWebKind",
  "function chpEngineErrText",
  "function chpEngineDropdownHtml",
  "function chpSetEngineMenuOpen",
  "function chpToggleEngineMenu",
  "function chpEngineMenuKey",
  "async function chpChooseEngine",
  "function chpAlignEffort",
  "function chpPickPreviewModel",
  "function chpPickPreviewEffort",
  "function chpCancelEnginePreview",
  "function chpQueuedSwitch",
  "function chpQueuedSwitchTarget",
  "function chpApplyEngineSwitchSuccess",
  "async function chpConfirmEngineSwitch",
  "async function chpCancelQueuedEngineSwitch",
  "async function chpForceQueuedEngineSwitch",
]) {
  assert.ok(app.includes(fn), "missing engine-switch function: " + fn);
}
// The old horizontal pill implementation must be fully removed (no black
// capsule regression): no pill hooks, classes or selector wiring remain.
assert.ok(app.indexOf("data-engine-pill") === -1, "old data-engine-pill hook must be gone");
assert.ok(app.indexOf("chp-eng-pill") === -1, "old chp-eng-pill classes must be gone from app.js");
assert.ok(css.indexOf(".chp-eng-pill") === -1, "old chp-eng-pill CSS must be removed");
assert.ok(app.indexOf("chpSelectEnginePill") === -1, "old chpSelectEnginePill name must be gone");
// The pure renderer degrades to the static label for 0/1 engines and only
// builds the trigger+list for 2+; the loading/API-failure path passes the
// exact existing「引擎 · {engine}」copy.
assert.ok(app.includes("if (engines.length <= 1)"), "dropdown renderer must gate the static branch on <=1 engine");
assert.ok(
  app.includes('tx("calico.head.engine", "引擎 · {engine}", { engine })'),
  "single-engine/loading fallback must keep the static 引擎 · {engine} label",
);
assert.ok(app.includes('class="pop-id-engine chp-engine-static"'), "static branch must carry the chp-engine-static class");
// Clicking the current engine's row dismisses preview and cancels any queued switch.
assert.ok(app.includes("if (chpEnginePreview) chpCancelEnginePreview();") && app.includes("if (chpQueuedSwitch(sup.router)) chpCancelQueuedEngineSwitch();"), "clicking current engine must cancel preview and queued switch");
// Async catalog loads are superseded by newer option/cancel actions.
assert.ok(app.includes("if (chpEnginePreview !== kind) return;"), "stale preview catalog load must not overwrite newer state");
// Document-level delegation must scope clicks to the live pop and respect disabled.
assert.ok(app.includes('e.target.closest("[data-engine-menu-toggle]")') && app.includes("pop.contains(engToggle)"), "trigger clicks must be delegated and pop-scoped");
assert.ok(app.includes('e.target.closest("[data-engine-opt]")') && app.includes("pop.contains(engOpt)"), "option clicks must be delegated and pop-scoped");
assert.ok(app.includes("chpSetEngineMenuOpen(false);") && app.includes('chpChooseEngine(engOpt.dataset.engineOpt || "")'), "choosing a row must close the list then enter the preview/confirm flow");
assert.ok(app.includes("if (chpEngineMenuKey(e)) return;"), "pop keydown must route dropdown keys first");
assert.ok(app.includes("queueMicrotask(() => { if (chpOpen) renderCalicoHeadPop(); })"), "outside-click menu close must defer its render so the same click can activate an underlying action");
assert.ok(app.includes('e.target.closest("[data-engine-confirm]")') && app.includes("!engConfirm.disabled"), "confirm delegation must respect disabled state");
assert.ok(app.includes('e.target.closest("[data-engine-cancel]")') && app.includes("!engCancel.disabled"), "cancel delegation must respect disabled state");
// Focus/scroll preservation across wholesale re-renders covers every new control.
assert.ok(app.includes('data-preview-model="${chpCssEsc(activeEl.dataset.previewModel)}"'), "focus restore must cover preview model rows");
assert.ok(app.includes('data-preview-effort="${chpCssEsc(activeEl.dataset.previewEffort)}"'), "focus restore must cover preview effort pills");
assert.ok(app.includes('activeSel = "[data-engine-menu-toggle]"'), "focus restore must cover the engine trigger");
assert.ok(app.includes('data-engine-opt="${chpCssEsc(activeEl.dataset.engineOpt)}"'), "focus restore must cover engine option rows");
assert.ok(app.includes('activeSel = "[data-engine-confirm]"') && app.includes('activeSel = "[data-engine-cancel]"'), "focus restore must cover confirm/cancel");
// Success path: bilingual toast + settings adoption + catalog cache invalidation.
assert.ok(app.includes('tx("calico.head.engineSwitched"'), "success must show the bilingual engine-switched toast key");
assert.ok(app.includes("chpModelsInfo = null;") && app.includes('ensureChpEngines(true)'), "after switch the model catalog cache and engine list must refresh");
// The long-badge compaction class is driven by the locale-aware width estimate.
assert.ok(app.includes('class="pop-head${longBadge ? " is-long-badge" : ""}"'), "pop-head must receive is-long-badge for wide badges");
assert.ok(app.includes('class="pop-state-badge-txt"'), "badge text must be wrapped for ellipsis guarding");

// ─── 3. CSS: opacity-only thinking pulse (#calico-head-dot) avoiding WebKit transform layer glitch ───
assert.match(
  css,
  /@keyframes chp-head-dot-breathe\s*\{[\s\S]*?opacity:\s*1;[\s\S]*?opacity:\s*\.28;/,
  "must define pure-opacity chp-head-dot-breathe keyframes without transform",
);
const breatheIdx = css.indexOf("@keyframes chp-head-dot-breathe");
const breatheBlock = css.slice(breatheIdx, css.indexOf("}\n", breatheIdx) + 1);
assert.equal(/transform|rotate|scale/.test(breatheBlock), false, "chp-head-dot-breathe must not use transform/rotate/scale");
assert.match(
  css,
  /#calico-head-btn \.dot\.sm\.working,\s*#calico-head-btn \.dot\.sm\.starting\s*\{[^}]*width:\s*7px;[^}]*height:\s*7px;[^}]*background:\s*var\(--fg\);[^}]*border-radius:\s*50%;/,
  "header thinking dot must render as a fixed-size monochrome dot",
);
assert.match(
  css,
  /#calico-head-btn \.dot\.sm\.working::after,\s*#calico-head-btn \.dot\.sm\.starting::after\s*\{\s*content:\s*none;\s*animation:\s*none;\s*\}/,
  "header thinking dot must disable inherited rotating ::after pseudo-element",
);
assert.ok(
  /@media \(prefers-reduced-motion: no-preference\) \{[^@]*#calico-head-btn \.dot\.sm\.working,\s*#calico-head-btn \.dot\.sm\.starting\s*\{\s*animation:\s*chp-head-dot-breathe 1\.6s ease-in-out infinite;\s*\}/.test(css),
  "header dot pulse must only animate under prefers-reduced-motion: no-preference",
);
assert.ok(css.includes(".chp-pop .pop-state-badge .dot.sm.working"), "pop badge must get the same thinking dot treatment");
assert.match(
  css,
  /\.chp-pop \.pop-state-badge \.dot\.sm\.working::after,\s*\.chp-pop \.pop-state-badge \.dot\.sm\.starting::after\s*\{\s*content:\s*none;\s*animation:\s*none;\s*\}/,
  "pop badge thinking dot must disable inherited rotating ::after pseudo-element",
);
assert.match(
  css,
  /\.chp-pop \.pop-state-badge \.dot\.sm\.working,\s*\.chp-pop \.pop-state-badge \.dot\.sm\.starting\s*\{\s*animation:\s*chp-head-dot-breathe 1\.6s ease-in-out infinite;/,
  "pop badge thinking dot must reuse the shared opacity-only pulse",
);
// The global .dot.working composite must remain untouched for sidebar/crew surfaces.
assert.match(
  css,
  /\.dot\.working, \.dot\.starting \{ box-shadow: inset 0 0 0 1\.5px var\(--fg\); \}/,
  "global .dot.working rule must stay as-is (header override is scoped)",
);
assert.ok(css.includes("contain: strict; animation: spin .9s linear infinite;"), "global spinner must keep its original strict-contain spin");

// ─── 4. CSS: minimal dropdown + confirm bar + fit/overflow guards ────────
for (const sel of [
  ".chp-pop .pop-id-engine.chp-engine-dd",
  ".chp-eng-trigger",
  ".chp-eng-trigger-name",
  ".chp-eng-caret",
  ".chp-eng-menu",
  "@keyframes chp-eng-menu-in",
  ".chp-eng-opt",
  ".chp-eng-opt-name",
  ".chp-eng-check",
  ".chp-eng-opt.is-current .chp-eng-check",
  ".chp-eng-opt.is-preview",
  ".chp-eng-confirm",
  ".chp-eng-confirm-title",
  ".chp-eng-confirm-warn",
  ".chp-eng-confirm-err",
  ".chp-eng-confirm-acts",
  ".chp-eng-confirm-primary",
  ".chp-eng-queued",
  ".chp-eng-queued-head",
  ".chp-eng-queued-title",
  ".chp-eng-queued-target",
  ".chp-pop .pop-sec-models:has(.chp-eng-queued)",
  ".chp-pop .pop-head.is-long-badge .chp-eng-trigger",
  ".chp-pop .pop-state-badge-txt",
]) {
  assert.ok(css.includes(sel), "CSS missing selector " + sel);
}
assert.match(
  css,
  /\.chp-pop\s*\{[^}]*width:\s*min\(336px, calc\(100vw - 24px\)\);/,
  "pop width must stay 336px for the head cluster + dropdown",
);
// Strict left-edge alignment: trigger label glyph edge must sit on the
// .pop-id-name ("Calico") edge: -4px margin-left paired with 4px padding-left.
assert.match(
  css,
  /\.chp-eng-trigger\s*\{[^}]*margin-left:\s*-4px;[^}]*padding:\s*2px 6px 2px 4px;/,
  "trigger must use the -4px margin / 4px left-padding alignment trick",
);
// The vertical list must be an in-pop absolute panel (no nested popover)
// with a bounded height and internal scroll so 10+ engines never overflow.
assert.match(
  css,
  /\.chp-eng-menu\s*\{[^}]*position:\s*absolute;[^}]*top:\s*calc\(100% \+ 6px\);[^}]*min-width:\s*168px;[^}]*max-width:\s*min\(248px, calc\(100vw - 56px\)\);[^}]*max-height:\s*min\(224px, 42vh\);[^}]*overflow-y:\s*auto;/,
  "menu must be an absolute bounded scrolling vertical panel",
);
// Rows stack full-width with no wrapping: 5+ engines cannot crowd or wrap.
assert.match(
  css,
  /\.chp-eng-opt\s*\{[^}]*display:\s*flex;[^}]*width:\s*100%;[^}]*white-space:\s*nowrap;/,
  "engine rows must be full-width flex rows with nowrap labels",
);
// Entrance motion is GPU-only (opacity/transform) and disabled for reduced motion.
const menuKeyframes = css.slice(css.indexOf("@keyframes chp-eng-menu-in"), css.indexOf("}", css.indexOf("@keyframes chp-eng-menu-in")) + 1);
assert.ok(menuKeyframes.includes("opacity") && menuKeyframes.includes("transform"), "menu entrance must animate opacity/transform");
assert.ok(!/width|height|left|top|margin/.test(menuKeyframes.replace(/transform[^;]*/g, "")), "menu keyframes must not animate layout properties");
assert.ok(/@media \(prefers-reduced-motion: reduce\)[^@]*\.chp-eng-menu\s*\{\s*animation:\s*none;\s*\}/.test(css), "menu animation must be disabled under reduced motion");
assert.ok(
  css.includes("@media (max-width: 430px) {\n  .chp-pop { width: calc(100vw - 24px); max-height: min(520px, calc(var(--vh, 100dvh) - var(--head-h, 54px) - env(safe-area-inset-top, 0px) - 16px)); }"),
  "phone media query must keep the full-viewport pop width",
);

// ─── 5. i18n dictionaries: all keys bilingual with placeholder parity ────
function loadI18n() {
  const storage = new Map();
  const doc = {
    documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute() { return null; } },
    title: "Calico",
    querySelectorAll: () => [],
    querySelector: () => null,
    getElementById: () => null,
  };
  const win = {
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    document: doc,
    addEventListener() {},
    dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  };
  win.window = win;
  win.globalThis = win;
  vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });
  return win.CalicoI18n;
}
const I = loadI18n();
for (const k of NEW_KEYS) {
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh key " + k);
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en key " + k);
  assert.ok(typeof I.D.zh[k] === "string" && I.D.zh[k].length > 0, "zh key empty: " + k);
  assert.ok(typeof I.D.en[k] === "string" && I.D.en[k].length > 0, "en key empty: " + k);
  const zp = [...I.D.zh[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  const ep = [...I.D.en[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  assert.deepEqual(zp, ep, "placeholder mismatch for " + k);
}
assert.equal(I.D.zh["calico.head.engineSwitchConfirm"], WARN_ZH);
assert.ok(
  I.D.en["calico.head.engineSwitchConfirm"].includes("hands over and restarts a new session")
    && I.D.en["calico.head.engineSwitchConfirm"].includes("memory is kept automatically"),
  "en warning must convey handover/restart + memory preservation",
);
assert.ok(I.D.zh["calico.head.enginePreviewTitle"].includes("{engine}"), "preview title must parameterize engine");
assert.ok(I.D.en["calico.head.enginePreviewTitle"].includes("{engine}"), "en preview title must parameterize engine");
assert.ok(I.D.zh["calico.head.engineTriggerAria"].includes("{engine}"), "trigger aria zh must parameterize current engine");
assert.ok(I.D.en["calico.head.engineTriggerAria"].includes("{engine}"), "trigger aria en must parameterize current engine");

// ─── 6. Runtime table tests of the extracted dropdown renderer ───────────
// This is the contract-level coverage for the task's required cases:
// 5 engines must all render as stacked rows without pill-style overflow,
// a single engine must be the static non-interactive label, and opening the
// list produces the option markup whose click is wired to the preview +
// handover-confirm flow asserted in section 2/1.
const ddMarker = /@@ENGINE_DROPDOWN_START@@([\s\S]*?)@@ENGINE_DROPDOWN_END@@/;
const ddMatch = app.match(ddMarker);
assert.ok(ddMatch, "engine dropdown helper block must be extractable");
const ddSandbox = {
  esc: function (s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;").replace(/'/g, "&#39;");
  },
};
vm.createContext(ddSandbox);
vm.runInContext(ddMatch[1] + "\n;this.__dd = chpEngineDropdownHtml;", ddSandbox);
const dd = ddSandbox.__dd;
assert.strictEqual(typeof dd, "function", "chpEngineDropdownHtml must be a function");

const three = [
  { kind: "claude", label: "Claude" },
  { kind: "codex", label: "Codex" },
  { kind: "antigravity", label: "Antigravity" },
];
const five = [
  { kind: "claude", label: "Claude" },
  { kind: "codex", label: "Codex" },
  { kind: "antigravity", label: "Antigravity" },
  { kind: "cursor", label: "Cursor" },
  { kind: "doubao", label: "豆包" },
];

// 0 engines (first load / API failure) -> static secondary text, no control.
const h0 = dd({ engines: [], cur: "claude", open: true, staticText: "引擎 · Claude" });
assert.ok(h0.indexOf("chp-engine-static") !== -1, "0 engines must render the static slot");
assert.ok(h0.indexOf("引擎 · Claude") !== -1, "static text must be rendered");
assert.ok(h0.indexOf("data-engine-menu-toggle") === -1, "0 engines must not render a trigger");
assert.ok(h0.indexOf("chp-eng-menu") === -1, "0 engines must not render a menu");

// 1 engine -> static label with no caret and no click target even if open=true.
const h1 = dd({ engines: [three[2]], cur: "antigravity", open: true, staticText: "引擎 · Antigravity" });
assert.ok(h1.indexOf("chp-engine-static") !== -1, "single engine must degrade to the static label");
assert.ok(h1.indexOf("引擎 · Antigravity") !== -1, "single-engine static text must name the engine");
assert.ok(h1.indexOf("chp-eng-caret") === -1, "single engine must not show the caret");
assert.ok(h1.indexOf("data-engine-menu-toggle") === -1, "single engine must not be interactive");
assert.ok(h1.indexOf("chp-eng-check") === -1, "static state must not render the list check");

// 3 engines closed -> aligned lightweight trigger only; list not in DOM.
const hc = dd({ engines: three, cur: "antigravity", open: false, triggerName: "Antigravity", triggerAria: "切换引擎（当前：Antigravity）", ariaLabel: "切换 Calico 引擎", staticText: "引擎 · Antigravity" });
assert.ok(hc.indexOf('class="pop-id-engine chp-engine-dd" data-engine-dd') !== -1, "multi-engine slot must be the dropdown wrapper");
assert.ok(hc.indexOf('data-engine-menu-toggle') !== -1, "must render the trigger button");
assert.ok(hc.indexOf('aria-expanded="false"') !== -1, "closed trigger must expose aria-expanded=false");
assert.ok(hc.indexOf('aria-haspopup="listbox"') !== -1, "trigger must declare a listbox popup");
assert.ok(hc.indexOf("chp-eng-caret") !== -1, "trigger must carry the tiny caret");
assert.ok(hc.indexOf('class="chp-eng-trigger-name">Antigravity<') !== -1, "trigger must show the current engine name");
assert.ok(hc.indexOf('id="chp-engine-menu"') === -1, "closed menu must not be rendered");
assert.ok(hc.indexOf("chp-eng-pill") === -1, "dropdown output must never contain pill classes");

// 3 engines open -> vertical list, exactly one current row with the ✓.
const ho = dd({ engines: three, cur: "antigravity", open: true, triggerName: "Antigravity", ariaLabel: "Switch Calico engine" });
assert.ok(ho.indexOf('aria-expanded="true"') !== -1, "open trigger must expose aria-expanded=true");
assert.ok(ho.indexOf('role="listbox"') !== -1, "menu must have listbox role");
assert.strictEqual((ho.match(/data-engine-opt=/g) || []).length, 3, "open menu must render all 3 rows");
assert.strictEqual((ho.match(/class="chp-eng-opt is-current"/g) || []).length, 1, "exactly one current row");
assert.ok(ho.indexOf('data-engine-opt="antigravity"') !== -1, "current engine row must be keyed");
const curIdx = ho.indexOf('data-engine-opt="antigravity"');
const curRow = ho.slice(Math.max(0, curIdx - 260), curIdx + 320);
assert.ok(curRow.indexOf('aria-selected="true"') !== -1, "current row must be aria-selected=true");
assert.ok(curRow.indexOf("chp-eng-check") !== -1, "current row must carry the check glyph");
assert.ok(ho.indexOf('data-engine-opt="claude"') !== -1 && ho.indexOf('data-engine-opt="codex"') !== -1, "the other engines must be listed");
assert.strictEqual((ho.match(/role="option"/g) || []).length, 3, "each row must be an option");

// 5 engines (future Cursor / 豆包 / Pi ...) -> all rows stack, one check,
// preview target marked amber without moving the current check.
const h5 = dd({ engines: five, cur: "claude", preview: "cursor", open: true, triggerName: "Claude", ariaLabel: "Switch Calico engine" });
assert.strictEqual((h5.match(/data-engine-opt=/g) || []).length, 5, "all 5 engines must render rows");
assert.strictEqual((h5.match(/class="chp-eng-opt is-current"/g) || []).length, 1, "exactly one current row among 5");
assert.ok(h5.indexOf('class="chp-eng-opt is-preview"') !== -1, "preview target row must carry is-preview");
assert.ok(h5.indexOf('data-engine-opt="doubao"') !== -1 && h5.indexOf("豆包") !== -1, "fifth CJK engine must render");
assert.strictEqual((h5.match(/role="option"/g) || []).length, 5, "all 5 rows must be options");
const cur5Idx = h5.indexOf('data-engine-opt="claude"');
assert.ok(h5.slice(cur5Idx, cur5Idx + 300).indexOf("chp-eng-check") !== -1, "the live engine keeps the ✓ at 5-engine scale");

// API-supplied labels are escaped (defense in depth for the mock/future kinds).
const hx = dd({ engines: [{ kind: "x", label: "<img src=x onerror=1>" }, { kind: "y", label: "Y" }], cur: "y", open: true, triggerName: "Y" });
assert.ok(hx.indexOf("&lt;img src=x onerror=1&gt;") !== -1, "engine labels must be HTML-escaped");
assert.ok(hx.indexOf("<img src=x") === -1, "raw markup must not survive into the slot");

// ─── 7. Go route + handler wiring (backend contract unchanged) ───────────
assert.ok(apiGo.includes('api("GET /api/super/engines", s.superRouterEngines)'), "superapi must register GET /api/super/engines");
assert.ok(apiGo.includes('api("POST /api/super/router/engine", s.superSwitchRouterEngine)'), "superapi must register POST /api/super/router/engine");
assert.ok(apiGo.includes('api("POST /api/super/router/engine/cancel", s.superCancelSwitchRouterEngine)'), "superapi must register POST /api/super/router/engine/cancel");
assert.match(engGo, /EffortExplicit\s+bool\s+\x60json:"effort_explicit,omitempty"\x60/, "switchRouterEngineRequest must expose optional effort_explicit field");
assert.match(engGo, /Force\s+bool\s+\x60json:"force,omitempty"\x60/, "switchRouterEngineRequest must expose optional force field");
assert.match(engGo, /Cancel\s+bool\s+\x60json:"cancel,omitempty"\x60/, "switchRouterEngineRequest must expose optional cancel field");
assert.ok(engGo.includes("func (s *Server) superRouterEngines"), "engine_switch.go must implement superRouterEngines");
assert.ok(engGo.includes("func (s *Server) superSwitchRouterEngine"), "engine_switch.go must implement superSwitchRouterEngine");
assert.ok(engGo.includes('var routerEngineWebKinds = []string{"claude", "codex", "antigravity", "cursor", "pi", "omp"}'), "router engine web kinds must include claude/codex/antigravity/cursor/pi/omp");
assert.ok(app.includes('cursor: "Cursor", pi: "Pi", omp: "Oh My Pi"'), "CHP_ENGINE_SHORT must include Cursor, Pi, and Oh My Pi");
assert.ok(app.includes('["cursor", "Cursor", "cursor"], ["pi", "Pi", "pi"], ["omp", "Oh My Pi", "omp"]'), "settingsRouterKindOptsHTML must include Cursor, Pi, and Oh My Pi");
assert.ok(app.includes('k === "claude" || k === "codex" || k === "antigravity" || k === "cursor" || k === "pi" || k === "omp"'), "onbWebKind must allow cursor/pi/omp");

// Verify settings router kind options, oh-my-pi alias normalization, and fallback helpers at runtime.
{
  const label = "web/app-panels.js", src = bundle.readWebAppPanelsJS();
  const fnStart = src.indexOf("function settingsRouterKindOptsHTML(");
  assert.ok(fnStart >= 0, label + " missing settingsRouterKindOptsHTML");
  const fnEnd = src.indexOf("function settingsWorkerKindOptsHTML(", fnStart);
  assert.ok(fnEnd > fnStart, label + " missing settingsWorkerKindOptsHTML boundary");
  const fbStart = src.indexOf("function normRouterFallbackKind(");
  const fbEnd = src.indexOf("function formatRouterFallbackLabel(", fbStart);
  assert.ok(fbStart >= 0 && fbEnd > fbStart, label + " missing router fallback helpers");
  const sb = {
    esc: (s) => String(s == null ? "" : s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"),
    standalonePluginsFor: () => [],
    pluginGlyphKey: () => "plugin",
    pluginLabelOf: (k) => k,
    chpEngines: [],
    __S: { chpEngines: [] },
    ROUTER_FALLBACK_SEP: "|",
  };
  vm.createContext(sb);
  vm.runInContext(
    src.slice(fnStart, fnEnd) + "\n" + src.slice(fbStart, fbEnd) +
    "\n;this.__routerOpts = settingsRouterKindOptsHTML; this.__normFb = normRouterFallbackKind; this.__fbLabel = routerFallbackEngineLabel; this.__fbGlyph = routerFallbackGlyph;",
    sb,
  );
  const piHtml = sb.__routerOpts("pi");
  assert.ok(piHtml.includes('<option value="pi" data-glyph="pi" selected>Pi</option>'), label + " must render selected Pi router option");
  assert.ok(piHtml.includes('<option value="omp" data-glyph="omp" >Oh My Pi</option>'), label + " must render Oh My Pi router option");
  const aliasHtml = sb.__routerOpts("oh-my-pi");
  assert.ok(aliasHtml.includes('<option value="omp" data-glyph="omp" selected>Oh My Pi</option>'), label + " must normalize oh-my-pi alias to selected omp option");
  assert.strictEqual(sb.__normFb("oh-my-pi"), "omp", label + " normRouterFallbackKind must normalize oh-my-pi");
  assert.strictEqual(sb.__fbLabel("pi"), "Pi", label + " routerFallbackEngineLabel(pi)");
  assert.strictEqual(sb.__fbLabel("oh-my-pi"), "Oh My Pi", label + " routerFallbackEngineLabel(oh-my-pi)");
  assert.strictEqual(sb.__fbGlyph("pi"), "pi", label + " routerFallbackGlyph(pi)");
  assert.strictEqual(sb.__fbGlyph("oh-my-pi"), "omp", label + " routerFallbackGlyph(oh-my-pi)");
}
for (const code of ["invalid_engine", "confirm_required", "engine_not_installed", "handover_in_progress", "router_busy", "hub_updating", "router_down", "handover_failed"]) {
  assert.ok(engGo.includes('"' + code + '"'), "engine_switch.go must emit error code " + code);
}
assert.ok(srvGo.includes("engineLookup func(binName string) string"), "Server must carry the injectable engineLookup seam");
// The shared handover error mapper must be used by both the legacy handover route and the new switch.
assert.ok(apiGo.includes("writeHandoverError(w, err)"), "legacy superHandover must reuse writeHandoverError");

console.log("engine dropdown contract ok (" + NEW_KEYS.length + " i18n keys, extracted renderer cases 0/1/3/5, ring + routes)");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("engine switch frontend contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}

// TestWebForceEngineSwitchBusyEscapeVM exercises the real bundled web/app.js
// inside a Node VM to verify progressive disclosure of the
// force-switch escape action: zero UI noise in normal state and on non-busy
// guards, instant upgrade to force-switch on 409 router_busy, force:true POST
// resubmission, and clean state reset on cancel/preview change/completion.
func TestWebForceEngineSwitchBusyEscapeVM(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

async function runSuite(label, appSrc) {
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
  function makeEl(id = "") {
    const listeners = new Map();
    const attrs = new Map();
    const styles = new Map();
    const el = {
      id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false,
      className: "", title: "",
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, scrollWidth: 400, clientWidth: 400,
      offsetWidth: 400, offsetHeight: 60, offsetParent: {}, isConnected: true,
      _rect: { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 },
      _qs: {}, _qsa: {}, _focused: 0,
      _popoverOpen: false,
      showPopover() { el._popoverOpen = true; },
      hidePopover() { el._popoverOpen = false; },
      matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains(node) { return node === el || Object.values(el._qs).includes(node); },
      append(...nodes) {
        for (const n of nodes) {
          if (!n) continue;
          n.parentNode = el;
          el.children.push(n);
        }
        el.firstElementChild = el.children[0] || null;
      },
      remove() {
        if (el.parentNode && Array.isArray(el.parentNode.children)) {
          const i = el.parentNode.children.indexOf(el);
          if (i >= 0) el.parentNode.children.splice(i, 1);
          el.parentNode.firstElementChild = el.parentNode.children[0] || null;
        }
      },
      after() {}, focus() { el._focused++; }, click() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return el._rect; },
    };
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

  const docListeners = new Map();
  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    activeElement: null,
    hasFocus: () => true,
    ariaNotify() {},
    createElement: (tag) => makeEl(tag),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  const enginePosts = [];
  let nextEngineResp = { ok: true, status: 202, data: { ok: true, mode: "restart", switched: true, kind: "codex", current: "codex", settings: { router_kind: "codex", router_model: "gpt-5.4" } } };
  let superResp = {
    router: { alive: true, status: "working", kind: "claude", model: "claude-sonnet-4-5", pending: false, handover: false, context: 0 },
    entries: [], pending: [], pinned: [], workers: [],
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1200, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "force-switch-uuid" },
    performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    confirm: () => true,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      if (u === "/api/super/engines") {
        return { ok: true, status: 200, json: async () => ({ engines: [{ kind: "claude", label: "Claude", installed: true }, { kind: "codex", label: "Codex", installed: true }, { kind: "antigravity", label: "Antigravity", installed: true }], current: "claude" }) };
      }
      if (u.startsWith("/api/models")) {
        return { ok: true, status: 200, json: async () => ({ default: "gpt-5.4", models: [{ id: "gpt-5.4", label: "GPT-5.4" }, { id: "gpt-5.3", label: "GPT-5.3" }] }) };
      }
      if (u === "/api/super/settings") {
        return { ok: true, status: 200, json: async () => ({ settings: { router_kind: "claude", router_model: "claude-sonnet-4-5" } }) };
      }
      if (u === "/api/super/router/engine") {
        enginePosts.push(body);
        const r = nextEngineResp;
        return { ok: r.ok, status: r.status, json: async () => r.data };
      }
      if (u === "/api/super") {
        return { ok: true, status: 200, json: async () => superResp };
      }
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setChpOpen: (v) => { chpOpen = !!v; }, ensureChpEngines, chpChooseEngine, chpPickPreviewModel, chpCancelEnginePreview, chpConfirmEngineSwitch, renderCalicoHeadPop, getRouter: () => sup.router, getBusyForce: () => chpEngineBusyForce };\n})();"
  );
  vm.runInNewContext(instrumented, ctx, { filename: label });
  const T = ctx.__test;
  const pop = getEl("#calico-head-pop");
  const confirmEl = makeEl("confirm-btn");
  pop._qs["[data-engine-confirm]"] = confirmEl;
  const toasts = getEl("#toasts");

  T.setSup(superResp);
  T.setChpOpen(true);
  await T.ensureChpEngines(true);
  await T.chpChooseEngine("codex");

  // 1) Normal preview state: zero force UI noise
  assert.ok(pop.innerHTML.includes("切换引擎将交接并重启新会话（记忆自动保留）"), label + ": normal preview shows handover warning");
  assert.ok(pop.innerHTML.includes("确认切换"), label + ": normal preview shows confirm label");
  assert.ok(!pop.innerHTML.includes("data-engine-force"), label + ": normal preview must NOT render data-engine-force");
  assert.ok(!pop.innerHTML.includes("不等了，强制切换"), label + ": normal preview must NOT show force label");
  assert.ok(!pop.innerHTML.includes("跳过当前轮交接"), label + ": normal preview must NOT show force hint");
  assert.equal(T.getBusyForce(), false);

  // 2) Non-busy guards (handover_in_progress / hub_updating) must NOT expose force-switch
  for (const [status, code] of [[409, "handover_in_progress"], [503, "hub_updating"]]) {
    nextEngineResp = { ok: false, status, data: { error: code, code } };
    await T.chpConfirmEngineSwitch();
    assert.equal(T.getBusyForce(), false, label + ": " + code + " must NOT activate force escape");
    assert.ok(!pop.innerHTML.includes("data-engine-force"), label + ": " + code + " must NOT render data-engine-force");
    assert.ok(!pop.innerHTML.includes("不等了，强制切换"), label + ": " + code + " must NOT render force label");
  }

  // 3) 409 router_busy progressively reveals force-switch escape in confirm card
  enginePosts.length = 0;
  toasts.children.length = 0;
  confirmEl._focused = 0;
  nextEngineResp = { ok: false, status: 409, data: { error: "calico is still answering", code: "router_busy" } };
  await T.chpConfirmEngineSwitch();
  assert.equal(enginePosts.length, 1, label + ": initial attempt sends 1 POST");
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "", confirm: true }, label + ": normal confirm omits force");
  assert.equal(T.getBusyForce(), true, label + ": router_busy activates force escape");
  assert.ok(pop.innerHTML.includes('data-engine-force="1"'), label + ": router_busy adds data-engine-force=1");
  assert.ok(pop.innerHTML.includes('aria-describedby="chp-eng-force-hint"'), label + ": upgraded button links force hint via aria-describedby");
  assert.ok(pop.innerHTML.includes("跳过当前轮交接，直接重启并切换"), label + ": router_busy renders short force explanation");
  assert.ok(pop.innerHTML.includes("不等了，强制切换"), label + ": router_busy upgrades confirm button label");
  assert.ok(confirmEl._focused >= 1, label + ": router_busy focuses upgraded force-switch button");

  // 4) Picking another preview model or switching target engine clears force state back to normal
  T.chpPickPreviewModel("gpt-5.3");
  assert.equal(T.getBusyForce(), false, label + ": picking preview model clears force escape");
  assert.ok(!pop.innerHTML.includes("data-engine-force"), label + ": picking preview model restores normal confirm");
  await T.chpConfirmEngineSwitch(); // trigger router_busy again on gpt-5.3
  assert.equal(T.getBusyForce(), true);
  await T.chpChooseEngine("antigravity");
  assert.equal(T.getBusyForce(), false, label + ": choosing another engine clears force escape");
  T.chpCancelEnginePreview();
  await T.chpChooseEngine("codex");
  assert.equal(T.getBusyForce(), false);

  // 5) Re-trigger router_busy and click upgraded [data-engine-confirm data-engine-force="1"] via DOM delegation
  enginePosts.length = 0;
  toasts.children.length = 0;
  nextEngineResp = { ok: false, status: 409, data: { error: "busy", code: "router_busy" } };
  await T.chpConfirmEngineSwitch();
  assert.equal(T.getBusyForce(), true);

  nextEngineResp = {
    ok: true, status: 202,
    data: { ok: true, switched: true, mode: "restart", kind: "codex", current: "codex", settings: { router_kind: "codex", router_model: "gpt-5.4" } },
  };
  superResp = {
    router: { alive: true, status: "idle", kind: "codex", model: "gpt-5.4", pending: false, handover: false, context: 0 },
    entries: [], pending: [], pinned: [], workers: [],
  };
  confirmEl.dataset = { engineConfirm: "", engineForce: "1" };
  confirmEl.disabled = false;
  confirmEl.closest = (sel) => (sel === "[data-engine-confirm]" ? confirmEl : null);
  doc.dispatch("click", { target: confirmEl });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  assert.equal(enginePosts.length, 2, label + ": clicking force button submits second POST");
  assert.deepEqual(enginePosts[1], { kind: "codex", model: "gpt-5.4", effort: "", confirm: true, force: true }, label + ": forced click sends force:true");
  assert.equal(T.getBusyForce(), false, label + ": successful force switch clears busy-force flag");
  assert.equal(T.getRouter().kind, "codex", label + ": router kind updates to codex");
  assert.equal(T.getRouter().pending, false, label + ": mode=restart does not leave router.pending stuck true");
  assert.ok(!pop.innerHTML.includes("chp-eng-confirm"), label + ": successful force switch exits preview confirm card");
  const lastToast = toasts.children[toasts.children.length - 1];
  assert.ok(lastToast && lastToast.dataset.msg.includes("已强制切换到 Codex"), label + ": shows force-switched toast, got " + (lastToast && lastToast.dataset.msg));
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("force engine switch busy-escape VM ok (web/app.js)");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("force engine switch VM test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}

// TestWebEngineSwitchBusyQueueVM exercises the busy-queue UX in web/app.js:
// confirming while busy transitions calmly into the
// queued card (zero red error), reflects queued target in topbar + popover,
// supports canceling via button or selecting the running engine, supports
// force-switching directly from the queued card (preserving effort/explicit
// default), and updates seamlessly when SSE delivers handover -> new engine.
func TestWebEngineSwitchBusyQueueVM(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

async function runSuite(label, appSrc) {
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
  function makeEl(id = "") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false,
      className: "", title: "",
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, scrollWidth: 400, clientWidth: 400,
      offsetWidth: 400, offsetHeight: 60, offsetParent: {}, isConnected: true,
      _rect: { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 },
      _qs: {}, _qsa: {}, _popoverOpen: false,
      showPopover() { el._popoverOpen = true; },
      hidePopover() { el._popoverOpen = false; },
      matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener() {},
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains(node) { return node === el || Object.values(el._qs).includes(node); },
      append(...nodes) {
        for (const n of nodes) { if (!n) continue; n.parentNode = el; el.children.push(n); }
        el.firstElementChild = el.children[0] || null;
      },
      appendChild(n) { if (n) { n.parentNode = el; el.children.push(n); el.firstElementChild = el.children[0] || null; } return n; },
      remove() {
        if (el.parentNode && Array.isArray(el.parentNode.children)) {
          const i = el.parentNode.children.indexOf(el);
          if (i >= 0) el.parentNode.children.splice(i, 1);
          el.parentNode.firstElementChild = el.parentNode.children[0] || null;
        }
      },
      after() {}, focus() {}, click() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return el._rect; },
    };
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

  const docListeners = new Map();
  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true, ariaNotify() {},
    createElement: (tag) => makeEl(tag),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  const enginePosts = [];
  const cancelPosts = [];
  let superResp = {
    router: { alive: true, status: "working", kind: "claude", model: "claude-opus-4-6", effort: "high", pending: false, handover: false, context: 20 },
    entries: [], pending: [], pinned: [], workers: [],
  };
  let curSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "high" };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1200, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "queue-switch-uuid" }, performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    confirm: () => true,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      if (u === "/api/super/engines") {
        return { ok: true, status: 200, json: async () => ({ engines: [{ kind: "claude", label: "Claude", installed: true }, { kind: "codex", label: "Codex", installed: true }], current: curSettings.router_kind }) };
      }
      if (u.startsWith("/api/models")) {
        return { ok: true, status: 200, json: async () => ({ default: "gpt-5.4", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["low", "medium", "high", "xhigh"] }], efforts: ["low", "medium", "high", "xhigh"] }) };
      }
      if (u === "/api/super/settings") {
        return { ok: true, status: 200, json: async () => ({ settings: curSettings }) };
      }
      if (u === "/api/super/router/engine/cancel") {
        cancelPosts.push(body || {});
        superResp = { ...superResp, router: { ...superResp.router, pending_switch: null } };
        return { ok: true, status: 200, json: async () => ({ ok: true, canceled: true, queued: false, current: curSettings.router_kind, settings: curSettings }) };
      }
      if (u === "/api/super/router/engine") {
        enginePosts.push(body);
        if (body.force) {
          curSettings = { router_kind: body.kind, router_model: body.model || "", ...(body.effort ? { router_effort: body.effort } : {}) };
          superResp = { ...superResp, router: { ...superResp.router, kind: body.kind, model: body.model || "", effort: body.effort || "", status: "idle", pending_switch: null } };
          return { ok: true, status: 202, json: async () => ({ ok: true, switched: true, mode: "restart", kind: body.kind, current: body.kind, settings: curSettings }) };
        }
        const ps = { kind: body.kind, label: body.kind === "codex" ? "Codex" : "Claude", model: body.model || "", effort: body.effort || "", effort_explicit: !!body.effort_explicit };
        superResp = { ...superResp, router: { ...superResp.router, pending_switch: ps } };
        return { ok: true, status: 202, json: async () => ({ ok: true, queued: true, switched: false, mode: "queued", kind: body.kind, current: curSettings.router_kind, pending_switch: ps, settings: curSettings }) };
      }
      if (u === "/api/super") return { ok: true, status: 200, json: async () => superResp };
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setSup: (s) => { sup = normSup(s); renderCalicoHead(); }, setSettings: (s) => { chpSyncSettingsBase(s, sup.router); }, setChpOpen: (v) => { chpOpen = !!v; }, ensureChpEngines, chpChooseEngine, chpPickPreviewEffort, chpConfirmEngineSwitch, chpCancelQueuedEngineSwitch, chpForceQueuedEngineSwitch, renderCalicoHead, renderCalicoHeadPop, getRouter: () => sup.router };\n})();"
  );
  vm.runInNewContext(instrumented, ctx, { filename: label });
  const T = ctx.__test;
  const pop = getEl("#calico-head-pop");
  const toasts = getEl("#toasts");

  T.setSup(superResp);
  T.setSettings(curSettings);
  T.setChpOpen(true);
  await T.ensureChpEngines(true);

  // 1) Busy confirm queues cleanly: zero red error, calm toast, queued card with 2 clean buttons, topbar shows target.
  await T.chpChooseEngine("codex");
  T.chpPickPreviewEffort("low");
  await T.chpConfirmEngineSwitch();
  assert.equal(enginePosts.length, 1);
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "low", confirm: true });
  assert.ok(pop.innerHTML.includes("chp-eng-queued"), label + ": queued card renders");
  assert.ok(!pop.innerHTML.includes("chp-eng-confirm-err"), label + ": no red error text when queued");
  assert.ok(pop.innerHTML.includes("data-engine-queue-cancel") && pop.innerHTML.includes("取消排队"), label + ": cancel queue button rendered");
  assert.ok(pop.innerHTML.includes("data-engine-queue-force") && pop.innerHTML.includes("不等了，强制切换"), label + ": force switch button rendered");
  assert.ok(pop.innerHTML.includes("Codex · GPT-5.4 · 低"), label + ": queued card shows target engine + model + effort");
  assert.ok(getEl("#calico-head-model").textContent.includes("本轮后切至 Codex · GPT-5.4 · 低"), label + ": topbar indicates queued switch target");
  const qToast = toasts.children[toasts.children.length - 1];
  assert.ok(qToast && qToast.dataset.msg.includes("已排队，本轮结束后自动切换到 Codex · GPT-5.4 · 低"), label + ": calm queued toast shown");
  assert.equal(qToast.classList.contains("attn"), false, label + ": queued toast must not use attn/error tone");

  // 2) Clicking cancel button via DOM delegation calls /api/super/router/engine/cancel and clears UI.
  const cancelBtn = makeEl("q-cancel");
  cancelBtn.dataset = { engineQueueCancel: "" };
  cancelBtn.disabled = false;
  cancelBtn.closest = (sel) => (sel === "[data-engine-queue-cancel]" ? cancelBtn : sel === "#calico-head-pop" ? pop : null);
  pop._qs["__qc"] = cancelBtn;
  doc.dispatch("click", { target: cancelBtn });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(cancelPosts.length, 1, label + ": cancel button POSTs /api/super/router/engine/cancel");
  assert.ok(!pop.innerHTML.includes("chp-eng-queued"), label + ": queued card disappears after cancel");
  assert.ok(!getEl("#calico-head-model").textContent.includes("本轮后切至"), label + ": topbar restores normal model text after cancel");

  // 3) Re-queue with explicit default (effort_explicit: true), then click [data-engine-queue-force].
  await T.chpChooseEngine("codex");
  T.chpPickPreviewEffort("");
  await T.chpConfirmEngineSwitch();
  assert.ok(pop.innerHTML.includes("chp-eng-queued"));
  enginePosts.length = 0;
  const forceBtn = makeEl("q-force");
  forceBtn.dataset = { engineQueueForce: "" };
  forceBtn.disabled = false;
  forceBtn.closest = (sel) => (sel === "[data-engine-queue-force]" ? forceBtn : sel === "#calico-head-pop" ? pop : null);
  pop._qs["__qf"] = forceBtn;
  doc.dispatch("click", { target: forceBtn });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(enginePosts.length, 1, label + ": force button submits force switch POST");
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "", effort_explicit: true, confirm: true, force: true }, label + ": force from queued card preserves effort_explicit");
  assert.ok(!pop.innerHTML.includes("chp-eng-queued"), label + ": queued card clears after force switch");
  assert.equal(T.getRouter().kind, "codex");

  // 4) SSE transition from queued -> handover -> completed new engine updates topbar and popover automatically.
  curSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "high" };
  superResp = { router: { alive: true, status: "working", kind: "claude", model: "claude-opus-4-6", effort: "high", pending_switch: { kind: "codex", label: "Codex", model: "gpt-5.4", effort: "low" }, context: 20 }, entries: [], pending: [], pinned: [], workers: [] };
  T.setSup(superResp);
  T.setSettings(curSettings);
  T.renderCalicoHead();
  assert.ok(pop.innerHTML.includes("chp-eng-queued"), label + ": SSE pending_switch surfaces queued card on other clients");
  assert.ok(getEl("#calico-head-model").textContent.includes("本轮后切至 Codex · GPT-5.4 · 低"));

  // Turn ends -> handover starts
  T.setSup({ ...superResp, router: { alive: true, status: "working", kind: "claude", model: "claude-opus-4-6", handover: true, pending_switch: null, context: 20 } });
  assert.ok(!pop.innerHTML.includes("chp-eng-queued"), label + ": handover clears queued card");

  // New engine comes online
  curSettings = { router_kind: "codex", router_model: "gpt-5.4", router_effort: "low" };
  T.setSup({ ...superResp, router: { alive: true, status: "idle", kind: "codex", model: "gpt-5.4", effort: "low", handover: false, pending_switch: null, context: 5 } });
  T.setSettings(curSettings);
  T.renderCalicoHead();
  assert.equal(getEl("#calico-head-effort").textContent, "· 低", label + ": completed auto-switch updates topbar effort");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("engine switch busy-queue VM ok (web/app.js)");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("engine switch busy-queue VM test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
