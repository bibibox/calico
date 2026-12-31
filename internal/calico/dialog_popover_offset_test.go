package calico

import (
	"path/filepath"
	"testing"
)

func TestWebDialogPopoverOffsetAndTopLayerContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();
const allAppSrc = bundle.readWebAllAppJS();

// ─── 1. Static CSS contracts ───
{
  const name = "web/app.css", src = cssSrc;
  // Open-state modal dialogs must settle to transform: none (never an identity transform
  // like translate3d(0,0,0) / translateY(0) / scale(1)) so position: fixed descendants
  // never inherit a dialog containing block.
  assert.match(
    src,
    /dialog\.sheet:not\(\.int-sheet\):not\(\.tm-sheet\):not\(\.mem-io-sheet\)\[open\][\s\S]{0,180}transform:\s*none;\s*@starting-style/,
    name + ": open dialog.sheet must settle to transform: none before @starting-style",
  );
  assert.doesNotMatch(
    src,
    /dialog\.sheet:not\(\.int-sheet\):not\(\.tm-sheet\):not\(\.mem-io-sheet\)\[open\][\s\S]{0,220}transform:\s*translate3d\(0,\s*0,\s*0\)/,
    name + ": open dialog.sheet must not use identity translate3d(0, 0, 0)",
  );
  for (const cls of ["mem-io-sheet", "tm-sheet", "int-sheet"]) {
    const reOpenNone = new RegExp(":is\\(dialog\\." + cls + "\\[open\\]\\):where\\(:not\\(\\[data-closing\\]\\)\\)[\\s\\S]{0,220}transform:\\s*none;\\s*@starting-style");
    assert.match(src, reOpenNone, name + ": open dialog." + cls + " must settle to transform: none before @starting-style");
    const reIdentity = new RegExp(":is\\(dialog\\." + cls + "\\[open\\]\\):where\\(:not\\(\\[data-closing\\]\\)\\)[\\s\\S]{0,220}transform:\\s*(?:translateY\\(0\\)|translate3d\\(0,\\s*0,\\s*0\\))");
    assert.doesNotMatch(src, reIdentity, name + ": open dialog." + cls + " must not use identity transform");
  }
  assert.match(
    src,
    /:is\(dialog\.lightbox\[open\]\):where\(:not\(\[data-closing\]\)\)[\s\S]{0,220}transform:\s*none;\s*@starting-style/,
    name + ": open dialog.lightbox must settle to transform: none before @starting-style",
  );
  assert.doesNotMatch(
    src,
    /:is\(dialog\.lightbox\[open\]\):where\(:not\(\[data-closing\]\)\)[\s\S]{0,220}transform:\s*scale\(1\)/,
    name + ": open dialog.lightbox must not use identity scale(1)",
  );

  // .sheet and mobile dialog sheets must use contain: style (not contain: layout style) so
  // layout containment never establishes a fixed-position containing block.
  assert.doesNotMatch(
    src,
    /(?:^|\n)[ \t]*\.sheet\s*\{[^}]*contain:\s*layout\s+style;/,
    name + ": .sheet must not use contain: layout style",
  );
  for (const cls of ["mem-io-sheet", "tm-sheet", "int-sheet"]) {
    const reContain = new RegExp("dialog\\." + cls + "\\s*\\{[^}]*contain:\\s*layout\\s+style;");
    assert.doesNotMatch(src, reContain, name + ": dialog." + cls + " must not use contain: layout style");
  }

  // .dir-pop / .pick-pop and their backdrops must reset UA [popover] defaults and keep
  // [hidden] separate from forgiving :is(:popover-open, .\:popover-open).
  assert.ok(
    src.includes(".dir-pop[hidden], .dir-back[hidden] { display: none; }") &&
      src.includes(".dir-pop[popover]:not(:is(:popover-open, .\\:popover-open))") &&
      src.includes(".dir-pop[popover]::backdrop, .dir-back[popover]::backdrop { display: none; }"),
    name + ": .dir-pop/.dir-back must separate [hidden] from forgiving :popover-open and hide ::backdrop",
  );
  assert.ok(
    src.includes(".pick-pop[hidden], .pick-back[hidden] { display: none; }") &&
      src.includes(".pick-pop[popover]:not(:is(:popover-open, .\\:popover-open))") &&
      src.includes(".pick-pop[popover]::backdrop, .pick-back[popover]::backdrop { display: none; }"),
    name + ": .pick-pop/.pick-back must separate [hidden] from forgiving :popover-open and hide ::backdrop",
  );
  assert.ok(
    src.includes(".dir-pop.sheet {\n  inset: auto 0 0 0; width: 100%; max-width: 100%; height: auto;") &&
      src.includes(".pick-pop.sheet {\n  inset: auto 0 0 0; width: 100%; max-width: 100%; height: auto;"),
    name + ": mobile .dir-pop.sheet and .pick-pop.sheet must enforce full-width bottom sheet geometry",
  );
}

