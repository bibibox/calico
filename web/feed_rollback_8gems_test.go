package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFeedRollback8GemsContractsAndRuntime verifies all 8 cherry-picked feed
// improvements from feat/feed-timeline-polish while strictly guarding Calico's
// green paw, borderless frameless identity, and main's surgical polish fixes:
//  1. Action bar DOM homing (settled decision receipt under .msg-acts inside
//     .inplace-receipts with FLIP, in-place <details open> preservation,
//     anti-double-rail, green paw, and Chinese colon intact).
//  2. Calico assistant replies always render completely unfolded (auto-fold
//     .is-calico-fold / .cf-body / .cf-toggle cleanly removed; <details>,
//     code-block fold, and external-quote expand remain untouched).
//  3. Named-topic timer cards open Thread Drawer directly (even 1-msg topics).
//  4. Scattered in-app jump arrows unified to lightweight ›.
//  5. Metrics 3rd-column plain subtext muted to --fg-3 (pos/neg unchanged).
//  6. Pure topic top bar denoise (same-topic omission, adjacent reply topic
//     switch header, pure topic bar drops left border vs real quote bar).
//  7. Topic rhythm (~12px same-topic consecutive without hairline + hover pad
//     + coarse-pointer in-flow acts vs ~26px cross-topic fading hairline).
//  8. Clickable quote bars always show subtle trailing › at right end while
//     user bubble quotes preserve their right-side 2px vertical line.
func TestFeedRollback8GemsContractsAndRuntime(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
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

function cssBlock(sel) {
  const s = cssSrc.indexOf("\n" + sel + " {");
  assert.ok(s >= 0, "CSS block exists: " + sel);
  return cssSrc.slice(s, cssSrc.indexOf("}", s));
}

// ─── 0. Static contracts: 8 gems + red-line guards ───
{
  // Red lines: green paws, green picked option tint, Chinese colons, solid disclosure triangle, borderless comment input, no breathe text anim, user quote right-border
  assert.ok(cssBlock(".inplace-receipt .rr-ico").includes("fill: var(--ok-muted)"), "red-line: inplace receipt keeps green paw");
  assert.ok(cssBlock(".reply-receipt .rr-ico").includes("fill: var(--ok-muted)"), "red-line: decision receipt keeps green paw");
  assert.ok(cssBlock(".rr-inline-ok svg").includes("color: var(--ok-muted)"), "red-line: morning-done keeps green paw");
  assert.ok(cssBlock(".rr-orig-opt.is-picked").includes("background: var(--ok-tint)") && cssBlock(".rr-orig-opt.is-picked").includes("color: var(--ok-fg)"),
    "red-line: expanded picked option keeps soft green highlight");
  assert.ok(i18nSrc.includes('"calico.receiptPicked": "已选："') && i18nSrc.includes('"calico.receiptInPlace": "已回复："'),
    "red-line: Chinese colon receipt prefixes preserved");
  assert.equal(i18nSrc.includes("已选 ·"), false, "red-line: no middle-dot 已选 ·");
  assert.equal(i18nSrc.includes("已回复 ·"), false, "red-line: no middle-dot 已回复 ·");
  assert.ok(cssBlock(".reply-receipt > summary::after").includes("M4.5 6l3.5 4.2L11.5 6z"),
    "red-line: decision receipt keeps solid triangle disclosure marker");
  assert.equal(cssSrc.includes("cm-receipt-breathe"), false, "red-line: no whole-line breathing text animation");
  assert.equal(cssSrc.includes(".reply-inline.is-comment .ri-box"), false, "red-line: no 1px boxed inline comment wrapper");
  assert.ok(cssBlock(".reply-inline.is-comment .ri-row").includes("border-bottom: 0") && cssBlock(".reply-inline").includes("border: 0; border-radius: 11px;") && cssBlock(".reply-inline").includes("box-shadow: none;"),
    "red-line: inline comment uses lineless, shadowless soft tinted paper surface");
  const mineRe = cssBlock("#v-calico .mine > .re");
  assert.ok(mineRe.includes("border-left: 0") && mineRe.includes("border-right: 2px solid var(--line-2)"),
    "red-line: user bubble quote bar keeps right-side 2px vertical line");
  assert.ok(cssSrc.includes("clamp(.9375rem, 3.8cqi, 1.03125rem)") && cssSrc.includes("clamp(.8125rem, 3.3cqi, .875rem)"),
    "main preservation: fluid container-query clamp on metrics values intact");
  assert.ok(cssSrc.includes("#v-calico .mine:has(> .mine-bubble-row > .silent-ack-slot.is-corner-paw:not([data-closing])):not(:has(> .inplace-receipts)) > .reply-inline.is-comment"),
    "main preservation: corner paw clearance intact");

  // Gem 1: anti-double-rail + unified frameless receipt rows + no full-width divider between 已选 and 已回复
  assert.ok(cssBlock(".inplace-receipts .reply-receipt-reply").includes("padding-inline-start: 0"),
    "gem 1: reply-receipt-reply inside .inplace-receipts removes nested indent");
  assert.ok(cssBlock(".inplace-receipts .reply-receipt-reply::before").includes("content: none"),
    "gem 1: reply-receipt-reply inside .inplace-receipts suppresses duplicate 1px rail");
  const rrSum = cssBlock(".reply-receipt > summary");
  const irBtn = cssBlock(".inplace-receipt");
  assert.ok(
    rrSum.includes("background: transparent;") && rrSum.includes("border: 0; border-radius: 7px;")
      && rrSum.includes("min-block-size: 24px;") && rrSum.includes("padding: 2px 7px 2px 5px;")
      && rrSum.includes("margin-inline-start: -5px;") && rrSum.includes("font-size: 12.5px; line-height: 1.45;")
      && !rrSum.includes("999px"),
    "gem 1 polish: decision receipt summary matches .inplace-receipt transparent frameless geometry and left alignment",
  );
  assert.equal(cssSrc.includes(".reply-receipt:not(.is-dismissed):not(.is-superseded) > summary {"), false,
    "gem 1 polish: grey capsule override on active decision receipt summary is removed");
  assert.ok(
    irBtn.includes("min-block-size: 24px; padding: 2px 7px 2px 5px;") && irBtn.includes("margin-inline-start: -5px;")
      && irBtn.includes("font-size: 12.5px; line-height: 1.45;"),
    "gem 1 polish: .inplace-receipt shares identical row geometry with .reply-receipt > summary",
  );
  assert.ok(
    cssBlock(".reply-receipt > summary:focus-visible").includes("outline: 2px solid")
      && cssBlock(".reply-receipt:not(.is-dismissed):not(.is-superseded) > summary:hover").includes("var(--rr-wash-hover)"),
    "gem 1 polish: transparent decision receipt keeps crisp hover and focus-visible feedback",
  );
  const decToThreadlet = cssBlock(".inplace-receipts > :is(.reply-receipt, .reply-receipt-wrap) + .inplace-threadlet,\n.inplace-receipts > :is(.reply-receipt, .reply-receipt-wrap) + .ip-more");
  assert.ok(
    decToThreadlet.includes("border-top: 0;") && decToThreadlet.includes("padding-top: 0;") && decToThreadlet.includes("margin-top: -3px;")
      && !decToThreadlet.includes("border-top: 1px"),
    "gem 1 polish: removes full-width horizontal divider between 已选 and 已回复 in favor of compact vertical rhythm",
  );
  const openDecToThreadlet = cssBlock(".inplace-receipts > :is(.reply-receipt[open], .reply-receipt-wrap:has(> .reply-receipt[open])) + .inplace-threadlet,\n.inplace-receipts > :is(.reply-receipt[open], .reply-receipt-wrap:has(> .reply-receipt[open])) + .ip-more");
  assert.ok(openDecToThreadlet.includes("margin-top: 2px;"),
    "gem 1 polish: expanded decision options body breathes gently above subsequent in-place receipts");
  assert.ok(
    cssBlock("#v-calico .say:is(:not(.has-copy-open), .has-co-check) .msg.assistant > .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)").includes("margin-top: 7px"),
    "gem 1 polish: receipt rail and inline comment input tuck 7px under body without an in-flow .msg-acts gap",
  );
  assert.ok(
    cssSrc.includes("#v-calico .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check) > .msg.assistant:has(> .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)) > .msg-acts {\n    position: absolute;\n    left: -6px;\n    top: calc(100% + 1px);\n    height: 22px;\n    padding: 0;\n    margin: 0;\n    border: 0;\n    border-radius: 0;\n    background: transparent;\n    box-shadow: none;")
      && !cssSrc.includes("#v-calico .viewer.chatbg:not(.is-scrolling) .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check):hover > .msg.assistant:has(> .msg-acts + .inplace-receipts)")
      && !cssSrc.includes("#v-calico .viewer.chatbg:not(.is-scrolling) .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check):has(+ .say.is-same-topic):hover > .msg.assistant:has(> .msg-acts + .inplace-receipts)")
      && !cssSrc.includes("padding-bottom: 24px;\n  }"),
    "gem 1 polish: desktop floats frameless transparent .msg-acts below receipts/inline input without boxed pill overlap and touch removes permanent-bar padding patch",
  );
  assert.ok(
    appSrc.includes('const ICON_PLUS_MINI =') && appSrc.includes('<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>')
      && !appSrc.includes("ICON_CLIP_MINI") && !appSrc.includes("m21.44 11.05")
      && cssBlock(".reply-inline.is-comment .reply-inline-attach svg").includes("stroke-width: 1.6"),
    "gem 1 polish: inline comment attach button uses unified minimal + SVG matching bottom main composer",
  );

  // Gem 2 retired: Calico assistant replies always render unfolded (zero .is-calico-fold / .cf-body / .cf-toggle)
  for (const dead of ["syncCalicoHistoryFolds", "wrapCalicoBodyFold", "is-calico-fold", "cf-toggle", "cf-body", "CALICO_FOLD_TRIGGER_PX"]) {
    assert.equal(appSrc.includes(dead), false, "calico reply auto-fold removed from app.js: " + dead);
  }
  for (const dead of [".is-calico-fold", ".cf-body", ".cf-toggle", "is-cf-fade-hover"]) {
    assert.equal(cssSrc.includes(dead), false, "calico reply auto-fold removed from app.css: " + dead);
  }
  assert.equal(i18nSrc.includes("calico.longFoldExpand"), false, "dead i18n key calico.longFoldExpand removed");
  assert.equal(i18nSrc.includes("calico.longFoldCollapse"), false, "dead i18n key calico.longFoldCollapse removed");
  assert.ok(appSrc.includes('".uf-toggle", ".ri-quote"'),
    "selection quote popup keeps excluding .uf-toggle without dead .cf-toggle");

  // Gem 4: unified lightweight › arrows
  assert.ok(i18nSrc.includes('"timer.runViewReply": "查看回复 ›"') && i18nSrc.includes('"timer.runViewWorker": "看任务 ›"'),
    "gem 4: ZH timer run links unified to ›");
  assert.ok(i18nSrc.includes('"timer.runViewReply": "View reply ›"') && i18nSrc.includes('"timer.runViewWorker": "View task ›"'),
    "gem 4: EN timer run links unified to ›");
  assert.ok(cssBlock(".rr-goto-new .rr-goto-arrow svg").includes("width: 11px"),
    "gem 4: superseded goto arrow uses lightweight SVG chevron");

  // Gem 5: metrics 3rd column muted gray subtext (pos/neg untouched)
  const mDelta = cssBlock(".md-metric-delta");
  assert.ok(mDelta.includes("color: var(--fg-3)") && mDelta.includes("font-weight: 450"),
    "gem 5: plain metrics subtext softened to --fg-3");
  assert.ok(cssSrc.includes(".md-metric-delta.is-pos { color: var(--md-metric-pos); }")
    && cssSrc.includes(".md-metric-delta.is-neg { color: var(--md-metric-neg); }"),
    "gem 5: pos/neg delta colors unchanged");

  // Gem 6: pure topic bar drops left border while real quote keeps 2px left border
  assert.ok(cssBlock("#v-calico .re").includes("border-left: 2px solid var(--line-2)"),
    "gem 6: real quote keeps 2px left border");
  assert.ok(cssBlock("#v-calico .re.is-topic-bar").includes("padding-left: 0") && cssBlock("#v-calico .re.is-topic-bar").includes("border-left: 0"),
    "gem 6: pure topic bar drops left vertical border");

  // Gem 7: topic rhythm CSS (no-hairline same-topic with toolbar clearance + touch in-flow + cross-topic hairline)
  assert.ok(cssBlock("#v-calico .thread > .say:not(.working-row) + .say.cont.is-same-topic").includes("margin-top: calc(26px - var(--thread-gap))"),
    "gem 7: same-topic consecutive reserves 26px clearance for 21px floating .msg-acts");
  assert.ok(cssBlock("#v-calico .thread > .say:not(.working-row):has(> .msg.assistant > .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)) + .say.cont.is-same-topic").includes("margin-top: calc(28px - var(--thread-gap))"),
    "gem 7: receipt/comment-bearing same-topic predecessor reserves 28px clearance for 22px floating .msg-acts at top: calc(100% + 1px)");
  assert.ok(cssBlock("#v-calico .thread > .say:not(.working-row) + .say.cont.is-same-topic::after").includes("content: none"),
    "gem 7: same-topic consecutive removes hairline");
  assert.equal(cssSrc.includes("top: calc(100% - 3px);"), false,
    "gem 7: never pulls .msg-acts up over previous block or paints boxed pill over next same-topic message");
  assert.equal(cssSrc.includes("#v-calico .thread > .say:has(+ .say.cont.is-same-topic) > .msg.assistant > .msg-acts"), false,
    "gem 7: touch screens keep .msg-acts out-of-flow (default zero permanent icons, tap-to-reveal)");
  assert.equal(cssSrc.includes("margin-top: calc(12px - var(--thread-gap));"), false,
    "gem 7: touch removes permanent-bar 12px override so 26-28px static clearance handles tap-to-reveal cleanly");
  assert.ok(cssBlock("#v-calico .thread > .say:not(.working-row) + .say.cont.is-topic-switch").includes("--say-cont-pt: 26px"),
    "gem 7: cross-topic Calico switch keeps ~26px breathing");
  assert.ok(cssBlock("#v-calico .thread > :is(.mine, .say:not(.working-row)) + .say.is-topic-switch:not(.cont)::after").includes("transparent 48%"),
    "gem 7: cross-topic switch after user/split keeps half-width fading hairline");

  // Gem 8: always-visible subtle › on clickable quote bars
  assert.ok(cssBlock("#v-calico .re-tail").includes("opacity: .56"),
    "gem 8: clickable quote .re-tail stays lightly visible at rest");
  assert.ok(cssBlock("#v-calico .mine > .re .re-tail").includes("position: static") && cssBlock("#v-calico .mine > .re .re-tail").includes("margin-left: 4px"),
    "gem 8: user quote .re-tail sits inline at right end inside right-bordered bar");
}

// ─── Minimal DOM + per-entry height VM harness ───
function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-17T10:00:00.000Z");
  let timerSeq = 1, rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map(), winListeners = new Map();
  const viewportHeight = opts.viewportHeight || 600;
  const bodyHeights = opts.bodyHeights || {};
  const fetchLog = [];
  let superThread = null, scroller = null;

  function escAttr(s) { return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }
  function decodeAttr(s) { return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&"); }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
      contains: (c) => set.has(c),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; on ? set.add(c) : set.delete(c); sync(); return on; },
    };
  }
  const VOID_TAGS = new Set(["IMG", "BR", "HR", "INPUT", "META", "LINK", "PATH", "RECT", "CIRCLE", "LINE", "POLYLINE", "ELLIPSE"]);
  function parseHtmlInto(parent, html) {
    parent.children = []; parent._textOnly = "";
    const s = String(html || "");
    if (!s.includes("<")) { parent._textOnly = decodeAttr(s); return; }
    const stack = [parent];
    const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9-]+)\s*>|<([a-zA-Z0-9-]+)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
    let m;
    while ((m = re.exec(s)) !== null) {
      if (m[0].startsWith("<!--")) continue;
      if (m[1]) {
        const closeTag = m[1].toUpperCase();
        for (let i = stack.length - 1; i >= 1; i--) {
          if (stack[i].tagName === closeTag) { stack.length = i; break; }
        }
        continue;
      }
      if (m[2]) {
        const tag = m[2].toUpperCase(), attrStr = m[3] || "", selfClose = !!m[4] || VOID_TAGS.has(tag);
        const node = makeEl("", tag);
        const attrRe = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
        let am;
        while ((am = attrRe.exec(attrStr)) !== null) {
          const k = am[1], v = decodeAttr(am[2] ?? am[3] ?? am[4] ?? "");
          node.setAttribute(k, v);
        }
        stack[stack.length - 1].appendChild(node);
        if (!selfClose) stack.push(node);
        continue;
      }
      if (m[5]) {
        const top = stack[stack.length - 1];
        if (!top.children.length) top._textOnly += decodeAttr(m[5]);
        else { const tn = makeEl("", "#TEXT"); tn._textOnly = decodeAttr(m[5]); top.appendChild(tn); }
      }
    }
  }
  function matchesAtom(el, raw) {
    if (!el || el.nodeType !== 1) return false;
    let s = raw.trim();
    if (!s || s === "*") return true;
    const negs = [];
    s = s.replace(/:not\(([^()]+)\)/g, (_, inner) => { negs.push(inner); return ""; });
    for (const neg of negs) { if (matchesSimple(el, neg)) return false; }
    const tagM = s.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tagM) { if (el.tagName !== tagM[1].toUpperCase()) return false; s = s.slice(tagM[0].length); }
    const idM = s.match(/#([a-zA-Z0-9_-]+)/);
    if (idM) { if (el.id !== idM[1]) return false; s = s.replace(idM[0], ""); }
    for (const am of [...s.matchAll(/\[([a-zA-Z0-9_:-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g)]) {
      const k = am[1], want = am[2] ?? am[3] ?? am[4], actual = el.getAttribute(k);
      if (want === undefined) { if (actual === null) return false; }
      else if (actual !== want) return false;
      s = s.replace(am[0], "");
    }
    for (const cm of [...s.matchAll(/\.([a-zA-Z0-9_-]+)/g)]) {
      if (!el.classList.contains(cm[1])) return false;
    }
    return true;
  }
  function matchesChain(el, sel, scopeEl) {
    const raw = sel.trim();
    if (!raw) return false;
    const tokens = [];
    let buf = "", depth = 0, quote = "";
    for (let i = 0; i < raw.length; i++) {
      const ch = raw[i];
      if (quote) { buf += ch; if (ch === quote) quote = ""; continue; }
      if (ch === '"' || ch === "'") { quote = ch; buf += ch; continue; }
      if (ch === "(" || ch === "[") { depth++; buf += ch; continue; }
      if (ch === ")" || ch === "]") { depth--; buf += ch; continue; }
      if (depth === 0 && ch === ">") { if (buf.trim()) tokens.push(buf.trim()); tokens.push(">"); buf = ""; continue; }
      if (depth === 0 && /\s/.test(ch)) { if (buf.trim()) { tokens.push(buf.trim()); buf = ""; } continue; }
      buf += ch;
    }
    if (buf.trim()) tokens.push(buf.trim());
    let ti = tokens.length - 1, cur = el;
    if (!matchesAtom(cur, tokens[ti])) return false;
    ti--;
    while (ti >= 0) {
      if (tokens[ti] === ">") {
        ti--;
        const want = tokens[ti];
        cur = cur.parentElement;
        if (!cur) return false;
        if (want === ":scope") { if (cur !== scopeEl) return false; }
        else if (!matchesAtom(cur, want)) return false;
        ti--;
      } else {
        const want = tokens[ti];
        let p = cur.parentElement, hit = null;
        while (p) { if (want === ":scope" ? p === scopeEl : matchesAtom(p, want)) { hit = p; break; } p = p.parentElement; }
        if (!hit) return false;
        cur = hit; ti--;
      }
    }
    return true;
  }
  function matchesSimple(el, sel, scopeEl) {
    for (const part of String(sel || "").split(",")) {
      if (matchesChain(el, part, scopeEl)) return true;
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

  function bodyHeightForMsg(msg) {
    const id = msg?.dataset?.id || "";
    if (id && Object.prototype.hasOwnProperty.call(bodyHeights, id)) return bodyHeights[id];
    return 110;
  }
  function rowHeightOf(row) {
    if (!row) return 110;
    if (row.id === "unread-sep") return 28;
    if (row.classList?.contains("time-sep") || row.classList?.contains("day-sep")) return 24;
    const msg = row.classList?.contains("msg") ? row : walk(row, (n) => n.classList?.contains("msg"));
    if (!msg) return 110;
    const rawH = bodyHeightForMsg(msg);
    return rawH + 20;
  }
  function rowTopAndHeight(target) {
    if (!superThread) return { top: 0, height: 110 };
    const rows = superThread.children || [];
    let row = target;
    if (!rows.includes(row)) row = target.closest(".say, .mine, .unread-sep, .time-sep, .day-sep");
    let y = 0;
    for (const r of rows) {
      const h = rowHeightOf(r);
      if (r === row) return { top: y, height: h };
      y += h + 16;
    }
    return { top: 0, height: 110 };
  }
  function totalThreadHeight() {
    if (!superThread) return viewportHeight;
    let y = 0;
    for (const r of superThread.children || []) y += rowHeightOf(r) + 16;
    return Math.max(viewportHeight, y);
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      _scrollTop: 0, clientHeight: viewportHeight, scrollWidth: 640, clientWidth: 640, offsetWidth: 640,
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() {
        return rowHeightOf(el);
      },
      get scrollHeight() {
        if (el.id === "super-scroller" || el.id === "super-thread") return totalThreadHeight();
        return Math.max(el.clientHeight, 110);
      },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get nextSibling() { return el.nextElementSibling; },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() { return el.children.length ? el.children.map((c) => c.textContent).join("") : (el._textOnly || ""); },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : (el._textOnly || ""); },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase(), parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) if (k !== "id" && k !== "class") parts.push(k + '="' + escAttr(v) + '"');
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return "";
      },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.appendChild(sub); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el; el.children.push(child); return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.insertBefore(sub, ref); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child); else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old); if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el; next.parentNode = el; el.children[idx] = next;
        old.parentElement = null; old.parentNode = null; return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      contains(other) { let c = other; while (c) { if (c === el) return true; c = c.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v); attrs.set(k, sv);
        if (k === "id") el.id = sv;
        else if (k === "class") el.classList._setFromString(sv);
        else if (k === "hidden") el.hidden = true;
        else if (k === "disabled") el.disabled = true;
        else if (k === "open") el.open = true;
        else if (k === "inert") el.inert = true;
        else if (k === "title") el.title = sv;
        else if (k === "href") el.href = sv;
        else if (k === "value") el.value = sv;
        else if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[prop] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "hidden") return el.hidden ? "" : null;
        if (k === "disabled") return el.disabled ? "" : null;
        if (k === "open") return el.open ? "" : null;
        if (k === "inert") return el.inert ? "" : null;
        if (k === "title") return el.title || (attrs.has("title") ? attrs.get("title") : null);
        if (k === "href") return el.href || (attrs.has("href") ? attrs.get("href") : null);
        if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[prop] !== undefined) return String(el.dataset[prop]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        else if (k === "disabled") el.disabled = false;
        else if (k === "open") el.open = false;
        else if (k === "inert") el.inert = false;
        else if (k.startsWith("data-")) delete el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())];
      },
      querySelector(sel) { return walk(el, (n) => matchesSimple(n, sel, el)); },
      querySelectorAll(sel) { return collect(el, (n) => matchesSimple(n, sel, el)); },
      matches(sel) { return matchesSimple(el, sel, el.parentElement); },
      closest(sel) { let c = el; while (c) { if (matchesSimple(c, sel, c.parentElement)) return c; c = c.parentElement; } return null; },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { if (listeners.has(type)) listeners.set(type, listeners.get(type).filter((f) => f !== fn)); },
      dispatchEvent(ev) { for (const fn of [...(listeners.get(ev.type) || [])]) fn(ev); return true; },
      focus() { document.activeElement = el; },
      blur() { if (document.activeElement === el) document.activeElement = document.body; },
      select() {},
      scrollIntoView() {},
      getBoundingClientRect() {
        if (el === scroller) return { top: 0, bottom: viewportHeight, left: 0, right: 640, width: 640, height: viewportHeight };
        if (el.classList?.contains("msg") && el.classList?.contains("assistant")) {
          const msgH = bodyHeightForMsg(el);
          const pos = rowTopAndHeight(el);
          const top = pos.top - (scroller ? scroller.scrollTop : 0);
          return { top, bottom: top + pos.height, left: 0, right: 640, width: 640, height: msgH };
        }
        const pMsg = el.parentElement;
        if (pMsg?.classList?.contains("msg") && pMsg?.classList?.contains("assistant") && !el.classList?.contains("re") && !el.classList?.contains("msg-acts") && !el.classList?.contains("inplace-receipts")) {
          const msgH = bodyHeightForMsg(pMsg);
          const pos = rowTopAndHeight(pMsg);
          const top = pos.top - (scroller ? scroller.scrollTop : 0);
          return { top, bottom: top + msgH, left: 0, right: 640, width: 640, height: msgH };
        }
        const pos = rowTopAndHeight(el);
        const top = pos.top - (scroller ? scroller.scrollTop : 0);
        return { top, bottom: top + pos.height, left: 0, right: 640, width: 640, height: pos.height };
      },
      getAnimations() { return []; },
    };
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel, tag = "DIV") => {
    if (!els.has(sel)) { const e = makeEl(sel.startsWith("#") ? sel.slice(1) : "", tag); els.set(sel, e); }
    return els.get(sel);
  };
  const htmlEl = makeEl("", "HTML");
  const bodyEl = makeEl("", "BODY");
  htmlEl.appendChild(bodyEl);
  const vCalico = getEl("#v-calico");
  scroller = makeEl("super-scroller", "DIV");
  scroller.classList.add("viewer", "chatbg");
  superThread = getEl("#super-thread");
  superThread.classList.add("thread");
  scroller.appendChild(superThread);
  const working = getEl("#super-working"); working.hidden = true;
  scroller.appendChild(working);
  vCalico.appendChild(scroller);
  const reDraft = getEl("#re-draft"); reDraft.hidden = true;
  reDraft.appendChild(makeEl("", "BUTTON"));
  const superJump = getEl("#super-jump", "BUTTON"); superJump.hidden = true;
  vCalico.appendChild(superJump);
  vCalico.appendChild(getEl("#super-in", "TEXTAREA"));
  vCalico.appendChild(getEl("#super-send", "BUTTON"));
  vCalico.appendChild(reDraft);
  const tdDrawer = getEl("#thread-drawer"); tdDrawer.hidden = true;
  const tdTitle = getEl("#td-title");
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdTitle);
  tdDrawer.appendChild(tdBody);
  bodyEl.appendChild(vCalico);
  bodyEl.appendChild(tdDrawer);

  const observedIO = new Set();
  const ioInstances = [];
  const storageMap = new Map();
  const storage = { getItem: (k) => (storageMap.has(k) ? storageMap.get(k) : null), setItem: (k, v) => storageMap.set(k, String(v)), removeItem: (k) => storageMap.delete(k) };
  const document = {
    documentElement: htmlEl, body: bodyEl, activeElement: bodyEl,
    hidden: false, visibilityState: "visible", hasFocus: () => true, title: "Calico",
    querySelector(sel) {
      if (sel === "#v-calico .viewer.chatbg") return scroller;
      if (sel === "#unread-sep") return walk(htmlEl, (n) => n.id === "unread-sep");
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) return getEl(sel);
      if (sel === "#re-draft button") return reDraft.firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createTextNode(txt) { const n = makeEl("", "#TEXT"); n._textOnly = String(txt ?? ""); return n; },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
  };
  function FakeDate(...args) { return args.length === 0 ? new Date(fakeNow) : new Date(...args); }
  FakeDate.now = () => fakeNow; FakeDate.parse = Date.parse; FakeDate.UTC = Date.UTC; FakeDate.prototype = Date.prototype;

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7799", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate, performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class {
      constructor(cb) { this._cb = cb; ioInstances.push(this); }
      observe(el) { observedIO.add(el); }
      unobserve(el) { observedIO.delete(el); }
      disconnect() { observedIO.clear(); }
      _trigger(el) { this._cb([{ isIntersecting: true, target: el }], this); }
    },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: (q) => ({ matches: !!opts.reducedMotion && q === "(prefers-reduced-motion: reduce)", addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + ms, interval: ms }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      let body = null;
      try { body = init && init.body ? JSON.parse(init.body) : null; } catch {}
      fetchLog.push({ url: u, body });
      const data = u.includes("/api/super/say") ? { ok: true, entry: opts.sayEntryId || "e950" } : { ok: true };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => data, text: async () => JSON.stringify(data) };
    },
    confirm: () => true, console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.addEventListener = (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); };
  ctx.removeEventListener = () => {}; ctx.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (r, f) => openThreadDrawer(r, f),",
    "    getActiveThreadRoot: () => activeThreadRoot || '',",
    "    jumpToEntry,",
    "    replyOptsMarkup,",
    "    renderMd: md,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
  vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });
  ctx.__T.setView("calico");

  function flushRAF() {
    for (let g = 0; g < 12 && rafQueue.length; g++) {
      const q = rafQueue; rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(n = 16) { for (let i = 0; i < n; i++) await Promise.resolve(); }
  function clickOn(target, extra = {}) {
    const ev = { type: "click", target, button: 0, detail: 1, defaultPrevented: false, propagationStopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.propagationStopped = true; }, ...extra };
    let cur = target;
    while (cur && !ev.propagationStopped) { cur.dispatchEvent(ev); cur = cur.parentElement; }
    if (!ev.propagationStopped) for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
    return ev;
  }
  return { ctx, T: ctx.__T, document, scroller, superThread, tdTitle, tdList, ioInstances, flushRAF, flushMicrotasks, clickOn, fetchLog };
}

