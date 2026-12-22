package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLeftPawAndCrossFloorReplyJump(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const threadSrc = fs.readFileSync(process.argv[3], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── 1. CSS & Geometry Contracts ───
{
  const rowIdx = cssSrc.indexOf("#v-calico .mine-bubble-row {");
  assert.ok(rowIdx >= 0, "CSS must define #v-calico .mine-bubble-row");
  const rowBlock = cssSrc.slice(rowIdx, cssSrc.indexOf("}", rowIdx) + 1);
  assert.ok(rowBlock.includes("position: relative;"), "mine-bubble-row must establish positioning context for absolute bottom-right paw");
  assert.ok(rowBlock.includes("display: flex;"), "mine-bubble-row must use horizontal flex");
  assert.ok(rowBlock.includes("flex-wrap: nowrap;"), "mine-bubble-row must not wrap");
  assert.ok(rowBlock.includes("align-items: flex-end;"), "mine-bubble-row must align bubble cleanly");
  assert.ok(rowBlock.includes("justify-content: flex-end;"), "mine-bubble-row must keep bubble right-aligned");

  const pawIdx = cssSrc.indexOf(".silent-ack-slot.is-corner-paw {");
  assert.ok(pawIdx >= 0, "CSS must define .silent-ack-slot.is-corner-paw");
  const pawBlock = cssSrc.slice(pawIdx, cssSrc.indexOf("}", pawIdx) + 1);
  assert.ok(pawBlock.includes("position: absolute;"), "bottom-right user paw must be position: absolute (zero flow height delta)");
  assert.ok(pawBlock.includes("top: calc(100% + 8px);") && pawBlock.includes("right: 4px;"), "user paw must anchor at bottom-right corner of user bubble aligned to .mine .msg-acts 14px centerline (8px vertical / 4px right offset)");
  assert.ok(pawBlock.includes("min-height: 0;"), "corner paw must not reserve vertical placeholder height");
  const wM = pawBlock.match(/width:\s*(\d+(?:\.\d+)?)px/);
  const hM = pawBlock.match(/height:\s*(\d+(?:\.\d+)?)px/);
  assert.ok(wM && Number(wM[1]) >= 11.5 && Number(wM[1]) <= 12, "corner paw slot width must be 11.5-12px");
  assert.ok(hM && Number(hM[1]) >= 11.5 && Number(hM[1]) <= 12, "corner paw slot height must be 11.5-12px");
  for (const sel of [
    ".silent-ack-slot.is-corner-paw .msg-state.is-queued .ms-paw {",
    ".silent-ack-slot.is-corner-paw .msg-state.is-processing .ms-paw {",
    ".silent-ack-slot.is-corner-paw .silent-ack .ack-paw {",
  ]) {
    const idx = cssSrc.indexOf(sel);
    assert.ok(idx >= 0, "CSS must define " + sel);
    const blk = cssSrc.slice(idx, cssSrc.indexOf("}", idx) + 1);
    assert.ok(blk.includes("width: 12px;") && blk.includes("height: 12px;"), sel + " SVG must be 12px x 12px");
  }
  assert.ok(
    cssSrc.includes("#v-calico .mine:has(> .mine-bubble-row > .silent-ack-slot.is-corner-paw:not([data-closing])) > .msg-acts {\n  padding-right: 34px;"),
    "hover .msg-acts must yield 34px right padding so pin↔paw spacing matches icon-to-icon rhythm without overlap",
  );

  // Simplified crisp 4-toe + smooth dome palm SVG check (reused across corner paw & receipt paw)
  const pawSvgM = appSrc.match(/const PAW_SVG_INNER = \x60([^\x60]+)\x60/);
  assert.ok(pawSvgM, "app.js must define PAW_SVG_INNER");
  assert.equal((pawSvgM[1].match(/<ellipse\b/g) || []).length, 4, "simplified paw SVG must have 4 distinct toe ellipses");
  assert.equal((pawSvgM[1].match(/<path\b/g) || []).length, 1, "simplified paw SVG must have 1 clean palm path");
  assert.ok(appSrc.includes('const ICON_RECEIPT_PAW = \x60<svg class="rr-ico" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>\x60;'), "receipt icon must reuse PAW_SVG_INNER on .rr-ico");

  // Soft resting opacity (0.38 light / 0.42 dark) and hover lift (0.72), zero transform jump
  assert.ok(pawBlock.includes("--paw-rest-op: .38;"), "light mode resting paw opacity must be softened (~0.38)");
  assert.ok(cssSrc.includes(':root[data-theme="dark"] .silent-ack-slot {\n  --paw-rest-op: .42;'), "dark mode resting paw opacity must stay balanced (~0.42)");
  assert.ok(cssSrc.includes("opacity: .72;"), "hover/focus paw opacity must gently lift to 0.72");

  assert.ok(
    cssSrc.includes(".silent-ack-slot:is(.is-corner-paw, .is-td-inline)[data-closing]")
      && cssSrc.includes("transition: opacity 220ms ease;")
      && cssSrc.includes("animation-play-state: paused;"),
    "corner paw fade-out must animate pure opacity smoothly without scaling or flash",
  );
  const ackPawIdx = cssSrc.indexOf(".silent-ack .ack-paw {");
  const ackPawBlock = cssSrc.slice(ackPawIdx, cssSrc.indexOf("}", ackPawIdx) + 1);
  assert.ok(!ackPawBlock.includes("transform"), ".ack-paw must not animate transform");
  assert.ok(!cssSrc.includes(".silent-ack:hover .ack-paw"), "hovering silent-ack paw must not scale/shift .ack-paw");
  for (const kfName of ["ms-paw-breathe", "cm-ack-fade", "cm-ack-pop", "rr-ico-breathe", "cm-paw-settle"]) {
    const kIdx = cssSrc.indexOf("@keyframes " + kfName + " {");
    assert.ok(kIdx >= 0, "CSS must define @keyframes " + kfName);
    const kEnd = cssSrc.indexOf("\n}\n", kIdx);
    const kBlk = cssSrc.slice(kIdx, kEnd >= 0 ? kEnd + 2 : kIdx + 240);
    assert.ok(!kBlk.includes("transform"), "@keyframes " + kfName + " must use pure opacity only with zero transform bounce");
  }

  const replyRowIdx = cssSrc.indexOf("#v-calico .mine > .mine-reply-row {");
  assert.ok(replyRowIdx >= 0, "CSS must define #v-calico .mine > .mine-reply-row");
  const replyRowBlock = cssSrc.slice(replyRowIdx, cssSrc.indexOf("}", replyRowIdx) + 1);
  assert.ok(
    replyRowBlock.includes("display: inline-flex;")
      && replyRowBlock.includes("align-items: center;")
      && replyRowBlock.includes("justify-content: flex-end;")
      && replyRowBlock.includes("flex-wrap: nowrap;")
      && replyRowBlock.includes("gap: 8px;"),
    "mine-reply-row must place jump capsule and reaction slot side-by-side in one nowrap flex row with clean gap",
  );
  assert.ok(
    cssSrc.includes("#v-calico .mine > .mine-reply-row.has-reaction {\n  padding-right: 4px;\n}"),
    "reacted mine-reply-row must align trailing reaction stamp onto the same right: 4px optical rail as standalone corner paw",
  );
  const jumpIdx = cssSrc.indexOf("#v-calico .mine-reply-row > .mine-reply-jump {");
  assert.ok(jumpIdx >= 0, "CSS must define #v-calico .mine-reply-row > .mine-reply-jump");
  const jumpBlock = cssSrc.slice(jumpIdx, cssSrc.indexOf("}", jumpIdx) + 1);
  assert.ok(
    jumpBlock.includes("border: 0;")
      && jumpBlock.includes("border-radius: 999px;")
      && jumpBlock.includes("margin: 0;")
      && jumpBlock.includes("background: color-mix(in oklab, var(--fg) var(--mrj-wash), transparent);"),
    "cross-floor reply jump must use borderless 999px neutral light capsule inside .mine-reply-row with zero outer margin",
  );
  assert.ok(!jumpBlock.includes("border: 1px") && !jumpBlock.includes("box-shadow:"), "cross-floor reply jump must not introduce card border or shadow");
  assert.ok(jumpBlock.includes("min-block-size: 24px;"), "cross-floor reply jump must maintain >=24px target height");
  assert.ok(jumpBlock.includes("--mrj-wash: 4.5%;") && jumpBlock.includes("color: var(--fg-2);"), "light mode reply jump capsule must use restrained 4.5% neutral wash and var(--fg-2)");
  assert.ok(
    cssSrc.includes(':root[data-theme="dark"] #v-calico .mine-reply-row > .mine-reply-jump {\n  --mrj-wash: 6.5%;')
      && cssSrc.includes(':root:not([data-theme="light"]) #v-calico .mine-reply-row > .mine-reply-jump {\n    --mrj-wash: 6.5%;'),
    "dark mode reply jump capsule must balance wash at 6.5% in explicit and system dark themes",
  );
  assert.ok(
    cssSrc.includes("#v-calico .mine-reply-row > .mine-reply-jump:hover {\n  background: color-mix(in oklab, var(--fg) var(--mrj-wash-hover), transparent);\n  color: var(--fg);"),
    "cross-floor reply jump hover must gently deepen neutral wash and lift text to var(--fg)",
  );
  const arrowIdx = cssSrc.indexOf("#v-calico .mine-reply-row > .mine-reply-jump .mrj-arrow {");
  assert.ok(arrowIdx >= 0, "CSS must define #v-calico .mine-reply-row > .mine-reply-jump .mrj-arrow");
  const arrowBlock = cssSrc.slice(arrowIdx, cssSrc.indexOf("}", arrowIdx) + 1);
  const aW = arrowBlock.match(/width:\s*(\d+(?:\.\d+)?)px/);
  const aH = arrowBlock.match(/height:\s*(\d+(?:\.\d+)?)px/);
  assert.ok(aW && Number(aW[1]) >= 11 && Number(aW[1]) <= 12, "reply jump SVG arrow width must be 11-12px");
  assert.ok(aH && Number(aH[1]) >= 11 && Number(aH[1]) <= 12, "reply jump SVG arrow height must be 11-12px");
  assert.ok(arrowBlock.includes("stroke-width: 1.6;") && arrowBlock.includes("flex: none;"), "reply jump SVG arrow must use 1.6 stroke-width and crisp non-shrinking alignment");
  const arrowSvgM = appSrc.match(/const ICON_REPLY_JUMP_DOWN = \x60([^\x60]+)\x60/);
  assert.ok(
    arrowSvgM && arrowSvgM[1].includes('<svg class="mrj-arrow"') && arrowSvgM[1].includes('stroke-width="1.6"') && arrowSvgM[1].includes('aria-hidden="true"') && !arrowSvgM[1].includes("↓"),
    "app.js must render thin-line SVG downward arrow instead of raw Unicode arrow",
  );
  assert.ok(
    cssSrc.includes(':root[data-theme="dark"] .silent-ack-slot:is(.is-corner-paw, .is-td-inline) .mine-ack-pop')
      && cssSrc.includes("@media (prefers-color-scheme: dark)"),
    "silent-ack floating popover must style dark mode cleanly",
  );
  // Unified frameless transparent settled decision receipt aligned with .inplace-receipt + bare 13px green paw accent
  const rrSumIdx = cssSrc.indexOf("\n.reply-receipt > summary {");
  assert.ok(rrSumIdx >= 0, "CSS must style settled decision receipt summary");
  const rrSumBlk = cssSrc.slice(rrSumIdx, cssSrc.indexOf("}", rrSumIdx) + 1);
  assert.ok(
    rrSumBlk.includes("border: 0;") && rrSumBlk.includes("border-radius: 7px;") && rrSumBlk.includes("background: transparent;")
      && rrSumBlk.includes("min-block-size: 24px;") && rrSumBlk.includes("padding: 2px 7px 2px 5px;") && rrSumBlk.includes("margin-inline-start: -5px;")
      && !rrSumBlk.includes("999px") && !rrSumBlk.includes("var(--ok)"),
    "settled decision receipt summary must match frameless transparent .inplace-receipt geometry without capsule pill",
  );
  assert.equal(
    cssSrc.includes(".reply-receipt:not(.is-dismissed):not(.is-superseded) > summary {"),
    false,
    "active settled decision receipt must not re-add grey 999px capsule override",
  );
  assert.ok(
    cssSrc.includes("@media (pointer: coarse) {\n  .reply-receipt > summary,\n  .inplace-receipt,\n  .inplace-reply {\n    min-block-size: 32px;\n    padding-block: 5px;\n  }"),
    "coarse pointer receipt rule must cover .reply-receipt > summary, .inplace-receipt, and .inplace-reply for 32px touch target",
  );
  const irWrapIdx = cssSrc.indexOf(".inplace-receipts {");
  assert.ok(irWrapIdx >= 0, "CSS must define .inplace-receipts");
  const irWrapBlk = cssSrc.slice(irWrapIdx, cssSrc.indexOf("}", irWrapIdx) + 1);
  assert.ok(irWrapBlk.includes("min-width: 0;") && irWrapBlk.includes("position: relative;"), ".inplace-receipts must declare position: relative and min-width: 0 for 1px hairline and Safari flex truncation");
  const irLineIdx = cssSrc.indexOf(".inplace-receipts::before {");
  assert.ok(irLineIdx >= 0, "CSS must draw 1px vertical hairline on .inplace-receipts::before");
  const irLineBlk = cssSrc.slice(irLineIdx, cssSrc.indexOf("}", irLineIdx) + 1);
  assert.ok(
    irLineBlk.includes("left: 3px;") && irLineBlk.includes("top: 3px;") && irLineBlk.includes("bottom: 4px;") && irLineBlk.includes("width: 1px;") && irLineBlk.includes("background: var(--line-2);"),
    ".inplace-receipts::before must render aligned 1px vertical hairline",
  );
  // Outer-loose, inner-tight receipt spacing invariants (prose -> receipt block > stacked receipt-to-receipt gap)
  assert.ok(
    cssSrc.includes(".msg.assistant > :not(.grounding-meta):has(+ :is(.reply-receipt, .reply-receipt-wrap, .inplace-receipts)) { margin-bottom: 0; }"),
    "assistant prose before receipts must zero margin-bottom without disturbing .grounding-meta",
  );
  assert.ok(
    cssSrc.includes(".td-text > :not(.grounding-meta):has(+ :is(.reply-receipt, .reply-receipt-wrap, .inplace-receipts)) { margin-bottom: 0; }"),
    "thread drawer prose before receipts must zero margin-bottom without disturbing .grounding-meta",
  );
  const extractPx = (blk, prop) => {
    const m = blk.match(new RegExp(prop + ":\\s*(\\d+(?:\\.\\d+)?)px"));
    return m ? Number(m[1]) : NaN;
  };
  const rrBoxIdx = cssSrc.indexOf("\n.reply-receipt {\n");
  assert.ok(rrBoxIdx >= 0, "CSS must define base .reply-receipt box block");
  const rrBoxBlk = cssSrc.slice(rrBoxIdx, cssSrc.indexOf("}", rrBoxIdx) + 1);
  const rrWrapBoxIdx = cssSrc.indexOf("\n.reply-receipt-wrap {\n");
  assert.ok(rrWrapBoxIdx >= 0, "CSS must define .reply-receipt-wrap");
  const rrWrapBoxBlk = cssSrc.slice(rrWrapBoxIdx, cssSrc.indexOf("}", rrWrapBoxIdx) + 1);
  const adjRecSel = ":is(.reply-receipt, .reply-receipt-wrap) + .inplace-receipts {";
  const adjRecIdx = cssSrc.indexOf(adjRecSel);
  assert.ok(adjRecIdx >= 0, "CSS must define adjacent stacked receipt rule :is(.reply-receipt, .reply-receipt-wrap) + .inplace-receipts");
  const adjRecBlk = cssSrc.slice(adjRecIdx, cssSrc.indexOf("}", adjRecIdx) + 1);
  const rrTop = extractPx(rrBoxBlk, "margin");
  const rrWrapTop = extractPx(rrWrapBoxBlk, "margin");
  const irTop = extractPx(irWrapBlk, "margin");
  const irPadTop = extractPx(irWrapBlk, "padding");
  const adjTop = extractPx(adjRecBlk, "margin-top");
  assert.ok(rrTop >= 10 && rrTop <= 12, ".reply-receipt outer margin-top must be 10-12px, got " + rrTop);
  assert.ok(rrWrapTop >= 10 && rrWrapTop <= 12, ".reply-receipt-wrap outer margin-top must be 10-12px, got " + rrWrapTop);
  assert.ok(irTop >= 10 && irTop <= 12, "standalone .inplace-receipts outer margin-top must be 10-12px, got " + irTop);
  assert.ok(adjTop >= 4 && adjTop <= 6, "stacked receipt-to-receipt margin-top must be 4-6px, got " + adjTop);
  assert.ok(adjTop + irPadTop <= 6, "stacked receipt visual gap (margin-top + padding-top) must stay <= 6px, got " + (adjTop + irPadTop));
  assert.ok(rrWrapTop > adjTop + irPadTop && rrTop > adjTop + irPadTop && irTop > adjTop, "outer prose-to-receipt gap must strictly exceed inner stacked receipt gap");
  assert.ok(
    cssSrc.includes(".reply-receipt-wrap > .reply-receipt {\n  margin: 0;"),
    "inner .reply-receipt inside .reply-receipt-wrap must keep margin: 0",
  );
  const mineIrIdx = cssSrc.indexOf(".mine > .inplace-receipts {");
  assert.ok(mineIrIdx >= 0, "CSS must define .mine > .inplace-receipts");
  const mineIrBlk = cssSrc.slice(mineIrIdx, cssSrc.indexOf("}", mineIrIdx) + 1);
  assert.ok(mineIrBlk.includes("margin-top: 8px;"), ".mine > .inplace-receipts must preserve 8px spacing below user bubble");
  assert.ok(
    cssSrc.includes("#v-calico .mine:has(> .mine-bubble-row > .silent-ack-slot.is-corner-paw:not([data-closing])) > .inplace-receipts {\n  margin-top: 26px;\n}"),
    "corner-paw .mine > .inplace-receipts must preserve 26px clearance",
  );
  const wkRecIdx = cssSrc.indexOf(".msg-workers + :is(.reply-receipt, .reply-receipt-wrap, .inplace-receipts) {");
  assert.ok(wkRecIdx >= 0, "CSS must define .msg-workers + receipt spacing");
  const wkRecBlk = cssSrc.slice(wkRecIdx, cssSrc.indexOf("}", wkRecIdx) + 1);
  const wkRecTop = extractPx(wkRecBlk, "margin-top");
  assert.ok(wkRecTop >= 8 && wkRecTop > adjTop, ".msg-workers to receipt spacing must stay >= 8px and exceed inner stacked receipt gap, got " + wkRecTop);
  const irBaseIdx = cssSrc.indexOf(".inplace-receipt {");
  assert.ok(irBaseIdx >= 0, "CSS must define .inplace-receipt");
  const irBaseBlk = cssSrc.slice(irBaseIdx, cssSrc.indexOf("}", irBaseIdx) + 1);
  assert.ok(
    irBaseBlk.includes("flex-wrap: nowrap;")
      && irBaseBlk.includes("border: 0;")
      && irBaseBlk.includes("box-shadow: none;")
      && irBaseBlk.includes("background: transparent;")
      && irBaseBlk.includes("-webkit-appearance: none;")
      && irBaseBlk.includes("touch-action: manipulation;"),
    ".inplace-receipt must enforce borderless shadowless single-line nowrap and crisp Safari button styling",
  );
  const rrLblIdx = cssSrc.indexOf(".reply-receipt .rr-lbl {");
  assert.ok(rrLblIdx >= 0, "CSS must define .reply-receipt .rr-lbl");
  const rrLblBlk = cssSrc.slice(rrLblIdx, cssSrc.indexOf("}", rrLblIdx) + 1);
  assert.ok(!rrLblBlk.includes("var(--ok)") && rrLblBlk.includes("var(--fg-2)"), "settled decision receipt label must be muted neutral gray (not green)");
  const irLblIdx = cssSrc.indexOf(".inplace-receipt .ir-lbl {");
  assert.ok(irLblIdx >= 0, "CSS must define .inplace-receipt .ir-lbl");
  const irLblBlk = cssSrc.slice(irLblIdx, cssSrc.indexOf("}", irLblIdx) + 1);
  assert.ok(
    !irLblBlk.includes("var(--ok)")
      && irLblBlk.includes("var(--fg-2)")
      && irLblBlk.includes("flex: none;")
      && irLblBlk.includes("white-space: nowrap;"),
    "inplace receipt prefix label must match muted neutral .rr-lbl style and never wrap or shrink",
  );
  const rrValIdx = cssSrc.indexOf(".reply-receipt .rr-val {");
  assert.ok(rrValIdx >= 0, "CSS must define .reply-receipt .rr-val");
  const rrValBlk = cssSrc.slice(rrValIdx, cssSrc.indexOf("}", rrValIdx) + 1);
  assert.ok(rrValBlk.includes("color-mix(in oklab, var(--fg) 76%, var(--fg-2))") && rrValBlk.includes("font-weight: 500;"), "settled decision receipt chosen value must use restrained sub-primary gray and medium weight");
  const irValIdx = cssSrc.indexOf(".inplace-receipt .ir-val {");
  assert.ok(irValIdx >= 0, "CSS must define .inplace-receipt .ir-val");
  const irValBlk = cssSrc.slice(irValIdx, cssSrc.indexOf("}", irValIdx) + 1);
  assert.ok(
    irValBlk.includes("color-mix(in oklab, var(--fg) 76%, var(--fg-2))")
      && irValBlk.includes("font-weight: 500;")
      && irValBlk.includes("flex: 0 1 auto;")
      && irValBlk.includes("min-width: 0;")
      && irValBlk.includes("text-overflow: ellipsis;")
      && irValBlk.includes("white-space: nowrap;"),
    "inplace receipt value must match restrained sub-primary gray and truncate cleanly with ellipsis",
  );
  const irTimeIdx = cssSrc.indexOf(".inplace-receipt .ir-time {");
  assert.ok(irTimeIdx >= 0, "CSS must define .inplace-receipt .ir-time");
  const irTimeBlk = cssSrc.slice(irTimeIdx, cssSrc.indexOf("}", irTimeIdx) + 1);
  assert.ok(irTimeBlk.includes("flex: none;") && irTimeBlk.includes("white-space: nowrap;"), "inplace receipt time must never shrink or wrap");
  const irChevIdx = cssSrc.indexOf(".inplace-receipt .ir-chev,");
  assert.ok(irChevIdx >= 0, "CSS must define .inplace-receipt .ir-chev");
  const irChevBlk = cssSrc.slice(irChevIdx, cssSrc.indexOf("}", irChevIdx) + 1);
  assert.ok(
    irChevBlk.includes("width: 11px;")
      && irChevBlk.includes("height: 11px;")
      && irChevBlk.includes("flex: none;")
      && irChevBlk.includes("pointer-events: none;"),
    "inplace receipt trailing chevron must be non-shrinking 11px decorative indicator",
  );
  const irChevSvgIdx = cssSrc.indexOf(".inplace-receipt .ir-chev svg,");
  assert.ok(irChevSvgIdx >= 0, "CSS must define .inplace-receipt .ir-chev svg");
  const irChevSvgBlk = cssSrc.slice(irChevSvgIdx, cssSrc.indexOf("}", irChevSvgIdx) + 1);
  assert.ok(
    irChevSvgBlk.includes("fill: none;")
      && irChevSvgBlk.includes("stroke: currentColor;")
      && irChevSvgBlk.includes("stroke-width: 1.9;"),
    "inplace receipt chevron SVG must match topic-bar thin-stroke arrow style",
  );
  const irReplyIdx = cssSrc.indexOf("\n.inplace-reply {");
  assert.ok(irReplyIdx >= 0, "CSS must define .inplace-reply for Calico threadlet summary row");
  const irReplyBlk = cssSrc.slice(irReplyIdx, cssSrc.indexOf("}", irReplyIdx) + 1);
  assert.ok(
    irReplyBlk.includes("border: 0;") && irReplyBlk.includes("box-shadow: none;") && irReplyBlk.includes("background: transparent;") && irReplyBlk.includes("flex-wrap: nowrap;"),
    ".inplace-reply must be borderless, shadowless, transparent-at-rest single-line flex row",
  );
  const irReplySumIdx = cssSrc.indexOf(".inplace-reply .ir-reply-sum {");
  assert.ok(irReplySumIdx >= 0, "CSS must define .inplace-reply .ir-reply-sum");
  const irReplySumBlk = cssSrc.slice(irReplySumIdx, cssSrc.indexOf("}", irReplySumIdx) + 1);
  assert.ok(
    irReplySumBlk.includes("min-width: 0;") && irReplySumBlk.includes("text-overflow: ellipsis;") && irReplySumBlk.includes("white-space: nowrap;"),
    ".inplace-reply .ir-reply-sum must truncate single-line cleanly with ellipsis",
  );
  assert.ok(
    cssSrc.includes(".inplace-receipt > .ir-lbl:lang(zh) + .ir-val {\n  margin-inline-start: -4px;\n}"),
    "Chinese inplace receipt must tighten full-width colon gap by 4px via :lang(zh)",
  );
  assert.ok(
    cssSrc.includes(".inplace-receipt:hover .ir-chev,\n.inplace-receipt:focus-visible .ir-chev,\n.inplace-reply:hover .ir-reply-chev,\n.inplace-reply:focus-visible .ir-reply-chev {")
      && cssSrc.includes(".inplace-receipt:active .ir-chev,\n.inplace-reply:active .ir-reply-chev {")
      && cssSrc.includes(".inplace-receipt:hover .ir-chev,\n    .inplace-reply:hover .ir-reply-chev { transform: translateX(1.5px); }"),
    "inplace receipt and reply chevrons must have restrained hover/focus/active feedback",
  );
  assert.ok(
    cssSrc.includes("@media (max-width: 760px) {\n  .inplace-receipts {\n    padding-inline-start: 11px;\n  }\n  .inplace-receipt,\n  .inplace-reply {\n    gap: 5px;\n    padding-inline: 5px 6px;\n  }"),
    "narrow <=760px viewport must gently tighten inplace threadlet padding and gap",
  );
  assert.ok(
    cssSrc.includes(".inplace-receipt .ir-chev,\n  .inplace-reply .ir-reply-chev { color: CanvasText; opacity: 1; }"),
    "forced-colors mode must keep inplace chevrons crisp in CanvasText",
  );
  for (const icoSel of [".reply-receipt .rr-ico {", ".inplace-receipt .rr-ico {"]) {
    const icoIdx = cssSrc.indexOf(icoSel);
    assert.ok(icoIdx >= 0, "CSS must define " + icoSel);
    const icoBlk = cssSrc.slice(icoIdx, cssSrc.indexOf("}", icoIdx) + 1);
    assert.ok(
      icoBlk.includes("width: 13px;") && icoBlk.includes("height: 13px;") && icoBlk.includes("padding: 0;") && icoBlk.includes("border-radius: 0;") && icoBlk.includes("background: transparent;") && icoBlk.includes("fill: var(--ok-muted);") && icoBlk.includes("stroke: none;"),
      icoSel + " must render a bare 13px muted sage-pine green paw without circular badge background",
    );
  }
  assert.ok(
    cssSrc.includes("--ok-muted: #1f864f;") && cssSrc.includes("--ok-muted: #54ba83;"),
    "tokens must define crisp restrained emerald --ok-muted for light (#1f864f) and dark (#54ba83) themes",
  );
  const morningIcoIdx = cssSrc.indexOf(".rr-inline-ok svg {");
  assert.ok(morningIcoIdx >= 0, "CSS must define .rr-inline-ok svg");
  const morningIcoBlk = cssSrc.slice(morningIcoIdx, cssSrc.indexOf("}", morningIcoIdx) + 1);
  assert.ok(
    morningIcoBlk.includes("color: var(--ok-muted);") && morningIcoBlk.includes("fill: currentColor;"),
    "morning-done paw icon must reuse muted sage-pine --ok-muted token",
  );
  assert.ok(
    cssSrc.includes(".reply-receipt:not(.is-dismissed):not(.is-superseded):not(.is-replied) > summary > .rr-lbl:lang(zh) + .rr-val {\n  margin-inline-start: -4px;\n}"),
    "Chinese picked receipt must tighten full-width colon gap by 4px via :lang(zh) while preserving natural English spacing",
  );
  assert.ok(!cssSrc.includes("--rr-ico-wash") && !cssSrc.includes("--ir-ico-wash"), "legacy circular icon wash custom properties must be removed");
  assert.ok(
    cssSrc.includes(".reply-receipt .rr-ico,\n  .inplace-receipt .rr-ico { background: transparent; fill: CanvasText; stroke: none; opacity: 1; }")
      && cssSrc.includes(".rr-inline-ok svg { color: CanvasText; fill: CanvasText; }"),
    "forced-colors mode must color filled receipt paws with CanvasText",
  );
  // HTML preview card hover/active must never touch margin (prevents overriding last-child margin-bottom: 0)
  const rvHoverSel = ".rv-card.snap-card:hover,\n.rv-card.snap-card:has(.snap-head.is-active) {";
  const rvHoverIdx = cssSrc.indexOf(rvHoverSel);
  assert.ok(rvHoverIdx >= 0, "CSS must split .rv-card.snap-card hover/active into its own rule");
  const rvHoverBlk = cssSrc.slice(rvHoverIdx, cssSrc.indexOf("}", rvHoverIdx) + 1);
  assert.ok(rvHoverBlk.includes("border-color: transparent;") && !rvHoverBlk.includes("margin"), ".rv-card.snap-card hover/active must only keep border-color: transparent without overriding margin");
}

// ─── 2. Runtime VM Harness (scalar/boolean assertions only; non-enumerable parentNode) ───
function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-06T12:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const apiCalls = [];
  const scrollToCalls = [];
  let reducedMotion = !!opts.reducedMotion;
  let animateLeftPawExit = !!opts.animateLeftPawExit;
  const pendingExitResolvers = [];

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        node.setAttribute(k, v);
        if (k === "disabled") node.disabled = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(":hover")) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part;
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      _customScrollHeight: null,
      _customRect: null,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return el._customScrollHeight != null ? el._customScrollHeight : Math.max(el.clientHeight, (el.children.length || 1) * 160); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.appendChild(sub);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el; next.parentNode = el;
        el.children[idx] = next;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") { el.title = sv; }
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "title") return el.title || (attrs.has(k) ? attrs.get(k) : null);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      dispatchEvent(ev) {
        const arr = listeners.get(ev.type) || [];
        for (const fn of [...arr]) fn(ev);
      },
      getAnimations() {
        if (animateLeftPawExit && el.classList.contains("is-corner-paw") && el.hasAttribute("data-closing")) {
          let done;
          const p = new Promise((r) => { done = r; });
          pendingExitResolvers.push(done);
          return [{ finished: p }];
        }
        return [];
      },
      scrollTo(arg) {
        const top = typeof arg === "object" ? Number(arg.top) : Number(arg);
        const behavior = typeof arg === "object" ? (arg.behavior || "auto") : "auto";
        scrollToCalls.push({ elId: el.id, top, behavior });
        el.scrollTop = top;
        if (behavior === "smooth") {
          return Promise.resolve();
        }
      },
      getBoundingClientRect() {
        if (typeof el._customRect === "function") return el._customRect();
        if (el._customRect) return el._customRect;
        if (el.id === "super-scroller") return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        if (el.classList.contains("msg") && el.dataset?.id) {
          const row = el.closest(".say, .mine");
          const rows = superThread.children || [];
          const idx = rows.indexOf(row);
          const docTop = (idx >= 0 ? idx : 0) * 180;
          const top = docTop - scroller.scrollTop;
          return { top, bottom: top + 60, left: 40, right: 560, width: 520, height: 60 };
        }
        return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 };
      },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
      [Symbol.for("nodejs.util.inspect.custom")]: {
        value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + (el._className ? "." + el._className : "") + ">",
        enumerable: false,
        configurable: true,
      },
    });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const tdDrawer = getEl("#thread-drawer");
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  body.appendChild(vCalico);
  body.appendChild(tdDrawer);
  for (const s of ["#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status", "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump", "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#np-threads-cnt", "#calico-threads-list"]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", documentElement: htmlEl, body,
    title: "Calico", activeElement: null,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener() {},
  };

  function FakeDate(...args) {
    if (!(this instanceof FakeDate)) return new Date(fakeNow).toString();
    if (args.length === 0) return new Date(fakeNow);
    return new Date(...args);
  }
  FakeDate.now = () => fakeNow;
  FakeDate.parse = Date.parse;
  FakeDate.UTC = Date.UTC;
  FakeDate.prototype = Date.prototype;

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: (q) => ({ matches: q === "(prefers-reduced-motion: reduce)" ? reducedMotion : false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch {}
      apiCalls.push({ url, method: init.method || (init.body ? "POST" : "GET"), body });
      const mkResp = (obj) => {
        const raw = JSON.stringify(obj);
        return {
          ok: true, status: 200,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj, text: async () => raw,
        };
      };
      if (url === "/api/super/ask-reply") return mkResp({ ok: true, entry_id: body?.entry_id || "", state: "queued" });
      if (url === "/api/super/resend") return mkResp({ ok: true, entry_id: body?.entry_id || "", state: "queued" });
      return mkResp({ ok: true });
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = () => {};
  ctx.window.removeEventListener = () => {};
  ctx.window.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setActiveThread: (r) => { activeThreadRoot = r; },",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    renderThreadDrawer: (o) => renderThreadDrawer(o),",
    "    promoteUserNodeInPlace: (el, it, cb) => promoteUserNodeInPlace(el, it, cb),",
    "    computeCrossFloorReplyMap: (e, k) => computeCrossFloorReplyMap(e, k),",
    "    alignMineAckPop: (slot) => alignMineAckPop(slot),",
    "    scrollCtrl: () => ScrollController,",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "failed to locate final boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
  vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });

  function flushRAF() {
    let guard = 0;
    while (rafQueue.length && guard++ < 20) {
      const q = rafQueue; rafQueue = [];
      for (const r of q) r.fn(fakeNow);
    }
  }
  function advance(ms) {
    const target = fakeNow + ms;
    while (true) {
      let nextId = null, nextAt = target + 1;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && t.at < nextAt) { nextAt = t.at; nextId = id; }
      }
      if (nextId === null) break;
      const t = timers.get(nextId);
      fakeNow = t.at;
      if (t.interval) t.at += t.interval; else timers.delete(nextId);
      t.fn();
      flushRAF();
    }
    fakeNow = target;
    flushRAF();
  }
  function dispatchDoc(type, ev) {
    for (const fn of docListeners.get(type) || []) fn(ev);
  }
  function clickEl(target) {
    dispatchDoc("click", { target, detail: 1, preventDefault() {}, stopPropagation() {} });
  }
  async function flushMicrotasks() {
    for (let i = 0; i < 6; i++) {
      await new Promise((r) => setImmediate(r));
      flushRAF();
    }
  }
  const isoNow = () => new Date(fakeNow).toISOString();
  return {
    ctx, T: ctx.__T, getEl, scroller, superThread, apiCalls, scrollToCalls,
    pendingExitResolvers, advance, flushRAF, flushMicrotasks, clickEl, dispatchDoc, isoNow,
  };
}