// ─── 2. Static JS contracts ───
{
  const name = "web/app*.js", src = allAppSrc;
  for (const sym of [
    "function initManualPopover(",
    "function syncOverlayLayer(",
    "function trackOverlayDuringDialogAnim(",
    "function anchorVisibleInViewport(",
    "function positionPick(",
    "function positionDirPop(",
  ]) {
    assert.ok(src.includes(sym), name + " missing " + sym);
  }
  assert.ok(src.includes('if (__S.dirCtx && intModal.contains(__S.dirCtx.input))'), name + " must guard #int-modal against open dir/pick popovers");
  assert.ok(src.includes('if (__S.dirCtx && timerModal.contains(__S.dirCtx.input))'), name + " must guard #timer-modal against open dir/pick popovers");
  assert.ok(
    src.includes("pickPop.scrollTop = selected ? Math.max(0, selected.offsetTop + selected.offsetHeight - pickPop.clientHeight) : 0;"),
    name + " openPick must set pickPop.scrollTop directly instead of calling scrollIntoView on the selected option",
  );
  assert.ok(
    !src.includes('$(".po.on", pickPop)?.scrollIntoView'),
    name + " openPick must not call scrollIntoView on .po.on (could scroll parent dialog)",
  );
}

// ─── 3. Runtime VM unit tests for syncOverlayLayer + positioning helpers ───
const extractFn = (name) => {
  const idx = appSrc.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing function " + name);
  let pDepth = 0, i = appSrc.indexOf("(", idx);
  for (; i < appSrc.length; i++) {
    if (appSrc[i] === "(") pDepth++;
    else if (appSrc[i] === ")" && --pDepth === 0) { i++; break; }
  }
  let depth = 0;
  i = appSrc.indexOf("{", i);
  for (; i < appSrc.length; i++) {
    if (appSrc[i] === "{") depth++;
    else if (appSrc[i] === "}" && --depth === 0) return appSrc.slice(idx, i + 1);
  }
  throw new Error("unclosed function " + name);
};

