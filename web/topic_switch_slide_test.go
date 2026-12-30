package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTopicSwitchSlideContracts(t *testing.T) {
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
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");

// ── 1. CSS contracts ──
for (const [label, css] of [["web/app.css", cssSrc]]) {
  assert.ok(css.includes("@keyframes tf-slide-next {"), label + ": defines tf-slide-next");
  assert.ok(css.includes("@keyframes tf-slide-next-b {"), label + ": defines tf-slide-next-b for zero-reflow restart");
  assert.ok(css.includes("@keyframes tf-slide-prev {"), label + ": defines tf-slide-prev");
  assert.ok(css.includes("@keyframes tf-slide-prev-b {"), label + ": defines tf-slide-prev-b for zero-reflow restart");
  assert.ok(css.includes(":is(#super-thread, #today-pane).is-tf-enter.is-tf-next { animation: tf-slide-next 200ms"), label + ": desktop next slide uses 200ms");
  assert.ok(css.includes(":is(#super-thread, #today-pane).is-tf-enter.is-tf-prev { animation: tf-slide-prev 200ms"), label + ": desktop prev slide uses 200ms");
  assert.ok(css.includes("animation-duration: 190ms;"), label + ": mobile slide aligns to 190ms");
  assert.ok(css.includes("calc(var(--tf-base-x, 0px) + 18px)"), label + ": desktop next slide uses short 18px travel from --tf-base-x");
  assert.ok(css.includes("calc(var(--tf-base-x, 0px) - 18px)"), label + ": desktop prev slide uses short 18px travel from --tf-base-x");
  assert.ok(css.includes("calc(var(--tf-base-x, 0px) + 16px)"), label + ": mobile next slide uses short 16px travel from --tf-base-x");
  assert.ok(css.includes("calc(var(--tf-base-x, 0px) - 16px)"), label + ": mobile prev slide uses short 16px travel from --tf-base-x");
  assert.ok(css.includes("#v-calico.has-notes:not(.notes-left) :is(#super-thread, #today-pane) {\n    --tf-base-x: var(--notes-shift, 0px);"), label + ": --tf-base-x binds --notes-shift only when right-docked notes shift is active");
  assert.ok(css.includes(".app #v-calico.has-notes.notes-left > .viewer.chatbg:has(> #super-thread.is-tf-enter) {\n    clip-path: inset(0 0 0 var(--notes-dock-w));"), label + ": clips animating thread at left floating notebook right edge");
  assert.ok(!css.includes("#v-calico {\n  contain: strict") && !css.includes("#v-calico { contain: strict"), label + ": never adds contain: strict on #v-calico");
  assert.ok(!css.includes("animation: tf-slide-next 200ms var(--ease-out-expo, cubic-bezier(.22, 1, .36, 1)) forwards"), label + ": never leaves residual transform via forwards");
}
for (const [label, js] of [["web/app.js", appSrc]]) {
  assert.ok(js.includes("function _tfResolveSlotIndex(target)"), label + ": exposes _tfResolveSlotIndex");
  assert.ok(js.includes("function _tfResolveDir(from, to)"), label + ": exposes _tfResolveDir");
  assert.ok(js.includes("function playTfAnim(box, dir = \"next\", opts = null)"), label + ": exposes playTfAnim");
  assert.ok(js.includes("if (typeof gmLive === \"function\" && !gmLive()) return false;"), label + ": guards with gmLive()");
  assert.ok(js.includes("if (typeof isMobNavAnimating === \"function\" && isMobNavAnimating(box)) return false;"), label + ": avoids double stacking with mobile pair anim");
}

// ── 2. Extract and test runtime functions in VM ──
const fnStart = appSrc.indexOf("  var _tfAnims = new Map();");
const fnEnd = appSrc.indexOf("  function clearPendingTopicSwitch(");
assert.ok(fnStart >= 0 && fnEnd > fnStart, "slice _tfAnims..playTfAnim");
const slice = appSrc.slice(fnStart, fnEnd);

function makeEl(id = "", cls = "", dataset = {}) {
  const classes = new Set(cls ? cls.split(/\s+/).filter(Boolean) : []);
  const listeners = new Map();
  return {
    id, hidden: false, dataset: { ...dataset },
    classList: {
      add(...xs) { for (const x of xs) if (x) classes.add(x); },
      remove(...xs) { for (const x of xs) classes.delete(x); },
      contains(x) { return classes.has(x); },
      _all() { return [...classes]; },
    },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type).add(fn);
    },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
    dispatch(type, ev = {}) {
      for (const fn of [...(listeners.get(type) || [])]) fn({ target: this, ...ev });
    },
    _listenerCount(type) { return listeners.get(type)?.size || 0; },
  };
}

const mainBtn = makeEl("tc-main-btn", "tc-seg-item");
const todayBtn = makeEl("tc-today-btn", "tc-seg-item");
const pinA = makeEl("", "tc-seg-item tc-pin-item", { tcRoot: "e1", tcTopic: "Alpha" });
const pinB = makeEl("", "tc-seg-item tc-pin-item", { tcRoot: "e2", tcTopic: "Beta" });
const track = { children: [mainBtn, todayBtn, pinA, pinB] };

