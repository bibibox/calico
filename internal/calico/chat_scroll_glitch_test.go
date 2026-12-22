package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebMainChatUpwardScrollGlitchRegression guards against GPU compositing & repaint
// defects that caused bottom-of-text visual corruption during upward scrolling in #v-calico:
//  1. Per-message resting will-change on .clap-ico / .dv-ico / .clap-burst / .clap-float /
//     details.md-fold > summary::before (caused 70-160+ composited layers & Overlap layer
//     tearing right under message text on both desktop and mobile).
//  2. Giant transparent 3D composited layer on resting #v-calico .thread / .working-row /
//     .composer and permanent will-change: scroll-position on .viewer.chatbg (now transient
//     via .is-calico-gliding and 2D integer-snapped translateX at rest when Notes is open).
//  3. Main-thread scrollbar-color CSS transition repaint storm on long scrollers (.viewer.chatbg,
//     .wd-thread, .td-body, .fv-body) when .is-scrolling toggles mid-scroll.
//  4. Transparent desktop #v-calico .composer seam below .viewer.chatbg.
//  5. Resting 3D transforms on #v-calico .re-tail and other main-chat message descendants
//     (which promoted per-message GPU layers and triggered Overlap layer cascades).
//  6. Desktop hover .say .msg-acts vertical intrusion into the following row (including the
//     22px .say.cont gap), resting z-index: 1 without visibility: hidden, and mid-scroll hover
//     stacking-context / transition churn on .viewer.chatbg.is-scrolling.
//  7. Rich-card compositing amplifiers: resting translate3d on .rv-html-frame & .rv-scroll-cue,
//     missing contain: layout style paint on .rv-html-stage, and off-screen / mid-scroll
//     skeleton sweep & breathe animations inside #super-thread.
//  8. Residual 3D hover transforms on .msg-worker-row / .event.is-dispatch, pre-scroll wheel
//     and programmatic-jump hover freeze gaps on #v-calico .viewer.chatbg, and semi-transparent
//     .super-jump background compositing over light chat text.
func TestWebMainChatUpwardScrollGlitchRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);

