package calico

import (
	"path/filepath"
	"testing"
)

func TestWebThinkingPhrasePacksAndCustomEditor(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const panelsSrc = require("./scripts/web-bundle.cjs").readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static i18n, CSS Contracts ───

// Load i18n dictionary cleanly and verify all 5 built-in packs (bilingual, unique, zero color emoji)
const i18nCtx = vm.createContext({
  window: null,
  navigator: { language: "zh-CN", languages: ["zh-CN"] },
  localStorage: { getItem: () => null, setItem() {} },
  document: { documentElement: { lang: "", dataset: {} }, querySelectorAll: () => [] },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  dispatchEvent() {},
});
i18nCtx.window = i18nCtx;
vm.runInContext(i18nSrc, i18nCtx, { filename: "web/i18n.js" });
const D = i18nCtx.CalicoI18n.D;

// Original calico.banner.wk.* stays strictly 40 keys (zero drift for existing users)
const zhOrigWk = Object.keys(D.zh).filter((k) => k.startsWith("calico.banner.wk."));
const enOrigWk = Object.keys(D.en).filter((k) => k.startsWith("calico.banner.wk."));
assert.equal(zhOrigWk.length, 40, "calico.banner.wk.* zh count must stay exactly 40");
assert.equal(enOrigWk.length, 40, "calico.banner.wk.* en count must stay exactly 40");

const EMOJI_RE = /\p{Extended_Pictographic}/u;
const PACK_SPECS = [
  { id: "calico", prefix: "calico.banner.wk.", count: 40 },
  { id: "minimal", prefix: "calico.banner.wkPack.minimal.", count: 16 },
  { id: "neko", prefix: "calico.banner.wkPack.neko.", count: 24 },
  { id: "anime", prefix: "calico.banner.wkPack.anime.", count: 24 },
  { id: "worker", prefix: "calico.banner.wkPack.worker.", count: 24 },
];
const PACK_PHRASES = { zh: {}, en: {} };
for (const spec of PACK_SPECS) {
  for (const lang of ["zh", "en"]) {
    const seen = new Set();
    for (let i = 0; i < spec.count; i++) {
      const key = spec.prefix + i;
      const val = D[lang][key];
      assert.equal(typeof val, "string", lang + " missing key " + key);
      assert.ok(val.trim() === val && val.length > 0, lang + " invalid whitespace for " + key);
      assert.ok(val.endsWith("…"), lang + " phrase must end with ellipsis: " + key + " => " + val);
      assert.ok(Array.from(val).length <= 48, lang + " phrase exceeds 48 runes: " + key);
      assert.equal(EMOJI_RE.test(val), false, lang + " phrase must not contain OS color emoji: " + key + " => " + val);
      assert.equal(seen.has(val), false, lang + " duplicate phrase in " + spec.id + ": " + val);
      seen.add(val);
    }
    PACK_PHRASES[lang][spec.id] = seen;
  }
}

// Default pack is the calico cat: retired Border Collie names must not come back.
const RETIRED_RE = /边牧|狗狗|羊群|Border (Calico|Collie)|herding|circling the flock/i;
for (const lang of ["zh", "en"]) {
  const uiKeys = ["prefs.phrases.calico", "prefs.phrases.calico.desc", "prefs.phrasesCustomPlaceholder", "prefs.phrasesCustomFallback"];
  for (const v of [...PACK_PHRASES[lang].calico, ...uiKeys.map((k) => D[lang][k])]) {
    assert.equal(RETIRED_RE.test(v), false, lang + " default pack keeps retired collie wording: " + v);
  }
}
assert.equal(D.zh["prefs.phrases.calico"], "三花本猫");
assert.equal(D.en["prefs.phrases.calico"], "Calico Cat");
assert.ok(D.zh["prefs.phrasesCustomFallback"].includes("三花默认词库"), "zh custom fallback must name the calico default pack");
assert.ok(D.en["prefs.phrasesCustomFallback"].includes("Calico Cat"), "en custom fallback must name the calico default pack");

const REQUIRED_UI_KEYS = [
  "prefs.phrases", "prefs.phrasesSub", "prefs.phrases.default",
  "prefs.phrases.calico", "prefs.phrases.calico.desc",
  "prefs.phrases.minimal", "prefs.phrases.minimal.desc",
  "prefs.phrases.neko", "prefs.phrases.neko.desc",
  "prefs.phrases.anime", "prefs.phrases.anime.desc",
  "prefs.phrases.worker", "prefs.phrases.worker.desc",
  "prefs.phrases.custom", "prefs.phrases.custom.desc",
  "prefs.phrasesPreviewAria", "prefs.phrasesPreviewPause", "prefs.phrasesPreviewPlay",
  "prefs.phrasesCustomLabel", "prefs.phrasesCustomPlaceholder", "prefs.phrasesCustomFill",
  "prefs.phrasesCustomCount", "prefs.phrasesCustomFallback",
  "prefs.phrasesCustomTrimNote", "prefs.phrasesCustomCapNote", "prefs.phrasesCustomExample",
];
for (const k of REQUIRED_UI_KEYS) {
  assert.equal(typeof D.zh[k], "string", "missing zh UI key " + k);
  assert.equal(typeof D.en[k], "string", "missing en UI key " + k);
  assert.equal(EMOJI_RE.test(D.zh[k]), false, "zh UI key must not contain OS emoji: " + k);
  assert.equal(EMOJI_RE.test(D.en[k]), false, "en UI key must not contain OS emoji: " + k);
}

// Static CSS checks (monochrome zero-shadow, container queries, discrete entry/exit, field-sizing, reduced motion)
function cssBlock(src, selector) {
  const escRe = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(escRe + "\\s*\\{([^}]*)\\}"));
  assert.equal(Boolean(m), true, "expected CSS block for " + selector);
  return m[1];
}
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(cssBlock(src, ".phrase-pick").includes("container: phrase-pick / inline-size;"), name + ": .phrase-pick container query");
  assert.ok(cssBlock(src, ".phrase-opt").includes("box-shadow: none;"), name + ": .phrase-opt zero box-shadow");
  assert.ok(cssBlock(src, ".phrase-opt.on").includes("box-shadow: none;"), name + ": .phrase-opt.on zero box-shadow");
  assert.ok(cssBlock(src, ".phrase-preview").includes("box-shadow: none;"), name + ": .phrase-preview zero box-shadow");
  const customBoxBlk = cssBlock(src, ".phrase-custom-box");
  assert.ok(customBoxBlk.includes("transition-behavior: allow-discrete;"), name + ": separate transition-behavior: allow-discrete");
  assert.ok(!/transition:\s*[^;]*allow-discrete/.test(customBoxBlk), name + ": must not put allow-discrete inside transition shorthand");
  assert.ok(src.includes("@starting-style") && src.includes(".phrase-custom-box:where([hidden], [data-closing])"), name + ": @starting-style + [data-closing] fallback");
  const taBlk = cssBlock(src, ".phrase-custom-input");
  assert.ok(taBlk.includes("field-sizing: content;") && taBlk.includes("min-block-size:") && taBlk.includes("max-block-size:"), name + ": textarea field-sizing: content with bounds");
  assert.ok(src.includes(".phrase-preview-wrap.is-swap-out { opacity: 0; }"), name + ": pure opacity preview fade");
}
assert.equal(/<select[^>]*phrase/i.test(appSrc), false, "must never use native <select> for thinking phrase picker");

