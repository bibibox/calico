package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCodeBlockHeightFold verifies that soft-wrapped code blocks exceeding the
// rendered pixel-height threshold auto-collapse on narrow viewports, toggle
// cleanly on click, clean up on resize wider, cap tall line-folded blocks
// without duplicating buttons, skip open streaming fences, and avoid
// ResizeObserver storms via width deduplication.
func TestCodeBlockHeightFold(t *testing.T) {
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

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");

// 1. Static CSS & i18n contracts
{
  const ruleIdx = cssSrc.indexOf(".md-code.is-height-fold.is-collapsed .md-code-body {");
  assert.ok(ruleIdx >= 0, "CSS rule for height-folded collapsed code body exists");
  const ruleBody = cssSrc.slice(ruleIdx, cssSrc.indexOf("}", ruleIdx));
  assert.ok(ruleBody.includes("max-height: var(--code-fold-max-h, 240px)"), "height-fold clamps max-height to 240px token");
  assert.ok(ruleBody.includes("overflow: hidden"), "height-fold clips overflow");
  assert.ok(i18nSrc.includes('"md.expandCodeAll": "展开全部"'), "zh i18n has md.expandCodeAll");
  assert.ok(i18nSrc.includes('"md.expandCodeAll": "Expand code"'), "en i18n has md.expandCodeAll");
}

// 2. Runtime harness for syncCodeHeightFolds / setCodeBlockExpanded / codeHeightRO
function makeClassList(el) {
  const set = new Set();
  const sync = () => {
    const raw = String(el._className || "").trim();
    set.clear();
    if (raw) for (const t of raw.split(/\s+/)) set.add(t);
  };
  const write = () => { el._className = [...set].join(" "); };
  return {
    add(...cls) { sync(); for (const c of cls) if (c) set.add(c); write(); },
    remove(...cls) { sync(); for (const c of cls) set.delete(c); write(); },
    contains(c) { sync(); return set.has(c); },
    toggle(c, force) {
      sync();
      const next = force === undefined ? !set.has(c) : !!force;
      if (next) set.add(c); else set.delete(c);
      write();
      return next;
    },
  };
}

function makeEl(tag, cls = "") {
  const el = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    _className: cls,
    children: [],
    parentNode: null,
    isConnected: true,
    attributes: new Map(),
    dataset: {},
    innerHTML: "",
    textContent: "",
    clientWidth: 350,
    scrollHeight: 0,
    scrollLeft: 0,
    hidden: false,
    _listeners: new Map(),
    get className() { return this._className; },
    set className(v) { this._className = String(v || ""); },
    classList: null,
    appendChild(child) {
      child.parentNode = this;
      this.children.push(child);
      return child;
    },
    remove() {
      if (this.parentNode) {
        this.parentNode.children = this.parentNode.children.filter((c) => c !== this);
        this.parentNode = null;
      }
      this.isConnected = false;
    },
    setAttribute(k, v) {
      const sv = String(v);
      this.attributes.set(k, sv);
      if (k.startsWith("data-")) {
        const key = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        this.dataset[key] = sv;
      }
    },
    getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; },
    hasAttribute(k) { return this.attributes.has(k); },
    removeAttribute(k) {
      this.attributes.delete(k);
      if (k.startsWith("data-")) {
        const key = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        delete this.dataset[key];
      }
    },
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    },
    matches(sel) {
      if (sel === "[data-code-block]") return this.hasAttribute("data-code-block");
      if (sel === "[data-code-fold]") return this.hasAttribute("data-code-fold");
      if (sel === "[data-height-fold-btn]") return this.hasAttribute("data-height-fold-btn");
      if (sel === "[data-fold-label]") return this.hasAttribute("data-fold-label");
      if (sel === ".md-code-body") return this.classList.contains("md-code-body");
      if (sel === ".md-code-surface") return this.classList.contains("md-code-surface");
      if (sel === ".code-tail") return this.classList.contains("code-tail");
      if (sel === "pre") return this.tagName === "PRE";
      if (sel === ".md-code[data-foldable]") return this.classList.contains("md-code") && this.hasAttribute("data-foldable");
      return false;
    },
    closest(sel) {
      let cur = this;
      while (cur && cur.nodeType === 1) {
        if (cur.matches && cur.matches(sel)) return cur;
        cur = cur.parentNode;
      }
      return null;
    },
    querySelector(sel) {
      return this.querySelectorAll(sel)[0] || null;
    },
    querySelectorAll(sel) {
      const out = [];
      const walk = (node) => {
        for (const ch of node.children || []) {
          if (ch.nodeType === 1) {
            if (ch.matches(sel)) out.push(ch);
            walk(ch);
          }
        }
      };
      walk(this);
      return out;
    },
  };
  el.classList = makeClassList(el);
  return el;
}

