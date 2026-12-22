package calico

import (
	"path/filepath"
	"testing"
)

func TestButtonActiveStatesTwoLayerSpec(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("node:assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

function cssBlock(src, selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.equal(!!m, true, "expected CSS block for " + selector);
  return m[1];
}

function hexToRgb(h) {
  const s = h.replace("#", "");
  return [0, 2, 4].map((i) => parseInt(s.slice(i, i + 2), 16));
}
function rgbToHex([r, g, b]) {
  return "#" + [r, g, b].map((v) => Math.round(v).toString(16).padStart(2, "0")).join("");
}
function blendHex(fgHex, bgHex, alpha) {
  const f = hexToRgb(fgHex), b = hexToRgb(bgHex);
  return rgbToHex([0, 1, 2].map((i) => f[i] * alpha + b[i] * (1 - alpha)));
}
function relLum(hex) {
  const [r, g, b] = hexToRgb(hex).map((v) => {
    const c = v / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
function contrast(a, b) {
  const la = relLum(a), lb = relLum(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}
function rgbToHsl(hex) {
  let [r, g, b] = hexToRgb(hex).map((v) => v / 255);
  const max = Math.max(r, g, b), min = Math.min(r, g, b), d = max - min;
  let h = 0, s = 0, l = (max + min) / 2;
  if (d) {
    s = d / (1 - Math.abs(2 * l - 1));
    if (max === r) h = ((g - b) / d + (g < b ? 6 : 0)) * 60;
    else if (max === g) h = ((b - r) / d + 2) * 60;
    else h = ((r - g) / d + 4) * 60;
  }
  return { h, s, l };
}

function extractHexToken(block, name) {
  const m = block.match(new RegExp(name + ":\\s*(#[0-9a-fA-F]{6})\\s*;"));
  assert.equal(!!m, true, "missing hex token " + name);
  return m[1].toLowerCase();
}

// ─── 1. Semantic Two-Layer Tokens (Light + System Dark + Explicit Dark) ───
const requiredTokens = [
  "--st-tint", "--st-tint-strong", "--st-seam", "--st-seam-hover",
  "--st-solid-bg", "--st-solid-fg",
  "--like-fg", "--like-fg-hover", "--like-tint", "--like-tint-hover",
  "--like-seam", "--like-seam-hover", "--like-on-solid",
  "--ok-fg", "--ok-tint",
  "--danger-fg", "--danger-tint", "--danger-solid-bg", "--danger-solid-bg-hover", "--danger-solid-fg",
];

{
  const label = "web/app.css", src = cssSrc;
  const lightRoot = cssBlock(src, ":root");
  const sysDarkRoot = cssBlock(src, ':root:not([data-theme="light"])');
  const expDarkRoot = cssBlock(src, ':root[data-theme="dark"]');

  for (const tok of requiredTokens) {
    assert.equal(lightRoot.includes(tok + ":"), true, label + " light :root missing " + tok);
    assert.equal(sysDarkRoot.includes(tok + ":"), true, label + " system dark missing " + tok);
    assert.equal(expDarkRoot.includes(tok + ":"), true, label + " explicit dark missing " + tok);
  }

  // System dark and explicit dark hex tokens must stay identical.
  for (const tok of ["--like-fg", "--like-fg-hover", "--like-on-solid", "--ok-fg", "--danger-fg", "--danger-solid-bg", "--danger-solid-bg-hover", "--danger-solid-fg"]) {
    assert.equal(extractHexToken(sysDarkRoot, tok), extractHexToken(expDarkRoot, tok), label + " system/explicit dark mismatch for " + tok);
  }

  // Contrast & hue verification for Light theme (#ffffff canvas, #f7f7f6 secondary)
  const likeLight = extractHexToken(lightRoot, "--like-fg");
  const likeLightHover = extractHexToken(lightRoot, "--like-fg-hover");
  const likeLightOnSolid = extractHexToken(lightRoot, "--like-on-solid");
  const okLight = extractHexToken(lightRoot, "--ok-fg");
  const dangerLight = extractHexToken(lightRoot, "--danger-fg");
  const dangerSolidLight = extractHexToken(lightRoot, "--danger-solid-bg");
  const dangerSolidLightFg = extractHexToken(lightRoot, "--danger-solid-fg");

  const likeLightHsl = rgbToHsl(likeLight);
  const likeLightHoverHsl = rgbToHsl(likeLightHover);
  assert.equal(likeLight, "#fb7299", label + " light --like-fg must be classic sakura pink #fb7299");
  assert.equal(likeLightHsl.h >= 335 && likeLightHsl.h <= 352, true, label + " light --like-fg must stay in sakura pink hue range, got " + likeLightHsl.h.toFixed(1));
  assert.equal(likeLightHoverHsl.h >= 335 && likeLightHoverHsl.h <= 352 && likeLightHoverHsl.l < likeLightHsl.l, true, label + " light --like-fg-hover must be a slightly deeper sakura pink");
  assert.equal(lightRoot.includes("--like-tint: rgba(251, 114, 153, 0.11);"), true, label + " light --like-tint must be rgba(251, 114, 153, 0.11)");
  assert.equal(lightRoot.includes("--like-seam: color-mix(in srgb, #fb7299 11%, var(--bg));"), true, label + " light --like-seam must match 11% sakura tint over coat --bg");
  assert.equal(likeLightOnSolid, "#ffffff", label + " light --like-on-solid must stay #ffffff");
  assert.equal(contrast(okLight, blendHex(okLight, "#ffffff", 0.08)) >= 4.5, true, label + " light --ok-fg vs --ok-tint < 4.5");
  assert.equal(contrast(dangerLight, blendHex(dangerLight, "#ffffff", 0.08)) >= 4.5, true, label + " light --danger-fg vs --danger-tint < 4.5");
  assert.equal(contrast(dangerSolidLightFg, dangerSolidLight) >= 4.5, true, label + " light danger solid contrast < 4.5");

  // Contrast & hue verification for Dark theme (#111113 graphite canvas)
  const likeDark = extractHexToken(expDarkRoot, "--like-fg");
  const likeDarkHover = extractHexToken(expDarkRoot, "--like-fg-hover");
  const likeDarkOnSolid = extractHexToken(expDarkRoot, "--like-on-solid");
  const okDark = extractHexToken(expDarkRoot, "--ok-fg");
  const dangerDark = extractHexToken(expDarkRoot, "--danger-fg");
  const dangerSolidDark = extractHexToken(expDarkRoot, "--danger-solid-bg");
  const dangerSolidDarkFg = extractHexToken(expDarkRoot, "--danger-solid-fg");

  const likeDarkHsl = rgbToHsl(likeDark);
  const likeDarkHoverHsl = rgbToHsl(likeDarkHover);
  assert.equal(likeDark, "#ff85a8", label + " dark --like-fg must be classic dark sakura pink #ff85a8");
  assert.equal(likeDarkHsl.h >= 335 && likeDarkHsl.h <= 352, true, label + " dark --like-fg must stay in sakura pink hue range, got " + likeDarkHsl.h.toFixed(1));
  assert.equal(likeDarkHoverHsl.h >= 335 && likeDarkHoverHsl.h <= 352 && likeDarkHoverHsl.l > likeDarkHsl.l, true, label + " dark --like-fg-hover must be a slightly brighter sakura pink");
  assert.equal(sysDarkRoot.includes("--like-tint: rgba(251, 114, 153, 0.16);") && expDarkRoot.includes("--like-tint: rgba(251, 114, 153, 0.16);"), true, label + " dark --like-tint must be rgba(251, 114, 153, 0.16)");
  assert.equal(sysDarkRoot.includes("--like-seam: color-mix(in srgb, #fb7299 16%, var(--bg));") && expDarkRoot.includes("--like-seam: color-mix(in srgb, #fb7299 16%, var(--bg));"), true, label + " dark --like-seam must match 16% sakura tint over coat --bg");
  assert.equal(contrast(likeDark, "#111113") >= 7.5, true, label + " dark --like-fg vs #111113 < 7.5");
  assert.equal(contrast(likeDark, blendHex("#fb7299", "#111113", 0.16)) >= 6.0, true, label + " dark --like-fg vs dark sakura tint < 6.0");
  assert.equal(contrast(likeDarkHover, blendHex("#fb7299", "#111113", 0.22)) >= 6.0, true, label + " dark --like-fg-hover vs dark hover tint < 6.0");
  assert.equal(contrast(likeDarkOnSolid, likeDark) >= 7.5, true, label + " dark --like-on-solid vs --like-fg < 7.5");
  assert.equal(contrast(okDark, blendHex(okDark, "#111113", 0.12)) >= 5.5, true, label + " dark --ok-fg vs --ok-tint < 5.5");
  assert.equal(contrast(dangerDark, blendHex(dangerDark, "#111113", 0.13)) >= 4.5, true, label + " dark --danger-fg vs --danger-tint < 4.5");
  assert.equal(contrast(dangerSolidDarkFg, dangerSolidDark) >= 4.5, true, label + " dark danger solid contrast < 4.5");

  // All 5 non-default coat themes (light + system dark + explicit dark) must inherit sakura --like-* and brick --danger-* cleanly
  for (const coatId of ["shiba", "husky", "russian-blue", "ragdoll", "black-cat"]) {
    for (const sel of [
      ':root[data-coat="' + coatId + '"]',
      ':root:not([data-theme="light"])[data-coat="' + coatId + '"]',
      ':root[data-theme="dark"][data-coat="' + coatId + '"]',
    ]) {
      const coatBlk = cssBlock(src, sel);
      assert.equal(coatBlk.includes("--like-"), false, label + " " + sel + " must inherit sakura --like-* tokens cleanly");
      assert.equal(coatBlk.includes("--danger"), false, label + " " + sel + " must not alter brick-red --danger* tokens");
    }
  }

  // ─── 2. All 6 Inconsistency Unifications ───
  // 2.1 Action row semantic separation (👍 rose / 👎 neutral gray / 📌 solid pin / 💬 focus)
  const clapOn = cssBlock(src, ".clap-btn.on");
  assert.equal(clapOn.includes("color: var(--like-fg)") && clapOn.includes("background: var(--like-tint)") && clapOn.includes("border-radius: 999px"), true, label + " .clap-btn.on must use rose pink pill tint");
  assert.equal(cssBlock(src, ".clap-btn.on .clap-ico .clap-seam").includes("var(--like-seam)"), true, label + " clap seam must use --like-seam");
  const dvOn = cssBlock(src, ".downvote-btn.on");
  assert.equal(dvOn.includes("color: var(--fg-2)") && dvOn.includes("background: var(--st-tint)"), true, label + " .downvote-btn.on must stay neutral gray + --st-tint");
  const pinOn = cssBlock(src, ".msg-acts button.pin-btn.on");
  assert.equal(pinOn.includes("color: var(--pin)") && pinOn.includes("background: var(--st-tint)"), true, label + " .pin-btn.on must use --pin + --st-tint");
  assert.equal(cssBlock(src, ".msg-acts button.focus-btn.active").includes("var(--st-tint-strong)"), true, label + " .focus-btn.active must use --st-tint-strong");

  // 2.2 Unified 5 copy confirmation paths (borderless sage --ok-fg + --ok-tint)
  for (const sel of [
    ".msg-acts button.copy-btn[data-copied]",
    ".fv-copy-btn[data-copied]",
    ".int-copy-btn[data-copied]",
    ".router-auth-note .ra-copy[data-copied]",
  ]) {
    const blk = cssBlock(src, sel);
    assert.equal(blk.includes("var(--ok-fg)") && blk.includes("var(--ok-tint)"), true, label + " " + sel + " must use --ok-fg and --ok-tint");
  }
  assert.equal(src.includes(".cli-copy-btn.is-copied") && src.includes("border-color: transparent;\n  background: var(--ok-tint);"), true, label + " .cli-copy-btn.is-copied must use borderless --ok-tint");
  assert.equal(src.includes(".md-code-bar .md-copy-btn.is-done") && src.includes(".copy-mini.is-copied"), true, label + " code/table and timeline copy buttons must style unified sage state");

  // 2.3 Decision card add-note & fallback .reply-picked-tag unified with borderless pill receipts
  const pickedTag = cssBlock(src, ".reply-picked-tag");
  assert.equal(pickedTag.includes("border: 0;") && pickedTag.includes("border-radius: 999px;") && pickedTag.includes("background: var(--st-tint);"), true, label + " .reply-picked-tag must use borderless --st-tint pill");
  assert.equal(cssBlock(src, ".reply-picked-tag svg").includes("var(--ok-fg)"), true, label + " .reply-picked-tag svg must use --ok-fg");
  const moreActive = cssBlock(src, '.reply-more-btn:hover, .reply-more-btn[aria-expanded="true"], .reply-more-btn.is-active-target');
  assert.equal(moreActive.includes("border-color: transparent") && moreActive.includes("background: var(--st-tint)"), true, label + " .reply-more-btn expanded must use borderless --st-tint");

  // 2.4 Navigation active states: shadowless, borderless --st-tint-strong
  for (const sel of [".nav-item.active, .item.active", ".sr-btn.active", ".sr-agent.active", ".sf-btn.active", ".side .nav-item.active, .side .item.active"]) {
    const blk = cssBlock(src, sel);
    assert.equal(blk.includes("var(--st-tint-strong)"), true, label + " " + sel + " must use --st-tint-strong");
    assert.equal(!blk.includes("var(--shadow-sm)") && !blk.includes("0 0 0 1px var(--line)"), true, label + " " + sel + " must drop card border and shadow");
  }

  // 2.5 Effort / chips / segmented / switches / days: zero double borders & shadows
  assert.equal(cssBlock(src, '.chp-pop .eff-opt[aria-pressed="true"]').includes("var(--st-tint-strong)"), true, label + " .eff-opt pressed must use --st-tint-strong");
  const mpOn = cssBlock(src, ".machine-pick button.on");
  assert.equal(mpOn.includes("var(--st-tint-strong)") && mpOn.includes("box-shadow: none") && !mpOn.includes("inset 0 0 0 1px var(--fg)"), true, label + " .machine-pick button.on must drop double border");
  assert.equal(cssBlock(src, ".seg button.on").includes("var(--st-tint-strong)") && cssBlock(src, ".seg button.on").includes("box-shadow: none"), true, label + " .seg button.on must drop shadow");
  assert.equal(cssBlock(src, '.ready-model-chip[aria-checked="true"]').includes("var(--st-tint-strong)") && cssBlock(src, '.ready-model-chip[aria-checked="true"]').includes("box-shadow: none"), true, label + " .ready-model-chip checked must drop shadow");
  assert.equal(cssBlock(src, '.model-chip[aria-pressed="true"]').includes("var(--st-tint-strong)") && cssBlock(src, '.model-chip[aria-pressed="true"]').includes("box-shadow: none"), true, label + " .model-chip pressed must drop shadow");
  assert.equal(cssBlock(src, ".switch::after").includes("box-shadow: none"), true, label + " .switch knob must stay shadowless");

  // 2.6 Unified brick-red danger tokens — zero hardcoded fluorescent/orange/pink reds
  for (const forbidden of ["#dc2626", "#b91c1c", "#ef4444", "#f87171", "color: #c2410c"]) {
    assert.equal(src.includes(forbidden), false, label + " must not contain legacy split danger color " + forbidden);
  }
  assert.equal(cssBlock(src, ".menu button.is-armed").includes("var(--danger-solid-bg)"), true, label + " .menu button.is-armed must use --danger-solid-bg");
  assert.equal(cssBlock(src, ".sd-act-btn.is-stop.is-armed").includes("var(--danger-solid-bg)") && cssBlock(src, ".sd-act-btn.is-stop.is-armed").includes("box-shadow: none"), true, label + " .sd-act-btn.is-stop.is-armed must use shadowless --danger-solid-bg");
  assert.equal(cssBlock(src, ".wd-mp-item.is-danger").includes("color: var(--fg-2)"), true, label + " .wd-mp-item.is-danger must stay calm achromatic at rest");
  assert.equal(cssBlock(src, ".wd-mp-item.is-danger.is-armed").includes("var(--danger-solid-bg)"), true, label + " .wd-mp-item.is-danger.is-armed must use --danger-solid-bg");
  assert.equal(cssBlock(src, ".btn.danger-ghost").includes("color: var(--fg-2)") && !cssBlock(src, ".btn.danger-ghost").includes("var(--attn)"), true, label + " .btn.danger-ghost must stay calm at rest without --attn");
  assert.equal(cssBlock(src, ".mem-io-foot .btn.is-danger").includes("var(--danger-solid-bg)"), true, label + " .mem-io-foot .btn.is-danger must use --danger-solid-bg");
  assert.equal(cssBlock(src, ".btn.plg-danger-ghost").includes("color: var(--fg-2)"), true, label + " .btn.plg-danger-ghost must stay calm at rest");
}

// ─── 3. Thumbs-up SVG preserved (no heart swap) & JS in-place copy flash ───
{
  const label = "web/app.js", js = appSrc;
  assert.equal(js.includes('class="clap-ico"') && js.includes('class="clap-body"') && js.includes('class="clap-seam"'), true, label + " must preserve thumbs-up SVG icon");
  assert.equal(js.includes('class="ic-copy"') && js.includes('class="ic-ok"') && js.includes("function flashCopyButtonOk("), true, label + " must provide dual-SVG in-place copy confirmation");
}

// Live VM test of flashCopyButtonOk timer lifecycle (primitive assertions only, OOM-safe)
const timers = [];
const cleared = [];
let nextId = 1;
const fnStart = appSrc.indexOf("function flashCopyButtonOk(");
assert.equal(fnStart >= 0, true, "flashCopyButtonOk must exist");
let depth = 0, i = appSrc.indexOf("{", fnStart), fnEnd = -1;
for (; i < appSrc.length; i++) {
  if (appSrc[i] === "{") depth++;
  else if (appSrc[i] === "}") { depth--; if (depth === 0) { fnEnd = i + 1; break; } }
}
assert.equal(fnEnd > fnStart, true, "flashCopyButtonOk body must terminate");
const ctx = {
  setTimeout: (fn, ms) => { const id = nextId++; timers.push({ id, fn, ms }); return id; },
  clearTimeout: (id) => { if (id) cleared.push(id); },
};
vm.runInNewContext(appSrc.slice(fnStart, fnEnd) + "\nthis.flashCopyButtonOk = flashCopyButtonOk;", ctx);

const attrs = new Map();
const fakeBtn = {
  setAttribute(k, v) { attrs.set(k, String(v)); },
  removeAttribute(k) { attrs.delete(k); },
  hasAttribute(k) { return attrs.has(k); },
};
Object.defineProperty(fakeBtn, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<FakeBtn>", enumerable: false });

ctx.flashCopyButtonOk(fakeBtn, 1500);
assert.equal(fakeBtn.hasAttribute("data-copied"), true, "flashCopyButtonOk sets data-copied immediately");
assert.equal(timers.length, 1, "schedules one reset timer");
assert.equal(timers[0].ms, 1500, "uses 1500ms confirmation duration");

// Re-clicking resets prior timer cleanly
ctx.flashCopyButtonOk(fakeBtn, 1500);
assert.equal(cleared.length, 1, "rapid re-click clears previous timer");
assert.equal(timers.length, 2, "schedules refreshed timer");
timers[1].fn();
assert.equal(fakeBtn.hasAttribute("data-copied"), false, "timer expiry clears data-copied");

console.log("ALL_BUTTON_ACTIVE_STATES_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("button active states contract test failed: %v\n%s", err, out)
	}
}