// Helper: strip CSS comments and @keyframes blocks (brace-balanced) so static-rule
// audits only inspect resting/interactive element declarations, never transient keyframes.
function stripCommentsAndKeyframes(css) {
  const s = css.replace(/\/\*[\s\S]*?\*\//g, "");
  let out = "";
  let i = 0;
  while (i < s.length) {
    if (s.startsWith("@keyframes ", i)) {
      let j = s.indexOf("{", i);
      if (j < 0) break;
      let depth = 1;
      j++;
      while (j < s.length && depth > 0) {
        if (s[j] === "{") depth++;
        else if (s[j] === "}") depth--;
        j++;
      }
      i = j;
      continue;
    }
    out += s[i++];
  }
  return out;
}

function collectCssRules(cssWithoutKeyframes) {
  const rules = [];
  const re = /([^{};@]+)\{([^{}]+)\}/g;
  let m;
  while ((m = re.exec(cssWithoutKeyframes)) !== null) {
    rules.push({
      sel: m[1].trim().replace(/\s+/g, " "),
      body: m[2].trim().replace(/\s+/g, " "),
    });
  }
  return rules;
}

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    !/\.clap-ico\s*\{[^}]*will-change:/m.test(src),
    name + ": .clap-ico must not declare resting will-change",
  );
  assert.ok(
    !/\.dv-ico\s*\{[^}]*will-change:/m.test(src),
    name + ": .dv-ico must not declare resting will-change",
  );
  assert.ok(
    !/\.clap-burst\s+i\s*\{[^}]*will-change:/m.test(src),
    name + ": .clap-burst i must not declare resting will-change",
  );
  assert.ok(
    !/\.clap-float\s*\{[^}]*will-change:/m.test(src),
    name + ": .clap-float must not declare resting will-change",
  );
  assert.ok(
    !/details\.md-fold\s*>\s*summary::before\s*\{[^}]*will-change:/m.test(src),
    name + ": details.md-fold > summary::before must not declare resting will-change",
  );
  // Desktop .msg-acts & reacted-row sibling fade transitions: pure opacity/visibility (plus button color/bg
  // on siblings), strictly gated to @media (hover: hover) and (prefers-reduced-motion: no-preference),
  // zero resting will-change/translate3d, placed before .clap-btn so its width transition stays intact,
  // and frozen by .viewer.chatbg.is-scrolling { transition: none !important; }.
  {
    const stripCss = src.replace(/\/\*[\s\S]*?\*\//g, "");
    const scopedRules = [];
    (function walk(str, media) {
      let i = 0;
      while (i < str.length) {
        while (i < str.length && /\s/.test(str[i])) i++;
        if (i >= str.length) break;
        const brace = str.indexOf("{", i);
        const semi = str.indexOf(";", i);
        if (str[i] === "@" && semi >= 0 && (brace < 0 || semi < brace)) { i = semi + 1; continue; }
        if (brace < 0) break;
        const head = str.slice(i, brace).trim().replace(/\s+/g, " ");
        let depth = 1, j = brace + 1;
        while (j < str.length && depth > 0) { if (str[j] === "{") depth++; else if (str[j] === "}") depth--; j++; }
        const inner = str.slice(brace + 1, j - 1);
        if (head.startsWith("@media ")) walk(inner, media ? media + " & " + head : head);
        else if (head.startsWith("@supports ")) walk(inner, media);
        else if (!head.startsWith("@")) scopedRules.push({ media, sel: head, body: inner.trim().replace(/\s+/g, " ") });
        i = j;
      }
    })(stripCss, "");
    const splitTop = (val) => {
      const out = []; let cur = "", p = 0;
      for (const ch of val) { if (ch === "(") p++; else if (ch === ")") p--; if (ch === "," && p === 0) { out.push(cur.trim()); cur = ""; } else cur += ch; }
      if (cur.trim()) out.push(cur.trim());
      return out;
    };
    const isDesktopMotion = (m) => m.includes("hover: hover") && m.includes("prefers-reduced-motion: no-preference");
    let desktopBarRest = false, desktopBarShow = false, desktopSibRestIdx = -1, desktopSibHoverIdx = -1, desktopClapIdx = -1;
    scopedRules.forEach((r, idx) => {
      if (r.sel.includes(".is-scrolling") || r.media.includes("hover: none")) return;
      const hasTrans = /\btransition\s*:/.test(r.body);
      const isBar = r.sel.split(",").some((s) => /\.msg-acts(?::[a-z-]+(?:\([^)]*\))?)*\s*$/.test(s.trim()));
      const isReactedSib = r.sel.includes(".say:is(.has-claps, .has-downvote, .has-copy-open)") && r.sel.includes(".msg-acts > :not(.dv-note-btn)");
      if (isBar && hasTrans) {
        assert.ok(isDesktopMotion(r.media), name + ": desktop .msg-acts transition must stay inside @media (hover: hover) and (prefers-reduced-motion: no-preference): " + r.media + " :: " + r.sel);
        assert.ok(!/\bwill-change\s*:|translate3d\s*\(/i.test(r.body), name + ": desktop .msg-acts must not declare will-change or translate3d: " + r.body);
        const props = splitTop(r.body.match(/\btransition\s*:\s*([^;]+)/)[1]).map((part) => part.split(/\s+/)[0]);
        assert.ok(props.length > 0 && props.every((p) => p === "opacity" || p === "visibility"), name + ": desktop .msg-acts transition may only use opacity/visibility, got " + props.join(", "));
        if (r.body.includes("opacity 110ms ease-out") && r.body.includes("visibility 0ms linear 110ms")) desktopBarRest = true;
        if (r.body.includes("opacity 150ms ease-out") && r.body.includes("visibility 0ms linear 0ms")) desktopBarShow = true;
      }
      if (isReactedSib && hasTrans) {
        assert.ok(isDesktopMotion(r.media), name + ": reacted-row .msg-acts sibling transition must stay inside @media (hover: hover) and (prefers-reduced-motion: no-preference): " + r.media + " :: " + r.sel);
        assert.ok(r.sel.includes(":not(.dv-note-btn):not(.copy-open-btn)"), name + ": reacted-row sibling fade must exclude .dv-note-btn and .copy-open-btn");
        const props = splitTop(r.body.match(/\btransition\s*:\s*([^;]+)/)[1]).map((part) => part.split(/\s+/)[0]);
        assert.ok(props.every((p) => p === "opacity" || p === "background-color" || p === "color"), name + ": reacted-row sibling fade must only transition opacity/background-color/color, got " + props.join(", "));
        if (r.body.includes("opacity 110ms ease-out")) desktopSibRestIdx = idx;
        if (r.body.includes("opacity 140ms ease-out")) desktopSibHoverIdx = idx;
      }
      if (isDesktopMotion(r.media) && r.sel.includes(".say.has-downvote:not(.has-claps)") && r.sel.includes(".msg-acts > .clap-btn") && r.body.includes("width .16s")) {
        desktopClapIdx = idx;
      }
    });
    assert.ok(desktopBarRest && desktopBarShow, name + ": desktop .msg-acts must define 110ms fade-out (with 110ms delayed visibility) and 150ms fade-in");
    assert.ok(desktopSibRestIdx >= 0 && desktopSibHoverIdx >= 0 && desktopClapIdx > desktopSibHoverIdx, name + ": reacted-row sibling fade rules must precede .clap-btn width transition rule");
  }

  // Desktop >=1001px scroller stays unpromoted at rest (no permanent will-change: scroll-position
  // or resting 3D transform layers); GPU transform promotion is strictly transient during glides.
  assert.ok(
    !/\.viewer\.chatbg[^{]*\{[^}]*will-change:\s*scroll-position/m.test(src),
    name + ": .viewer.chatbg must not declare resting will-change: scroll-position",
  );
  const dockedMarker = "@media (min-width: 1001px) {\n  .app:is(.is-side-opening, .is-side-closing) #v-calico .viewer.chatbg,";
  const dockedIdx = src.indexOf(dockedMarker);
  assert.ok(dockedIdx > 0, name + ": must keep @media (min-width: 1001px) transient glide will-change block");
  const dockedBlock = src.slice(dockedIdx, dockedIdx + 700);
  assert.ok(
    !dockedBlock.includes("will-change: scroll-position")
      && !dockedBlock.includes("transform: translate3d(0, 0, 0);"),
    name + ": resting >=1001px #v-calico scroller/thread must not permanently promote scroll-position or 3D transform layers",
  );
  assert.ok(
    dockedBlock.includes("#v-calico.is-calico-gliding .thread")
      && dockedBlock.includes("#v-calico.is-calico-gliding .working-row")
      && dockedBlock.includes("#v-calico.is-calico-gliding .composer"),
    name + ": #v-calico .thread/.working-row/.composer transform promotion must be scoped transiently to .is-calico-gliding",
  );

  // Wide desktop Notes keeps integer-snapped --notes-shift and 2D translateX at rest for thread, working-row, and composer.
  assert.ok(
    src.includes("@supports (width: round(nearest, 1px, 1px))")
      && src.includes("--notes-shift: round(nearest, calc(-1 * var(--notes-shift-abs)), 1px);"),
    name + ": --notes-shift must snap to integer CSS pixels when round() is supported",
  );
  assert.ok(
    src.includes("#v-calico.has-notes:not(.is-calico-gliding) .thread,\n  #v-calico.has-notes:not(.is-calico-gliding) .working-row,\n  #v-calico.has-notes:not(.is-calico-gliding) .composer {\n    transform: translateX(var(--notes-shift));\n  }"),
    name + ": resting wide-notes .thread/.working-row/.composer must all use 2D translateX to avoid permanent 3D composited layers",
  );

  // Main-thread scrollbar-color transition must never run on long scrollers.
  const noComments = src.replace(/\/\*[\s\S]*?\*\//g, "");
  const sbTransMatch = noComments.match(/([^{}]+)\{\s*transition:\s*scrollbar-color[^}]*\}/);
  assert.ok(sbTransMatch, name + ": compact scrollbar-color transition block exists");
  for (const longSel of [".viewer.chatbg", ".wd-thread", ".td-body", ".fv-body"]) {
    assert.ok(
      !sbTransMatch[1].includes(longSel),
      name + ": " + longSel + " must NOT animate non-composited scrollbar-color mid-scroll",
    );
  }

  // Global opaque composer mask across desktop and mobile.
  assert.ok(
    src.includes("#v-calico .composer { background: var(--bg); z-index: 4; }"),
    name + ": #v-calico .composer must stay opaque (background: var(--bg); z-index: 4) on all viewports",
  );

  // ── P0-1: Zero resting 3D transforms on .re-tail and main-chat message descendants ──
  const staticRules = collectCssRules(stripCommentsAndKeyframes(src));
  const reTailRules = staticRules.filter((r) => r.sel.includes(".re-tail"));
  assert.ok(reTailRules.length >= 4, name + ": must include .re-tail layout/motion rules");
  for (const r of reTailRules) {
    assert.ok(
      !/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body),
      name + ": .re-tail rule must use 2D translate instead of 3D transform: " + r.sel + " => " + r.body,
    );
  }
  assert.ok(
    reTailRules.some((r) => r.sel === "#v-calico .re-tail" && !/translate3d|translateZ|matrix3d/i.test(r.body))
      && reTailRules.some((r) => r.sel.includes(":hover") && r.sel.includes(".re-tail") && /transform:\s*translateX\([\d.]+px\)/.test(r.body)),
    name + ": .re-tail must keep zero 3D transform at rest and 2D translateX on hover",
  );

  const mainMsgDescendantRe = /(?:#super-thread|\.(?:say|mine|msg|msg-acts|re|re-tail|clap-float|clap-ico|dv-ico|rv-html-frame|rv-scroll-cue|rv-mermaid-skeleton|rv-html-skeleton|gal-tile)\b)/;
  for (const r of staticRules) {
    if (!/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body)) continue;
    if (!mainMsgDescendantRe.test(r.sel)) continue;
    // Allow only transient outer container glide rules or non-resting :hover/:active states.
    if (/\.is-calico-gliding\b|#v-calico\.has-notes\b|:hover\b|:active\b/.test(r.sel)) continue;
    assert.fail(
      name + ": resting main-chat message descendant must not declare 3D transform: " + r.sel + " => " + r.body,
    );
  }
  const clapFloatRule = staticRules.find((r) => r.sel === ".clap-float");
  assert.ok(
    clapFloatRule && /transform:\s*translateX\(-50%\)/.test(clapFloatRule.body),
    name + ": .clap-float resting offset must stay 2D translateX(-50%)",
  );

  // Guard: forbid resting 3D layers on .working-row / .composer (3D transform allowed only while .is-calico-gliding).
  for (const r of staticRules) {
    if (!/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body)) continue;
    for (const part of r.sel.split(",")) {
      const sel = part.trim();
      if (!/\.(?:working-row|composer)\b/.test(sel)) continue;
      if (/\.is-calico-gliding\b/.test(sel)) continue;
      assert.fail(
        name + ": resting .working-row/.composer must not declare 3D transform outside .is-calico-gliding: " + sel + " => " + r.body,
      );
    }
  }

  // Guard: forbid 3D transforms (including hover) on .msg-worker-row and .event.is-dispatch.
  for (const r of staticRules) {
    if (!/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body)) continue;
    if (!/\.msg-worker-row\b|\.event\.is-dispatch\b/.test(r.sel)) continue;
    assert.fail(
      name + ": .msg-worker-row and .event.is-dispatch must never declare 3D transforms: " + r.sel + " => " + r.body,
    );
  }
  assert.ok(
    staticRules.some((r) => r.sel.includes("a.event.is-dispatch:hover .dl-chev") && /transform:\s*translateX\(2px\)/.test(r.body))
      && staticRules.some((r) => r.sel.includes("a.msg-worker-row:hover .dl-chev") && /transform:\s*translateX\(2px\)/.test(r.body)),
    name + ": .event.is-dispatch:hover and .msg-worker-row:hover .dl-chev must use 2D translateX(2px)",
  );

  // Guard: .super-jump must use 100% opaque solid backgrounds (var(--bg) light / var(--bg-2) dark).
  const superJumpBase = staticRules.find((r) => r.sel === ".super-jump" && r.body.includes("position: absolute"));
  assert.ok(
    superJumpBase && /\bbackground:\s*var\(--bg\)\s*;/.test(superJumpBase.body) && !/\btransparent\b/.test(superJumpBase.body),
    name + ": light .super-jump must use opaque solid background: var(--bg), got " + (superJumpBase ? superJumpBase.body : "missing"),
  );
  const superJumpDarkRules = staticRules.filter(
    (r) => (r.sel === ':root[data-theme="dark"] .super-jump' || r.sel === ':root:not([data-theme="light"]) .super-jump')
      && /\bbackground\s*:/.test(r.body),
  );
  assert.equal(superJumpDarkRules.length, 2, name + ": dark .super-jump rules (explicit + prefers-color-scheme) must both exist");
  for (const r of superJumpDarkRules) {
    assert.ok(
      /\bbackground:\s*var\(--bg-2\)\s*;/.test(r.body) && !/\btransparent\b/.test(r.body),
      name + ": dark .super-jump must use opaque solid background: var(--bg-2): " + r.sel + " => " + r.body,
    );
  }

  // ── P0-2: Compact non-intruding .say .msg-acts, visibility: hidden, no resting z-index: 1, scroll freeze ──
  const msgActsBase = staticRules.find((r) => r.sel === ".msg-acts");
  assert.ok(msgActsBase, name + ": base .msg-acts rule must exist");
  assert.ok(
    /\bvisibility:\s*hidden\b/.test(msgActsBase.body) && !/\bz-index\s*:/.test(msgActsBase.body),
    name + ": resting .msg-acts must set visibility: hidden and omit resting z-index: 1",
  );

  const sayMsgActsRules = [
    staticRules.find((r) => r.sel === "#v-calico .say .msg-acts"),
    staticRules.find((r) => r.sel === "#v-calico .say.has-copy-open.has-co-check:not(.has-claps):not(.has-downvote) .msg-acts"),
  ];
  for (const r of sayMsgActsRules) {
    assert.ok(r, name + ": desktop hover .say .msg-acts rule must exist");
    assert.ok(/\bposition:\s*absolute\b/.test(r.body) && /\btop:\s*100%(?:;|\s|$)/.test(r.body), name + ": " + r.sel + " must float at top: 100%");
    const hm = r.body.match(/\bheight:\s*(\d+(?:\.\d+)?)px\b/);
    assert.ok(hm && Number(hm[1]) <= 21, name + ": " + r.sel + " height must stay < 22px (.say.cont gap), got " + (hm ? hm[0] : r.body));
  }
  assert.ok(
    /\bvisibility:\s*hidden\b/.test(sayMsgActsRules[1].body),
    name + ": has-co-check hover-only .msg-acts must reset visibility: hidden",
  );
  assert.ok(
    src.includes("#v-calico .say:hover .msg-acts, #v-calico .msg.show-time .msg-acts, #v-calico .say .msg-acts:focus-within { opacity: 1; visibility: visible; pointer-events: auto; }")
      && src.includes("#v-calico .mine:hover .msg-acts, #v-calico .mine .msg.show-time + .msg-acts, #v-calico .mine .msg-acts:focus-within { opacity: 1; visibility: visible; pointer-events: auto; }"),
    name + ": visible .msg-acts states must restore visibility: visible",
  );
  // Persistent reaction (.has-claps / .has-downvote) stays in the floating position: absolute; top: 100% slot
  // on desktop (0px layout shift on click); only in-bar .has-copy-open:not(.has-co-check) reserves normal flow.
  const persistentVisRule = staticRules.find(
    (r) => r.sel.includes("#v-calico .say.has-claps .msg-acts")
      && r.sel.includes("#v-calico .say.has-downvote .msg-acts")
      && r.sel.includes("#v-calico .say.has-copy-open .msg-acts")
      && !r.body.includes("max-height:"),
  );
  assert.ok(persistentVisRule, name + ": desktop persistent reaction visibility rule must exist");
  assert.ok(
    /\bopacity:\s*1\b/.test(persistentVisRule.body)
      && /\bvisibility:\s*visible\b/.test(persistentVisRule.body)
      && !/\bposition:\s*relative\b/.test(persistentVisRule.body)
      && !/\bmargin(?:-top)?\s*:/.test(persistentVisRule.body),
    name + ": desktop .has-claps/.has-downvote .msg-acts must stay out-of-flow (zero layout shift), got " + persistentVisRule.body,
  );
  const inFlowCopyOpenRule = staticRules.find(
    (r) => r.sel === "#v-calico .say.has-copy-open:not(.has-co-check) .msg-acts" && /\bposition:\s*relative\b/.test(r.body),
  );
  assert.ok(
    inFlowCopyOpenRule && /\bheight:\s*28px\b/.test(inFlowCopyOpenRule.body) && /\bmargin:\s*4px 0 0 -6px\b/.test(inFlowCopyOpenRule.body),
    name + ": only non-co-check .has-copy-open .msg-acts may reserve 28px normal flow on desktop",
  );
  const compactHoverBtnRule = staticRules.find(
    (r) => r.sel === "#v-calico .say:is(:not(.has-copy-open), .has-co-check) .msg-acts button, .turn > .msg-acts:not(.is-mine) button",
  );
  assert.ok(
    compactHoverBtnRule && /\bheight:\s*20px\b/.test(compactHoverBtnRule.body),
    name + ": desktop floating .say .msg-acts buttons (including .has-claps/.has-downvote) must fit within <=20px so children never overflow into .say.cont",
  );
  const compactDvNoteRule = staticRules.find(
    (r) => r.sel === "#v-calico .say:is(:not(.has-copy-open), .has-co-check) .msg-acts button.dv-note-btn",
  );
  assert.ok(
    compactDvNoteRule && /\bwidth:\s*auto\b/.test(compactDvNoteRule.body),
    name + ": compact floating .dv-note-btn must preserve width: auto so Add note label is never squashed to 24px",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === "#v-calico .thread > .say + :is(.time-sep, .day-sep)" && /margin-top:\s*calc\(22px - var\(--thread-gap\)\)/.test(r.body),
    ),
    name + ": desktop hover .say followed by .time-sep/.day-sep must keep 22px clearance (> 21px .msg-acts)",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === "#v-calico > .viewer.chatbg > #super-thread:not(:has(+ .working-row:not([hidden])))" && /\bpadding-bottom:\s*26px\b/.test(r.body),
    ),
    name + ": idle #super-thread must keep 26px bottom padding (pairing with 10px --super-tail-clearance + 4px composer padding-top for 14-17px breathing room below floating .msg-acts)",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === "#v-calico .thread:has(+ .working-row.is-ack-collapsing)" && /\bpadding-bottom:\s*26px\b/.test(r.body),
    ),
    name + ": silent-ack collapse padding-bottom target must match idle 26px so hiding #super-working never steps",
  );
  assert.ok(
    !staticRules.some(
      (r) => r.sel.includes("> .say:last-child") && r.sel.includes(".msg-acts") && /\bpadding-top:\s*0\b/.test(r.body),
    ),
    name + ": last-child .msg-acts must not be crushed to padding-top: 0 (inherits consistent breathing rhythm)",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === "#v-calico .say.cont .msg.assistant > .re:first-child" && /\bmargin-top:\s*0\b/.test(r.body),
    ),
    name + ": .say.cont without visible avatar must zero extra .re:first-child top offset so hairline breathing stays balanced",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === ".thread > .unread-sep" && /margin-top:\s*calc\(26px - var\(--thread-gap\)\)/.test(r.body),
    ) && staticRules.some(
      (r) => r.sel === ".thread > .unread-sep + :is(.say, .mine, .event, .msg, .tools, .needs)" && /margin-top:\s*calc\(20px - var\(--thread-gap\)\)/.test(r.body),
    ),
    name + ": .unread-sep must clear 25-26px .mine .msg-acts above (26px) and balance 20px below",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel === ".thread > .day-sep" && /margin-top:\s*calc\(26px - var\(--thread-gap\)\)/.test(r.body) && /margin-bottom:\s*calc\(16px - var\(--thread-gap\)\)/.test(r.body),
    ),
    name + ": .day-sep must clear .mine .msg-acts above (26px) and give 16px breathing below",
  );

  // Breathing-space centering for spacious desktop floating rows (28px normal gap / 30px thinking row),
  // shared across un-reacted hover and persistent .has-claps/.has-downvote states so toggling causes 0px shift.
  const spaciousMediaIdx = src.indexOf("@media (hover: hover) and (min-width: 761px) {\n  #v-calico .say:is(:not(.has-copy-open), .has-copy-open.has-co-check)");
  assert.ok(spaciousMediaIdx > 0, name + ": spacious desktop .say .msg-acts centering must be scoped to @media (hover: hover) and (min-width: 761px)");
  const spaciousProseRule = staticRules.find(
    (r) => r.sel.includes(":not(:has(+ :is(.say.cont, .time-sep, .day-sep, .unread-sep, .tools))) .msg-acts"),
  );
  assert.ok(spaciousProseRule, name + ": spacious desktop prose .say .msg-acts rule must exist and exclude compact following rows");
  {
    const hm = spaciousProseRule.body.match(/\bheight:\s*(\d+(?:\.\d+)?)px\b/);
    const pm = spaciousProseRule.body.match(/\bpadding-top:\s*(\d+(?:\.\d+)?)px\b/);
    assert.ok(hm && Number(hm[1]) >= 22 && Number(hm[1]) <= 24 && pm && Number(pm[1]) >= 2 && Number(pm[1]) <= 4,
      name + ": spacious prose .msg-acts must stay strictly < 28px with unbroken padding-top bridge, got " + spaciousProseRule.body);
  }
  const spaciousCapsuleRule = staticRules.find(
    (r) => r.sel.includes(":not(:has(+ :is(.say.cont, .time-sep, .day-sep, .unread-sep, .tools))) .msg.assistant:has(> :is(.reply-receipt, .decision-wrap, .reply-opts, .inplace-receipts")
      && r.sel.endsWith("> .msg-acts"),
  );
  assert.ok(spaciousCapsuleRule, name + ": spacious desktop trailing-capsule .say .msg-acts centering rule must exist");
  {
    const hm = spaciousCapsuleRule.body.match(/\bheight:\s*(\d+(?:\.\d+)?)px\b/);
    const pm = spaciousCapsuleRule.body.match(/\bpadding-top:\s*(\d+(?:\.\d+)?)px\b/);
    assert.ok(hm && Number(hm[1]) >= 24 && Number(hm[1]) <= 26 && pm && Number(pm[1]) >= 4 && Number(pm[1]) <= 6,
      name + ": trailing-capsule .msg-acts must center cleanly inside 28px/30px gaps with zero intrusion, got " + spaciousCapsuleRule.body);
  }
  // Mobile/iPad touch @media (hover: none) keeps floating .msg-acts in the whitespace band below
  // the message (0px layout shift on tap/like/downvote, zero text penetration/clipping, pure GPU
  // horizontal optical reveal opted in under prefers-reduced-motion: no-preference).
  const touchStart = src.indexOf("@media (hover: none) {\n  /* Keep touch .msg-acts strictly in the whitespace band below the message:");
  assert.ok(touchStart > 0, name + ": @media (hover: none) touch floating layout block must exist");
  const touchMotionStart = src.indexOf("@media (hover: none) and (prefers-reduced-motion: no-preference)", touchStart);
  assert.ok(touchMotionStart > touchStart, name + ": @media (hover: none) and (prefers-reduced-motion: no-preference) opt-in motion block must exist");
  const touchEnd = src.indexOf("#v-calico .say, #v-calico .mine { position: relative; }", touchMotionStart);
  const touchBlock = src.slice(touchStart, touchEnd > touchMotionStart ? touchEnd : touchMotionStart + 3500);
  const touchLayoutBlock = src.slice(touchStart, touchMotionStart);
  const touchMotionBlock = src.slice(touchMotionStart, touchEnd > touchMotionStart ? touchEnd : touchMotionStart + 2500);
  assert.ok(
    touchLayoutBlock.includes("#v-calico .say .msg-acts,\n  #v-calico .say.has-copy-open.has-co-check:not(.has-claps):not(.has-downvote) .msg-acts {")
      && touchLayoutBlock.includes("position: absolute;")
      && touchLayoutBlock.includes("top: 100%;")
      && touchLayoutBlock.includes("#v-calico .mine .msg-acts {")
      && touchLayoutBlock.includes("#v-calico .say.has-copy-open:not(.has-co-check) .msg-acts {\n    position: relative;")
      && touchLayoutBlock.includes("#v-calico .say.has-claps .msg-acts,\n  #v-calico .say.has-downvote .msg-acts,\n  #v-calico .say.has-copy-open:not(.has-co-check) .msg-acts")
      && touchLayoutBlock.includes("#v-calico .thread { --thread-gap: 26px; }")
      && touchLayoutBlock.includes("#v-calico .thread:has(+ .working-row:not([hidden])) { padding-bottom: 22px; }"),
    name + ": touch @media (hover: none) must keep floating .say/.mine .msg-acts out-of-flow with breathing clearance and reserve flow only for in-bar .has-copy-open",
  );
  assert.ok(
    !touchBlock.includes("max-height:")
      && !touchBlock.includes("translateY(")
      && !touchBlock.includes("overflow: hidden"),
    name + ": touch @media (hover: none) .msg-acts must never animate max-height/translateY or clip icons out of text",
  );
  assert.ok(
    touchMotionBlock.includes("transform: translateX(-4px);")
      && touchMotionBlock.includes("transform: translateX(4px);")
      && !/margin-top\s+\d+ms/.test(touchMotionBlock),
    name + ": touch reveal must use horizontal-only pure GPU transform/opacity inside prefers-reduced-motion: no-preference",
  );
  const coarseIdx = src.indexOf("@media (pointer: coarse) {\n  .msg-acts { gap: 4px; }");
  assert.ok(coarseIdx > 0, name + ": @media (pointer: coarse) compact .msg-acts sizing block must exist");
  const coarseBlock = src.slice(coarseIdx, coarseIdx + 1200);
  assert.ok(
    coarseBlock.includes(".msg-acts button::after {")
      && coarseBlock.includes("inset: -7px -2px;")
      && coarseBlock.includes("-webkit-tap-highlight-color: transparent;"),
    name + ": coarse-pointer .msg-acts buttons must provide invisible >=32x36px ::after touch hitboxes without bloated visual height",
  );
  // Narrow-screen (<=480px / <=440px) zero-layout-shift guard for .msg-acts & [data-time]::after:
  // tapping (.show-time) or focusing (:focus-within) must never flip position: absolute <-> relative,
  // wrap .msg-acts to a second line, or toggle static display: none -> block on ::after.
  for (const r of staticRules) {
    if (r.sel.includes(".msg-acts") && /(?:show-time|focus-within|delete-chat-btn)/.test(r.sel)) {
      assert.ok(
        !/\bposition:\s*relative\b/.test(r.body)
          && !/\bmargin-bottom:\s*-22px\b/.test(r.body)
          && !/\bflex-wrap:\s*wrap\b/.test(r.body),
        name + ": .msg-acts interactive/delete rule must never cause layout shift or wrap: " + r.sel + " => " + r.body,
      );
    }
    if (r.sel.includes(".msg") && r.sel.includes("::after") && (r.sel.includes("show-time") || r.sel.includes("data-time"))) {
      assert.ok(
        !/\bposition:\s*static\b/.test(r.body) && !/\bdisplay:\s*block\b/.test(r.body),
        name + ": #v-calico .msg[data-time]::after must stay out-of-flow with opacity-only reveal on touch: " + r.sel + " => " + r.body,
      );
    }
  }
  assert.ok(
    staticRules.some((r) => r.sel === ".msg-acts .t" && /\bwhite-space:\s*nowrap\b/.test(r.body) && /\bflex-shrink:\s*0\b/.test(r.body)),
    name + ": base .msg-acts .t must declare white-space: nowrap and flex-shrink: 0 so timestamps never wrap vertically",
  );
  assert.ok(
    src.includes("@media (max-width: 480px) {\n  #v-calico .say .msg-acts button {\n    flex: none;\n  }")
      && src.includes("#v-calico .say.has-copy-open:not(.has-co-check) .msg-acts {\n    flex-wrap: nowrap;\n    max-width: calc(100% + 6px);\n    height: 28px;\n    min-height: 28px;\n  }")
      && src.includes("#v-calico .say:is(.has-copy-open:not(.has-co-check), .has-grounding) .msg-acts,\n  #v-calico .say .msg-acts:has(.dv-note-btn:not([hidden])) {\n    overflow-x: auto;\n    overflow-y: hidden;\n    scrollbar-width: none;"),
    name + ": <=480px must keep .say .msg-acts buttons un-squished and wide-pill rows single-line scrollable without reflow",
  );
  assert.ok(
    src.includes("@media (max-width: 440px) {\n  #v-calico .say .msg-acts {\n    flex-wrap: nowrap;\n    gap: 1px;\n  }")
      && src.includes("#v-calico .say .msg-acts button:not(.clap-btn, .dv-note-btn, .copy-open-btn, .grounding-btn) {\n    width: 24px;\n    min-width: 24px;\n  }")
      && src.includes("#v-calico .say .msg-acts .pin-btn + .delete-chat-btn {\n    margin-inline-start: 2px;\n  }")
      && src.includes("@media (max-width: 440px) and (pointer: coarse) {\n  #v-calico .say .msg-acts button::after,\n  #v-calico .say .msg-acts button.dv-note-btn::after {\n    inset: -7px 0;\n  }\n}"),
    name + ": <=440px must keep compact single-line 24px icon sizing and non-overlapping touch hitboxes so 375px rows fit with 0px shift",
  );
  assert.ok(
    src.includes("@media (max-width: 480px) and (pointer: coarse) {\n  #v-calico .say:is(.has-copy-open:not(.has-co-check), .has-grounding) .msg-acts button::after,")
      && src.includes("inset: 0;"),
    name + ": <=480px scrollable wide-pill .msg-acts bars must clamp ::after inset to 0 so scrollHeight matches clientHeight with zero vertical scroll",
  );
  assert.ok(
    staticRules.some((r) => r.sel === "#v-calico .working-row.say" && /\bmargin-top:\s*0\b/.test(r.body))
      && staticRules.some((r) => r.sel === "#v-calico .working-row.say > .avatar" && /\bmargin-top:\s*0\b/.test(r.body)),
    name + ": desktop #v-calico .working-row.say must cancel -12px negative top margin (30px gap) and center its avatar",
  );
  const mobileWorkingIdx = src.indexOf("@media (max-width: 760px) {\n  .working-row { padding: 0 16px 18px; }\n  #v-calico .working-row.say { margin-top: 4px; }\n}");
  assert.ok(mobileWorkingIdx > 0, name + ": mobile <=760px #v-calico .working-row.say must restore 22px rhythm (18px thread bottom + 4px margin-top)");

  // Active/inertial scroll freeze on .viewer.chatbg.is-scrolling
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling :is(.say, .mine):hover:not(:focus-within)")
        && /\bz-index:\s*auto\b/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must freeze .say:hover/.mine:hover z-index elevation",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling :is(.msg-acts, .msg-acts > *, .re, .re-tail)")
        && /transition:\s*none\s*!important/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must freeze .msg-acts and .re-tail transitions",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling .say:is(:not(.has-claps, .has-downvote, .has-copy-open)")
        && /\bopacity:\s*0\b/.test(r.body) && /\bvisibility:\s*hidden\b/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must suppress hover-only .msg-acts reveal",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling :is(a.re[href], button.re):hover:not(:focus-visible):not(.active) .re-tail")
        && /transform:\s*(?:none|translateX\(0\))/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must suppress hover-only .re-tail motion",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling :is(.msg-worker-row, .msg-worker-row .dl-chev, .event.is-dispatch, .event.is-dispatch .dl-chev)")
        && /transition:\s*none\s*!important/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must freeze .msg-worker-row and .event.is-dispatch transitions",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling .msg-worker-row:hover")
        && r.sel.includes("#v-calico .viewer.chatbg.is-scrolling .event.is-dispatch:hover")
        && /\bbackground:\s*transparent\b/.test(r.body),
    ) && staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling .msg-worker-row:hover")
        && r.sel.includes(".dl-chev")
        && /\btransform:\s*none\b/.test(r.body),
    ),
    name + ": .viewer.chatbg.is-scrolling must suppress .msg-worker-row:hover and .event.is-dispatch:hover visual changes",
  );

  // ── P1-3: Rich content cards (.rv-html-frame, .rv-html-stage, skeletons, .rv-scroll-cue) ──
  const htmlStageRule = staticRules.find((r) => r.sel === ".rv-html-stage");
  assert.ok(
    htmlStageRule && /\bcontain:\s*layout style paint\b/.test(htmlStageRule.body),
    name + ": .rv-html-stage must declare contain: layout style paint",
  );
  const htmlFrameRules = staticRules.filter((r) => r.sel === ".rv-html-frame");
  assert.ok(htmlFrameRules.length >= 1, name + ": .rv-html-frame base rule must exist");
  for (const r of htmlFrameRules) {
    assert.ok(
      !/\btransform\s*:/.test(r.body),
      name + ": loaded .rv-html-frame must not keep resting transform (" + r.body + ")",
    );
  }
  const htmlFrameLoadingRules = staticRules.filter((r) => r.sel === ".rv-html-frame.is-loading");
  assert.ok(
    htmlFrameLoadingRules.some((r) => /opacity:\s*0\b/.test(r.body))
      && htmlFrameLoadingRules.every((r) => !/translate3d|translateY/i.test(r.body)),
    name + ": .rv-html-frame.is-loading must enter via pure opacity fade without translateY/translate3d",
  );

  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#super-thread :is(.rv-card.is-pending:not([data-rv-mounting], [data-rv-mounted-hash], [data-rv-rendering]), .is-layout-parked, .rv-card.is-offscreen) :is(.rv-mermaid-skeleton, .rv-html-skeleton)::after")
        && /\bcontent:\s*none\b/.test(r.body) && /\banimation:\s*none\b/.test(r.body),
    ) && staticRules.some(
      (r) => r.sel.includes("#super-thread :is(.rv-card.is-pending:not([data-rv-mounting], [data-rv-mounted-hash], [data-rv-rendering]), .is-layout-parked, .rv-card.is-offscreen) :is(.rv-mermaid-skeleton, .rv-html-skeleton) > span")
        && /\banimation:\s*none\b/.test(r.body),
    ),
    name + ": off-screen pending rich skeletons in #super-thread must suppress sweep and breathe animations",
  );
  assert.ok(
    staticRules.some(
      (r) => r.sel.includes("#v-calico .viewer.chatbg.is-scrolling #super-thread :is(.rv-mermaid-skeleton, .rv-html-skeleton)::after")
        && r.sel.includes("#v-calico .viewer.chatbg.is-scrolling #super-thread :is(.rv-mermaid-skeleton, .rv-html-skeleton) > span")
        && /\banimation:\s*none\b/.test(r.body),
    ),
    name + ": active scrolling in #super-thread must pause rich skeleton sweep and breathe animations",
  );

  const scrollCueRules = staticRules.filter((r) => r.sel.includes(".rv-scroll-cue") && !r.sel.includes("svg"));
  assert.ok(scrollCueRules.length >= 3, name + ": .rv-scroll-cue rules must exist");
  for (const r of scrollCueRules) {
    assert.ok(
      !/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body),
      name + ": .rv-scroll-cue must use 2D translate instead of 3D transform: " + r.sel + " => " + r.body,
    );
  }
  const scrollCueBase = staticRules.find((r) => r.sel === ".rv-scroll-cue" && r.body.includes("position: absolute"));
  assert.ok(
    scrollCueBase && /\bvisibility:\s*hidden\b/.test(scrollCueBase.body) && /transform:\s*translate\(4px,\s*-50%\)/.test(scrollCueBase.body),
    name + ": resting .rv-scroll-cue must stay visibility: hidden with 2D translate(4px, -50%)",
  );
  const scrollCueVis = staticRules.find((r) => r.sel.includes(".can-scroll-r:not([data-rv-mode=\"source\"]) > .rv-scroll-cue"));
  assert.ok(
    scrollCueVis && /\bvisibility:\s*visible\b/.test(scrollCueVis.body) && /transform:\s*translate\(0,\s*-50%\)/.test(scrollCueVis.body),
    name + ": active .can-scroll-r > .rv-scroll-cue must reveal with visibility: visible and 2D translate(0, -50%)",
  );
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes('classList?.add("is-calico-gliding"')
      && src.includes('classList?.remove("is-calico-gliding"'),
    name + ": must manage transient .is-calico-gliding promotion during CSS transitions and clean up on settle",
  );
  assert.ok(
    src.includes('if (e.target.closest("#v-calico .msg-acts button")) return;'),
    name + ": touch .show-time click handler must ignore taps inside #v-calico .msg-acts buttons (including .mine sibling actions)",
  );
}