// ─── 2. Runtime VM Suite (web/app.js) ───
function runRuntimeSuite(label, src, panels) {
  const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
  function unescAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function camelToDataAttr(prop) {
    return "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
  }
  class TextNode {
    constructor(text) { this.nodeType = 3; this.textContent = String(text ?? ""); this.parentNode = null; }
  }
  let mockDocHidden = false;
  let mockReducedMotion = false;
  let mockCanTransitionDisplay = false;
  let fakeNow = 10000;
  let nextTimerId = 1;
  const timers = new Map();

  class DomNode {
    constructor(tag = "DIV", id = "") {
      this.nodeType = tag === "#fragment" ? 11 : 1;
      this.tagName = String(tag).toUpperCase();
      this.childNodes = [];
      this.parentNode = null;
      this._attrs = new Map();
      this._listeners = new Map();
      this._classes = new Set();
      this.hidden = false;
      this.disabled = false;
      this.checked = false;
      this.value = "";
      this.tabIndex = 0;
      this._focused = false;
      this.scrollTop = 0;
      this.scrollHeight = 400;
      this.clientHeight = 400;
      this.offsetWidth = 400;
      this.offsetParent = {};
      this.isConnected = true;
      this._anims = [];
      this.style = { cssText: "", display: "", setProperty() {}, getPropertyValue: () => "", removeProperty() {} };
      const self = this;
      this.classList = {
        add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClass(); },
        remove: (...cs) => { for (const c of cs) self._classes.delete(c); self._syncClass(); },
        toggle: (c, f) => { const on = f === undefined ? !self._classes.has(c) : !!f; if (on) self._classes.add(c); else self._classes.delete(c); self._syncClass(); return on; },
        contains: (c) => self._classes.has(c),
        toString: () => [...self._classes].join(" "),
      };
      this.dataset = new Proxy({}, {
        get(_, p) { return typeof p === "string" ? self._attrs.get(camelToDataAttr(p)) : undefined; },
        set(_, p, v) { self._attrs.set(camelToDataAttr(p), String(v)); return true; },
        deleteProperty(_, p) { self._attrs.delete(camelToDataAttr(p)); return true; },
        has(_, p) { return typeof p === "string" && self._attrs.has(camelToDataAttr(p)); },
      });
      if (id) this.setAttribute("id", id);
    }
    _syncClass() { const s = [...this._classes].join(" "); if (s) this._attrs.set("class", s); else this._attrs.delete("class"); }
    get id() { return this._attrs.get("id") || ""; }
    set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
    get className() { return this._attrs.get("class") || ""; }
    set className(v) { this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean)); this._syncClass(); }
    get title() { return this._attrs.get("title") || ""; }
    set title(v) { this._attrs.set("title", String(v)); }
    get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
    get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
    get firstElementChild() { return this.children[0] || null; }
    setAttribute(k, v) {
      k = String(k); v = String(v);
      if (k === "class") { this.className = v; return; }
      if (k === "hidden") { this.hidden = true; return; }
      if (k === "disabled") { this.disabled = true; return; }
      if (k === "tabindex") { this.tabIndex = Number(v); }
      this._attrs.set(k, v);
    }
    getAttribute(k) {
      if (k === "hidden") return this.hidden ? "" : null;
      return this._attrs.has(k) ? this._attrs.get(k) : null;
    }
    hasAttribute(k) { return k === "hidden" ? this.hidden : this._attrs.has(k); }
    removeAttribute(k) {
      if (k === "class") this._classes.clear();
      if (k === "hidden") this.hidden = false;
      this._attrs.delete(k);
    }
    appendChild(n) {
      if (n.parentNode) n.parentNode.removeChild(n);
      n.parentNode = this;
      this.childNodes.push(n);
      return n;
    }
    removeChild(n) {
      const i = this.childNodes.indexOf(n);
      if (i >= 0) { this.childNodes.splice(i, 1); n.parentNode = null; }
      return n;
    }
    insertBefore(n, ref) {
      if (n.parentNode) n.parentNode.removeChild(n);
      n.parentNode = this;
      const i = ref ? this.childNodes.indexOf(ref) : -1;
      if (i >= 0) this.childNodes.splice(i, 0, n);
      else this.childNodes.push(n);
      return n;
    }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
    append(...ns) { for (const n of ns) if (n != null) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
    get textContent() {
      if (this.tagName === "TEXTAREA") return this.value;
      return this.childNodes.map((c) => c.textContent).join("");
    }
    set textContent(v) {
      if (this.tagName === "TEXTAREA") { this.value = String(v ?? ""); }
      this.childNodes = [];
      if (v != null && v !== "") this.appendChild(new TextNode(v));
    }
    get innerHTML() { return this._rawHTML || ""; }
    set innerHTML(html) {
      this._rawHTML = String(html ?? "");
      this.childNodes = [];
      parseHTMLInto(this, this._rawHTML);
    }
    addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); }
    removeEventListener(t, fn) { const l = this._listeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); }
    dispatch(type, ev = {}) {
      const e = { type, target: this, currentTarget: this, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
      return e;
    }
    focus() { this._focused = true; doc.activeElement = this; }
    click() { this.dispatch("click", { target: this }); }
    scrollIntoView() {}
    getAnimations() { return this._anims; }
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; }
    matches(sel) { return matchesSelector(this, sel); }
    closest(sel) {
      let cur = this;
      while (cur && cur.nodeType === 1) {
        if (matchesSelector(cur, sel)) return cur;
        cur = cur.parentNode;
      }
      return null;
    }
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => {
        for (const ch of n.childNodes) {
          if (ch.nodeType === 1) {
            if (matchesSelector(ch, sel)) out.push(ch);
            walk(ch);
          }
        }
      };
      walk(this);
      return out;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  }

  function parseHTMLInto(parent, html) {
    const stack = [parent];
    const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9-]+)\s*>|<([a-zA-Z0-9-]+)((?:\s+[^>"'=]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>]+))?)*)\s*(\/?)>|([^<]+)/g;
    let m;
    while ((m = re.exec(html))) {
      const top = stack[stack.length - 1];
      if (m[5] !== undefined) {
        const txt = unescAttr(m[5]);
        if (top.tagName === "TEXTAREA") top.value += txt;
        else top.appendChild(new TextNode(txt));
        continue;
      }
      if (m[1]) {
        const closeTag = m[1].toUpperCase();
        for (let i = stack.length - 1; i > 0; i--) {
          if (stack[i].tagName === closeTag) { stack.length = i; break; }
        }
        continue;
      }
      if (!m[2]) continue;
      const tag = m[2].toUpperCase();
      const el = new DomNode(tag);
      const attrs = m[3] || "";
      const attrRe = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
      let am;
      while ((am = attrRe.exec(attrs))) {
        const k = am[1];
        const v = am[2] !== undefined ? am[2] : am[3] !== undefined ? am[3] : am[4] !== undefined ? am[4] : "";
        el.setAttribute(k, unescAttr(v));
      }
      top.appendChild(el);
      if (!m[4] && !VOID_TAGS.has(tag)) stack.push(el);
    }
  }

  function matchSingle(el, part) {
    if (!part) return false;
    let rest = part.trim();
    const tagM = /^([a-zA-Z0-9-]+)/.exec(rest);
    if (tagM) {
      if (el.tagName !== tagM[1].toUpperCase()) return false;
      rest = rest.slice(tagM[0].length);
    }
    const tokenRe = /#([a-zA-Z0-9_-]+)|\.([a-zA-Z0-9_-]+)|\[([a-zA-Z0-9_:-]+)(?:="([^"]*)")?\]/g;
    let tm;
    while ((tm = tokenRe.exec(rest))) {
      if (tm[1] && el.id !== tm[1]) return false;
      if (tm[2] && !el.classList.contains(tm[2])) return false;
      if (tm[3]) {
        if (!el.hasAttribute(tm[3])) return false;
        if (tm[4] !== undefined && el.getAttribute(tm[3]) !== tm[4]) return false;
      }
    }
    return true;
  }
  function matchesSelector(el, sel) {
    for (const raw of String(sel || "").split(",")) {
      const parts = raw.trim().split(/\s+/).filter(Boolean);
      if (!parts.length) continue;
      if (!matchSingle(el, parts[parts.length - 1])) continue;
      let ok = true;
      let cur = el.parentElement;
      for (let i = parts.length - 2; i >= 0; i--) {
        while (cur && !matchSingle(cur, parts[i])) cur = cur.parentElement;
        if (!cur) { ok = false; break; }
        cur = cur.parentElement;
      }
      if (ok) return true;
    }
    return false;
  }

  const rootBody = new DomNode("BODY");
  const byId = new Map();
  function ensureId(id, tag = "DIV") {
    if (!byId.has(id)) {
      const n = new DomNode(tag, id);
      rootBody.appendChild(n);
      byId.set(id, n);
    }
    return byId.get(id);
  }
  for (const id of [
    "app", "v-calico", "v-prefs", "v-auto", "v-devices", "v-ext", "v-file", "detail",
    "prefs-tabs", "prefs-body", "super-thread", "super-working", "router-status",
    "super-composer", "super-input", "composer", "input", "x-composer", "x-input",
    "td-composer", "td-input", "re-draft", "toasts", "login", "login-error",
  ]) ensureId(id);

  const fallbackBySel = new Map();
  function fallbackEl(sel) {
    if (!fallbackBySel.has(sel)) fallbackBySel.set(sel, new DomNode("DIV"));
    return fallbackBySel.get(sel);
  }
  for (const [formId, inputId] of [["super-composer", "super-input"], ["composer", "input"], ["x-composer", "x-input"], ["td-composer", "td-input"]]) {
    const f = ensureId(formId, "FORM");
    const ta = new DomNode("TEXTAREA", inputId);
    byId.set(inputId, ta);
    f.appendChild(ta);
    const send = new DomNode("BUTTON"); send.className = "send"; f.appendChild(send);
    const files = new DomNode("DIV"); files.className = "files"; f.appendChild(files);
    const attach = new DomNode("BUTTON"); attach.className = "attach"; f.appendChild(attach);
    const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file"); f.appendChild(fileIn);
  }
  {
    const rd = ensureId("re-draft");
    const rt = new DomNode("SPAN"); rt.className = "re-t"; rd.appendChild(rt);
    rd.appendChild(new DomNode("BUTTON"));
  }
  const storage = new Map();
  const winListeners = new Map();
  const docListeners = new Map();
  const doc = {
    documentElement: new DomNode("HTML"),
    body: rootBody,
    activeElement: null,
    get hidden() { return mockDocHidden; },
    hasFocus: () => !mockDocHidden,
    createElement: (tag) => new DomNode(tag),
    getElementById: (id) => rootBody.querySelector("#" + id) || ensureId(id),
    querySelector: (sel) => {
      if (sel.startsWith("#") && !sel.includes(" ")) {
        const id = sel.slice(1);
        return rootBody.querySelector("#" + id) || ensureId(id);
      }
      return rootBody.querySelector(sel) || (sel === "dialog[open]" ? null : fallbackEl(sel));
    },
    querySelectorAll: (sel) => rootBody.querySelectorAll(sel),
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) { for (const fn of (docListeners.get(t) || [])) fn({ type: t, ...ev }); },
  };

  function setTimer(fn, ms) {
    const id = nextTimerId++;
    timers.set(id, { id, fn, ms: Number(ms) || 0, due: fakeNow + (Number(ms) || 0) });
    return id;
  }
  function clearTimer(id) { timers.delete(id); }
  function activeTimers(ms) { return [...timers.values()].filter((t) => ms === undefined || t.ms === ms); }
  function fireTimer(ms) {
    const list = activeTimers(ms);
    assert.ok(list.length >= 1, label + ": expected active timer for " + ms + "ms");
    const t = list[0];
    timers.delete(t.id);
    fakeNow = Math.max(fakeNow, t.due);
    t.fn();
  }

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: setTimer, clearTimeout: clearTimer,
    setInterval: () => 0, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/prefs", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/prefs", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1280, innerHeight: 800,
    visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: (prop, val) => (prop === "transition-behavior" && val === "allow-discrete" ? mockCanTransitionDisplay : true) },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "phrase-uuid" },
    performance: { now: () => fakeNow },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({ get matches() { return q.includes("prefers-reduced-motion: reduce") ? mockReducedMotion : false; }, addEventListener() {} }),
    getComputedStyle: () => ({ display: mockCanTransitionDisplay ? "block" : "none", getPropertyValue: () => "" }),
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of (winListeners.get(ev.type) || [])) fn(ev); },
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "{}" }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__P = {",
    "    prefs, setView: (v) => { view = v; }, setPrefsTab, renderPrefs,",
    "    setSup: (s) => { sup = s; }, renderSuper,",
    "    parseCustomThinkingPhrases, inspectCustomThinkingPhrases, resolveThinkingPhrasePool,",
    "    resolveSuperWorkingText, resetSuperWorkingPhraseDeck, stopPhrasePreview,",
    "    getPhrasePreviewTimer,",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(src.includes(marker), label + ": expected boot() marker");
  vm.runInNewContext(src.replace(marker, hook), ctx, { filename: label });
  vm.runInNewContext(panels, ctx, { filename: label.replace(/app\.js$/, "app-panels.js") });

  const P = ctx.__P;
  const prefsBody = doc.getElementById("prefs-body");
  const wkEl = doc.getElementById("super-working");

  // 2a) Default compatibility & invalid persisted value fallback
  assert.equal(P.prefs.phrasePack(), "calico", label + ": default pack must be calico");
  assert.equal(P.prefs.phraseCustom(), "", label + ": default custom text must be empty");
  for (const bad of ["unknown-pack", "__proto__", "toString", 42, null, ""]) {
    storage.set("calico.phrasePack", JSON.stringify(bad));
    assert.equal(P.prefs.phrasePack(), "calico", label + ": invalid pack falls back to calico: " + String(bad));
  }
  storage.set("calico.phraseCustom", JSON.stringify(12345));
  assert.equal(P.prefs.phraseCustom(), "", label + ": non-string custom falls back to empty string");
  storage.clear();

  // 2b) Custom parser: trim, drop empty lines, control chars, <=48 runes (surrogate-safe), <=60 lines
  {
    const longLine = "测".repeat(55);
    const astralLine = "𠀀".repeat(50); // 50 astral codepoints (100 UTF-16 code units)
    const manyLines = [];
    for (let i = 1; i <= 65; i++) manyLines.push("  第 " + i + " 句测试…  ");
    const parsed = P.inspectCustomThinkingPhrases("\n  \r\n" + longLine + "\r\n" + astralLine + "\n\t带制表符\x00清理…\n" + manyLines.join("\n"));
    assert.equal(parsed.items.length, 60, label + ": custom phrases capped at 60 lines");
    assert.equal(parsed.truncatedLines, 2, label + ": tracks truncated lines");
    assert.equal(parsed.droppedLines, 8, label + ": tracks dropped lines beyond 60");
    assert.equal(Array.from(parsed.items[0]).length, 48, label + ": truncates CJK line to 48 runes");
    assert.equal(Array.from(parsed.items[1]).length, 48, label + ": truncates astral surrogate line cleanly to 48 runes");
    assert.equal(parsed.items[2], "带制表符 清理…", label + ": strips control chars and trims");
  }

  // 2c) Render Appearance tab: 6 radio options, live preview with Calico icon, hidden custom editor
  P.setView("prefs");
  P.setPrefsTab("appearance");
  P.renderPrefs();
  const zhHtml = prefsBody.innerHTML;
  assert.ok(zhHtml.includes('id="pref-phrases-label">思考文案风格<'), label + ": zh label rendered");
  assert.ok(zhHtml.indexOf('data-pref="text"') < zhHtml.indexOf('data-pref="phrasePack"'), label + ": placed after text row");
  const radios = prefsBody.querySelectorAll('.phrase-pick[data-pref="phrasePack"] button[role="radio"]');
  assert.equal(radios.length, 6, label + ": renders 6 radio options");
  assert.equal(radios[0].dataset.v, "calico");
  assert.equal(radios[0].getAttribute("aria-checked"), "true");
  assert.ok(prefsBody.querySelector("#prefs-phrase-preview .phrase-preview-av img"), label + ": preview renders Calico icon");
  const pauseBtn = prefsBody.querySelector("#prefs-phrase-preview-pause");
  assert.ok(pauseBtn && !pauseBtn.hasAttribute("aria-pressed"), label + ": pause button omits aria-pressed per WCAG");
  const customBox = prefsBody.querySelector("#prefs-phrase-custom-box");
  assert.equal(customBox.hidden, true, label + ": custom box hidden by default");
  const previewTextEl = prefsBody.querySelector("#prefs-phrase-preview-t");
  assert.ok(PACK_PHRASES.zh.calico.has(previewTextEl.textContent), label + ": initial preview uses calico pack");

  // 2d) Live preview rotates every 2500ms with 160ms opacity fade, pause/resume works
  const firstPreview = previewTextEl.textContent;
  assert.ok(P.getPhrasePreviewTimer() > 0 && timers.has(P.getPhrasePreviewTimer()), label + ": preview schedules 2500ms timer");
  const firePreviewTimer = () => {
    const id = P.getPhrasePreviewTimer();
    assert.ok(id > 0 && timers.has(id), label + ": expected active phrasePreviewTimer");
    const t = timers.get(id);
    assert.equal(t.ms, 2500, label + ": phrasePreviewTimer interval must be 2500ms");
    timers.delete(id);
    fakeNow = Math.max(fakeNow, t.due);
    t.fn();
  };
  firePreviewTimer();
  const previewWrap = prefsBody.querySelector("#prefs-phrase-preview-wrap");
  assert.equal(previewWrap.classList.contains("is-swap-out"), true, label + ": preview adds .is-swap-out");
  fireTimer(160);
  assert.equal(previewWrap.classList.contains("is-swap-out"), false, label + ": preview clears .is-swap-out");
  assert.notEqual(previewTextEl.textContent, firstPreview, label + ": preview advances to distinct phrase");

  // Pause & resume preview
  prefsBody.dispatch("click", { target: pauseBtn });
  assert.equal(P.getPhrasePreviewTimer(), 0, label + ": pause clears 2500ms timer");
  assert.equal(pauseBtn.getAttribute("aria-label"), "继续轮播预览");
  prefsBody.dispatch("click", { target: pauseBtn });
  assert.ok(P.getPhrasePreviewTimer() > 0, label + ": resume re-arms 2500ms timer");
  assert.equal(pauseBtn.getAttribute("aria-label"), "暂停轮播预览");

  // 2e) Switch across all 5 built-in packs: immediate persistence, preview refresh & #super-working bilingual pool
  for (const spec of PACK_SPECS) {
    const btn = radios.find((b) => b.dataset.v === spec.id);
    prefsBody.dispatch("click", { target: btn });
    assert.equal(storage.get("calico.phrasePack"), JSON.stringify(spec.id), label + ": persists " + spec.id);
    assert.equal(btn.getAttribute("aria-checked"), "true", label + ": active radio " + spec.id);
    assert.ok(PACK_PHRASES.zh[spec.id].has(previewTextEl.textContent), label + ": preview immediately switches to zh " + spec.id);
  }

  // Test full non-repeating shuffle cycle of minimal (16 phrases) on #super-working in zh & en
  prefsBody.dispatch("click", { target: radios.find((b) => b.dataset.v === "minimal") });
  P.setView("calico");
  P.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: [], workers: [], pending: [], pinned: [] });
  P.renderSuper({ immediate: true });
  const minSeen = new Set([wkEl.textContent]);
  assert.ok(PACK_PHRASES.zh.minimal.has(wkEl.textContent), label + ": #super-working uses minimal pack");
  let lastMin = wkEl.textContent;
  for (let i = 1; i < 16; i++) {
    fireTimer(3500);
    fireTimer(160);
    const cur = wkEl.textContent;
    assert.ok(PACK_PHRASES.zh.minimal.has(cur), label + ": rotated minimal phrase valid");
    assert.equal(minSeen.has(cur), false, label + ": minimal shuffle cycle has no duplicate: " + cur);
    minSeen.add(cur);
    lastMin = cur;
  }
  assert.equal(minSeen.size, 16, label + ": minimal full cycle covers all 16 phrases");
  fireTimer(3500);
  fireTimer(160);
  assert.notEqual(wkEl.textContent, lastMin, label + ": reshuffle boundary avoids immediate repeat");
  // Bilingual EN switch updates active working phrase cleanly
  ctx.CalicoI18n.setLang("en");
  P.renderSuper({ immediate: true });
  assert.ok(PACK_PHRASES.en.minimal.has(wkEl.textContent), label + ": EN switch serves minimal EN phrase: " + wkEl.textContent);
  // Retrying still overrides pack copy and keeps is-health-slow
  P.setSup({ router: { status: "working", alive: true, turn_kind: "chat", activity: "retrying" }, entries: [], workers: [], pending: [], pinned: [] });
  P.renderSuper({ immediate: true });
  assert.equal(wkEl.querySelector(".wk-t").textContent, "Calico is retrying…", label + ": retrying overrides pack copy");
  assert.equal(wkEl.classList.contains("is-health-slow"), true, label + ": retrying keeps is-health-slow");

  // 2f) Switch back to zh + prefs -> Custom mode: empty fallback, live input, XSS safety, fill examples, single-line pause hide
  ctx.CalicoI18n.setLang("zh");
  P.setView("prefs");
  P.setPrefsTab("appearance");
  P.renderPrefs();
  const customRadio = prefsBody.querySelector('.phrase-pick button[data-v="custom"]');
  prefsBody.dispatch("click", { target: customRadio });
  const cBox = prefsBody.querySelector("#prefs-phrase-custom-box");
  const ta = prefsBody.querySelector("#prefs-phrase-custom");
  const cnt = prefsBody.querySelector("#prefs-phrase-count");
  const pText = prefsBody.querySelector("#prefs-phrase-preview-t");
  assert.equal(cBox.hidden, false, label + ": selecting custom opens custom box");
  assert.ok(cnt.textContent.includes("0 / 60"), label + ": empty custom count shown");
  assert.ok(PACK_PHRASES.zh.calico.has(pText.textContent), label + ": empty custom gracefully falls back to calico pack");
  assert.equal(P.resolveThinkingPhrasePool("custom", "   \n\n  ").fallback, true, label + ": whitespace-only falls back");

  // XSS safety: HTML/script payloads stay plain text, never injected as raw tags
  const xssPayload = '<img src=x onerror=alert(1)>\n<script>alert("xss")</script>';
  ta.value = xssPayload;
  prefsBody.dispatch("input", { target: ta });
  assert.equal(storage.get("calico.phraseCustom"), JSON.stringify(xssPayload), label + ": custom text saved immediately");
  assert.equal(cnt.textContent, "2 / 60 句", label + ": counter updated to 2 / 60");
  assert.ok(
    pText.textContent === "<img src=x onerror=alert(1)>" || pText.textContent === '<script>alert("xss")</script>',
    label + ": preview textContent preserves literal text safely",
  );
  // Force full re-render to verify esc() in HTML template
  prefsBody._prefsSig = "";
  P.renderPrefs();
  assert.equal(prefsBody.innerHTML.includes("<img src=x"), false, label + ": innerHTML must escape custom img tag");
  assert.equal(prefsBody.innerHTML.includes("<script>alert"), false, label + ": innerHTML must escape custom script tag");
  assert.ok(prefsBody.innerHTML.includes("&lt;img src=x onerror=alert(1)&gt;"), label + ": escaped payload preserved in DOM");

  // Single-line custom hides pause button & skips rotation timer
  const ta2 = prefsBody.querySelector("#prefs-phrase-custom");
  ta2.value = "只写一句自定义…\n\n";
  prefsBody.dispatch("input", { target: ta2 });
  assert.equal(prefsBody.querySelector("#prefs-phrase-preview-t").textContent, "只写一句自定义…");
  assert.equal(prefsBody.querySelector("#prefs-phrase-preview-pause").hidden, true, label + ": single phrase hides pause button");
  assert.equal(P.getPhrasePreviewTimer(), 0, label + ": single phrase does not schedule 2500ms timer");

  // Fill example button populates examples, updates counter, resumes preview
  const fillBtn = prefsBody.querySelector('button[data-phrase-act="fill-example"]');
  prefsBody.dispatch("click", { target: fillBtn });
  assert.equal(ta2.value, D.zh["prefs.phrasesCustomExample"], label + ": fill-example fills zh samples");
  assert.equal(prefsBody.querySelector("#prefs-phrase-count").textContent, "6 / 60 句");
  assert.equal(prefsBody.querySelector("#prefs-phrase-preview-pause").hidden, false, label + ": multi-line examples re-enable pause button");
  assert.ok(P.getPhrasePreviewTimer() > 0, label + ": multi-line examples re-arm 2500ms timer");

  // Keyboard navigation across radio group + closing custom box
  const nekoRadio = prefsBody.querySelector('.phrase-pick button[data-v="neko"]');
  const allRadios = prefsBody.querySelectorAll('.phrase-pick button[role="radio"]');
  prefsBody.dispatch("keydown", { key: "Home", target: allRadios[5] });
  assert.equal(P.prefs.phrasePack(), "calico", label + ": Home selects calico");
  assert.equal(prefsBody.querySelector("#prefs-phrase-custom-box").hidden, true, label + ": leaving custom hides custom box");
  prefsBody.dispatch("keydown", { key: "ArrowRight", target: allRadios[0] });
  assert.equal(P.prefs.phrasePack(), "minimal", label + ": ArrowRight selects minimal");
  prefsBody.dispatch("keydown", { key: "End", target: allRadios[1] });
  assert.equal(P.prefs.phrasePack(), "custom", label + ": End selects custom");
  assert.equal(prefsBody.querySelector("#prefs-phrase-custom-box").hidden, false, label + ": End opens custom box");
  prefsBody.dispatch("keydown", { key: "ArrowLeft", target: nekoRadio });
  assert.equal(P.prefs.phrasePack(), "minimal", label + ": ArrowLeft from neko selects minimal");

  // Cross-tab storage sync
  storage.set("calico.phrasePack", JSON.stringify("anime"));
  ctx.dispatchEvent({ type: "storage", key: "calico.phrasePack" });
  assert.equal(P.prefs.phrasePack(), "anime");
  assert.ok(PACK_PHRASES.zh.anime.has(prefsBody.querySelector("#prefs-phrase-preview-t").textContent), label + ": storage sync updates preview");

  // Visibility & tab leave stop timers cleanly
  P.setPrefsTab("calico");
  assert.equal(P.getPhrasePreviewTimer(), 0, label + ": switching prefs tab stops preview timer");
  P.setPrefsTab("appearance");
  assert.ok(P.getPhrasePreviewTimer() > 0, label + ": returning to appearance restarts preview timer");
  mockDocHidden = true;
  doc.dispatch("visibilitychange");
  assert.equal(P.getPhrasePreviewTimer(), 0, label + ": document hidden stops preview timer");
  mockDocHidden = false;
  doc.dispatch("visibilitychange");
  assert.ok(P.getPhrasePreviewTimer() > 0, label + ": document visible restarts preview timer");

  // Bilingual EN appearance panel check
  ctx.CalicoI18n.setLang("en");
  P.renderPrefs();
  const enHtml = prefsBody.innerHTML;
  assert.ok(enHtml.includes('id="pref-phrases-label">Thinking phrases<'), label + ": EN heading rendered");
  assert.ok(enHtml.includes("Office Realist"), label + ": EN worker pack label rendered");
  assert.ok(enHtml.includes("Fill examples"), label + ": EN fill examples button rendered");

  P.stopPhrasePreview();
}

runRuntimeSuite("web/app.js", appSrc, panelsSrc);

console.log("ALL THINKING PHRASE PACK TESTS PASSED");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node thinking phrase pack test failed: %v\n%s", err, out)
	}
}