(async () => {
// ─── 3. Zero vertical placeholder / zero layoutChanged across single <-> burst & smooth fade-out on adjacent reply ───
{
  const E = createEnv({ animateLeftPawExit: true });
  E.T.setView("calico");
  const box = E.superThread;
  const u1 = { id: "e1", role: "user", text: "第一句测试", at: E.isoNow() };
  const u2 = { id: "e2", role: "user", text: "紧接着第二句", at: E.isoNow() };
  const c1 = { id: "e3", role: "calico", text: "已收到第一句。", re: { entry: "e1", who: "你", text: u1.text }, at: E.isoNow() };

  // Single message queued -> processing -> burst u2 queued -> u1 adjacent replied
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", queued_chat: true },
    entries: [u1],
    msg_states: { e1: { state: "queued", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mine1 = box.querySelector(".mine");
  const row1 = mine1.querySelector(".mine-bubble-row");
  const bubble1 = row1.querySelector(".msg.user");
  const pawSlot1 = row1.querySelector(".silent-ack-slot.is-corner-paw");
  assert.equal(Boolean(pawSlot1 && pawSlot1.getAttribute("data-msg-state") === "queued"), true, "u1 starts with bottom-right queued paw");
  assert.equal(mine1.querySelector(".mine-state-bar") === null, true, "u1 queued has zero below-bubble bar");

  // Transition queued -> processing: verify promoteUserNodeInPlace reports layoutChanged=false
  let mutateCalls = 0;
  const promRes = E.T.promoteUserNodeInPlace(mine1, {
    key: "e1", entryId: "e1", sig: "sig-proc", msgSig: mine1._calicoMsgSig,
    pinned: false, hasQuote: false, quoteSig: "", rootId: "", at: Date.parse(u1.at),
    msgState: { kind: "processing", entryId: "e1", reason: "", busy: false },
    replyJump: null,
    renderFoot: () => "",
  }, () => { mutateCalls++; });
  assert.equal(promRes.layoutChanged, false, "queued -> processing corner paw transition has layoutChanged=false");
  assert.equal(mutateCalls, 0, "queued -> processing never triggers layout mutation anchor");
  assert.equal(row1.querySelector(".silent-ack-slot.is-corner-paw") === pawSlot1, true, "corner paw DOM node updated in-place");
  assert.equal(Boolean(pawSlot1.querySelector("svg.ms-paw.is-breathing")), true, "corner paw starts breathing in-place");

  // Burst: send u2 while u1 is processing -> u1 paw stays completely unchanged, u2 gets quiet corner static paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat", queued_chat: true },
    entries: [u1, u2],
    msg_states: {
      e1: { state: "processing", since: E.isoNow() },
      e2: { state: "queued", since: E.isoNow() },
    },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mines = box.querySelectorAll(".mine");
  assert.equal(mines.length, 2);
  assert.equal(mines[0] === mine1, true, "burst send preserves u1 .mine in-place");
  assert.equal(mines[0].querySelector(".msg.user") === bubble1, true, "burst send preserves u1 bubble in-place");
  assert.equal(mines[0].querySelector(".silent-ack-slot.is-corner-paw") === pawSlot1, true, "burst send keeps u1 corner paw node untouched");
  assert.equal(mines[1].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw")?.getAttribute("data-msg-state"), "queued", "u2 gets corner queued paw");
  assert.equal(box.querySelector(".mine-state-bar") === null, true, "burst processing+queued adds zero below-bubble bars");

  // Adjacent reply to u1 (entries: [u1, c1]) -> corner paw enters smooth fade-out (data-closing), then removes cleanly
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [u1, c1],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const closingPaw = mine1.querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw");
  assert.equal(Boolean(closingPaw && closingPaw.hasAttribute("data-closing")), true, "replied corner paw enters smooth data-closing fade-out");
  assert.equal(mine1.querySelector(".mine-reply-jump") === null, true, "adjacent reply mounts zero jump-to-reply link");
  // Resolve fade animation -> paw cleanly removed
  for (const done of E.pendingExitResolvers) done();
  await E.flushMicrotasks();
  assert.equal(mine1.querySelector(".silent-ack-slot") === null, true, "corner paw removed after fade-out completes");
  assert.equal(mine1.querySelector(".mine-state-bar") === null, true, "replied adjacent bubble has zero below-bubble indicators");
}

// ─── 4. Silent-ack bottom-right paw popup + viewport-edge alignment + Escape dismiss + requeue + media-only ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.superThread;
  const u1 = { id: "e1", role: "user", text: "记下这条即可", silent_ack: true, at: E.isoNow() };
  const uMedia = { id: "e2", role: "user", text: "附件：\n/tmp/a1b2c3-shot.png", at: E.isoNow() };

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [u1, uMedia],
    msg_states: { e2: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();

  const mines = box.querySelectorAll(".mine");
  const ackSlot = mines[0].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-state='silent_ack']");
  assert.equal(Boolean(ackSlot), true, "silent_ack renders corner paw inside .mine-bubble-row");
  assert.equal(mines[0].querySelector(".mine-state-bar") === null, true, "silent_ack adds zero vertical bar below bubble");
  const ackBtn = ackSlot.querySelector("button.silent-ack");
  const pop = ackSlot.querySelector(".mine-ack-pop");
  const askBtn = pop.querySelector("button[data-msg-ask-reply='e1']");
  assert.equal(pop.querySelector(".ack-reveal-txt").textContent, "已记下", "popup shows 已记下");
  assert.equal(askBtn.textContent, "让它回一句", "popup shows 让它回一句");
  assert.equal(askBtn.getAttribute("tabindex"), "-1", "ask-reply non-focusable at rest");

  // Simulate narrow/wide bubble near left edge -> alignMineAckPop flips .is-align-left
  pop.offsetWidth = 148;
  ackSlot._customRect = { left: 16, right: 28, top: 100, bottom: 112, width: 12, height: 12 };
  E.clickEl(ackBtn);
  assert.equal(ackSlot.classList.contains("is-revealed"), true, "tap reveals silent-ack popup");
  assert.equal(ackBtn.getAttribute("aria-expanded"), "true", "aria-expanded synced to true");
  assert.equal(askBtn.getAttribute("tabindex"), "0", "revealed ask-reply becomes focusable");
  assert.equal(pop.classList.contains("is-align-left"), true, "near left viewport edge flips popup to left-anchored");

  // Simulate bubble near right edge -> clears .is-align-left
  ackSlot._customRect = { left: 480, right: 492, top: 100, bottom: 112, width: 12, height: 12 };
  E.T.alignMineAckPop(ackSlot);
  assert.equal(pop.classList.contains("is-align-left"), false, "plenty of room on left keeps right-anchored popup");

  // Escape key dismisses revealed silent-ack popup
  E.dispatchDoc("keydown", { key: "Escape", isComposing: false, keyCode: 27 });
  assert.equal(ackSlot.classList.contains("is-revealed"), false, "Escape dismisses revealed silent-ack popup");
  assert.equal(ackBtn.getAttribute("aria-expanded"), "false", "Escape resets aria-expanded");

  // Click 让它回一句 -> POST /api/super/ask-reply and transitions cleanly to corner queued paw
  E.clickEl(askBtn);
  await E.flushMicrotasks();
  assert.equal(E.apiCalls.some((c) => c.url === "/api/super/ask-reply" && c.body?.entry_id === "e1"), true, "ask-reply posts to backend");
  assert.equal(mines[0].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw")?.getAttribute("data-msg-state"), "queued", "requeued silent_ack switches smoothly to corner queued paw");
  assert.equal(mines[0].querySelector(".mine-state-bar") === null, true, "requeued silent_ack still adds zero below-bubble bar");

  // Media-only user bubble also wraps inside .mine-bubble-row with corner paw after .msg.user.is-media-only
  const mediaRow = mines[1].querySelector(".mine-bubble-row");
  assert.equal(Boolean(mediaRow), true, "media-only bubble uses .mine-bubble-row");
  assert.equal(Boolean(mediaRow.children[0].classList.contains("is-media-only")), true, "media-only bubble sits first inside .mine-bubble-row");
  assert.equal(Boolean(mediaRow.children[1].classList.contains("is-corner-paw")), true, "media-only corner paw sits after media bubble");
}

// ─── 5. Cross-floor "查看回复" capsule trigger matrix (strict gap >= 3 OR cross-window), SVG icon, in-place promotion, EN/ZH i18n, and ScrollController jump + flash ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.superThread;
  const t0 = E.isoNow();

  // Case 5.1: Adjacent (0 interspersed, separated only by spawn event) -> ZERO jump
  const uAdj = { id: "u1", role: "user", text: "相邻问题", at: t0 };
  const evSpawn = { id: "ev1", role: "event", ref: "worker-a", tone: "spawn", text: "派出 worker-a", at: t0 };
  const cAdj = { id: "c1", role: "calico", text: "紧邻回复，不该挂查看回复。", re: { entry: "u1", who: "你", text: uAdj.text }, at: t0 };

  // Case 5.2: Burst 2 user messages followed immediately by reply (1 interspersed: uBurst1 -> uBurst2 -> cBurst1) -> ZERO jump
  const uOneGap = { id: "u1g", role: "user", text: "把小爪印收小一点", at: t0 };
  const uOneGap2 = { id: "u1g2", role: "user", text: "顺便看下对齐", at: t0 };
  const cOneGap = { id: "c1g", role: "calico", text: "好，收到，马上改。", re: { entry: "u1g", who: "你", text: uOneGap.text }, at: t0 };

  // Case 5.3: Burst 2 user messages + 2 replies in same/no topic (2 interspersed: u2 -> u3 -> c2 -> c3) -> ZERO jump
  const uBurst1 = { id: "u2", role: "user", text: "连发问题 A", at: t0 };
  const uBurst2 = { id: "u3", role: "user", text: "连发问题 B", at: t0 };
  const cBurst2 = { id: "c2", role: "calico", text: "先回问题 B（紧跟 u3）。", topic: "日常打磨", re: { entry: "u3", who: "你", text: uBurst2.text }, at: t0 };
  const cBurst1 = { id: "c3", role: "calico", text: "再回问题 A（只夹了 2 条同话题消息）。", topic: "日常打磨", re: { entry: "u2", who: "你", text: uBurst1.text }, at: t0 };

  // Case 5.4: >=3 interspersed visible talk messages (uLong -> m1, m2, m3 -> cLong) -> SHOW jump
  const uLong = { id: "uLong", role: "user", text: "远楼层问题（中间穿插 3 条消息）", at: t0 };
  const m1 = { id: "m1", role: "user", text: "顺手插一句 1", at: t0 };
  const m2 = { id: "m2", role: "calico", text: "穿插回复 2", re: { entry: "m1", who: "你", text: m1.text }, at: t0 };
  const m3 = { id: "m3", role: "calico", text: "穿插同步 3", at: t0 };
  const cLong = { id: "cLong", role: "calico", text: "远楼层问题回复来了。", re: { entry: "uLong", who: "你", text: uLong.text }, at: t0 };

  // Case 5.5: 1 or 2 interspersed messages even from a clearly different explicit topic -> ZERO jump (reply is right nearby)
  const uTopicA = { id: "uTopA", role: "user", text: "发版节奏怎么定", at: t0 };
  const cTopicB = { id: "cTopB", role: "calico", text: "另一话题的进展同步。", topic: "监控告警", at: t0 };
  const cTopicA = { id: "cTopA", role: "calico", text: "发版走两段式灰度。", topic: "发版计划", re: { entry: "uTopA", who: "你", text: uTopicA.text }, at: t0 };

  const uTopic2A = { id: "uTop2A", role: "user", text: "文档示例何时同步", at: t0 };
  const uTopic2B = { id: "uTop2B", role: "user", text: "顺便看下告警状态", topic: "监控告警", at: t0 };
  const cTopic2B = { id: "cTop2B", role: "calico", text: "告警已全部恢复。", topic: "监控告警", re: { entry: "uTop2B", who: "你", text: uTopic2B.text }, at: t0 };
  const cTopic2A = { id: "cTop2A", role: "calico", text: "文档示例会一起更新。", topic: "文档同步", re: { entry: "uTop2A", who: "你", text: uTopic2A.text }, at: t0 };

  // Case 5.6: Dynamic in-place promotion when >=3 interspersed messages precede late reply c5 for u4
  const uInter = { id: "u4", role: "user", text: "稍后跨 3 条才回的问题 C", at: t0 };
  const cOther1 = { id: "c4a", role: "calico", text: "主动同步进展 1。", at: t0 };
  const uOther2 = { id: "u4b", role: "user", text: "中间插问一句", at: t0 };
  const cOther3 = { id: "c4c", role: "calico", text: "好的收到。", re: { entry: "u4b", who: "你", text: uOther2.text }, at: t0 };

  const baseEntries = [
    uAdj, evSpawn, cAdj,
    uOneGap, uOneGap2, cOneGap,
    uBurst1, uBurst2, cBurst2, cBurst1,
    uLong, m1, m2, m3, cLong,
    uTopicA, cTopicB, cTopicA,
    uTopic2A, uTopic2B, cTopic2B, cTopic2A,
    uInter, cOther1, uOther2, cOther3,
  ];

  // Step A: Before c5 arrives for u4
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: baseEntries,
    msg_states: { u4: { state: "processing", since: t0 } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();

  const mineOf = (id) => box.querySelector('.msg.user[data-id="' + id + '"]').closest(".mine");
  assert.equal(mineOf("u1").querySelector(".mine-reply-jump") === null, true, "adjacent reply separated only by spawn event has ZERO jump");
  assert.equal(mineOf("u1g").querySelector(".mine-reply-jump") === null, true, "1 interspersed message (burst 2 msgs) has ZERO jump");
  assert.equal(mineOf("u3").querySelector(".mine-reply-jump") === null, true, "u3 immediately followed by c2 has ZERO jump");
  assert.equal(mineOf("u2").querySelector(".mine-reply-jump") === null, true, "2 interspersed messages in same topic has ZERO jump");
  assert.equal(mineOf("uTopA").querySelector(".mine-reply-jump") === null, true, "1 interspersed message from a different explicit topic must NOT trigger jump");
  assert.equal(mineOf("uTop2A").querySelector(".mine-reply-jump") === null, true, "2 interspersed messages from a different explicit topic must NOT trigger jump");

  const jumpLong = mineOf("uLong").querySelector("a.mine-reply-jump");
  assert.equal(Boolean(jumpLong), true, ">=3 interspersed visible talk messages mounts neutral a.mine-reply-jump capsule");
  assert.equal(jumpLong.getAttribute("data-goto"), "cLong", "uLong jump link targets cLong");
  assert.equal(jumpLong.querySelector(".mrj-lbl").textContent, "查看回复", "ZH jump label is 查看回复");
  assert.equal(jumpLong.getAttribute("aria-label").startsWith("查看回复："), true, "ZH aria-label preserves visible label prefix");
  const arrowSvg = jumpLong.querySelector("svg.mrj-arrow");
  assert.equal(Boolean(arrowSvg), true, "jump link renders crisp inline svg.mrj-arrow");
  assert.equal(arrowSvg.getAttribute("aria-hidden"), "true", "decorative svg arrow is aria-hidden");
  assert.equal(arrowSvg.getAttribute("stroke-width"), "1.6", "svg arrow uses 1.6 stroke-width");
  assert.equal(jumpLong.textContent.includes("↓"), false, "jump link must not contain raw Unicode downward arrow");

  assert.equal(mineOf("u4").querySelector(".mine-reply-jump") === null, true, "still-processing u4 has no jump link yet");

  // Case 5.7: Cross-window positive & negative verification (reply outside currently rendered window)
  {
    const uWinEdge = { id: "wU1", role: "user", text: "历史窗口内的提问", at: t0 };
    const uWinAdj = { id: "wU2", role: "user", text: "窗口内紧邻已回的提问", at: t0 };
    const cWinAdj = { id: "wC2", role: "calico", text: "紧邻已回", re: { entry: "wU2", who: "你", text: uWinAdj.text }, at: t0 };
    const uWinTail = { id: "wU3", role: "user", text: "窗口最末尾提问", at: t0 };
    const cWinTailReply = { id: "wC3", role: "calico", text: "落在更新窗口中的回复", re: { entry: "wU3", who: "你", text: uWinTail.text }, at: t0 };
    const cWinEdgeReply = { id: "wC1", role: "calico", text: "跨加载窗口的回复", re: { entry: "wU1", who: "你", text: uWinEdge.text }, at: t0 };
    const cWinAdjFollowup = { id: "wC2b", role: "calico", text: "补充回复", re: { entry: "wU2", who: "你", text: uWinAdj.text }, at: t0 };

    const renderedWin = [uWinEdge, uWinAdj, cWinAdj, uWinTail];
    const knownAll = [uWinEdge, uWinAdj, cWinAdj, uWinTail, cWinTailReply, cWinEdgeReply, cWinAdjFollowup];
    const crossMap = E.T.computeCrossFloorReplyMap(renderedWin, knownAll);
    assert.equal(crossMap.get("wU1")?.replyId, "wC1", "cross-window reply outside rendered window triggers jump");
    assert.equal(crossMap.get("wU3")?.replyId, "wC3", "reply immediately outside rendered window edge triggers jump");
    assert.equal(crossMap.has("wU2"), false, "user msg whose first reply is adjacent inside rendered window does NOT jump to later outside reply");

    // Disjoint knownEntries (only reply present in newer slice)
    const disjointMap = E.T.computeCrossFloorReplyMap([uWinEdge], [cWinEdgeReply]);
    assert.equal(disjointMap.get("wU1")?.replyId, "wC1", "disjoint newer window reply still triggers cross-window jump");
  }

  // Step B: c5 arrives for u4 (>=3 interspersed) -> u4 promotes in-place without tearing down .mine/.msg.user!
  const u4MineBefore = mineOf("u4");
  const u4BubbleBefore = u4MineBefore.querySelector(".msg.user");
  const cInterReply = { id: "c5", role: "calico", text: "问题 C 的答复来了。", re: { entry: "u4", who: "你", text: uInter.text }, at: t0 };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [...baseEntries, cInterReply],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(mineOf("u4") === u4MineBefore, true, "u4 .mine preserved in-place when cross-floor reply arrives");
  assert.equal(mineOf("u4").querySelector(".msg.user") === u4BubbleBefore, true, "u4 .msg.user preserved in-place");
  assert.equal(mineOf("u4").querySelector(".silent-ack-slot") === null, true, "u4 left paw cleared on reply");
  const jumpU4 = mineOf("u4").querySelector("a.mine-reply-jump");
  assert.equal(Boolean(jumpU4 && jumpU4.getAttribute("data-goto") === "c5"), true, "u4 dynamically mounts 查看回复 capsule targeting c5");

  // EN i18n updates label & accessible name in-place
  E.ctx.CalicoI18n.setLang("en");
  E.T.renderSuper({ force: true });
  const enJumpLong = mineOf("uLong").querySelector("a.mine-reply-jump");
  assert.equal(enJumpLong.querySelector(".mrj-lbl").textContent, "View reply", "EN jump label is View reply");
  assert.equal(enJumpLong.getAttribute("aria-label").startsWith("View reply: "), true, "EN aria-label preserves visible label prefix");
  assert.equal(Boolean(enJumpLong.querySelector("svg.mrj-arrow")), true, "EN i18n in-place update preserves svg.mrj-arrow");
  E.ctx.CalicoI18n.setLang("zh");
  E.T.renderSuper({ force: true });

  // Step C: Clicking 查看回复 uses ScrollController + smooth scrollTo + flashes target reply!
  E.scroller._customScrollHeight = 4200;
  E.scroller.scrollTop = 0;
  E.T.scrollCtrl().armBottomStick({ forceMs: 4000 });
  assert.equal(E.T.scrollCtrl().stickBottom, true, "precondition: bottom stick armed");

  E.scrollToCalls.length = 0;
  E.clickEl(mineOf("uLong").querySelector("a.mine-reply-jump"));
  await E.flushMicrotasks();
  assert.equal(E.T.scrollCtrl().stickBottom, false, "clicking 查看回复 releases ScrollController bottom stick");
  assert.equal(E.scrollToCalls.some((c) => c.elId === "super-scroller" && c.behavior === "smooth" && c.top > 0), true, "clicking 查看回复 smoothly scrolls main scroller to target reply");
  const targetCLong = box.querySelector('.msg.assistant[data-id="cLong"]');
  assert.equal(targetCLong.classList.contains("flash"), true, "target reply cLong receives subtle .flash highlight after smooth scroll");

  // Rapid second click to c5 cancels cLong settle and flashes c5 exclusively
  E.clickEl(mineOf("u4").querySelector("a.mine-reply-jump"));
  await E.flushMicrotasks();
  const targetC5 = box.querySelector('.msg.assistant[data-id="c5"]');
  assert.equal(targetC5.classList.contains("flash"), true, "second jump flashes c5");
  assert.equal(targetCLong.classList.contains("flash"), false, "previous flash cleared on new jump");

  // Flash clears automatically after timeout
  E.advance(1500);
  assert.equal(targetC5.classList.contains("flash"), false, "flash highlight clears cleanly after animation window");

  // Step D: Cross-floor jump + reaction coexistence (single paw/dog/check & multi-reaction) shares .mine-reply-row with zero corner-paw overlap!
  const uReactJump = {
    id: "uRJ", role: "user", text: "既表态又跨楼层回复的消息",
    reactions: [{ kind: "ack", by: "calico", note: "收到，稍后一起汇报" }],
    at: t0,
  };
  const rjM1 = { id: "rj1", role: "user", text: "中间穿插 1", at: t0 };
  const rjM2 = { id: "rj2", role: "calico", text: "中间回复 2", re: { entry: "rj1", who: "你", text: rjM1.text }, at: t0 };
  const rjM3 = { id: "rj3", role: "calico", text: "中间同步 3", at: t0 };
  const cRJ = { id: "cRJ", role: "calico", text: "跨楼层的正式答复。", re: { entry: "uRJ", who: "你", text: uReactJump.text }, at: t0 };

  // D1: Before cross-floor reply arrives, reaction sits as standalone .is-corner-paw in .mine-bubble-row
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [uReactJump, rjM1, rjM2, rjM3],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mineRJ = mineOf("uRJ");
  const bubbleRJ = mineRJ.querySelector(".msg.user");
  assert.equal(Boolean(mineRJ.querySelector(".mine-bubble-row > .silent-ack-slot.is-corner-paw.has-reaction")), true, "reaction-only message keeps standalone corner paw");
  assert.equal(mineRJ.querySelector(".mine-reply-row"), null, "reaction-only message renders zero .mine-reply-row");

  // D2: Cross-floor reply cRJ arrives -> corner paw clears immediately (no overlap!) and moves into .mine-reply-row beside 查看回复
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [uReactJump, rjM1, rjM2, rjM3, cRJ],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(mineOf("uRJ"), mineRJ, ".mine preserved in-place when reaction+jump promotes");
  assert.equal(mineRJ.querySelector(".msg.user"), bubbleRJ, ".msg.user preserved in-place");
  assert.equal(mineRJ.querySelector(".mine-bubble-row > .silent-ack-slot"), null, "coexisting jump+reaction must mount ZERO absolute .is-corner-paw in .mine-bubble-row");
  const rjRow = mineRJ.querySelector(":scope > .mine-reply-row.has-reaction");
  assert.equal(Boolean(rjRow), true, "coexisting jump+reaction renders .mine-reply-row.has-reaction");
  const rjLink = rjRow.children[0];
  const rjSlot = rjRow.children[1];
  assert.equal(Boolean(rjLink && rjLink.classList.contains("mine-reply-jump") && rjLink.getAttribute("data-goto") === "cRJ"), true, "jump capsule sits first in .mine-reply-row");
  assert.equal(Boolean(rjSlot && rjSlot.classList.contains("is-receipt-react") && rjSlot.getAttribute("data-reaction") === "ack"), true, "reaction slot sits beside jump capsule as flex sibling");
  assert.equal(rjSlot.querySelector(".ack-reveal-txt")?.textContent, "收到，稍后一起汇报");

  // D3: Switch ack -> watching + multi-reaction -> clear back to jump-only, preserving exact a.mine-reply-jump node!
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [{ ...uReactJump, reactions: [{ kind: "watching", by: "calico", note: "正在推进" }, { kind: "approved", by: "you" }] }, rjM1, rjM2, rjM3, cRJ],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(mineRJ.querySelector(".mine-reply-row > .mine-reply-jump"), rjLink, "switching to multi-reaction preserves exact a.mine-reply-jump node");
  assert.equal(mineRJ.querySelector(".mine-reply-row > .silent-ack-slot.is-receipt-react.has-multi-reaction")?.querySelectorAll("button.silent-ack").length, 2, "multi-reaction renders 2 stamps side-by-side in .mine-reply-row");
  assert.equal(mineRJ.querySelector(".mine-bubble-row > .silent-ack-slot"), null, "still zero corner paw in .mine-bubble-row");

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [{ ...uReactJump, reactions: [] }, rjM1, rjM2, rjM3, cRJ],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(mineRJ.querySelector(".mine-reply-row > .mine-reply-jump"), rjLink, "clearing reaction preserves exact a.mine-reply-jump node");
  assert.equal(mineRJ.querySelector(".mine-reply-row").classList.contains("has-reaction"), false, "clearing reaction removes .has-reaction from .mine-reply-row");
  assert.equal(mineRJ.querySelector(".mine-reply-row > .silent-ack-slot"), null, "clearing reaction removes reaction slot from .mine-reply-row");
}

// ─── 6. Topic drawer inline paw alignment (zero below-body paw slot) ───
{
  const E = createEnv();
  E.T.setView("calico");
  const tdList = E.getEl("#td-list");
  const t0 = E.isoNow();
  const r1 = { id: "d1", role: "user", text: "抽屉话题起点", topic: "对齐检查", at: t0 };
  const r2 = { id: "d2", role: "calico", text: "好的收到。", topic: "对齐检查", re: { entry: "d1", who: "你", text: r1.text }, at: t0 };
  const r3 = { id: "d3", role: "user", text: "正在处理这条", topic: "对齐检查", re: { entry: "d2", who: "Calico", text: r2.text }, at: t0 };
  const r4 = { id: "d4", role: "user", text: "中断了这条", topic: "对齐检查", re: { entry: "d2", who: "Calico", text: r2.text }, at: t0 };

  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [r1, r2, r3, r4],
    msg_states: {
      d3: { state: "processing", since: t0 },
      d4: { state: "missed", reason: "interrupted", since: t0 },
    },
    topics: [{ root_id: "d1", latest_id: "d4", latest_role: "user", latest_at: t0, topic: "对齐检查", title: "对齐检查", total_count: 4, reply_count: 3, router_busy: true, entry_ids: ["d1", "d2", "d3", "d4"], parent_ids: { d2: "d1", d3: "d2", d4: "d2" } }],
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  E.T.setActiveThread("d1");
  E.T.renderThreadDrawer({ force: true });

  const tdNodes = tdList.querySelectorAll(".td-node");
  assert.equal(tdNodes.length, 4);
  const procTopPaw = tdNodes[2].querySelector(".td-node-top > .silent-ack-slot.is-td-inline[data-msg-state='processing']");
  assert.equal(Boolean(procTopPaw && procTopPaw.querySelector("svg.ms-paw.is-breathing")), true, "drawer processing paw renders inline inside .td-node-top (zero vertical bounce)");
  assert.equal(tdNodes[2].querySelector(".td-content > .silent-ack-slot") === null, true, "drawer processing adds zero below-body .silent-ack-slot");
  const missedBar = tdNodes[3].querySelector(".td-content > .mine-state-bar");
  assert.equal(Boolean(missedBar && missedBar.querySelector("button[data-msg-resend='d4']")), true, "drawer missed renders clickable 未处理 · 重送 below body");
}

// ─── 7. Stacked .reply-receipt + .inplace-receipt differentiation, trailing chevron, breathing paw preservation, & ZH/EN in-place patching ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.superThread;
  const t0 = E.isoNow();

  const decMsg = {
    id: "dec1",
    role: "calico",
    text: "要同步落地暗色与窄屏回归吗？",
    options: ["直接落地", "先记下"],
    pick: { state: "picked", text: "直接落地", at: t0 },
    at: t0,
  };
  const followUpInPlace = {
    id: "ip1",
    role: "user",
    text: "顺手核对一下长文本截断和移动端单行不换行",
    in_place: true,
    re: { entry: "dec1", who: "Calico", text: decMsg.text },
    at: t0,
  };
  const userAnchor = { id: "uA", role: "user", text: "这是一条被原地回复的用户消息", at: t0 };
  // A separator keeps ip2 non-adjacent to its target uA (an adjacent in-place reply reads as a plain bubble).
  const sepB = { id: "sepB", role: "calico", text: "另一条进度同步。", at: t0 };
  const userInPlaceNoTime = {
    id: "ip2",
    role: "user",
    text: "补充一条不带时间戳的原地回复",
    in_place: true,
    re: { entry: "uA", who: "你", text: userAnchor.text },
  };

  // Step 7.1: Stacked .reply-receipt ("已选：") + processing .inplace-receipt ("已回复：") on same decision card
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [decMsg, followUpInPlace, userAnchor, sepB, userInPlaceNoTime],
    msg_states: { ip1: { state: "processing", since: t0 } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();

  const decEl = box.querySelector('.msg.assistant[data-id="dec1"]');
  const rrEl = decEl?.querySelector("details.reply-receipt");
  const irEl = decEl?.querySelector('button.inplace-receipt[data-focus-msg="ip1"]');
  assert.equal(Boolean(rrEl), true, "decision card renders details.reply-receipt");
  assert.equal(Boolean(irEl), true, "follow-up in-place reply renders stacked button.inplace-receipt below decision receipt");
  assert.equal(rrEl.querySelector(".rr-lbl")?.textContent, "已选：", "ZH decision receipt prefix is 已选：");
  assert.equal(rrEl.querySelector(".rr-val")?.textContent, "直接落地", "decision receipt keeps chosen option value");
  assert.equal(rrEl.querySelector(".ir-chev") === null, true, "details.reply-receipt does not render jump chevron");

  // Verify .inplace-receipt internal structure & order: paw -> .ir-lbl -> .ir-val -> .ir-time -> .ir-chev
  const irChildTags = irEl.children.map((c) => c.tagName + "." + (c.className || "").split(/\s+/).filter(Boolean).join("."));
  assert.deepEqual(
    irChildTags,
    ["SVG.rr-ico", "SPAN.ir-lbl", "SPAN.ir-val", "SPAN.ir-time", "SPAN.ir-chev"],
    "inplace-receipt must render [paw, .ir-lbl, .ir-val, .ir-time, .ir-chev] in exact order",
  );
  assert.equal(irEl.querySelector(".ir-lbl")?.textContent, "已回复：", "ZH inplace-receipt prefix is 已回复：");
  assert.equal(irEl.querySelector(".ir-val")?.textContent, "顺手核对一下长文本截断和移动端单行不换行", "inplace-receipt preserves full value text in DOM");
  assert.equal(irEl.classList.contains("is-processing"), true, "processing inplace-receipt preserves is-processing for breathing paw");
  assert.equal(irEl.querySelectorAll(".rr-ico ellipse").length, 4, "inplace-receipt keeps 4-toe green paw");
  assert.equal(irEl.querySelectorAll(".rr-ico path").length, 1, "inplace-receipt keeps palm path");
  const chevEl = irEl.querySelector(".ir-chev");
  assert.equal(chevEl?.getAttribute("aria-hidden"), "true", "decorative trailing jump chevron is aria-hidden");
  assert.equal(chevEl?.querySelector("svg path")?.getAttribute("d"), "M9 6l6 6-6 6", "trailing jump chevron reuses ICON_RE_CHEV path");

  // Step 7.2: Settling processing -> idle patches exact DOM node in-place without replay
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [decMsg, followUpInPlace, userAnchor, sepB, userInPlaceNoTime],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const irAfterSettle = decEl.querySelector('button.inplace-receipt[data-focus-msg="ip1"]');
  assert.equal(irAfterSettle === irEl, true, "settling inplace-receipt preserves exact button DOM node in-place");
  assert.equal(irAfterSettle.classList.contains("is-processing"), false, "settled inplace-receipt clears is-processing");
  assert.equal(irAfterSettle.querySelector(".ir-lbl")?.textContent, "已回复：", "settled inplace-receipt retains prefix label");
  assert.equal(Boolean(irAfterSettle.querySelector(".ir-chev svg")), true, "settled inplace-receipt retains trailing chevron");

  // Step 7.3: Language toggle ZH -> EN -> ZH updates both receipts cleanly (preserving .inplace-receipt node in-place)
  E.ctx.CalicoI18n.setLang("en");
  E.T.renderSuper({ force: true });
  const decElEn = box.querySelector('.msg.assistant[data-id="dec1"]');
  const rrEn = decElEn?.querySelector("details.reply-receipt");
  const irEn = decElEn?.querySelector('button.inplace-receipt[data-focus-msg="ip1"]');
  assert.equal(rrEn?.querySelector(".rr-lbl")?.textContent, "Picked: ", "EN decision receipt prefix is Picked: ");
  assert.equal(irEn?.querySelector(".ir-lbl")?.textContent, "Replied: ", "EN inplace-receipt prefix is Replied: ");
  assert.equal(Boolean(irEn?.querySelector(".ir-chev svg")), true, "EN inplace-receipt preserves trailing chevron");
  E.ctx.CalicoI18n.setLang("zh");
  E.T.renderSuper({ force: true });
  assert.equal(box.querySelector('.msg.assistant[data-id="dec1"] button.inplace-receipt[data-focus-msg="ip1"] .ir-lbl')?.textContent, "已回复：", "switching back to ZH restores 已回复：");

  // Step 7.4: User message (.mine) in-place receipt without timestamp still renders [paw, .ir-lbl, .ir-val, .ir-chev]
  const uMine = box.querySelector('.msg.user[data-id="uA"]')?.closest(".mine");
  const uIr = uMine?.querySelector('button.inplace-receipt[data-focus-msg="ip2"]');
  assert.equal(Boolean(uIr), true, "user bubble also mounts .inplace-receipt");
  const uIrTags = uIr.children.map((c) => c.tagName + "." + (c.className || "").split(/\s+/).filter(Boolean).join("."));
  assert.deepEqual(
    uIrTags,
    ["SVG.rr-ico", "SPAN.ir-lbl", "SPAN.ir-val", "SPAN.ir-chev"],
    "timestamp-free inplace-receipt cleanly places trailing .ir-chev right after .ir-val",
  );
}

console.log("ALL_LEFT_PAW_AND_CROSS_FLOOR_JUMP_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("left paw & cross-floor jump test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
