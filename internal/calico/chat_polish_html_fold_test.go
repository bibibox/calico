package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestChatPolishHtmlCardNoGhostAndLongUserFold verifies both v0.4.0 main-chat polish items:
//  1. HTML card preview anti-ghosting: opaque stage/frame backdrop, stacking isolation,
//     skeleton z-index ordering & cleanup, zero nested enter opacity animation, CV:auto &
//     parking exemption, single-frame/async-race/dispose hygiene, viewport clamp, unpark
//     sync, and zero-reload SSE incremental patching.
//  2. Long user message default folding: calibrated line/char threshold, frameless bottom
//     fade mask + micro-toggle CSS across light/dark & desktop/mobile, scroll-anchor
//     preservation on expand/collapse (both top-visible and scrolled-past-top), and
//     in-place optimistic-to-persisted state migration.
func TestChatPolishHtmlCardNoGhostAndLongUserFold(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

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
  const rules = collectCssRules(stripCommentsAndKeyframes(src));

  // HTML card anti-ghosting CSS contracts
  const stageRule = rules.find((r) => r.sel === ".rv-html-stage");
  assert.ok(
    stageRule && /\bbackground:\s*var\(--bg\)/.test(stageRule.body) && /\bisolation:\s*isolate\b/.test(stageRule.body) && /\bcontain:\s*layout style paint\b/.test(stageRule.body),
    name + ": .rv-html-stage must use opaque var(--bg), isolation: isolate, and contain: layout style paint",
  );
  const skelRule = rules.find((r) => r.sel === ".rv-html-stage > .rv-html-skeleton" && /position:\s*absolute/.test(r.body));
  assert.ok(skelRule && /\bz-index:\s*1\b/.test(skelRule.body), name + ": .rv-html-skeleton must sit at z-index: 1 behind .rv-html-frame");
  const skelFadeRule = rules.find((r) => r.sel === ".rv-html-stage > .rv-html-skeleton.is-fading");
  assert.ok(skelFadeRule && /\bopacity:\s*0\b/.test(skelFadeRule.body) && /\bvisibility:\s*hidden\b/.test(skelFadeRule.body), name + ": fading skeleton hides cleanly");
  const frameRule = rules.find((r) => r.sel === ".rv-html-frame" && /display:\s*block/.test(r.body));
  assert.ok(
    frameRule && /\bposition:\s*relative\b/.test(frameRule.body) && /\bz-index:\s*2\b/.test(frameRule.body) && /\bbackground:\s*var\(--bg\)/.test(frameRule.body) && !/\btransform\s*:/.test(frameRule.body),
    name + ": .rv-html-frame must composite cleanly at z-index: 2 with var(--bg) and zero resting transform",
  );
  assert.ok(
    rules.some((r) => r.sel === ".rv-html-frame.is-loading" && /\bopacity:\s*0\b/.test(r.body) && /\bpointer-events:\s*none\b/.test(r.body)),
    name + ": loading iframe stays non-interactive and invisible",
  );
  assert.ok(
    rules.some((r) => r.sel === ".rv-html-frame.is-settled" && /\btransition:\s*none\b/.test(r.body)),
    name + ": settled iframe clears transition to avoid compositor churn",
  );
  assert.ok(
    rules.some((r) => r.sel === "#v-calico .say[data-enter^=\"calico\"] .msg.assistant > .rv-html-card" && /\banimation:\s*none\b/.test(r.body)),
    name + ": .rv-html-card skips nested parent cm-fade-in opacity compositing",
  );
  assert.ok(
    !/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(src),
    name + ": #super-thread rows must not use content-visibility: auto (prevents OOPIF .rv-html-card teardown and jump collapse)",
  );

  // Long user message fold CSS contracts
  const foldRule = rules.find((r) => r.sel === ".msg.user.is-user-fold");
  assert.ok(
    foldRule && /\bwhite-space:\s*normal\b/.test(foldRule.body) && /\bcontain:\s*layout style\b/.test(foldRule.body),
    name + ": .msg.user.is-user-fold must isolate layout/style and reset pre-wrap on shell",
  );
  const ufBodyRule = rules.find((r) => r.sel === ".uf-body");
  assert.ok(ufBodyRule && /\bwhite-space:\s*pre-wrap\b/.test(ufBodyRule.body), name + ": .uf-body preserves pre-wrap formatting");
  assert.ok(
    rules.some((r) => r.sel === ".msg.user.is-user-fold:not(.is-expanded) .uf-body" && /\bmax-height:\s*15\.2em\b/.test(r.body) && /\boverflow:\s*clip\b/.test(r.body)),
    name + ": desktop collapsed .uf-body clamps to 15.2em with overflow clip",
  );
  assert.ok(
    rules.some((r) => r.sel === ".msg.user.is-user-fold:not(.is-expanded) .uf-body" && /\bmax-height:\s*13\.6em\b/.test(r.body)),
    name + ": mobile collapsed .uf-body clamps to 13.6em",
  );
  const fadeMaskRule = rules.find((r) => r.sel === ".msg.user.is-user-fold .uf-body::after");
  assert.ok(
    fadeMaskRule && fadeMaskRule.body.includes("var(--user-bubble-bg, var(--human-bg))") && /\bpointer-events:\s*none\b/.test(fadeMaskRule.body),
    name + ": bottom fade mask adapts to light/dark user bubble tokens",
  );
  const toggleRule = rules.find((r) => r.sel === ".uf-toggle" && /display:\s*inline-flex/.test(r.body));
  assert.ok(
    toggleRule
      && /\bborder:\s*0\b/.test(toggleRule.body)
      && /\bbackground:\s*transparent\b/.test(toggleRule.body)
      && !/\bwidth:\s*100%\b/.test(toggleRule.body)
      && !/\bborder-top\s*:/.test(toggleRule.body),
    name + ": .uf-toggle must be compact, frameless, borderless, and transparent (no full-width bar or top divider)",
  );
  const toggleHoverRule = rules.find((r) => r.sel === ".uf-toggle:hover");
  assert.ok(
    toggleHoverRule && !/\bbackground(?:-color)?\s*:/.test(toggleHoverRule.body),
    name + ": .uf-toggle:hover keeps transparent background (zero grey hover bar on desktop)",
  );
  assert.ok(
    rules.some((r) => r.sel === ".uf-toggle" && /\bmin-block-size:\s*36px\b/.test(r.body)),
    name + ": touch/mobile .uf-toggle maintains >= 36px touch target",
  );
  assert.ok(
    !src.includes("is-calico-fold") && !src.includes(".cf-body") && !src.includes(".cf-toggle"),
    name + ": assistant auto-fold CSS completely removed",
  );
  for (const r of rules) {
    if (!/(?:is-user-fold|uf-body|uf-toggle)/.test(r.sel)) continue;
    assert.ok(!/transition:[^;]*max-height/i.test(r.body), name + ": user fold must not transition max-height: " + r.body);
    assert.ok(!/(?:translate3d|translateZ|matrix3d)\s*\(/i.test(r.body), name + ": user fold must not keep resting 3D transforms: " + r.body);
  }
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function disposeHtmlCard(") && src.includes("function syncHtmlCardsOnShow(") && src.includes("function patchHtmlCardInPlace("), name + ": HTML card lifecycle & SSE patch helpers synced");
  assert.ok(src.includes("function shouldFoldUserMessage(") && src.includes("function setUserMsgFoldExpanded(") && src.includes("function renderUserMsgBubbleHtml("), name + ": user message fold helpers synced");
  assert.ok(!src.includes("syncCalicoHistoryFolds") && !src.includes("is-calico-fold") && !src.includes("cf-toggle"), name + ": assistant auto-fold JS completely removed");
}

// Bilingual i18n keys
assert.ok(i18nSrc.includes('"calico.userMsgExpand": "展开全文"') && i18nSrc.includes('"calico.userMsgCollapse": "收起"'), "zh user fold i18n keys exist");
assert.ok(i18nSrc.includes('"calico.userMsgExpand": "Show more"') && i18nSrc.includes('"calico.userMsgCollapse": "Show less"'), "en user fold i18n keys exist");

// ─── 2. Runtime VM Harness (scalar-safe non-enumerable parentNode) ───
function makeClassList(owner) {
  const set = new Set();
  const sync = () => { owner._className = [...set].join(" "); };
  return {
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    setFromString: (s) => { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    toString: () => [...set].join(" "),
  };
}

let nowMs = 1000, seq = 1;
const rafs = [];
const timers = new Map();

function matchesSimple(el, sel) {
  const s = sel.trim();
  if (!s) return false;
  if (s.includes(",")) return s.split(",").some((p) => matchesSimple(el, p));
  if (s === "*") return true;
  let rest = s;
  const tagM = rest.match(/^([a-zA-Z0-9_-]+)/);
  if (tagM) {
    if (el.tagName !== tagM[1].toUpperCase()) return false;
    rest = rest.slice(tagM[0].length);
  }
  for (const im of rest.matchAll(/#([a-zA-Z0-9_-]+)/g)) {
    if (el.id !== im[1]) return false;
  }
  rest = rest.replace(/#[a-zA-Z0-9_-]+/g, "");
  const attrRe = /\[([^\]=]+)(?:="([^"]*)")?\]/g;
  let am;
  while ((am = attrRe.exec(rest)) !== null) {
    const k = am[1], v = am[2];
    if (!el.hasAttribute(k)) return false;
    if (v !== undefined && el.getAttribute(k) !== v) return false;
  }
  rest = rest.replace(attrRe, "");
  for (const cm of rest.matchAll(/\.([a-zA-Z0-9_-]+)/g)) {
    if (!el.classList.contains(cm[1])) return false;
  }
  return true;
}

function makeEl(tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    tagName: String(tag).toUpperCase(),
    localName: String(tag).toLowerCase(),
    nodeType: 1,
    id: "",
    hidden: false,
    _className: "",
    _html: "",
    textContent: "",
    children: [],
    dataset: {},
    style: {
      height: "", minHeight: "", colorScheme: "", transition: "", transform: "",
      setProperty(k, v) { this[k] = String(v); },
      getPropertyValue(k) { return this[k] || ""; },
      removeProperty(k) { delete this[k]; },
    },
    scrollTop: 0, scrollHeight: 2400, clientHeight: 700, offsetHeight: 220,
    _rect: { top: 0, bottom: 220, left: 0, right: 500, width: 500, height: 220 },
    get className() { return el._className; },
    set className(v) { el.classList.setFromString(v); },
    get innerHTML() { return el._html; },
    set innerHTML(v) { el._html = String(v || ""); el.children = []; },
    get outerHTML() { return "<" + el.localName + ' class="' + el._className + '">' + el._html + "</" + el.localName + ">"; },
    get firstChild() { return el.children[0] || null; },
    get firstElementChild() { return el.children[0] || null; },
    get lastElementChild() { return el.children[el.children.length - 1] || null; },
    get childElementCount() { return el.children.length; },
    get nextSibling() {
      const p = el.parentNode;
      if (!p || !p.children) return null;
      const idx = p.children.indexOf(el);
      return idx >= 0 && idx + 1 < p.children.length ? p.children[idx + 1] : null;
    },
    get nextElementSibling() { return el.nextSibling; },
    get isConnected() {
      let cur = el;
      while (cur) {
        if (cur === bodyEl || cur === headEl || cur === docEl) return true;
        cur = cur.parentNode;
      }
      return false;
    },
    setAttribute(k, v) {
      const sv = String(v);
      attrs.set(k, sv);
      if (k === "id") el.id = sv;
      if (k === "class") el.className = sv;
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        el.dataset[dk] = sv;
      }
    },
    getAttribute(k) {
      if (k === "id" && el.id) return el.id;
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        if (dk in el.dataset) return String(el.dataset[dk]);
      }
      return attrs.has(k) ? attrs.get(k) : null;
    },
    hasAttribute(k) { return el.getAttribute(k) !== null; },
    removeAttribute(k) {
      attrs.delete(k);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        delete el.dataset[dk];
      }
    },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
    prepend(...ns) { for (const n of ns.reverse()) if (n && typeof n === "object") el.insertBefore(n, el.firstChild); },
    focus() {}, blur() {}, scrollTo() {},
    appendChild(ch) {
      if (ch.nodeType === 11) {
        for (const k of [...ch.children]) el.appendChild(k);
        return ch;
      }
      if (ch.parentNode && ch.parentNode.removeChild) ch.parentNode.removeChild(ch);
      ch.parentNode = el;
      el.children.push(ch);
      return ch;
    },
    insertBefore(ch, ref) {
      if (!ref) return el.appendChild(ch);
      if (ch.nodeType === 11) {
        for (const k of [...ch.children]) el.insertBefore(k, ref);
        return ch;
      }
      if (ch.parentNode && ch.parentNode.removeChild) ch.parentNode.removeChild(ch);
      const idx = el.children.indexOf(ref);
      ch.parentNode = el;
      if (idx < 0) el.children.push(ch);
      else el.children.splice(idx, 0, ch);
      return ch;
    },
    removeChild(ch) {
      const idx = el.children.indexOf(ch);
      if (idx >= 0) { el.children.splice(idx, 1); ch.parentNode = null; }
      return ch;
    },
    replaceChild(n, o) {
      const idx = el.children.indexOf(o);
      if (idx < 0) return o;
      if (n.parentNode && n.parentNode.removeChild) n.parentNode.removeChild(n);
      n.parentNode = el;
      o.parentNode = null;
      el.children[idx] = n;
      return o;
    },
    remove() { if (el.parentNode && el.parentNode.removeChild) el.parentNode.removeChild(el); },
    contains(target) {
      let cur = target;
      while (cur) { if (cur === el) return true; cur = cur.parentNode; }
      return false;
    },
    closest(sel) {
      let cur = el;
      while (cur && cur.nodeType === 1) {
        if (matchesSimple(cur, sel)) return cur;
        cur = cur.parentNode;
      }
      return null;
    },
    querySelectorAll(sel) {
      const out = [];
      const parts = sel.trim().split(/\s+/);
      const leaf = parts[parts.length - 1];
      const walk = (n) => {
        for (const c of n.children || []) {
          if (matchesSimple(c, leaf)) out.push(c);
          walk(c);
        }
      };
      walk(el);
      return out;
    },
    querySelector(sel) { return el.querySelectorAll(sel)[0] || (!bootDone ? makeEl("div") : null); },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = listeners.get(type);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      for (const fn of [...(listeners.get(type) || [])]) fn({ target: el, preventDefault() {}, ...ev });
    },
    getBoundingClientRect() { return el._rectFn ? el._rectFn() : el._rect; },
  };
  Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  el.classList = makeClassList(el);
  return el;
}

const docEl = makeEl("html");
const headEl = makeEl("head");
const bodyEl = makeEl("body");
const byId = new Map();
function getById(id) {
  if (!byId.has(id)) {
    const e = makeEl("div");
    e.id = id;
    bodyEl.appendChild(e);
    byId.set(id, e);
  }
  return byId.get(id);
}

const docListeners = new Map();
let fetchResolver = null;
let bootDone = false;
const doc = {
  documentElement: docEl, head: headEl, body: bodyEl, hidden: false, visibilityState: "visible",
  hasFocus: () => true,
  createElement(tag) {
    const e = makeEl(tag);
    if (String(tag).toLowerCase() === "template") {
      e.content = makeEl("#fragment");
      e.content.nodeType = 11;
    }
    if (String(tag).toLowerCase() === "iframe") {
      const posted = [];
      let srcdocVal = "", writes = 0;
      e.contentWindow = { posted, postMessage(msg, target) { posted.push({ msg, target }); } };
      Object.defineProperty(e, "srcdoc", {
        get() { return srcdocVal; },
        set(v) { srcdocVal = String(v || ""); writes++; },
      });
      e._getSrcdocWrites = () => writes;
    }
    return e;
  },
  createDocumentFragment() {
    const f = makeEl("#fragment");
    f.nodeType = 11;
    return f;
  },
  getElementById: (id) => getById(id),
  querySelector: (s) => {
    if (s.startsWith("#")) return getById(s.slice(1));
    return bodyEl.querySelector(s) || (!bootDone ? makeEl("div") : null);
  },
  querySelectorAll: (s) => bodyEl.querySelectorAll(s),
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  removeEventListener() {},
  dispatch(type, ev) {
    for (const fn of [...(docListeners.get(type) || [])]) fn({ preventDefault() {}, ...ev });
  },
};

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  innerWidth: 1440, innerHeight: 900,
  navigator: { userAgent: "NodeTest", language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { const id = seq++; rafs.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
  setTimeout: (fn, ms = 0) => { const id = seq++; timers.set(id, { fn, due: nowMs + ms }); return id; },
  clearTimeout: (id) => timers.delete(id),
  setInterval: () => seq++, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: () => new Promise((resolve) => { fetchResolver = resolve; }),
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail");
const probe = "  globalThis.__P = { disposeHtmlCard, disposeHtmlCardsIn, buildSandboxedCardSrcdoc, syncHtmlCardsOnShow, setRichCardMode, patchHtmlCardInPlace, patchAssistantBlocksFrom, patchCalicoContentInPlace, estimateUserMsgLines, shouldFoldUserMessage, renderUserMsgBubbleHtml, setUserMsgFoldExpanded, expandedUserFoldKeys, promoteUserNodeInPlace, parseUserParts, setView: (v) => { view = v; } };\n  mountAppViewerIfRegistered();\n})();";
const viewerSrc = bundle.readWebAppViewerJS(rootDir,
  "  Object.assign(globalThis.__P, { mountHtmlCard, hasMountedHtmlCardIn, htmlCardFrames, handleRichCardMessage, onRichVisualViewportChange });\n");
vm.runInNewContext(viewerSrc, ctx, { filename: "web/app-viewer.js" });
vm.runInNewContext(appSrc.replace(marker, probe), ctx, { filename: "web/app.js" });
bootDone = true;
const P = ctx.__P;
P.setView("calico");

function flushRAFs() {
  let guard = 0;
  while (rafs.length && guard++ < 8) {
    const batch = rafs.splice(0);
    for (const r of batch) r.fn(nowMs);
  }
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

function makeHtmlCard(kind, hash, code = "<div>KPI 99.9%</div>", extra = {}) {
  const card = makeEl("section");
  card.className = "rv-card rv-html-card is-pending";
  card.setAttribute("data-rv-kind", kind);
  card.setAttribute("data-rv-hash", hash);
  card.setAttribute("data-rv-mode", "preview");
  if (extra.path) card.setAttribute("data-rv-path", extra.path);
  if (extra.title) card.setAttribute("data-rv-title", extra.title);
  if (extra.revealed) card.dataset.rvRevealed = "1";
  const stage = makeEl("div");
  stage.className = "rv-html-stage";
  stage.setAttribute("data-rv-stage", "");
  const sk = makeEl("div");
  sk.className = "rv-html-skeleton";
  stage.appendChild(sk);
  const pre = makeEl("pre");
  pre.className = "rv-source";
  pre.hidden = true;
  const codeEl = makeEl("code");
  codeEl.textContent = code;
  pre.appendChild(codeEl);
  card.appendChild(stage);
  card.appendChild(pre);
  return { card, stage, sk };
}

async function runTests() {
  // ── 2A. Single-frame mount, reveal settle, skeleton sweep, idempotent remount ──
  const { card, stage } = makeHtmlCard("html-code", "h-single-1", "<div>Card A</div>");
  bodyEl.appendChild(card);
  await P.mountHtmlCard(card);
  const frame1 = stage.querySelector("iframe");
  assert.ok(frame1, "iframe created");
  assert.equal(frame1._getSrcdocWrites(), 1, "srcdoc written once");
  const outputDoc = P.buildSandboxedCardSrcdoc("<p>Report</p>", { fit: true });
  function measurements(innerWidth, innerHeight, visibilityState = "visible", layout) {
    const srcdoc = layout ? outputDoc : frame1.srcdoc;
    const bridge = srcdoc.match(/<script>([\s\S]+?)<\/script>/)[1];
    const messages = [];
    const root = Object.assign(makeEl("html"), {
      clientWidth: innerWidth - (layout?.gutter || 0), offsetWidth: innerWidth, scrollWidth: 1200,
    });
    const children = (layout?.children || []).map(({ left = 0, offsetLeft = left, width = 1200, ...style }) => ({
      style, offsetLeft, offsetWidth: width, getBoundingClientRect: () => ({ left, width, right: left + width, bottom: 440 }),
    }));
    const win = {
      innerWidth, innerHeight, addEventListener() {}, setTimeout() {},
      requestAnimationFrame: (fn) => fn(),
      getComputedStyle: (el) => ({
        overflowX: (el === root ? layout.root : layout.body) || "visible",
        position: "static", transform: "none", translate: "none", visibility: "visible", ...el.style,
      }),
      document: {
        documentElement: root, body: { children, scrollHeight: 440, offsetWidth: layout?.bodyWidth || innerWidth },
        visibilityState, querySelector() {}, addEventListener() {},
      },
      parent: { postMessage: (m) => messages.push([m.type, m.height, m.width]) },
    };
    win.window = win;
    vm.runInNewContext(bridge, win);
    return messages;
  }
  assert.deepEqual(measurements(600, 240, "hidden"), []);
  assert.deepEqual(measurements(0, 240), []);
  assert.deepEqual(measurements(600, 0), []);
  assert.deepEqual(measurements(600, 240), [["calico:card-height", 440, 0]]);
  const pageWidth = (layout) => measurements(600, 240, "visible", layout)[0][2];
  assert.equal(pageWidth({}), 1200);
  assert.equal(pageWidth({ root: "hidden" }), 600);
  assert.equal(pageWidth({ body: "clip" }), 600);
  assert.equal(pageWidth({ body: "hidden", bodyWidth: 900 }), 900);
  assert.equal(pageWidth({ body: "hidden", children: [{ left: 8 }] }), 1208, "fit a fixed-width document inside a clipped body");
  assert.equal(pageWidth({ body: "hidden", children: [{ left: 40, width: 580 }] }), 620, "include left padding when the right edge overflows");
  assert.equal(pageWidth({ body: "hidden", children: [{ left: -300, transform: "matrix(1,0,0,1,0,20)" }] }), 1200, "centered canvas with a vertical transform");
  assert.equal(pageWidth({ root: "clip", gutter: 15, children: [{ width: 600 }] }), 600, "100vw fits even with a scrollbar");
  assert.equal(pageWidth({ root: "clip", children: [
    { position: "absolute" }, { position: "fixed" }, { left: 600 }, { left: 80, offsetLeft: 0, transform: "matrix(1,0,0,1,80,0)" },
  ] }), 600, "off-canvas menus and decoration do not shrink the page");
  assert.equal(P.hasMountedHtmlCardIn(bodyEl), true, "hasMountedHtmlCardIn detects live mounted card");
  assert.equal(P.hasMountedHtmlCardIn(makeEl("div")), false, "hasMountedHtmlCardIn returns false for unrelated rows");

  // Trigger iframe load -> arm -> reveal -> settle
  frame1.dispatch("load");
  flushRAFs();
  assert.equal(card.classList.contains("is-ready"), true, "card transitions to is-ready");
  assert.equal(frame1.classList.contains("is-loaded"), true, "iframe transitions to is-loaded");
  assert.equal(frame1.classList.contains("is-loading"), false, "iframe drops is-loading");
  advanceTimers(300);
  assert.equal(frame1.classList.contains("is-settled"), true, "iframe settles with transition:none");
  assert.equal(stage.querySelector(".rv-html-skeleton"), null, "skeleton completely removed after settle");
  assert.equal(stage.children.length, 1, "stage keeps strictly 1 iframe child");

  // Re-mounting same hash is a strict no-op
  await P.mountHtmlCard(card);
  assert.equal(stage.querySelector("iframe") === frame1, true, "same iframe reused");
  assert.equal(frame1._getSrcdocWrites(), 1, "srcdoc not rewritten on idempotent mount");

  // ── 2B. Hidden / source-mode / parked height guard & viewport clamp ──
  const [[fid1, rec1]] = [...P.htmlCardFrames.entries()];
  P.handleRichCardMessage({ source: frame1.contentWindow, origin: "null", data: { type: "calico:card-height", id: fid1, token: rec1.token, height: 440 } });
  assert.equal(stage.style.height, "442px", "visible height message applied");

  // Switch to source mode -> height message must be ignored
  P.setRichCardMode(card, "source");
  P.handleRichCardMessage({ source: frame1.contentWindow, origin: "null", data: { type: "calico:card-height", id: fid1, token: rec1.token, height: 120 } });
  assert.equal(stage.style.height, "442px", "source-mode height message ignored");

  // Switch back to preview -> re-syncs theme without recreating iframe
  const sentBefore = frame1.contentWindow.posted.length;
  P.setRichCardMode(card, "preview");
  assert.equal(frame1.contentWindow.posted.length > sentBefore, true, "preview return resyncs theme/measure");
  assert.equal(stage.querySelector("iframe") === frame1, true, "preview return keeps same iframe");

  // Desktop -> mobile viewport switch clamps 442px to 380px
  ctx.innerWidth = 390;
  P.onRichVisualViewportChange();
  assert.equal(stage.style.height, "380px", "viewport switch to mobile clamps oversized HTML stage height to 380px");
  ctx.innerWidth = 1440;

  // Unpark sync sweeps stale skeletons & resyncs theme without rebuilding iframe
  const rogueSk = makeEl("div");
  rogueSk.className = "rv-html-skeleton";
  stage.appendChild(rogueSk);
  P.syncHtmlCardsOnShow(bodyEl);
  assert.equal(stage.querySelector(".rv-html-skeleton"), null, "syncHtmlCardsOnShow sweeps stale skeleton");
  assert.equal(frame1._getSrcdocWrites(), 1, "syncHtmlCardsOnShow never rewrites srcdoc");

  // ── 2C. Already-revealed remount skips crossfade ghosting ──
  const { card: cardRev, stage: stageRev } = makeHtmlCard("html-code", "h-rev-1", "<div>Carried</div>", { revealed: true });
  bodyEl.appendChild(cardRev);
  await P.mountHtmlCard(cardRev);
  const frameRev = stageRev.querySelector("iframe");
  assert.equal(frameRev.classList.contains("is-settled"), true, "already-revealed card mounts directly in settled mode");
  frameRev.dispatch("load");
  assert.equal(stageRev.querySelector(".rv-html-skeleton"), null, "already-revealed card leaves zero skeleton overlay");
  P.disposeHtmlCard(cardRev);
  cardRev.remove();

  // ── 2D. Async html-file race: detach/dispose before fetch resolves leaves 0 leaked frames ──
  const { card: fileCard, stage: fileStage } = makeHtmlCard("html-file", "h-file-race", "", { path: "~/demo/report.html" });
  bodyEl.appendChild(fileCard);
  const pendingMount = P.mountHtmlCard(fileCard);
  assert.equal(fileCard.dataset.rvMounting, "h-file-race", "in-flight html-file sets rvMounting");
  P.disposeHtmlCard(fileCard);
  fileCard.remove();
  if (fetchResolver) {
    fetchResolver({ ok: true, headers: { get: () => "text/html" }, text: async () => "<html><body>Late</body></html>" });
    fetchResolver = null;
  }
  await pendingMount;
  assert.equal(fileStage.querySelector("iframe"), null, "aborted async html-file mount must not append iframe");
  assert.equal(fileCard.dataset.rvMounting, undefined, "aborted mount clears rvMounting");

  // ── 2E. SSE / Streaming patchAssistantBlocksFrom preserves live mounted .rv-html-card ──
  const assistantEl = makeEl("div");
  assistantEl.className = "msg assistant";
  const pBefore = makeEl("p"); pBefore.innerHTML = "Intro";
  assistantEl.appendChild(pBefore);
  assistantEl.appendChild(card); // live mounted card (NO _rawOuterHtml!)
  bodyEl.appendChild(assistantEl);

  const nextP = makeEl("p"); nextP.innerHTML = "Intro";
  const { card: freshCard } = makeHtmlCard("html-code", "h-single-1", "<div>Card A</div>");
  const nextTail = makeEl("p"); nextTail.innerHTML = "Trailing SSE chunk";
  P.patchAssistantBlocksFrom(assistantEl, 0, [nextP, freshCard, nextTail], [], false);
  assert.equal(assistantEl.children[1] === card, true, "patchAssistantBlocksFrom preserves live mounted .rv-html-card DOM node");
  assert.equal(card.querySelector("iframe") === frame1, true, "iframe survives SSE streaming block patch untouched");
  assert.equal(frame1._getSrcdocWrites(), 1, "SSE patch causes zero iframe srcdoc rewrites");
  assert.equal(assistantEl.children.length, 3, "trailing SSE block appended cleanly");

  // Disposing assistant subtree removes frame from htmlCardFrames cleanly
  P.disposeHtmlCardsIn(assistantEl);
  assert.equal(P.htmlCardFrames.size, 0, "disposeHtmlCardsIn cleans all frame records");
  assistantEl.remove();

  // ── 2F. Long user message default folding thresholds & markup ──
  assert.equal(P.shouldFoldUserMessage("hello world"), false, "short message never folds");
  assert.equal(P.shouldFoldUserMessage(Array.from({ length: 12 }, (_, i) => "line " + i).join("\n")), false, "12-line message stays open");
  const log16 = Array.from({ length: 16 }, (_, i) => "2026-12-04T10:00:" + String(i).padStart(2, "0") + " INFO worker step ok").join("\n");
  assert.equal(P.shouldFoldUserMessage(log16), true, "16-line log triggers default fold");
  assert.equal(P.shouldFoldUserMessage("中".repeat(540)), true, "540-char unwrapped CJK doc triggers default fold");
  assert.equal(P.shouldFoldUserMessage("x".repeat(920)), true, "920-char single-line ASCII blob triggers default fold");
  assert.equal(P.shouldFoldUserMessage("中".repeat(260)), false, "260-char normal CJK paragraph stays open");

  const shortParts = P.parseUserParts("短消息");
  const shortHtml = P.renderUserMsgBubbleHtml(shortParts, 'data-id="u1"', "u1");
  assert.ok(!shortHtml.includes("is-user-fold") && !shortHtml.includes("uf-toggle"), "short user message renders plain .msg.user");

  const longParts = P.parseUserParts(log16);
  const longHtml = P.renderUserMsgBubbleHtml(longParts, 'data-id="u2"', "u2");
  assert.ok(longHtml.includes('class="msg user is-user-fold"') && longHtml.includes('data-fold-key="u2"'), "long user message emits .is-user-fold");
  assert.ok(longHtml.includes('aria-expanded="false"') && longHtml.includes("展开全文") && longHtml.includes("收起"), "long user message defaults collapsed with expand/collapse micro-button");
  const ctrlM = longHtml.match(/aria-controls="([^"]+)"/);
  assert.ok(ctrlM && longHtml.includes('id="' + ctrlM[1] + '"'), "aria-controls matches .uf-body id");

  // ── 2G. Expand / collapse zero-jump scroll preservation (both top-visible & scrolled-past-top) ──
  const sc = makeEl("div");
  sc.className = "viewer chatbg";
  sc.clientHeight = 700;
  sc.scrollHeight = 4000;
  sc.scrollTop = 1000;
  sc._rect = { top: 0, bottom: 700, left: 0, right: 900, width: 900, height: 700 };

  const foldMsg = makeEl("div");
  foldMsg.className = "msg user is-user-fold";
  foldMsg.setAttribute("data-id", "local:1");
  foldMsg.setAttribute("data-fold-key", "local:1");
  const foldBody = makeEl("div");
  foldBody.className = "uf-body";
  const foldBtn = makeEl("button");
  foldBtn.className = "uf-toggle";
  foldBtn.setAttribute("data-user-fold", "");
  foldBtn.setAttribute("aria-expanded", "false");
  foldMsg.appendChild(foldBody);
  foldMsg.appendChild(foldBtn);
  sc.appendChild(foldMsg);
  bodyEl.appendChild(sc);

  // Model realistic layout: msg document top = 1240 (viewport top = 1240 - scrollTop = 240).
  // Simulate browser anchor drift (+120px shift when expanded) and verify zero net jump!
  let docMsgTop = 1240;
  let syntheticDrift = 0;
  foldMsg._rectFn = () => {
    const h = foldMsg.classList.contains("is-expanded") ? 1100 : 250;
    const top = docMsgTop - sc.scrollTop + syntheticDrift;
    return { top, bottom: top + h, left: 200, right: 800, width: 600, height: h };
  };
  foldBtn._rectFn = () => {
    const r = foldMsg.getBoundingClientRect();
    return { top: r.bottom - 30, bottom: r.bottom - 2, left: 200, right: 800, width: 600, height: 28 };
  };

  // Case 1: Expand while bubble top visible (top = 240) with synthetic +120px drift
  const topBeforeExpand = foldMsg.getBoundingClientRect().top;
  assert.equal(topBeforeExpand, 240);
  // Inject drift right after class toggle via classList hook? Even simpler: docMsgTop jumps on expanded!
  const origRectFn = foldMsg._rectFn;
  foldMsg._rectFn = () => {
    syntheticDrift = foldMsg.classList.contains("is-expanded") ? 120 : 0;
    return origRectFn();
  };
  P.setUserMsgFoldExpanded(foldMsg, true);
  assert.equal(foldMsg.classList.contains("is-expanded"), true, "expand toggles .is-expanded");
  assert.equal(foldBtn.getAttribute("aria-expanded"), "true", "expand syncs aria-expanded=true");
  assert.equal(foldMsg.getBoundingClientRect().top, topBeforeExpand, "expand holds bubble top at exact 240px (0px scroll jump)");
  assert.equal(P.expandedUserFoldKeys.has("local:1"), true, "expanded state persisted");

  // Case 2: Collapse while scrolled far down to bottom of tall expanded message (top = -520, btnTop = 550)
  syntheticDrift = 0;
  foldMsg._rectFn = origRectFn;
  sc.scrollTop = 1760; // top = 1240 - 1760 = -520, bottom = 580, btnTop = 550
  const btnTopBeforeCollapse = foldBtn.getBoundingClientRect().top;
  assert.equal(btnTopBeforeCollapse, 550);
  P.setUserMsgFoldExpanded(foldMsg, false);
  assert.equal(foldMsg.classList.contains("is-expanded"), false, "collapse clears .is-expanded");
  assert.equal(foldBtn.getAttribute("aria-expanded"), "false", "collapse syncs aria-expanded=false");
  assert.equal(foldBtn.getBoundingClientRect().top, btnTopBeforeCollapse, "collapsing tall message from bottom keeps toggle pinned at exact pre-click Y (0px jump)");
  assert.ok(foldMsg.getBoundingClientRect().top >= 16, "collapsed bubble top lands cleanly inside viewport");
  assert.equal(P.expandedUserFoldKeys.has("local:1"), false, "collapsed state removed from persistence set");

  // ── 2H. Optimistic send -> SSE promotion migrates fold state in-place ──
  P.setUserMsgFoldExpanded(foldMsg, true, { skipScrollAnchor: true, noAnim: true });
  const mineRow = makeEl("div");
  mineRow.className = "mine";
  mineRow.appendChild(foldMsg);
  P.promoteUserNodeInPlace(mineRow, {
    key: "e-99", entryId: "e-99", sig: "s2", msgSig: "m1", pinned: false, rootId: "", at: 0,
    renderFoot: () => "",
  });
  assert.equal(foldMsg.classList.contains("is-expanded"), true, "promotion keeps .is-expanded in place");
  assert.equal(foldMsg.dataset.foldKey, "e-99", "promotion migrates data-fold-key to persisted entry id");
  assert.equal(P.expandedUserFoldKeys.has("e-99") && !P.expandedUserFoldKeys.has("local:1"), true, "promotion migrates expandedUserFoldKeys entry");

  // Subsequent re-render preserves expanded state
  const rerenderHtml = P.renderUserMsgBubbleHtml(longParts, 'data-id="e-99"', "e-99");
  assert.ok(rerenderHtml.includes('class="msg user is-user-fold is-expanded"') && rerenderHtml.includes('aria-expanded="true"'), "re-render preserves persisted expanded state");

  console.log("OK: html-card anti-ghosting and long user message fold verified");
}

runTests().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("chat polish html-card & user-fold test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: html-card anti-ghosting and long user message fold verified") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
