package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRichVisualRevealAndMainEarlierAnimContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(root);
const cssSrc = bundle.readWebAppCSS(root);
const viewerSrc = bundle.readWebAppViewerJS(root,
  "  Object.assign(globalThis.__anim, { mountHtmlCard, handleRichCardMessage, htmlCardFrames, applyMermaidSvg, applySanitizedSvg, onRichVisualThemeChange, renderMermaidCard, mermaidSvgCache, svgSanitizedCache });\n");

// ─── 1. Static CSS contracts ───
{
  const label = "web/app.css", css = cssSrc;
  // Monochrome paper / dark graphite skeleton breathe + pure-GPU sweep
  assert.ok(
    css.includes("@keyframes rv-skel-sweep") &&
      css.includes("transform: translate3d(-100%, 0, 0)") &&
      css.includes("transform: translate3d(100%, 0, 0)") &&
      css.includes("@keyframes rv-skel-breathe") &&
      css.includes("@keyframes rv-media-reveal"),
    label + " must define pure-GPU rv-skel-sweep, rv-skel-breathe, and rv-media-reveal keyframes"
  );
  // Ensure none of the new keyframes animate layout-reflow properties
  for (const kf of ["rv-skel-sweep", "rv-skel-breathe", "rv-media-reveal"]) {
    const m = css.match(new RegExp("@keyframes\\s+" + kf + "\\s*\\{([\\s\\S]*?)\\n\\}"));
    assert.ok(m, label + " missing @keyframes " + kf);
    assert.ok(!/\b(width|height|top|left|right|bottom|margin|padding|background-position)\s*:/i.test(m[1]),
      label + " @keyframes " + kf + " must stay 100% GPU (transform/opacity only)");
  }
  assert.ok(
    css.includes(".rv-html-stage > .rv-html-skeleton") &&
      css.includes(".rv-html-stage > .rv-html-skeleton.is-fading") &&
      css.includes("--rv-skel-bg: #151518;") &&
      css.includes("--rv-skel-sheen: rgba(255, 255, 255, .048);"),
    label + " must style overlay .rv-html-skeleton with light paper & dark Linear graphite tokens"
  );
  assert.ok(
    css.includes(".rv-html-frame.is-loading") &&
      css.includes("transition: opacity 220ms var(--ease-out-expo);") &&
      !css.includes("transform: translateY(6px);"),
    label + " must reveal .rv-html-frame via pure opacity fade over 220ms ease-out-expo without translateY"
  );
  assert.ok(
    css.includes(".rv-card.is-rv-pre-reveal > .rv-mermaid-stage > svg") &&
      css.includes(".rv-card.is-rv-revealing > .rv-mermaid-stage > svg") &&
      css.includes(".rv-card.is-rv-revealing > .rv-svg-stage > svg"),
    label + " must animate Mermaid & SVG first-time reveal without overriding stage scroll-timeline"
  );
  assert.ok(
    css.includes(".md-gallery .gal-tile:has(img:not([src])):not(.broken)::after") &&
      css.includes(".file-gallery .gal-tile:has(img.is-img-loading):not(.broken)::after"),
    label + " must add subtle GPU sweep to loading image gallery tiles"
  );
  assert.ok(
    css.includes("#super-thread > .earlier-row .earlier-dot::after") &&
      css.includes("#super-thread > .earlier-row.is-loading .earlier-dot::after") &&
      css.includes("animation: spin .85s linear infinite;") &&
      css.includes("#super-thread > .is-earlier-entering"),
    label + " must render crisp micro-ring spinner and earlier-entering fade for main chat #super-thread"
  );
  assert.ok(
    css.includes("html.is-bg .rv-html-skeleton::after") &&
      css.includes("html.is-bg .rv-mermaid-skeleton::after") &&
      css.includes("html.is-bg #super-thread > .earlier-row .earlier-dot::after"),
    label + " must pause ambient skeleton & spinner animations when tab is hidden"
  );
  assert.ok(
    css.includes(".rv-html-frame, .rv-html-stage > .rv-html-skeleton { transition: none !important; }") &&
      css.includes(".rv-card.is-rv-revealing > .rv-svg-stage > svg { animation: none !important; }"),
    label + " must disable reveal transitions & animations under prefers-reduced-motion: reduce"
  );
}
{
  for (const helper of ["scheduleRichReveal", "fadeOutAndRemoveEl", "armRichDiagramReveal"]) {
    assert.ok(viewerSrc.includes("function " + helper + "("), "viewer must contain " + helper);
    assert.ok(!appSrc.includes("function " + helper + "("), "initial bundle must omit " + helper);
  }
  assert.ok(appSrc.includes("function showOlderRowIfAtTop("), "main earlier-load helper stays in app.js");
}