const topLayerStack = [];
function makeNode(name) {
  const node = {
    name,
    parentNode: null,
    hidden: true,
    attrs: new Map(),
    children: [],
    setAttribute(k, v) { this.attrs.set(k, String(v)); },
    append(...els) {
      for (const el of els) {
        if (el.parentNode) {
          el.parentNode.children = el.parentNode.children.filter((c) => c !== el);
          const idx = topLayerStack.indexOf(el);
          if (idx >= 0) topLayerStack.splice(idx, 1);
        }
        el.parentNode = this;
        this.children.push(el);
      }
    },
    matches(sel) { return sel === ":popover-open" ? topLayerStack.includes(this) : false; },
    showPopover() {
      if (!topLayerStack.includes(this)) topLayerStack.push(this);
    },
    hidePopover() {
      const idx = topLayerStack.indexOf(this);
      if (idx >= 0) topLayerStack.splice(idx, 1);
    },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(node, _k, Object.prototype.hasOwnProperty.call(node, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(node, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (node.tagName || "") + (node.id ? "#" + node.id : "") + ">", enumerable: false, configurable: true });
  return node;
}

const body = makeNode("body");
const dialog = makeNode("dialog");
const pop = makeNode("pop");
const back = makeNode("back");
body.append(back, pop);

const sandbox = {
  HTMLElement: { prototype: { popover: null } },
  hasNativePopover: true,
  document: { body },
  window: { visualViewport: null },
  innerHeight: 900,
};
vm.runInNewContext([
  extractFn("initManualPopover"),
  extractFn("isPopoverShown"),
  extractFn("showManualPopover"),
  extractFn("hideManualPopover"),
  extractFn("syncOverlayLayer"),
  extractFn("anchorVisibleInViewport"),
  "this.api = { initManualPopover, isPopoverShown, showManualPopover, hideManualPopover, syncOverlayLayer, anchorVisibleInViewport };",
].join("\n"), sandbox);

const { initManualPopover, syncOverlayLayer, anchorVisibleInViewport } = sandbox.api;

// 3a) Manual popover init
initManualPopover(pop);
initManualPopover(back);
assert.equal(pop.attrs.get("popover"), "manual");
assert.equal(back.attrs.get("popover"), "manual");

// 3b) Desktop open inside dialog: mounts into dialog (non-inert), promotes pop only to top layer
syncOverlayLayer(pop, back, { showPop: true, showBack: false, host: dialog });
assert.equal(pop.parentNode, dialog);
assert.equal(pop.hidden, false);
assert.equal(back.hidden, true);
assert.deepEqual(topLayerStack.map((n) => n.name), ["pop"]);

// 3c) Desktop -> Mobile resize while open: back MUST enter top layer BEFORE pop so pop stays on top
syncOverlayLayer(pop, back, { showPop: true, showBack: true, host: dialog });
assert.equal(pop.hidden, false);
assert.equal(back.hidden, false);
assert.deepEqual(topLayerStack.map((n) => n.name), ["back", "pop"]);

// 3d) Close: hides both from top layer and restores nodes cleanly back to document.body
syncOverlayLayer(pop, back, { showPop: false, showBack: false });
assert.equal(pop.hidden, true);
assert.equal(back.hidden, true);
assert.equal(pop.parentNode, body);
assert.equal(back.parentNode, body);
assert.deepEqual(topLayerStack, []);

// A native exit keeps both nodes in the dialog until it finishes. A quick reopen wins.
let finish, cancel;
pop.getAnimations = () => [{ transitionProperty: "display", finished: { then(ok, fail) { finish = ok; cancel = fail; } } }];
syncOverlayLayer(pop, back, { showPop: true, showBack: true, host: dialog });
syncOverlayLayer(pop, back, { showPop: false, showBack: false });
assert.equal(pop.hidden, true);
assert.deepEqual(topLayerStack, []);
assert.equal(pop.parentNode, dialog);
syncOverlayLayer(pop, back, { showPop: true, showBack: true, host: dialog });
cancel();
assert.equal(pop.parentNode, dialog);
assert.deepEqual(topLayerStack, [back, pop]);
syncOverlayLayer(pop, back, { showPop: false, showBack: false });
finish();
assert.equal(pop.parentNode, body);
assert.equal(back.parentNode, body);

// Inline project picker: only the pop moves into the form, its backdrop stays on body.
dialog.append(pop);
pop.hidden = false;
syncOverlayLayer(pop, back, { showPop: false, showBack: false });
assert.equal(pop.parentNode, body, "inline picker must leave the form synchronously for the next open");
assert.equal(back.parentNode, body);

// 3e) Anchor visibility clips against scrollable .sheet-body as well as viewport
const scroller = { getBoundingClientRect: () => ({ top: 120, bottom: 520, height: 400 }) };
const anchorEl = { closest: (sel) => (sel.includes(".sheet-body") ? scroller : null) };
assert.equal(anchorVisibleInViewport(anchorEl, { top: 200, bottom: 232, width: 300, height: 32 }), true);
assert.equal(anchorVisibleInViewport(anchorEl, { top: 80, bottom: 120, width: 300, height: 40 }), false);
assert.equal(anchorVisibleInViewport(anchorEl, { top: 520, bottom: 552, width: 300, height: 32 }), false);
assert.equal(anchorVisibleInViewport(anchorEl, { top: 200, bottom: 232, width: 0, height: 32 }), false);

// 3f) openPick sets pickPop.scrollTop directly without invoking scrollIntoView
const openPickSrc = extractFn("openPick");
let scrollIntoViewCalls = 0;
let focusedEl = null;
const mockPickPop = {
  innerHTML: "",
  hidden: true,
  scrollTop: 99,
  clientHeight: 200,
};
let mockSelected = null;
let mockFirst = null;
const pickSandbox = {
  pickOpen: null,
  pickPop: mockPickPop,
  document: { body },
  closePick() {},
  closeDirPick() {},
  clearPickDesktopStyles() {},
  positionPick() {},
  trackOverlayDuringDialogAnim() {},
  optIcon: () => "",
  esc: (s) => String(s),
  $: (sel) => (sel === ".po.on" ? mockSelected : sel === ".po" ? mockFirst : null),
};
vm.runInNewContext(openPickSrc + "\nthis.openPick = openPick;", pickSandbox);
const makeSel = () => ({
  dataset: {},
  children: [{ tagName: "OPTION", selected: true, value: "a", textContent: "A", dataset: {}, disabled: false }],
  _pick: { setAttribute() {} },
  closest: () => null,
});
mockFirst = { offsetTop: 10, offsetHeight: 32, focus(opts) { focusedEl = { el: "first", opts }; }, scrollIntoView() { scrollIntoViewCalls++; } };
// Selected below fold: scrollTop reveals selected without scrollIntoView
mockSelected = { offsetTop: 260, offsetHeight: 36, focus(opts) { focusedEl = { el: "selected", opts }; }, scrollIntoView() { scrollIntoViewCalls++; } };
pickSandbox.openPick(makeSel());
assert.equal(mockPickPop.scrollTop, 96);
assert.equal(scrollIntoViewCalls, 0);
assert.equal(focusedEl.el, "selected");
assert.equal(focusedEl.opts?.preventScroll, true);
// Selected near top: scrollTop clamps to 0
mockSelected = { offsetTop: 12, offsetHeight: 32, focus() {}, scrollIntoView() { scrollIntoViewCalls++; } };
pickSandbox.openPick(makeSel());
assert.equal(mockPickPop.scrollTop, 0);
// No selected option: resets scrollTop to 0 and focuses first option
mockSelected = null;
mockPickPop.scrollTop = 120;
pickSandbox.openPick(makeSel());
assert.equal(mockPickPop.scrollTop, 0);
assert.equal(scrollIntoViewCalls, 0);
assert.equal(focusedEl.el, "first");
assert.equal(focusedEl.opts?.preventScroll, true);
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("dialog popover offset contract tests failed: %v\n%s", err, out)
	}
}