const timers = new Map();
let nextTid = 1;
const sandbox = {
  tcTrackEl: track,
  tcMainBtn: mainBtn,
  tcTodayBtn: todayBtn,
  normalizeTopicKey: (s) => String(s || "").trim().toLowerCase(),
  gmLive: () => true,
  isMobNavAnimating: () => false,
  narrow: () => false,
  $: (sel) => sel === "#super-thread" ? box : null,
  setTimeout(fn, ms) { const id = nextTid++; timers.set(id, { fn, ms }); return id; },
  clearTimeout(id) { timers.delete(id); },
  Map, Set, String, Array, Math,
};
const box = makeEl("super-thread");
const pane = makeEl("today-pane");
vm.runInNewContext(slice, sandbox);

// Direction mapping aligned with left-to-right pill order
assert.equal(sandbox._tfResolveSlotIndex({ type: "main" }), 0);
assert.equal(sandbox._tfResolveSlotIndex({ type: "today" }), 1);
assert.equal(sandbox._tfResolveSlotIndex({ type: "topic", rootId: "e1", topic: "Alpha" }), 2);
assert.equal(sandbox._tfResolveSlotIndex({ type: "topic", rootId: "e2", topic: "Beta" }), 3);
assert.ok(sandbox._tfResolveSlotIndex({ type: "topic", rootId: "e99", topic: "New" }) > 3);

assert.equal(sandbox._tfResolveDir({ type: "main" }, { type: "today" }), "next");
assert.equal(sandbox._tfResolveDir({ type: "main" }, { type: "topic", rootId: "e1", topic: "Alpha" }), "next");
assert.equal(sandbox._tfResolveDir({ type: "today" }, { type: "topic", rootId: "e1", topic: "Alpha" }), "next");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e1", topic: "Alpha" }, { type: "topic", rootId: "e2", topic: "Beta" }), "next");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e2", topic: "Beta" }, { type: "topic", rootId: "e99", topic: "New" }), "next");

assert.equal(sandbox._tfResolveDir({ type: "today" }, { type: "main" }), "prev");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e1", topic: "Alpha" }, { type: "today" }), "prev");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e1", topic: "Alpha" }, { type: "main" }), "prev");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e2", topic: "Beta" }, { type: "topic", rootId: "e1", topic: "Alpha" }), "prev");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e99", topic: "New" }, { type: "topic", rootId: "e2", topic: "Beta" }), "prev");

// Same target never animates
assert.equal(sandbox._tfResolveDir({ type: "main" }, { type: "main" }), "");
assert.equal(sandbox._tfResolveDir({ type: "topic", rootId: "e1", topic: "Alpha" }, { type: "topic", rootId: "e1", topic: "Alpha" }), "");

// Start + animationend cleanup
assert.equal(sandbox.playTfAnim(box, "next"), true);
assert.equal(box.classList.contains("is-tf-enter"), true);
assert.equal(box.classList.contains("is-tf-next"), true);
assert.equal(box.dataset.tf, "next");
assert.equal(box.dataset.tfAlt, undefined);
box.dispatch("animationend", { animationName: "tf-slide-next" });
assert.equal(box.classList.contains("is-tf-enter"), false);
assert.equal(box.classList.contains("is-tf-next"), false);
assert.equal(box.dataset.tf, undefined);
assert.equal(box._listenerCount("animationend"), 0);
assert.equal(timers.size, 0);

// Rapid consecutive switches flip data-tf-alt cleanly with zero lingering listeners
assert.equal(sandbox.playTfAnim(box, "next"), true);
assert.equal(box.dataset.tfAlt, "1");
assert.equal(box._listenerCount("animationend"), 1);
assert.equal(sandbox.playTfAnim(box, "prev"), true);
assert.equal(box.classList.contains("is-tf-next"), false);
assert.equal(box.classList.contains("is-tf-prev"), true);
assert.equal(box.dataset.tfAlt, undefined);
assert.equal(box._listenerCount("animationend"), 1);
assert.equal(timers.size, 1);

// Independent element tracking (#today-pane does not cancel #super-thread)
assert.equal(sandbox.playTfAnim(pane, "next"), true);
assert.equal(box.classList.contains("is-tf-prev"), true);
assert.equal(pane.classList.contains("is-tf-next"), true);
pane.dispatch("animationcancel", { animationName: "tf-slide-next-b" });
assert.equal(pane.classList.contains("is-tf-enter"), false);
assert.equal(box.classList.contains("is-tf-enter"), true);

// Timeout fallback clears residual state
const [tid, entry] = [...timers.entries()][0];
timers.delete(tid);
entry.fn();
assert.equal(box.classList.contains("is-tf-enter"), false);
assert.equal(box.dataset.tf, undefined);

// Skip guards: immediate, gmLive=false, isMobNavAnimating=true
assert.equal(sandbox.playTfAnim(box, "next", { immediate: true }), false);
assert.equal(box.classList.contains("is-tf-enter"), false);
sandbox.gmLive = () => false;
assert.equal(sandbox.playTfAnim(box, "next"), false);
assert.equal(box.classList.contains("is-tf-enter"), false);
sandbox.gmLive = () => true;
sandbox.isMobNavAnimating = () => true;
assert.equal(sandbox.playTfAnim(box, "next"), false);
assert.equal(box.classList.contains("is-tf-enter"), false);
`
	if out, err := runNodeScript(t, "", script, appJSPath, appCSSPath); err != nil {
		t.Fatalf("topic switch slide: %v\n%s", err, out)
	}
}