const origInnerHTMLSetter = Object.getOwnPropertyDescriptor(makeEl("div"), "innerHTML");
function createRichBtn(tag) {
  const el = makeEl(tag);
  let raw = "";
  Object.defineProperty(el, "innerHTML", {
    get() { return raw; },
    set(v) {
      raw = String(v || "");
      el.children = [];
      if (raw.includes("data-fold-label")) {
        const lbl = makeEl("span");
        lbl.setAttribute("data-fold-label", "");
        el.appendChild(lbl);
      }
    },
  });
  return el;
}

const rafQueue = [];
const roInstances = [];
class FakeRO {
  constructor(cb) { this.cb = cb; this.observed = []; roInstances.push(this); }
  observe(el) { this.observed.push(el); }
  unobserve() {}
  disconnect() {}
  fire(entries) { this.cb(entries); }
}

const doc = {
  createElement(tag) { return tag.toLowerCase() === "button" ? createRichBtn(tag) : makeEl(tag); },
  querySelectorAll() { return []; },
  addEventListener() {},
};

const ctx = {
  document: doc,
  window: null,
  ResizeObserver: FakeRO,
  requestAnimationFrame(fn) { rafQueue.push(fn); return rafQueue.length; },
  cancelAnimationFrame() {},
  setTimeout() { return 1; },
  clearTimeout() {},
  matchMedia() { return { matches: false, addEventListener() {} }; },
  prefersReducedMotion() { return false; },
  console,
  Map, Set, WeakSet, WeakMap, Math, Number, String, Array, Object,
  SUPPORTS_UNTIL_FOUND: true,
  richUiState: new Map(),
  getRichBlockKey(block) { return block.dataset.testKey || ""; },
  setRichUiState(k, v) { ctx.richUiState.set(k, v); },
  tx(k, fb, vars) {
    let s = fb;
    if (vars) for (const [vk, vv] of Object.entries(vars)) s = s.replace("{" + vk + "}", String(vv));
    return s;
  },
  isLayoutGliding() { return false; },
  isAnyMobileSheetAnimating() { return false; },
  reconcileActiveThreadScrollPins() {},
  withCalicoStreamScrollAnchor(_el, fn) { fn(); },
  boundCodeScrolls: new WeakSet(),
  observeCodeResize() {},
  codeBlockContentSig() { return "sig"; },
};
ctx.window = ctx;

// Slice the exact functions from app.js between setCodeBlockExpanded and hydrateCodeBlocks
const startMarker = "  function setCodeBlockExpanded(block, expanded, persist = true) {";
const endMarker = "  function hydrateDetails(root) {";
const sIdx = appSrc.indexOf(startMarker);
const eIdx = appSrc.indexOf(endMarker);
assert.ok(sIdx >= 0 && eIdx > sIdx, "found code fold functions in app.js");

const extractFn = (name) => {
  const start = appSrc.indexOf("  function " + name + "(");
  assert.ok(start >= 0, "found " + name);
  let depth = 0, opened = false;
  for (let i = start; i < appSrc.length; i++) {
    if (appSrc[i] === "{") { depth++; opened = true; }
    else if (appSrc[i] === "}") { depth--; if (opened && depth === 0) return appSrc.slice(start, i + 1); }
  }
  throw new Error("unclosed " + name);
};

const codeBlockSrc = [
  extractFn("setCodeBlockExpanded"),
  extractFn("toggleCodeBlock"),
  extractFn("isWrappedCodeBlock"),
  extractFn("syncCodeBlocksBatch"),
  extractFn("syncCodeBlockScroll"),
  appSrc.slice(
    appSrc.indexOf("  const CODE_FOLD_HEIGHT_THRESHOLD ="),
    appSrc.indexOf("  function hydrateDetails(root) {")
  ),
].join("\n\n") + "\nglobalThis.__T = { setCodeBlockExpanded, toggleCodeBlock, syncCodeHeightFolds, hydrateCodeBlocks, CODE_FOLD_HEIGHT_THRESHOLD, getCodeHeightRO: () => codeHeightRO };";

