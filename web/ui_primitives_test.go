package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnchorPopoverPrimitive(t *testing.T) {
	t.Parallel()

	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
function extractFn(name) {
  const sig = "function " + name + "(";
  const idx = appSrc.indexOf(sig);
  assert.ok(idx >= 0, "missing " + sig);
  let p = 0, i = appSrc.indexOf("(", idx);
  for (; i < appSrc.length; i++) {
    if (appSrc[i] === "(") p++;
    else if (appSrc[i] === ")") { p--; if (p === 0) break; }
  }
  let b = 0;
  i = appSrc.indexOf("{", i);
  const start = idx;
  for (; i < appSrc.length; i++) {
    if (appSrc[i] === "{") b++;
    else if (appSrc[i] === "}") { b--; if (b === 0) return appSrc.slice(start, i + 1); }
  }
  throw new Error("unterminated " + name);
}

function makeStyle() {
  const map = new Map();
  const s = {
    setProperty(k, v) { map.set(k, String(v)); },
    getPropertyValue(k) { return map.get(k) || ""; },
    removeProperty(k) { map.delete(k); },
    _map: map,
  };
  return s;
}

function makeBox({ w = 200, h = 160, rect = null } = {}) {
  return {
    offsetWidth: w,
    offsetHeight: h,
    style: makeStyle(),
    getBoundingClientRect() { return rect || { left: 0, top: 0, right: w, bottom: h, width: w, height: h }; },
  };
}

let cssSupports = () => false;
const ctx = {
  Math, Number, String, Boolean, Object, Array,
  innerWidth: 1280,
  innerHeight: 800,
  document: { documentElement: { clientWidth: 1280, clientHeight: 800 } },
  visualViewport: { height: 760, offsetTop: 0 },
  CSS: { supports: (...args) => cssSupports(...args) },
};
ctx.window = ctx;

const code = [
  extractFn("supportsNativeAnchorPositioning"),
  extractFn("setPopoverStyle"),
  extractFn("clearPopoverAnchorStyles"),
  extractFn("anchorPopover"),
  "this.api = { supportsNativeAnchorPositioning, clearPopoverAnchorStyles, anchorPopover };",
].join("\n");
vm.runInNewContext(code, ctx);
const { anchorPopover, clearPopoverAnchorStyles, supportsNativeAnchorPositioning } = ctx.api;

// 1. Visual-viewport desktop picker: below vs flip-above + maxHeight clamp
{
  const pop = makeBox({ w: 240, h: 180 });
  const anchor = makeBox({ rect: { left: 1120, right: 1240, top: 100, bottom: 132, width: 120, height: 32 } });
  const res = anchorPopover(pop, anchor, {
    useVisualViewport: true, align: "start", gap: 6, margin: 8, vMargin: 10,
    minWidth: 200, maxWidth: 360, resetOppositeAxis: true,
    maxHeight: { min: 96, max: 380, preferBelow: 226 },
  });
  assert.equal(res.placement, "bottom");
  assert.equal(pop.style.left, "1032px", "clamps right edge to vw - w - margin");
  assert.equal(pop.style.top, "138px");
  assert.equal(pop.style.bottom, "auto");
  assert.equal(pop.style.maxHeight, "380px");
}

// 2. Dir picker flip-above with aboveMode="bottom"
{
  const pop = makeBox({ w: 360, h: 300 });
  const anchor = makeBox({ rect: { left: 40, right: 400, top: 650, bottom: 682, width: 360, height: 32 } });
  const res = anchorPopover(pop, anchor, {
    useVisualViewport: true, align: "start", gap: 6, margin: 8, vMargin: 10,
    width: 360, resetOppositeAxis: true, aboveMode: "bottom",
    maxHeight: { min: 120, max: 440, preferBelow: 260 },
  });
  assert.equal(res.placement, "top");
  assert.equal(pop.style.top, "auto");
  assert.equal(pop.style.bottom, "156px", "layoutH(800) - anchor.top(650) + gap(6)");
  assert.equal(pop.style.width, "360px");
}

// 3. Header popover: fixed + transform-origin flip when near bottom
{
  const pop = makeBox({ w: 296, h: 300 });
  const btn = makeBox({ rect: { left: 4, right: 160, top: 620, bottom: 656, width: 156, height: 36 } });
  const res = anchorPopover(pop, btn, {
    fixed: true, align: "start", gap: 8, margin: 12,
    fallbackVW: 1024, fallbackVH: 768, estWidth: 296, estHeight: 380,
    capWidthMargin: 24, capHeightMargin: 32, clampTop: false, transformOrigin: true,
  });
  assert.equal(res.placement, "top");
  assert.equal(pop.style.getPropertyValue("position"), "fixed");
  assert.equal(pop.style.getPropertyValue("left"), "12px", "clamps left to margin 12");
  assert.equal(pop.style.getPropertyValue("top"), "312px", "620 - 300 - 8");
  assert.equal(pop.style.getPropertyValue("transform-origin"), "bottom left");
}

// 4. Pending overflow menu: placement="top" + align="end" + flip-below when near top + native skip
{
  const menu = makeBox({ w: 136, h: 40 });
  const btn = makeBox({ rect: { left: 100, right: 132, top: 20, bottom: 48, width: 32, height: 28 } });
  const res = anchorPopover(menu, btn, {
    checkNativeAnchor: "area", placement: "top", align: "end", gap: 6, margin: 8,
    estWidth: 136, estHeight: 40,
  });
  assert.equal(res.placement, "bottom", "flips below when top - mh - gap < margin");
  assert.equal(menu.style.left, "8px", "clamps end-aligned menu left edge to margin");
  assert.equal(menu.style.top, "54px");

  cssSupports = (q) => q === "position-area: block-end";
  assert.equal(supportsNativeAnchorPositioning(), true);
  const skipped = anchorPopover(menu, btn, { checkNativeAnchor: "area", placement: "top", align: "end" });
  assert.equal(skipped.native, true);
  cssSupports = () => false;
}

// 5. Peer popover: matchTriggerWidth + measureRect
{
  const pop = makeBox({ w: 0, h: 0, rect: { width: 260, height: 150 } });
  const trig = makeBox({ rect: { left: 500, right: 760, top: 200, bottom: 236, width: 260, height: 36 } });
  anchorPopover(pop, trig, {
    align: "start", gap: 5, margin: 10, matchTriggerWidth: true, measureRect: true,
    estWidth: 272, estHeight: 180, clampTop: true,
  });
  assert.equal(pop.style.width, "260px");
  assert.equal(pop.style.minWidth, "260px");
  assert.equal(pop.style.maxWidth, "260px");
  assert.equal(pop.style.left, "500px");
  assert.equal(pop.style.top, "241px");
}

// 6. Worker drawer popover: right-inset + native anchor clears inline styles
{
  const pop = makeBox({ w: 200, h: 180 });
  const btn = makeBox({ rect: { left: 1200, right: 1244, top: 50, bottom: 82, width: 44, height: 32 } });
  const res = anchorPopover(pop, btn, {
    checkNativeAnchor: "area", clearOnNative: ["top", "right", "left"],
    align: "right-inset", gap: 6, margin: 12, estHeight: 220, requireAnchorWidth: true, clampTop: true,
  });
  assert.equal(res.placement, "bottom");
  assert.equal(pop.style.left, "auto");
  assert.equal(pop.style.right, "36px", "1280 - 1244");
  assert.equal(pop.style.top, "88px");

  cssSupports = (q) => q === "position-area: block-end";
  const nativeRes = anchorPopover(pop, btn, {
    checkNativeAnchor: "area", clearOnNative: ["top", "right", "left"], align: "right-inset",
  });
  assert.equal(nativeRes.native, true);
  assert.equal(pop.style.top, "");
  assert.equal(pop.style.right, "");
  assert.equal(pop.style.left, "");
  clearPopoverAnchorStyles(pop);
}

console.log("anchorPopover primitive tests ok");
`
	if out, err := runNodeScript(t, "", script, tmpJS); err != nil {
		t.Fatalf("anchorPopover node test failed: %v\n%s", err, string(out))
	}
}

func TestBatch2UIPrimitivesContracts(t *testing.T) {
	t.Parallel()
	appSrc := string(AppJS())

	// 1. Unified popover primitive, ScrollController, DrawerShell, and hoisted renderSuper sub-renderers exist.
	for _, sym := range []string{
		"function anchorPopover(",
		"function supportsNativeAnchorPositioning(",
		"function clearPopoverAnchorStyles(",
		"function calicoScroll()",
		"const ScrollController = {",
		"function drawerShell()",
		"const DrawerShell = {",
		"function syncSuperWorkingRow(",
		"function syncSuperChrome(",
		"function syncSuperUnreadAndThreads(",
		"function computeSuperBodyKey(",
		"function buildSuperThreadItems(",
		"function applySuperThreadDomPatch(",
		"function reconcileSuperScroll(",
	} {
		if !strings.Contains(appSrc, sym) {
			t.Fatalf("web.AppJS() missing expected Batch 2 primitive %q", sym)
		}
	}

	// 2. renderSuper() orchestration function stays slim (<= 220 lines).
	idx := strings.Index(appSrc, "function renderSuper(opts) {")
	if idx < 0 {
		t.Fatal("missing function renderSuper(opts)")
	}
	braceIdx := strings.Index(appSrc[idx:], "{")
	if braceIdx < 0 {
		t.Fatal("malformed renderSuper header")
	}
	depth := 0
	end := -1
	for i := idx + braceIdx; i < len(appSrc); i++ {
		if appSrc[i] == '{' {
			depth++
		} else if appSrc[i] == '}' {
			depth--
			if depth == 0 {
				end = i + 1
				break
			}
		}
	}
	if end < 0 {
		t.Fatal("unterminated renderSuper body")
	}
	lines := strings.Count(appSrc[idx:end], "\n") + 1
	if lines > 220 {
		t.Fatalf("renderSuper(opts) regressed in size: %d lines (max 220)", lines)
	}
}