// ─── 2. Runtime VM Verification: transient .is-calico-gliding lifecycle ───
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

let nowMs = 1000;
let seq = 1;
const rafs = [];
const timers = new Map();

function makeEl(id = "", tagName = "DIV") {
  const styles = new Map(), attrs = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", textContent: "", innerHTML: "",
    scrollTop: 0, scrollHeight: 4000, clientHeight: 700, scrollWidth: 1140, clientWidth: 1140,
    offsetWidth: 1140, offsetHeight: 700, offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "", transformOrigin: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener() {}, removeEventListener() {},
    querySelector(s) { return getEl(s); },
    querySelectorAll() { return []; },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { return c; }, removeChild() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 1140, bottom: 700, width: 1140, height: 700 }; },
  };
  Object.defineProperties(el, {
    parentNode: { value: null, writable: true, enumerable: false, configurable: true },
    parentElement: { value: null, writable: true, enumerable: false, configurable: true },
    [Symbol.for("nodejs.util.inspect.custom")]: { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true },
  });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

for (const s of ["#app", ".side", ".main", "#v-calico", "#super-thread", "#super-working", "#super-composer", "#notes-pane", "#file-view", "#thread-drawer", "#worker-drawer"]) {
  getEl(s);
}
getEl(".side").offsetWidth = 300;
getEl(".side").clientWidth = 300;
const colEl = getEl("#v-calico");
const docListeners = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false, visibilityState: "visible", hasFocus: () => true,
  querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createElement: (t) => makeEl("", t.toUpperCase()),
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  removeEventListener(type, fn) {
    const arr = docListeners.get(type);
    if (!arr) return;
    const i = arr.indexOf(fn);
    if (i >= 0) arr.splice(i, 1);
  },
  dispatchEvent(ev) {
    for (const fn of (docListeners.get(ev?.type) || []).slice()) fn(ev);
  },
};
const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  navigator: { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/537.36 Chrome/126.0.0.0", language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1px") || q.includes("min-width: 1360px") || q.includes("min-width: 1280px") || q.includes("min-width: 1281px") || q.includes("hover: hover") || q.includes("pointer: fine"),
    addEventListener() {}, removeEventListener() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px" }),
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { const id = seq++; rafs.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
  setTimeout: (fn, ms = 0) => { const id = seq++; timers.set(id, { fn, due: nowMs + ms }); return id; },
  clearTimeout: (id) => timers.delete(id),
  setInterval: () => seq++, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: () => new Promise(() => {}),
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  Event: class { constructor(t) { this.type = t; } },
  Element: class {},
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

const probe = "\nwindow.__SG = { syncCalicoLeftShift, clearCalicoShiftInline, markProgrammaticScroll, setView: (v) => { view = v; } };\n";
vm.runInNewContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
const T = ctx.__SG;

function stepRAF(dt) {
  nowMs += dt;
  const batch = rafs.splice(0);
  for (const r of batch) r.fn(nowMs);
}
function advanceTimers(dt) {
  nowMs += dt;
  for (const [id, entry] of [...timers.entries()]) {
    if (entry.due <= nowMs) {
      timers.delete(id);
      entry.fn();
    }
  }
}

T.setView("calico");
// First call initializes steady state immediately: must NOT leave .is-calico-gliding set
T.syncCalicoLeftShift("none", { immediate: true });
assert.equal(colEl.classList.contains("is-calico-gliding"), false, "resting state has no .is-calico-gliding");

// Transition none -> notes activates transient .is-calico-gliding + .is-notes-shifting via pure CSS transition (0 inline transform writes) and clears on settle
T.syncCalicoLeftShift("notes");
assert.equal(colEl.classList.contains("is-calico-gliding"), true, "wide notes shift adds transient .is-calico-gliding");
assert.equal(colEl.classList.contains("is-notes-shifting"), true, "wide notes shift adds transient .is-notes-shifting");
assert.equal(getEl("#super-thread").style.transform, "", "CSS transition must not write inline JS transform on #super-thread");
assert.equal(getEl("#super-composer").style.transform, "", "CSS transition must not write inline JS transform on #super-composer");
advanceTimers(120);
assert.equal(colEl.classList.contains("is-calico-gliding"), true, ".is-calico-gliding stays active mid-transition");
assert.equal(colEl.classList.contains("is-notes-shifting"), true, ".is-notes-shifting stays active mid-transition");
advanceTimers(340);
assert.equal(colEl.classList.contains("is-calico-gliding"), false, ".is-calico-gliding clears immediately on settle");
assert.equal(colEl.classList.contains("is-notes-shifting"), false, ".is-notes-shifting clears immediately on settle");

// Interruption via clearCalicoShiftInline clears .is-calico-gliding and .is-notes-shifting immediately
T.syncCalicoLeftShift("none");
assert.equal(colEl.classList.contains("is-calico-gliding"), true);
assert.equal(colEl.classList.contains("is-notes-shifting"), true);
T.clearCalicoShiftInline();
assert.equal(colEl.classList.contains("is-calico-gliding"), false, "clearCalicoShiftInline removes .is-calico-gliding");
assert.equal(colEl.classList.contains("is-notes-shifting"), false, "clearCalicoShiftInline removes .is-notes-shifting");

// Pure CSS desktop drawers never leave stale .is-calico-gliding
assert.equal(colEl.classList.contains("is-calico-gliding"), false, "resting #v-calico stays free of .is-calico-gliding");

// ─── 3. Runtime VM Verification: .viewer.chatbg.is-scrolling lifecycle ───
const viewerEl = makeEl("calico-viewer");
viewerEl.classList.add("viewer", "chatbg");
viewerEl.parentElement = colEl;
viewerEl.scrollHeight = 4000;
viewerEl.clientHeight = 700;
const msgChildEl = makeEl("msg-child");
msgChildEl.parentElement = viewerEl;

// 3a) Wheel directly pre-arms .is-scrolling on #v-calico .viewer.chatbg BEFORE any scroll event fires.
doc.dispatchEvent({ type: "wheel", target: msgChildEl });
assert.equal(viewerEl.classList.contains("is-scrolling"), true, "wheel over #v-calico .viewer.chatbg descendant pre-arms .is-scrolling before scroll fires");
advanceTimers(140);
assert.equal(viewerEl.classList.contains("is-scrolling"), true, "pre-armed .is-scrolling remains active during coast");
doc.dispatchEvent({ type: "scroll", target: viewerEl });
advanceTimers(160);
assert.equal(viewerEl.classList.contains("is-scrolling"), true, "scroll extends .is-scrolling settle timer");
advanceTimers(100);
assert.equal(viewerEl.classList.contains("is-scrolling"), false, ".is-scrolling clears cleanly once scroll settles");

// 3b) Programmatic scroll (e.g. clicking unread jump) inside programmaticScrollUntil STILL freezes hover on #v-calico .viewer.chatbg.
advanceTimers(2000);
T.markProgrammaticScroll(300);
doc.dispatchEvent({ type: "scroll", target: viewerEl });
assert.equal(viewerEl.classList.contains("is-scrolling"), true, "programmatic scroll on #v-calico .viewer.chatbg still adds .is-scrolling to freeze hover");
advanceTimers(300);
assert.equal(viewerEl.classList.contains("is-scrolling"), false, "programmatic .is-scrolling clears cleanly after settle");

// 3c) Non-Calico scroller (e.g. #v-ext .viewer.chatbg) keeps quiet-scrollbar programmatic suppression and does not pre-arm on wheel.
const extSection = makeEl("v-ext", "SECTION");
const extViewer = makeEl("ext-viewer");
extViewer.classList.add("viewer", "chatbg");
extViewer.parentElement = extSection;
extViewer.scrollHeight = 4000;
extViewer.clientHeight = 700;
doc.dispatchEvent({ type: "wheel", target: extViewer });
assert.equal(extViewer.classList.contains("is-scrolling"), false, "wheel on #v-ext .viewer.chatbg does not pre-arm .is-scrolling");
T.markProgrammaticScroll(300);
doc.dispatchEvent({ type: "scroll", target: extViewer });
assert.equal(extViewer.classList.contains("is-scrolling"), false, "programmatic scroll on non-Calico scroller keeps quiet-scrollbar suppression");

console.log("OK: main chat upward-scroll glitch regression verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("main chat upward scroll glitch test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: main chat upward-scroll glitch regression verified") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