vm.runInNewContext(codeBlockSrc, ctx);
const T = ctx.__T;

function makeBlock({ key = "", scrollHeight = 120, clientWidth = 350, lineFolded = false, openFence = false } = {}) {
  const block = makeEl("div", "md-code");
  block.setAttribute("data-code-block", "");
  if (key) block.dataset.testKey = key;
  if (openFence) block.setAttribute("data-stream-open-fence", "1");
  const surface = makeEl("div", "md-code-surface");
  const body = makeEl("div", "md-code-body");
  body.scrollHeight = scrollHeight;
  body.clientWidth = clientWidth;
  const pre = makeEl("pre");
  const code = makeEl("code");
  pre.appendChild(code);
  body.appendChild(pre);
  surface.appendChild(body);
  if (lineFolded) {
    block.setAttribute("data-foldable", "1");
    block.setAttribute("data-total-lines", "22");
    block.setAttribute("data-head-lines", "14");
    block.classList.add("is-collapsed");
    const tail = makeEl("span", "code-tail");
    tail.setAttribute("hidden", "until-found");
    code.appendChild(tail);
    const btn = createRichBtn("button");
    btn.className = "md-code-fold-btn";
    btn.setAttribute("data-code-fold", "");
    btn.setAttribute("aria-expanded", "false");
    btn.innerHTML = "<span data-fold-label></span>";
    btn.querySelector("[data-fold-label]").textContent = "展开剩余 8 行";
    surface.appendChild(btn);
  }
  block.appendChild(surface);
  return { block, surface, body, pre, code };
}

function flushRAF() {
  while (rafQueue.length) {
    const fn = rafQueue.shift();
    fn();
  }
}

// A. Short block (<= 280px) stays untouched
{
  const b = makeBlock({ scrollHeight: 280 });
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.hasAttribute("data-foldable"), false, "280px block at threshold does not fold");
  assert.equal(b.block.classList.contains("is-height-fold"), false);
  assert.equal(b.block.querySelector("[data-code-fold]"), null);
}

// B. Soft-wrapped tall block (> 280px, <= 18 raw lines) auto-folds, toggles, persists, and cleans up on resize wider
{
  const b = makeBlock({ key: "k-soft", scrollHeight: 620, clientWidth: 350 });
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.getAttribute("data-foldable"), "1");
  assert.equal(b.block.getAttribute("data-height-fold"), "1");
  assert.equal(b.block.classList.contains("is-height-fold"), true);
  assert.equal(b.block.classList.contains("is-collapsed"), true);
  const btn = b.block.querySelector("[data-code-fold]");
  assert.ok(btn, "dynamic fold button injected");
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.equal(btn.querySelector("[data-fold-label]").textContent, "展开全部");

  // Expand
  T.setCodeBlockExpanded(b.block, true, true);
  assert.equal(b.block.classList.contains("is-collapsed"), false);
  assert.equal(btn.getAttribute("aria-expanded"), "true");
  assert.equal(btn.querySelector("[data-fold-label]").textContent, "收起代码");
  assert.equal(ctx.richUiState.get("k-soft"), true);

  // Collapse again
  T.setCodeBlockExpanded(b.block, false, true);
  assert.equal(b.block.classList.contains("is-collapsed"), true);
  assert.equal(btn.getAttribute("aria-expanded"), "false");
  assert.equal(btn.querySelector("[data-fold-label]").textContent, "展开全部");
  assert.equal(ctx.richUiState.get("k-soft"), false);

  // Resize wider so natural scrollHeight drops <= 280px -> removes height fold & button
  b.body.scrollHeight = 200;
  b.body.clientWidth = 720;
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.classList.contains("is-height-fold"), false);
  assert.equal(b.block.classList.contains("is-collapsed"), false);
  assert.equal(b.block.hasAttribute("data-height-fold"), false);
  assert.equal(b.block.hasAttribute("data-foldable"), false);
  assert.equal(b.block.querySelector("[data-code-fold]"), null, "dynamic fold button removed when no longer tall");
}