function mkEntry(id, role, text, extra = {}) {
  const n = Number(String(id).replace(/\D+/g, "")) || 1;
  return Object.assign({ id, role, text, at: new Date(Date.parse("2026-12-17T09:00:00.000Z") + n * 60000).toISOString() }, extra);
}

(async () => {
  // ─── 1. Gem 1 + Gem 6 + Gem 7 + Gem 8: Action bar DOM homing, green paw preservation, in-place <details open>, topic denoise & rhythm, always-visible › ───
  {
    const entries = [
      mkEntry("e1", "user", "请把 8 项体验改进干净摘回 main", { topic: "体验打磨" }),
      mkEntry("e2", "calico", "已整理方案，请拍板是否直接按选项一执行。", {
        topic: "体验打磨",
        re: { entry: "e1", who: "你", text: "请把 8 项体验改进干净摘回 main" },
        options: ["按选项一执行", "先看对比"],
        pick: { state: "picked", text: "按选项一执行", at: "2026-12-17T09:03:00.000Z" },
      }),
      mkEntry("e3", "user", "顺便检查暗色和手机 390px 截图", {
        topic: "体验打磨",
        in_place: true,
        re: { entry: "e2", who: "Calico", text: "已整理方案，请拍板是否直接按选项一执行。" },
      }),
      mkEntry("e4", "calico", "这是同话题连发第二条，应省略重复顶栏并收紧间距。", { topic: "体验打磨" }),
      mkEntry("e5", "calico", "切换到新话题，待拍板选项仍保留在操作条上方。", {
        topic: "发版窗口",
        options: ["今晚发版", "明早发版"],
      }),
      mkEntry("e6", "user", "引用前面那条确认下细节", {
        topic: "体验打磨",
        re: { entry: "e2", who: "Calico", text: "已整理方案", excerpt: true },
      }),
    ];
    const E = createEnv();
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e6",
      entries,
      workers: [],
      pending: [{ id: "e5", options: ["今晚发版", "明早发版"] }],
      pinned: [],
    });
    E.flushRAF();

    // Gem 1: Settled decision e2 puts .msg-acts ABOVE .inplace-receipts (holding BOTH green-paw 已选： and green-paw 已回复：)
    const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    const kids2 = msg2.children;
    const idxActs2 = kids2.findIndex((c) => c.classList.contains("msg-acts"));
    const idxRail2 = kids2.findIndex((c) => c.classList.contains("inplace-receipts"));
    assert.ok(idxActs2 >= 0 && idxRail2 > idxActs2, "gem 1: action bar sits directly under body ABOVE settled decision + inplace receipt rail");
    const rail2 = kids2[idxRail2];
    const rr2 = rail2.querySelector('details.reply-receipt[data-entry="e2"]');
    const ir2 = rail2.querySelector('button.inplace-receipt[data-focus-msg="e3"]');
    assert.ok(rr2 && rr2.querySelector(".rr-ico") && rr2.querySelector(".rr-lbl")?.textContent === "已选：",
      "gem 1 red-line: settled decision receipt keeps green paw + 已选：");
    assert.ok(ir2 && ir2.querySelector(".rr-ico") && ir2.querySelector(".ir-lbl")?.textContent === "已回复：",
      "gem 1 red-line: in-place receipt keeps green paw + 已回复：");

    // Gem 1: In-place diff preserves exact <details.reply-receipt> DOM node AND open=true when another in-place reply arrives
    rr2.open = true;
    const e7 = mkEntry("e7", "user", "再补一条检查项", {
      topic: "体验打磨",
      in_place: true,
      re: { entry: "e2", who: "Calico", text: "已整理方案，请拍板是否直接按选项一执行。" },
    });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e7",
      entries: [...entries, e7],
      workers: [],
      pending: [{ id: "e5", options: ["今晚发版", "明早发版"] }],
      pinned: [],
    });
    E.flushRAF();
    const rr2After = msg2.querySelector('details.reply-receipt[data-entry="e2"]');
    assert.equal(rr2After === rr2, true, "gem 1: adding in-place reply preserves exact <details.reply-receipt> node");
    assert.equal(rr2After.open, true, "gem 1: adding in-place reply does NOT reset <details open> state");

    // Gem 1: Pending decision e5 keeps .decision-wrap ABOVE .msg-acts
    const msg5 = E.superThread.querySelector('.msg.assistant[data-id="e5"]');
    const kids5 = msg5.children;
    const idxDec5 = kids5.findIndex((c) => c.classList.contains("decision-wrap"));
    const idxActs5 = kids5.findIndex((c) => c.classList.contains("msg-acts"));
    assert.ok(idxDec5 >= 0 && idxActs5 > idxDec5, "gem 1: pending decision options remain ABOVE action bar");

    // Gem 6 & 7: Adjacent reply e2 gets synthesized pure topic bar (.re.is-topic-bar); same-topic e4 omits bar & gets .is-same-topic; cross-topic e5 gets .is-topic-switch & .re.is-topic-bar
    const row2 = msg2.closest(".say");
    const row4 = E.superThread.querySelector('.msg.assistant[data-id="e4"]').closest(".say");
    const row5 = msg5.closest(".say");
    const re2 = row2.querySelector("button.re.is-topic-bar");
    assert.ok(re2 && re2.querySelector(".re-topic")?.textContent === "体验打磨" && re2.querySelector(".re-tail svg"),
      "gem 6 & 8: adjacent reply switching to named topic renders pure topic bar + ›");
    assert.equal(row4.querySelector(".re"), null, "gem 6: consecutive same-topic Calico message omits duplicate top bar");
    assert.equal(row4.classList.contains("is-same-topic"), true, "gem 7: consecutive same-topic Calico message gets .is-same-topic");
    assert.equal(row5.classList.contains("is-topic-switch"), true, "gem 7: cross-topic Calico message gets .is-topic-switch");
    assert.ok(row5.querySelector("button.re.is-topic-bar .re-topic")?.textContent === "发版窗口",
      "gem 6: cross-topic switch renders pure topic bar");

    // Gem 8: Clickable user excerpt quote link e6 includes .re-tail ›
    const mine6 = E.superThread.querySelector('.msg.user[data-id="e6"]').closest(".mine");
    const re6 = mine6.querySelector("a.re.is-excerpt");
    assert.ok(re6 && re6.querySelector(".re-tail svg"), "gem 8: clickable excerpt quote renders trailing .re-tail ›");
  }

  // ─── 2. Calico long replies always render straight out unfolded (zero .is-calico-fold / .cf-toggle) ───
  {
    const longTableMd = [
      "历史已读超长表格报告（直出不折叠）：",
      "",
      "| 指标 | 现状 | 目标 |",
      "| --- | --- | --- |",
      ...Array.from({ length: 16 }, (_, i) => "| Row " + (i + 1) + " | " + (i * 10 + 1) + "ms | < 50ms |"),
      "",
      "<details><summary>展开原始诊断</summary>\n\n详细诊断正文仍保持原生 details 折叠。\n\n</details>",
    ].join("\n");
    const entries = [
      mkEntry("e1", "calico", longTableMd, { topic: "性能复盘" }),
      mkEntry("e2", "calico", "历史已读中等消息（550px）", { topic: "性能复盘" }),
      mkEntry("e3", "user", "短用户消息"),
      mkEntry("e4", "calico", "待拍板超长卡（740px）", { options: ["甲", "乙"] }),
      mkEntry("e5", "calico", "历史长回复（760px）"),
      mkEntry("e6", "calico", "未读区超长文（760px）"),
      mkEntry("e7", "calico", "最底末条超长文（800px）"),
    ];
    const heights = { e1: 980, e2: 550, e3: 120, e4: 740, e5: 760, e6: 760, e7: 800 };
    const E = createEnv({ viewportHeight: 600, bodyHeights: heights });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e5",
      entries,
      workers: [],
      pending: [{ id: "e4", options: ["甲", "乙"] }],
      pinned: [],
    });
    E.flushRAF();

    const msg = (id) => E.superThread.querySelector('.msg[data-id="' + id + '"]');
    for (const id of ["e1", "e2", "e4", "e5", "e6", "e7"]) {
      const m = msg(id);
      assert.ok(m, "assistant message rendered: " + id);
      assert.equal(m.classList.contains("is-calico-fold"), false, "Calico reply never auto-folds: " + id);
      assert.equal(m.querySelector(".cf-body"), null, "Calico reply has no .cf-body wrapper: " + id);
      assert.equal(m.querySelector(".cf-toggle"), null, "Calico reply has no .cf-toggle bar: " + id);
    }
    assert.ok(msg("e1").querySelector("table"), "long markdown table renders directly inside .msg.assistant");
    assert.ok(msg("e1").querySelector("details.md-fold"), "native <details> fold block remains 100% intact");

    // Re-render and jumpToEntry stay clean without auto-fold
    E.T.renderSuper({ force: true });
    E.flushRAF();
    assert.equal(msg("e1").classList.contains("is-calico-fold"), false, "force re-render keeps Calico reply unfolded");
    await E.T.jumpToEntry("e1");
    E.flushRAF();
    assert.equal(msg("e1").classList.contains("is-calico-fold"), false, "jumpToEntry lands cleanly on unfolded Calico reply");
  }

  // ─── 3. Gem 3 + Gem 4 + Gem 8: Single-msg named timer opens drawer; superseded receipt uses lightweight › SVG ───
  {
    const E = createEnv();
    const timerEntries = [
      mkEntry("t1", "calico", "所有服务健康，无异常。", {
        topic: "夜间巡检",
        re: { who: "定时", text: "检查 worker:nightly-audit 进展并执行 calico status" },
      }),
      mkEntry("t2", "calico", "无话题静默检查。", {
        re: { who: "timer", text: "check worker:sync-job --verbose" },
      }),
    ];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "t2",
      entries: timerEntries,
      workers: [],
      pending: [],
      pinned: [],
    });
    E.flushRAF();
    const t1Re = E.superThread.querySelector('.msg.assistant[data-id="t1"] > .re.is-timer-quote');
    assert.ok(t1Re && t1Re.tagName === "BUTTON" && t1Re.dataset.openThread === "t1" && t1Re.querySelector(".re-tail svg"),
      "gem 3 & 8: 1-msg named timer card renders clickable button opening thread drawer + ›");
    E.T.openThreadDrawer(t1Re.dataset.openThread, "t1");
    E.flushRAF();
    assert.equal(E.T.getActiveThreadRoot(), "t1", "gem 3: clicking 1-msg named timer opens thread drawer");
    assert.equal(E.tdTitle.textContent, "夜间巡检", "gem 3: drawer shows timer topic title");

    const t2Re = E.superThread.querySelector('.msg.assistant[data-id="t2"] > .re.is-timer-quote');
    assert.ok(t2Re && t2Re.tagName === "DIV" && !t2Re.querySelector(".re-tail"),
      "gem 3 & 8: untagged 1-msg timer stays non-clickable div without .re-tail");

    // Gem 4: superseded receipt goto button uses SVG chevron instead of →
    const supEntry = mkEntry("d1", "calico", "旧决策提问", {
      options: ["A", "B"],
      pick: { state: "superseded", by: "d2", at: "2026-12-17T09:05:00.000Z" },
    });
    const supHtml = E.T.replyOptsMarkup(supEntry, 0, [supEntry], new Set());
    assert.ok(supHtml.includes('class="rr-goto-arrow"') && supHtml.includes("<svg") && !supHtml.includes(">→<"),
      "gem 4: superseded 查看新提问 uses lightweight SVG › instead of →");
  }

  console.log("ALL_FEED_ROLLBACK_8GEMS_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("feed rollback 8gems test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