// ─── 2. Runtime Harness (real controllable IO + timers + rAF + reduced-motion toggle) ───
let reducedMotion = false;
let darkMatches = false;
let timerSeq = 0;
const timers = new Map();
let rafSeq = 0;
const rafs = new Map();
const ioInstances = [];
let bootFinished = false;

function flushRAF(limit = 10) {
  let n = 0;
  while (rafs.size && n++ < limit) {
    const batch = [...rafs.entries()];
    rafs.clear();
    for (const [, fn] of batch) fn(16);
  }
}
function flushTimers(maxMs = 10000) {
  let guard = 0;
  while (guard++ < 40) {
    const due = [...timers.entries()].filter(([, t]) => t.ms <= maxMs);
    if (!due.length) break;
    for (const [id, t] of due) {
      timers.delete(id);
      t.fn();
    }
  }
}

class MockIO {
  constructor(cb, opts = {}) {
    this.cb = cb;
    this.opts = opts;
    this.targets = new Set();
    ioInstances.push(this);
  }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
  emit(el, isIntersecting) {
    if (!this.targets.has(el)) return;
    this.cb([{ target: el, isIntersecting }], this);
  }
}

function matchesAtom(el, atom) {
  let s = atom;
  const tagM = s.match(/^([a-z][a-z0-9-]*)/i);
  if (tagM) {
    if (el.tagName.toUpperCase() !== tagM[1].toUpperCase() && el.localName !== tagM[1].toLowerCase()) return false;
    s = s.slice(tagM[1].length);
  }
  for (const m of s.matchAll(/#([a-zA-Z0-9_-]+)/g)) {
    if (el.id !== m[1]) return false;
  }
  for (const m of s.matchAll(/\.([a-zA-Z0-9_-]+)/g)) {
    if (!el.classList.contains(m[1])) return false;
  }
  for (const m of s.matchAll(/\[([^=\]]+)(?:="([^"]*)")?\]/g)) {
    const k = m[1], want = m[2];
    const dk = k.startsWith("data-") ? k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()) : "";
    const has = el.hasAttribute(k) || (dk && el.dataset[dk] !== undefined);
    if (!has) return false;
    if (want !== undefined) {
      const got = el.getAttribute(k) ?? (dk ? el.dataset[dk] : null);
      if (String(got) !== want) return false;
    }
  }
  return true;
}
function matchesSimple(el, selectorList) {
  if (!el || el.nodeType !== 1 || !selectorList) return false;
  for (const rawSel of String(selectorList).split(",")) {
    const sel = rawSel.trim().replace(/^:scope\s*>\s*/, "");
    if (!sel) continue;
    const parts = sel.split(/\s+/);
    if (!matchesAtom(el, parts[parts.length - 1])) continue;
    if (parts.length === 1) return true;
    let p = el.parentElement;
    let ok = true;
    for (let k = parts.length - 2; k >= 0; k--) {
      while (p && !matchesAtom(p, parts[k])) p = p.parentElement;
      if (!p) { ok = false; break; }
      p = p.parentElement;
    }
    if (ok) return true;
  }
  return false;
}