// C. Line-folded block (>18 lines) whose head lines still wrap >280px caps height without duplicating button
{
  const b = makeBlock({ key: "k-line", scrollHeight: 540, clientWidth: 350, lineFolded: true });
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.classList.contains("is-height-fold"), true, "line-folded tall block gets .is-height-fold cap");
  assert.equal(b.block.hasAttribute("data-height-fold"), false, "keeps line-fold ownership");
  assert.equal(b.block.querySelectorAll("[data-code-fold]").length, 1, "does not duplicate fold button");
  assert.equal(b.block.querySelector("[data-fold-label]").textContent, "展开剩余 8 行", "preserves line-fold label");

  // Resize wider -> removes .is-height-fold while keeping line-fold intact
  b.body.scrollHeight = 240;
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.classList.contains("is-height-fold"), false);
  assert.equal(b.block.hasAttribute("data-foldable"), true, "line-fold attribute preserved");
  assert.equal(b.block.classList.contains("is-collapsed"), true, "line-fold collapsed state preserved");
  assert.equal(b.block.querySelectorAll("[data-code-fold]").length, 1);
}

// Reversing a disclosure starts where the previous animation was interrupted. An
// old completion cannot clear the new clip, and an offscreen fold restores synchronously.
{
  const { block, body } = makeBlock({ key: "rapid", lineFolded: true });
  let top = 40, running;
  const syncs = [];
  ctx.sessCardOf = () => ({});
  ctx.syncSessTurnCurSoon = () => syncs.push(body.classList.contains("is-folding"));
  block.closest = () => ({ getBoundingClientRect: () => ({ top: 0, bottom: 640 }) });
  body.getBoundingClientRect = () => {
    const height = running ? 350 : block.classList.contains("is-collapsed") ? 240 : 500;
    return { top, bottom: top + height, height };
  };
  body.animate = frames => running = { frames, cancel() { running = null; } };
  T.toggleCodeBlock(block);
  const first = running;
  T.toggleCodeBlock(block);
  first.oncancel();
  assert.deepEqual([...running.frames.height], ["350px", "240px"]);
  assert.ok(body.classList.contains("is-folding"));
  running.onfinish();
  assert.ok(!body.classList.contains("is-folding"));
  assert.deepEqual(syncs, [false], "only the settled fold refreshes the jump button, after removing the clip");
  running = null;
  top = -600;
  T.toggleCodeBlock(block);
  assert.equal(running, null);
  assert.equal(ctx.richUiState.get("rapid"), true);
}

// D. Streaming open-fence block is skipped
{
  const b = makeBlock({ scrollHeight: 900, openFence: true });
  T.hydrateCodeBlocks(b.block);
  T.syncCodeHeightFolds([b.block]);
  assert.equal(b.block.hasAttribute("data-foldable"), false, "open streaming fence never auto-folds");
  assert.equal(b.block.classList.contains("is-height-fold"), false);
}

// E. codeHeightRO deduplicates height-only updates (no RO storm)
{
  const host = makeEl("div");
  const b = makeBlock({ scrollHeight: 500, clientWidth: 350 });
  host.appendChild(b.block);
  T.hydrateCodeBlocks(host);
  const hro = T.getCodeHeightRO();
  assert.ok(hro && hro.observed.includes(b.body), "hydrateCodeBlocks observes body with codeHeightRO");

  // First layout notification at width 350 schedules 1 rAF
  hro.fire([{ target: b.body, contentRect: { width: 350, height: 500 } }]);
  assert.equal(rafQueue.length, 1, "initial width fires 1 rAF");
  flushRAF();
  assert.equal(b.block.classList.contains("is-height-fold"), true);

  // Height-only change at same width 350 is ignored
  hro.fire([{ target: b.body, contentRect: { width: 350, height: 240 } }]);
  assert.equal(rafQueue.length, 0, "same rounded width skips scheduling (0 RO storm)");

  // Real width change to 720 schedules 1 rAF and unfolds
  b.body.scrollHeight = 190;
  hro.fire([{ target: b.body, contentRect: { width: 720, height: 190 } }]);
  assert.equal(rafQueue.length, 1, "width change schedules 1 rAF");
  flushRAF();
  assert.equal(b.block.classList.contains("is-height-fold"), false);
}

console.log("ALL_CODEBLOCK_HEIGHT_FOLD_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("codeblock height fold JS test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