function makeEl(tag = "div") {
  const attrs = new Map();
  const listeners = new Map();
  const classSet = new Set();
  const el = {
    tagName: String(tag).toUpperCase(),
    localName: String(tag).toLowerCase(),
    nodeType: 1,
    hidden: false,
    _html: "",
    _text: "",
    _connected: true,
    children: [],
    parentNode: null,
    parentElement: null,
    dataset: {},
    style: {
      _props: new Map(),
      setProperty(k, v) { this._props.set(k, String(v)); },
      getPropertyValue(k) { return this._props.get(k) || ""; },
      removeProperty(k) { this._props.delete(k); },
      height: "", minHeight: "", maxWidth: "", transform: "", colorScheme: "", cssText: "",
    },
    get className() { return [...classSet].join(" "); },
    set className(v) {
      classSet.clear();
      for (const c of String(v || "").trim().split(/\s+/).filter(Boolean)) classSet.add(c);
    },
    classList: {
      add(...cs) { for (const c of cs) if (c) classSet.add(c); },
      remove(...cs) { for (const c of cs) classSet.delete(c); },
      toggle(c, force) {
        const on = force === undefined ? !classSet.has(c) : !!force;
        if (on) classSet.add(c); else classSet.delete(c);
        return on;
      },
      contains(c) { return classSet.has(c); },
    },
    get isConnected() {
      let cur = this;
      while (cur) {
        if (!cur._connected) return false;
        if (cur === bodyEl || cur === docEl) return true;
        cur = cur.parentNode;
      }
      return this._connected;
    },
    get childNodes() { return this.children; },
    get childElementCount() { return this.children.length; },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    get lastElementChild() { return this.children[this.children.length - 1] || null; },
    get nextSibling() {
      const p = this.parentNode;
      if (!p) return null;
      const i = p.children.indexOf(this);
      return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
    },
    get nextElementSibling() { return this.nextSibling; },
    setAttribute(k, v) {
      const val = String(v);
      attrs.set(k, val);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        this.dataset[dk] = val;
      }
      if (k === "class") this.className = val;
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) {
      attrs.delete(k);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
        delete this.dataset[dk];
      }
    },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    removeEventListener(ev, fn) {
      const arr = listeners.get(ev);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatch(ev, payload = {}) {
      const arr = [...(listeners.get(ev) || [])];
      for (const fn of arr) fn({ type: ev, target: this, ...payload });
    },
    appendChild(child) {
      if (child.tagName === "#FRAGMENT") {
        for (const c of [...child.children]) this.appendChild(c);
        child.children.length = 0;
        return child;
      }
      if (child.parentNode && child.parentNode !== this) child.parentNode.removeChild(child);
      child.parentNode = this;
      child.parentElement = this;
      child._connected = true;
      this.children.push(child);
      return child;
    },
    replaceChildren(...nodes) {
      for (const c of [...this.children]) this.removeChild(c);
      for (const n of nodes) if (n && typeof n === "object") this.appendChild(n);
    },
    insertBefore(child, ref) {
      if (!ref) return this.appendChild(child);
      if (child.parentNode) child.parentNode.removeChild(child);
      const idx = this.children.indexOf(ref);
      child.parentNode = this;
      child.parentElement = this;
      child._connected = true;
      if (idx < 0) this.children.push(child);
      else this.children.splice(idx, 0, child);
      return child;
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) this.children.splice(idx, 1);
      child.parentNode = null;
      child.parentElement = null;
      child._connected = false;
      return child;
    },
    remove() { if (this.parentNode) this.parentNode.removeChild(this); else this._connected = false; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") this.appendChild(n); },
    after() {},
    focus() {},
    blur() {},
    scrollIntoView() {},
    options: [],
    selectedOptions: [],
    cloneNode(deep = false) {
      const cp = makeEl(this.localName || this.tagName);
      for (const [k, v] of attrs.entries()) cp.setAttribute(k, v);
      cp._text = this._text;
      cp._html = this._html;
      if (deep) for (const c of this.children) cp.appendChild(c.cloneNode(true));
      return cp;
    },
    closest(sel) {
      let cur = this;
      while (cur) {
        if (matchesSimple(cur, sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
    contains(other) {
      let cur = other;
      while (cur) { if (cur === this) return true; cur = cur.parentNode; }
      return false;
    },
    querySelector(sel) { return this.querySelectorAll(sel)[0] || (!bootFinished ? makeEl("div") : null); },
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        for (const c of n.children || []) {
          if (matchesSimple(c, sel)) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    },
    getElementsByTagName(name) {
      const low = String(name || "").toLowerCase();
      const out = [];
      const walk = (n) => {
        for (const c of n.children || []) {
          if (low === "*" || c.localName === low) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    },
    getElementsByTagNameNS(_ns, name) { return this.getElementsByTagName(name); },
    getBoundingClientRect: () => ({ top: 0, bottom: 240, left: 0, right: 600, width: 600, height: 240 }),
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v || ""); this.children = []; },
    get textContent() { return this._text; },
    set textContent(v) { this._text = String(v || ""); },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getById = (id) => {
  if (!byId.has(id)) byId.set(id, makeEl("div"));
  return byId.get(id);
};
const docEl = makeEl("html");
const headEl = makeEl("head");
const bodyEl = makeEl("body");
const doc = {
  documentElement: docEl,
  head: headEl,
  body: bodyEl,
  hidden: false,
  createElement(t) {
    const e = makeEl(t);
    if (String(t).toLowerCase() === "iframe") {
      let srcdocVal = "";
      let writes = 0;
      const posted = [];
      e.contentWindow = { posted, postMessage(msg, target) { posted.push({ msg, target }); } };
      Object.defineProperty(e, "srcdoc", {
        get() { return srcdocVal; },
        set(v) { srcdocVal = String(v || ""); writes++; },
      });
      e._srcdocWrites = () => writes;
    }
    return e;
  },
  importNode: (n, d) => n.cloneNode(!!d),
  createDocumentFragment: () => makeEl("#FRAGMENT"),
  getElementById: (id) => getById(id),
  querySelector: (sel) => sel.startsWith("#") ? getById(sel.slice(1)) : (bodyEl.querySelector(sel) || (!bootFinished ? makeEl("div") : null)),
  querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
  addEventListener() {},
  hasFocus: () => true,
};

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  window: null,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1", href: "http://127.0.0.1/#/calico" },
  history: { state: {}, replaceState() {}, back() {} },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    get matches() {
      if (q.includes("prefers-reduced-motion: reduce")) return reducedMotion;
      if (q.includes("prefers-reduced-motion: no-preference")) return !reducedMotion;
      if (q.includes("prefers-color-scheme: dark")) return darkMatches;
      return false;
    },
    addEventListener() {},
  }),
  IntersectionObserver: MockIO,
  MutationObserver: class { observe() {} },
  ResizeObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  Blob,
  performance: { now: () => 1000 },
  requestAnimationFrame: (fn) => { const id = ++rafSeq; rafs.set(id, fn); return id; },
  cancelAnimationFrame: (id) => { rafs.delete(id); },
  setTimeout: (fn, ms) => { const id = ++timerSeq; timers.set(id, { fn, ms: ms || 0 }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 0,
  clearInterval() {},
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  Event,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: () => Promise.reject(new Error("no network")),
  innerWidth: 1440,
  innerHeight: 900,
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__anim = { observeRichVisuals, carryRichVisualState, renderSuper, loadOlder, showOlderRowIfAtTop, setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, getOlderShowRow: () => olderShowRow };\n  mountAppViewerIfRegistered();\n})();"
);
vm.runInNewContext(viewerSrc, ctx, { filename: "web/app-viewer.js" });
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
bootFinished = true;
const A = ctx.__anim;

function makeHtmlCard(hash, htmlBody = "<div>Metric 99.8%</div>") {
  const viewer = makeEl("div");
  viewer.className = "viewer";
  const card = makeEl("section");
  card.className = "rv-card rv-html-card is-pending";
  card.setAttribute("data-rv-kind", "html-code");
  card.setAttribute("data-rv-hash", hash);
  card.setAttribute("data-rv-title", "Demo");
  const stage = makeEl("div");
  stage.className = "rv-html-stage";
  stage.setAttribute("data-rv-stage", "");
  const skel = makeEl("div");
  skel.className = "rv-html-skeleton";
  const span = makeEl("span");
  span.textContent = "渲染卡片中…";
  skel.appendChild(span);
  stage.appendChild(skel);
  const pre = makeEl("pre");
  pre.className = "rv-source";
  pre.hidden = true;
  const code = makeEl("code");
  code.textContent = htmlBody;
  pre.appendChild(code);
  card.appendChild(stage);
  card.appendChild(pre);
  viewer.appendChild(card);
  bodyEl.appendChild(viewer);
  return { viewer, card, stage, skel };
}

(async () => {
  // ─── Test A: HTML card keeps skeleton during load, defers reveal until viewport entry, crossfades smoothly, & removes skeleton ───
  const { viewer, card, stage, skel } = makeHtmlCard("anim-html-1");
  A.observeRichVisuals(viewer);
  const prefetchIO = ioInstances[0];
  assert.ok(prefetchIO && prefetchIO.targets.has(card), "card registered on prefetch IO");

  // Prefetch IO fires at 360px offscreen -> mounts iframe.is-loading while KEEPING .rv-html-skeleton!
  prefetchIO.emit(card, true);
  await Promise.resolve();
  const iframe = stage.querySelector("iframe");
  assert.ok(iframe, "iframe mounted on prefetch IO");
  assert.equal(iframe.classList.contains("is-loading"), true, "iframe starts .is-loading (opacity:0 pure fade)");
  assert.equal(iframe.classList.contains("is-loaded"), false, "iframe not .is-loaded before load event");
  assert.equal(stage.querySelector(".rv-html-skeleton"), skel, "skeleton stays mounted while iframe loads (zero blank hole)");
  assert.equal(card.dataset.rvMountedHash, "anim-html-1", "rvMountedHash stamped immediately for liveAnchorKey reuse");
  assert.equal(card.classList.contains("is-pending"), true, "card remains .is-pending until revealed");

  // Even if iframe load fires BEFORE Frame 1 paints, rAF arming guarantees start state paints first!
  iframe.dispatch("load");
  assert.equal(iframe.classList.contains("is-loading"), true, "load before first rAF waits for paint frame so transition never skips");
  flushRAF();

  // After rAF, card is registered on reveal IO (rootMargin: 0px) — still waiting offscreen until it enters viewport!
  const revealIO = ioInstances.find((io) => io !== prefetchIO && io.targets.has(card));
  assert.ok(revealIO, "ready iframe defers reveal via 0px reveal IO until card enters viewport");
  assert.equal(iframe.classList.contains("is-loading"), true, "offscreen loaded iframe holds pre-reveal state until visible");

  // User scrolls card into viewport -> reveal IO fires -> iframe fades in & skeleton fades out!
  revealIO.emit(card, true);
  assert.equal(iframe.classList.contains("is-loading"), false, "iframe clears .is-loading on viewport reveal");
  assert.equal(iframe.classList.contains("is-loaded"), true, "iframe gains .is-loaded on viewport reveal");
  assert.equal(card.classList.contains("is-ready"), true, "card transitions to .is-ready on reveal");
  assert.equal(card.classList.contains("is-pending"), false, "card clears .is-pending on reveal");
  assert.equal(card.dataset.rvRevealed, "1", "card stamped rvRevealed=1 so animation never replays");
  assert.equal(skel.classList.contains("is-fading"), true, "skeleton starts fade-out transition");
  assert.equal(stage.querySelector(".rv-html-skeleton"), skel, "skeleton remains during fade-out");

  // Skeleton transitionend removes skeleton cleanly
  skel.dispatch("transitionend", { target: skel });
  assert.equal(stage.querySelector(".rv-html-skeleton"), null, "skeleton removed after fade-out transitionend");

  // Theme change NEVER recreates iframe or replays .is-loading
  docEl.dataset.theme = "dark";
  A.onRichVisualThemeChange();
  assert.equal(stage.querySelector("iframe"), iframe, "theme switch keeps same iframe");
  assert.equal(iframe.classList.contains("is-loading"), false, "theme switch never replays .is-loading");
  assert.equal(iframe._srcdocWrites(), 1, "theme switch never rewrites srcdoc");
  docEl.dataset.theme = "light";
  A.onRichVisualThemeChange();

  // ─── Test B: Slow external subresource -> calico:card-height grace timer reveals iframe cleanly ───
  const slow = makeHtmlCard("anim-html-slow");
  A.observeRichVisuals(slow.viewer);
  const slowPrefetchIO = ioInstances.find((io) => io.targets.has(slow.card));
  slowPrefetchIO.emit(slow.card, true);
  await Promise.resolve();
  flushRAF();
  const slowFrame = slow.stage.querySelector("iframe");
  assert.equal(slowFrame.classList.contains("is-loading"), true);
  const [[slowId, slowRec]] = [...A.htmlCardFrames.entries()].filter(([, r]) => r.card === slow.card);
  A.handleRichCardMessage({
    source: slowFrame.contentWindow,
    origin: "null",
    data: { type: "calico:card-height", id: slowId, token: slowRec.token, height: 280 },
  });
  flushTimers(300);
  const slowRevealIO = ioInstances.find((io) => io !== slowPrefetchIO && io.targets.has(slow.card));
  if (slowRevealIO) slowRevealIO.emit(slow.card, true);
  assert.equal(slowFrame.classList.contains("is-loaded"), true, "calico:card-height grace timer reveals iframe even if load stalls");
  flushTimers(300);
  assert.equal(slow.stage.querySelector(".rv-html-skeleton"), null, "failsafe timer removes fading skeleton");

  // ─── Test C: prefers-reduced-motion: reduce reveals immediately with zero skeleton fade delay ───
  reducedMotion = true;
  const rm = makeHtmlCard("anim-html-rm");
  A.observeRichVisuals(rm.viewer);
  const rmPrefetchIO = ioInstances.find((io) => io.targets.has(rm.card));
  rmPrefetchIO.emit(rm.card, true);
  await Promise.resolve();
  const rmFrame = rm.stage.querySelector("iframe");
  rmFrame.dispatch("load");
  assert.equal(rmFrame.classList.contains("is-loaded"), true, "reduced-motion reveals immediately on load");
  assert.equal(rm.stage.querySelector(".rv-html-skeleton"), null, "reduced-motion removes skeleton immediately without fade wait");
  reducedMotion = false;

  // ─── Test D: Mermaid & SVG first-time reveal vs zero replay on carryRichVisualState / theme change ───
  const mmdViewer = makeEl("div"); mmdViewer.className = "viewer";
  const mmdCard = makeEl("div");
  mmdCard.className = "rv-card rv-mermaid is-pending";
  mmdCard.setAttribute("data-rv-kind", "mermaid");
  mmdCard.setAttribute("data-rv-hash", "mmd-anim-1");
  const mmdStage = makeEl("div"); mmdStage.className = "rv-stage rv-mermaid-stage";
  mmdCard.appendChild(mmdStage);
  mmdViewer.appendChild(mmdCard);
  bodyEl.appendChild(mmdViewer);

  A.applyMermaidSvg(mmdCard, '<svg viewBox="0 0 120 40"></svg>', "light", "mmd-anim-1", "d");
  assert.equal(mmdCard.classList.contains("is-rv-pre-reveal"), true, "Mermaid waits for viewport reveal when IO active");
  const mmdRevIO = ioInstances.find((io) => io.targets.has(mmdCard));
  assert.ok(mmdRevIO, "Mermaid registered on reveal IO");
  mmdRevIO.emit(mmdCard, true);
  assert.equal(mmdCard.classList.contains("is-rv-pre-reveal"), false);
  assert.equal(mmdCard.classList.contains("is-rv-revealing"), true, "Mermaid plays pure-GPU reveal animation once");
  flushTimers(350);
  assert.equal(mmdCard.classList.contains("is-rv-revealing"), false, "Mermaid clears .is-rv-revealing after animation");
  assert.equal(mmdCard.dataset.rvRevealed, "1");

  // Carry state into a fresh DOM card (SSE / in-place message patch) -> ZERO replay!
  A.mermaidSvgCache.set("light:d:mmd-anim-1", '<svg viewBox="0 0 120 40"></svg>');
  const freshWrap = makeEl("div");
  const freshMmd = makeEl("div");
  freshMmd.className = "rv-card rv-mermaid is-pending";
  freshMmd.setAttribute("data-rv-kind", "mermaid");
  freshMmd.setAttribute("data-rv-hash", "mmd-anim-1");
  const freshStage = makeEl("div"); freshStage.className = "rv-stage rv-mermaid-stage";
  freshMmd.appendChild(freshStage);
  freshWrap.appendChild(freshMmd);
  bodyEl.appendChild(freshWrap);

  A.carryRichVisualState(mmdViewer, freshWrap);
  assert.equal(freshMmd.classList.contains("is-ready"), true, "carried Mermaid immediately ready");
  assert.equal(freshMmd.classList.contains("is-rv-pre-reveal"), false, "carried Mermaid must NEVER re-hide");
  assert.equal(freshMmd.classList.contains("is-rv-revealing"), false, "carried Mermaid must NEVER replay reveal anim");
  assert.equal(freshMmd.dataset.rvRevealed, "1", "carried Mermaid inherits rvRevealed=1");

  // Theme switch on ready Mermaid -> cached dark SVG renders WITHOUT replaying reveal!
  A.mermaidSvgCache.set("dark:d:mmd-anim-1", '<svg viewBox="0 0 120 40" data-t="dark"></svg>');
  docEl.dataset.theme = "dark";
  A.onRichVisualThemeChange();
  assert.equal(freshMmd.classList.contains("is-rv-revealing"), false, "theme switch must NEVER replay Mermaid reveal anim");
  assert.equal(freshMmd.classList.contains("is-rv-pre-reveal"), false, "theme switch must NEVER hide ready Mermaid");

  // ─── Test E: SVG card first-time reveal vs carryRichVisualState non-replay ───
  const svgViewer = makeEl("div"); svgViewer.className = "viewer";
  const svgCard = makeEl("div");
  svgCard.className = "rv-card rv-svg is-pending";
  svgCard.setAttribute("data-rv-kind", "svg");
  svgCard.setAttribute("data-rv-hash", "svg-anim-1");
  const svgStage = makeEl("div"); svgStage.className = "rv-stage rv-svg-stage";
  svgCard.appendChild(svgStage);
  svgViewer.appendChild(svgCard);
  bodyEl.appendChild(svgViewer);
  const svgNode = makeEl("svg");
  svgNode.setAttribute("viewBox", "0 0 100 40");
  const svgEntry = { node: svgNode, lightCanvas: false, animated: false };
  A.svgSanitizedCache.set("svg-anim-1", svgEntry);

  A.applySanitizedSvg(svgCard, svgEntry, "svg-anim-1");
  assert.equal(svgCard.classList.contains("is-rv-pre-reveal"), true, "SVG waits for viewport reveal when IO active");
  const svgRevIO = ioInstances.find((io) => io.targets.has(svgCard));
  assert.ok(svgRevIO, "SVG registered on reveal IO");
  svgRevIO.emit(svgCard, true);
  assert.equal(svgCard.classList.contains("is-rv-revealing"), true, "SVG plays reveal animation once");
  // Child animationend must not prematurely clear .is-rv-revealing; own svg animationend does
  const mountedSvg = svgStage.querySelector("svg");
  mountedSvg.dispatch("animationend", { target: makeEl("rect") });
  assert.equal(svgCard.classList.contains("is-rv-revealing"), true, "bubbled child animationend ignored");
  mountedSvg.dispatch("animationend", { target: mountedSvg });
  assert.equal(svgCard.classList.contains("is-rv-revealing"), false, "own svg animationend clears .is-rv-revealing");

  const freshSvgWrap = makeEl("div");
  const freshSvg = makeEl("div");
  freshSvg.className = "rv-card rv-svg is-pending";
  freshSvg.setAttribute("data-rv-kind", "svg");
  freshSvg.setAttribute("data-rv-hash", "svg-anim-1");
  const freshSvgStage = makeEl("div"); freshSvgStage.className = "rv-stage rv-svg-stage";
  freshSvg.appendChild(freshSvgStage);
  freshSvgWrap.appendChild(freshSvg);
  bodyEl.appendChild(freshSvgWrap);
  A.carryRichVisualState(svgViewer, freshSvgWrap);
  assert.equal(freshSvg.classList.contains("is-ready"), true);
  assert.equal(freshSvg.classList.contains("is-rv-revealing"), false, "carried SVG never replays reveal");
  assert.equal(freshSvg.dataset.rvRevealed, "1");

  console.log("ALL_RICH_REVEAL_ANIM_TESTS_PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("rich reveal anim test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_RICH_REVEAL_ANIM_TESTS_PASSED") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
