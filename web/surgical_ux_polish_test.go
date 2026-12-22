package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSurgicalUXPolishContractsAndRuntime verifies the 3 zero-regression UX
// fixes while guarding Calico's existing brand visual identity (green paw,
// decision receipt hierarchy, borderless underline inline comment box, quote
// header styling, and unfolded main timeline):
//  1. metrics long-value smooth font-size step-down (.is-val-md / .is-val-lg)
//     while keeping short KPIs at base 22px.
//  2. Timer-origin quote header denoising (main timeline + Thread Drawer) so
//     raw worker/CLI execution prompts never leak while original .re styling
//     stays intact.
//  3. Historical message text-selection in-place quote comment (Calico cards,
//     pending decision cards, and user messages) using the existing borderless
//     underline comment box + single-line ellipsized excerpt with non-shrinking
//     dismiss ×, while bottom-most messages keep routing to the main composer.
func TestSurgicalUXPolishContractsAndRuntime(t *testing.T) {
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

// ─── 0. Static contracts & visual-identity red-line guards ───
{
  // Red line: green paw & decision receipt hierarchy 100% preserved
  const ipPaw = cssBlock(".inplace-receipt .rr-ico");
  assert.ok(ipPaw.includes("fill: var(--ok-muted)"), "in-place receipt keeps green brand paw");
  const rrPaw = cssBlock(".reply-receipt .rr-ico");
  assert.ok(rrPaw.includes("fill: var(--ok-muted)"), "decision receipt keeps green brand paw");
  const rrPicked = cssBlock(".rr-orig-opt.is-picked");
  assert.ok(rrPicked.includes("background: var(--ok-tint)") && rrPicked.includes("color: var(--ok-fg)"),
    "picked option keeps brand green tint");
  assert.ok(i18nSrc.includes('"calico.receiptPicked": "已选："') && i18nSrc.includes('"calico.receiptInPlace": "已回复："'),
    "receipt prefix copy preserved");
  assert.ok(i18nSrc.includes('"timer.runViewReply": "查看回复 ›"'), "timer link uses lightweight › arrow");

  // Calico replies always render straight out unfolded (no assistant auto-fold)
  assert.equal(appSrc.includes("syncCalicoHistoryFolds"), false, "assistant auto-fold removed from app.js");
  assert.equal(cssSrc.includes(".is-calico-fold"), false, "assistant auto-fold removed from app.css");

  // Red line: original #v-calico .re left border & borderless underline .reply-inline.is-comment preserved
  const reBlk = cssBlock("#v-calico .re");
  assert.ok(reBlk.includes("border-left: 2px solid var(--line-2)") && reBlk.includes("height: 18px"),
    "original .re quote header geometry preserved");
  const cmtForm = cssBlock(".reply-inline.is-comment");
  assert.ok(cmtForm.includes("border: 0") && cmtForm.includes("border-radius: 12px") && cmtForm.includes("box-shadow: none"),
    "in-place quote box stays consistent with borderless tinted paper comment input");
  const cmtRow = cssBlock(".reply-inline.is-comment .ri-row");
  assert.ok(cmtRow.includes("border-bottom: 0"),
    "in-place comment input omits bottom hairline");
  assert.equal(cssSrc.includes(".reply-inline.is-comment .ri-box"), false,
    "no boxed .ri-box override added to in-place comment input");

  // Fix 1: metrics long-value responsive step-down rules
  const mvMd = cssBlock(".md-metric-val.is-val-md");
  const mvLg = cssBlock(".md-metric-val.is-val-lg");
  assert.ok(mvMd.includes("font-size: 16.5px") && mvLg.includes("font-size: 14px"),
    "metrics long values smoothly step down font-size");
  assert.ok(cssSrc.includes("clamp(.9375rem, 3.8cqi, 1.03125rem)") && cssSrc.includes("clamp(.8125rem, 3.3cqi, .875rem)"),
    "metrics container query steps down long values with fluid rem+cqi clamp");

  // Fix 3: single-line ellipsized excerpt + non-shrinking × inside borderless inline input
  const riQuote = cssBlock(".reply-inline.is-comment .ri-quote");
  assert.ok(riQuote.includes("border: 0;") && !riQuote.includes("border-left"),
    "inline quote strip omits inner vertical border (reuses outer 1px rail)");
  const riQTxt = cssBlock(".reply-inline.is-comment .ri-quote-txt");
  assert.ok(riQTxt.includes("min-width: 0") && riQTxt.includes("overflow: hidden") && riQTxt.includes("text-overflow: ellipsis") && riQTxt.includes("white-space: nowrap"),
    "inline quote excerpt ellipsizes on one line on narrow screens");
  const riQX = cssBlock(".reply-inline.is-comment .ri-quote-x");
  assert.ok(riQX.includes("flex: none"), "inline quote clear × never shrinks or gets squeezed");
  const irQuote = cssBlock(".inplace-receipt .ir-quote");
  assert.ok(irQuote.includes("max-width: 38%") && irQuote.includes("text-overflow: ellipsis") && irQuote.includes("white-space: nowrap"),
    "in-place receipt excerpt stays single-line ellipsized");
}

// ─── Minimal DOM VM harness ───
function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-17T10:00:00.000Z");
  let timerSeq = 1, rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map(), winListeners = new Map();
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
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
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
  function makeEl(id, tag = "DIV") {
    const attrs = new Map();
    const el = {
      id: id || "",
      tagName: tag.toUpperCase(),
      nodeType: tag === "#TEXT" ? 3 : 1,
      parentElement: null,
      get parentNode() { return this.parentElement; },
      children: [],
      get childNodes() { return this.children; },
      get firstElementChild() { return this.children.find((c) => c.nodeType === 1) || null; },
      get lastElementChild() { for (let i = this.children.length - 1; i >= 0; i--) if (this.children[i].nodeType === 1) return this.children[i]; return null; },
      get nextElementSibling() {
        const p = this.parentElement; if (!p) return null;
        const idx = p.children.indexOf(this);
        for (let i = idx + 1; i < p.children.length; i++) if (p.children[i].nodeType === 1) return p.children[i];
        return null;
      },
      get previousElementSibling() {
        const p = this.parentElement; if (!p) return null;
        const idx = p.children.indexOf(this);
        for (let i = idx - 1; i >= 0; i--) if (p.children[i].nodeType === 1) return p.children[i];
        return null;
      },
      get isConnected() { let cur = this; while (cur) { if (cur === document.body || cur === document.documentElement) return true; cur = cur.parentElement; } return false; },
      _className: "",
      style: { setProperty(k, v) { this[k] = v; }, removeProperty(k) { delete this[k]; } },
      dataset: {},
      hidden: false,
      disabled: false,
      open: false,
      value: "",
      _textOnly: "",
      listeners: new Map(),
      scrollTop: 0,
      clientHeight: 600,
      clientWidth: 900,
      offsetHeight: 80,
      get scrollHeight() { return Math.max(this.clientHeight, (this.children?.length || 1) * 100); },
      get className() { return this._className; },
      set className(v) { this.classList._setFromString(v); },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") this.id = sv;
        else if (k === "class") this.classList._setFromString(sv);
        else if (k === "hidden") this.hidden = true;
        else if (k === "disabled") this.disabled = true;
        else if (k === "open") this.open = true;
        else if (k === "value") this.value = sv;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          this.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return this.id || null;
        if (k === "class") return this._className || null;
        if (k === "hidden") return this.hidden ? "" : null;
        if (k === "disabled") return this.disabled ? "" : null;
        if (k === "open") return this.open ? "" : null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (Object.prototype.hasOwnProperty.call(this.dataset, dk) && this.dataset[dk] !== undefined) return String(this.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return this.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") this.hidden = false;
        else if (k === "disabled") this.disabled = false;
        else if (k === "open") this.open = false;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete this.dataset[dk];
        }
      },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        ch.parentElement = this;
        this.children.push(ch);
        if (this.tagName === "TEXTAREA" && ch.nodeType === 3) this.value = this.textContent;
        return ch;
      },
      append(...nodes) {
        for (const n of nodes) {
          if (typeof n === "string") { const tn = makeEl("", "#TEXT"); tn._textOnly = n; this.appendChild(tn); }
          else if (n) this.appendChild(n);
        }
      },
      prepend(...nodes) {
        for (let i = nodes.length - 1; i >= 0; i--) {
          const n = nodes[i];
          if (n) this.insertBefore(n, this.children[0] || null);
        }
      },
      insertBefore(ch, ref) {
        if (!ch) return ch;
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        const idx = ref ? this.children.indexOf(ref) : -1;
        ch.parentElement = this;
        if (idx >= 0) this.children.splice(idx, 0, ch);
        else this.children.push(ch);
        return ch;
      },
      removeChild(ch) {
        const idx = this.children.indexOf(ch);
        if (idx >= 0) { this.children.splice(idx, 1); ch.parentElement = null; }
        return ch;
      },
      replaceChild(n, o) {
        const idx = this.children.indexOf(o);
        if (idx < 0) return o;
        if (n.parentElement) n.parentElement.removeChild(n);
        n.parentElement = this; o.parentElement = null;
        this.children[idx] = n;
        return o;
      },
      remove() { if (this.parentElement) this.parentElement.removeChild(this); },
      contains(o) { let c = o; while (c) { if (c === this) return true; c = c.parentElement; } return false; },
      closest(sel) { let c = this; while (c) { if (matchesSimple(c, sel)) return c; c = c.parentElement; } return null; },
      querySelector(sel) { return walk(this, (n) => n.nodeType === 1 && matchesSimple(n, sel, this)); },
      querySelectorAll(sel) { return collect(this, (n) => n.nodeType === 1 && matchesSimple(n, sel, this)); },
      addEventListener(t, fn) { if (!this.listeners.has(t)) this.listeners.set(t, []); this.listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const a = this.listeners.get(t); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
      dispatchEvent(ev) { for (const fn of [...(this.listeners.get(ev.type) || [])]) fn(ev); return true; },
      focus() { document.activeElement = this; },
      blur() { if (document.activeElement === this) document.activeElement = document.body; },
      setSelectionRange() {},
      scrollTo(a, b) { this.scrollTop = typeof a === "object" ? (a.top || 0) : (b || 0); },
      getBoundingClientRect() { return { top: 100, bottom: 180, left: 0, right: 800, width: 800, height: 80 }; },
      getAnimations() { return []; },
      get textContent() {
        if (this.tagName === "TEXTAREA") return this.value || this._textOnly || "";
        if (!this.children.length) return this._textOnly;
        return this.children.map((c) => c.textContent).join("");
      },
      set textContent(v) {
        this.children = [];
        this._textOnly = String(v ?? "");
        if (this.tagName === "TEXTAREA") this.value = this._textOnly;
      },
      get innerHTML() {
        if (!this.children.length) return escAttr(this._textOnly);
        return this.children.map((c) => c.outerHTML).join("");
      },
      set innerHTML(v) {
        parseHtmlInto(this, v);
        if (this.tagName === "TEXTAREA") this.value = this.textContent;
      },
      get outerHTML() {
        if (this.nodeType === 3) return escAttr(this._textOnly);
        const tag = this.tagName.toLowerCase();
        const parts = [];
        const seen = new Set();
        if (this.id) { parts.push('id="' + escAttr(this.id) + '"'); seen.add("id"); }
        if (this._className) { parts.push('class="' + escAttr(this._className) + '"'); seen.add("class"); }
        for (const [k, v] of attrs.entries()) {
          if (seen.has(k)) continue;
          if ((k === "hidden" && !this.hidden) || (k === "disabled" && !this.disabled) || (k === "open" && !this.open)) continue;
          parts.push(v === "" && (k === "hidden" || k === "disabled" || k === "open") ? k : k + '="' + escAttr(v) + '"');
          seen.add(k);
        }
        if (this.hidden && !seen.has("hidden")) parts.push("hidden");
        if (this.disabled && !seen.has("disabled")) parts.push("disabled");
        if (this.open && !seen.has("open")) parts.push("open");
        const open = "<" + tag + (parts.length ? " " + parts.join(" ") : "") + ">";
        if (VOID_TAGS.has(this.tagName)) return open;
        return open + this.innerHTML + "</" + tag + ">";
      },
    };
    el.classList = makeClassList(el);
    return el;
  }

  const byId = new Map();
  const reg = (id, tag = "DIV") => { const e = makeEl(id, tag); byId.set(id, e); return e; };
  const docEl = makeEl("", "HTML");
  const body = makeEl("", "BODY");
  docEl.appendChild(body);

  const vCalico = reg("v-calico", "SECTION");
  scroller = makeEl("", "DIV");
  scroller.className = "viewer chatbg";
  superThread = reg("super-thread", "DIV");
  superThread.className = "thread";
  scroller.appendChild(superThread);
  vCalico.appendChild(scroller);
  const superInput = reg("super-input", "TEXTAREA");
  const superSend = reg("super-send", "BUTTON");
  const reDraft = reg("re-draft", "DIV");
  reDraft.appendChild(makeEl("", "BUTTON"));
  const superJump = reg("super-jump", "BUTTON"); superJump.hidden = true;
  vCalico.appendChild(reDraft); vCalico.appendChild(superInput); vCalico.appendChild(superSend); vCalico.appendChild(superJump);
  body.appendChild(vCalico);

  const tdDrawer = reg("thread-drawer", "ASIDE"); tdDrawer.hidden = true;
  const tdBody = reg("td-body", "DIV");
  const tdList = reg("td-list", "DIV");
  const tdTitle = reg("td-title", "DIV");
  const tdSub = reg("td-sub", "DIV");
  const tdInput = reg("td-input", "TEXTAREA");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdTitle); tdDrawer.appendChild(tdSub); tdDrawer.appendChild(tdBody); tdDrawer.appendChild(tdInput);
  body.appendChild(tdDrawer);

  for (const id of [
    "super-head", "super-status", "super-typing", "super-files", "super-form",
    "super-file", "super-attach", "super-drop", "super-pending", "super-pending-list",
    "super-search", "super-search-in", "super-search-meta", "super-search-list",
    "side", "side-list", "side-workers", "side-topics", "side-pins", "side-timers",
    "v-worker", "v-empty", "toast", "app", "top-title", "top-sub", "main",
    "sel-quote-pop", "sel-quote-btn", "sel-quote-bar", "sel-quote-bar-btn",
    "td-sel-quote-bar", "td-sel-quote-bar-btn", "td-target", "td-target-txt",
    "td-send", "td-form", "td-close", "td-files", "td-file", "td-attach",
    "nav-calico-badge", "unread-pill", "notes-panel", "np-body",
  ]) {
    if (!byId.has(id)) body.appendChild(reg(id, id.endsWith("-in") || id.endsWith("-file") ? "INPUT" : "DIV"));
  }

  const getLazyById = (id) => {
    if (!id) return null;
    if (byId.has(id)) return byId.get(id);
    const found = body.querySelector("#" + id);
    if (found) return found;
    const tag = (id.endsWith("-in") || id.endsWith("-file") || id.endsWith("-input")) ? "INPUT" : "DIV";
    const created = reg(id, tag);
    body.appendChild(created);
    return created;
  };
  const document = {
    head: makeEl("head", "HEAD"),
    documentElement: docEl,
    body,
    activeElement: body,
    visibilityState: "visible",
    hidden: false,
    hasFocus: () => true,
    getElementById: (id) => getLazyById(id),
    querySelector: (sel) => {
      if (sel === "#unread-sep") return body.querySelector("#unread-sep");
      if (sel === "#re-draft button") return reDraft.firstElementChild;
      if (/^#[a-zA-Z0-9_-]+$/.test(sel)) return getLazyById(sel.slice(1));
      return body.querySelector(sel);
    },
    querySelectorAll: (sel) => body.querySelectorAll(sel),
    createElement: (tag) => {
      const el = makeEl("", tag);
      if (String(tag || "").toUpperCase() === "TEMPLATE") {
        const content = makeEl("", "FRAGMENT");
        el.content = content;
        Object.defineProperty(el, "innerHTML", {
          get() { return content.innerHTML; },
          set(v) { parseHtmlInto(content, v); },
        });
      }
      return el;
    },
    createTextNode: (t) => { const n = makeEl("", "#TEXT"); n._textOnly = String(t || ""); return n; },
    createDocumentFragment: () => makeEl("", "FRAGMENT"),
    addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const a = docListeners.get(t); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
  };
  const storage = new Map([["calico.lang", JSON.stringify("zh")]]);
  const win = {
    document,
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0", clipboard: { writeText: async () => {} } },
    location: { href: "http://127.0.0.1:7788/", pathname: "/", search: "", hash: "#/calico", origin: "http://127.0.0.1:7788", protocol: "http:", host: "127.0.0.1:7788", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    innerWidth: opts.innerWidth || 1280,
    innerHeight: 800,
    devicePixelRatio: 2,
    scrollTo() {},
    matchMedia: (q) => ({ matches: q.includes("max-width: 760px") ? (opts.innerWidth || 1280) <= 760 : false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", paddingTop: "0", paddingBottom: "0" }),
    CSS: { escape: (s) => String(s || "").replace(/[^a-zA-Z0-9_-]/g, "\\$&"), supports: () => false },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    performance: { now: () => fakeNow },
    Date: class extends Date { constructor(...a) { super(...(a.length ? a : [fakeNow])); } static now() { return fakeNow; } },
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => timers.delete(id),
    setInterval: () => timerSeq++,
    clearInterval: () => {},
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const a = winListeners.get(t); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
    dispatchEvent: (ev) => { for (const fn of [...(winListeners.get(ev?.type) || [])]) fn(ev); return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    URLSearchParams,
    AbortController,
    HTMLElement: { prototype: {} },
    HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    URL: Object.assign(URL, { createObjectURL: () => "blob:mock", revokeObjectURL() {} }),
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch { body = init.body; }
      fetchLog.push({ url: String(url), method: init.method || "GET", body });
      if (String(url).includes("/api/super/say")) {
        const sid = opts.sayEntryId || "e951";
        return { ok: true, status: 200, headers: new Map([["content-type", "application/json"]]), text: async () => JSON.stringify({ ok: true, entry: sid }) };
      }
      return { ok: true, status: 200, headers: new Map([["content-type", "application/json"]]), text: async () => "{}" };
    },
    console,
  };
  win.window = win; win.self = win; win.globalThis = win;
  const ctx = vm.createContext(win);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(cacheSrc, ctx);
  const patchedApp = appSrc.replace(/  boot\(\);\n\}\)\(\);/, [
    "  globalThis.__T = {",
    "    applyLiveSuper: (snap) => { sup = normSup(snap); renderSuper({ force: true }); },",
    "    renderSuper: (o) => renderSuper(o),",
    "    openInlineQuoteComment: (e, ex, o) => openInlineQuoteComment(e, ex, o),",
    "    canOpenInlineQuoteComment: (e) => canOpenInlineQuoteComment(e),",
    "    openThreadDrawer: (rootId, anchorId) => openThreadDrawer(rootId, anchorId),",
    "    getInline: () => ({ openId: openInlineDecisionId || '', quote: openInlineDecisionId ? getInlineCommentQuote(openInlineDecisionId) : '', draft: openInlineDecisionId ? getInlineDraft(openInlineDecisionId) : '' }),",
    "    getReplyTo: () => replyTo,",
    "    renderMd: (src) => md(src),",
    "    isTimerQuote: (q) => isTimerQuote(q),",
    "    cleanTimerQuotePreview: (s) => cleanTimerQuotePreview(s),",
    "    metricValSizeClass: (v, c) => metricValSizeClass(v, c),",
    "  };",
    "})();",
  ].join("\n"));
  vm.runInContext(patchedApp, ctx);
  vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });

  function flushRAF(limit = 16) {
    let n = 0;
    while (rafQueue.length && n++ < limit) {
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const item of batch) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(n = 8) { for (let i = 0; i < n; i++) await Promise.resolve(); }
  function bubbleEv(type, target, props) {
    const ev = Object.assign({
      type,
      target,
      button: 0,
      defaultPrevented: false,
      propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
    }, props || {});
    let cur = target;
    while (cur && !ev.propagationStopped) {
      if (typeof cur.dispatchEvent === "function") cur.dispatchEvent(ev);
      cur = cur.parentElement;
    }
    if (!ev.propagationStopped) {
      for (const fn of [...(docListeners.get(type) || [])]) {
        fn(ev);
        if (ev.propagationStopped) break;
      }
    }
    return ev;
  }
  function clickOn(target) { return bubbleEv("click", target); }
  function fireDoc(type, props) { return bubbleEv(type, props?.target || null, props); }
  return { ctx, T: ctx.__T, document, scroller, superThread, tdList, reDraft, flushRAF, flushMicrotasks, clickOn, fireDoc, fetchLog };
}

function mkEntry(id, role, text, extra = {}) {
  const n = Number(String(id).replace(/\D+/g, "")) || 1;
  return Object.assign({ id, role, text, at: new Date(Date.parse("2026-12-17T09:00:00.000Z") + n * 60000).toISOString() }, extra);
}

(async () => {
  // ─── 1. Metrics long-value smooth font step-down ───
  {
    const E = createEnv();
    const mdHtml = E.T.renderMd([
      "\x60\x60\x60metrics",
      "可用率 | 99.4% | +0.2%",
      "吞吐量 | 1,284 条 / 小时 | 较昨日",
      "入库总量 | 2,480 条（较昨日新增 312 条，已去重清洗） | 已对账",
      "\x60\x60\x60",
    ].join("\n"));
    assert.ok(mdHtml.includes('<dd class="md-metric-val">99.4%</dd>'), "short KPI keeps base 22px class");
    assert.ok(mdHtml.includes('<dd class="md-metric-val is-val-md">1,284 条 / 小时</dd>'), "medium value steps down to .is-val-md");
    assert.ok(mdHtml.includes('<dd class="md-metric-val is-val-lg">2,480 条（较昨日新增 312 条，已去重清洗）</dd>'), "long value steps down to .is-val-lg");
    assert.ok(mdHtml.includes('<dd class="md-metric-delta is-pos">+0.2%</dd>'), "delta tone classes stay intact");

    assert.equal(E.T.metricValSizeClass("42ms", 4), "", "short 4-col value keeps base size");
    assert.equal(E.T.metricValSizeClass("2026-12-17 18:30", 4), "is-val-md", "medium 4-col value steps down to md");
    assert.equal(E.T.metricValSizeClass("feat/surgical-ux-polish-20261217", 4), "is-val-lg", "long unbroken 4-col value steps down to lg");
  }

  // ─── 2. Timer quote header denoising (main timeline + Thread Drawer) ───
  {
    const E = createEnv();
    assert.equal(E.T.isTimerQuote({ who: "定时", text: "检查 worker:foo" }), true);
    assert.equal(E.T.isTimerQuote({ who: "timer", text: "check worker:bar" }), true);
    assert.equal(E.T.isTimerQuote({ who: "定时任务", text: "夜间构建" }), true);
    assert.equal(E.T.isTimerQuote({ who: "你", text: "普通用户消息", entry: "e1" }), false);
    assert.equal(E.T.isTimerQuote({ who: "定时", text: "摘录片段", excerpt: true }), false);

    assert.equal(E.T.cleanTimerQuotePreview("【夜间构建批次】检查 worker:run-batch-v2 进展，异常立刻汇报"), "夜间构建批次");
    assert.equal(E.T.cleanTimerQuotePreview("[Nightly CI] Check worker:build-01 status"), "Nightly CI");
    assert.equal(E.T.cleanTimerQuotePreview("晚间构建巡检：检查 worker:nightly-ci 状态并汇报失败用例"), "晚间构建巡检");
    assert.equal(E.T.cleanTimerQuotePreview("每日 09:00 巡检：检查 worker:daily-01 状态"), "每日 09:00 巡检");
    assert.equal(E.T.cleanTimerQuotePreview("定时任务：检查 worker:run-batch-v2 进展"), "", "generic timer prefix before colon does not duplicate 定时巡检");
    assert.equal(E.T.cleanTimerQuotePreview("检查 worker:run-batch-v2 进展并执行 calico status"), "");
    assert.equal(E.T.cleanTimerQuotePreview("每隔 15 分钟检查 /tmp/run.log 并汇总输出"), "");
    assert.equal(E.T.cleanTimerQuotePreview("每日晨报"), "每日晨报");

    const timerEntries = [
      mkEntry("t1", "calico", "批次进度已达 82%，预计 20 分钟后完成。", {
        topic: "数据入库批次",
        re: { who: "定时", text: "【夜间构建批次】检查 worker:run-batch-v2 进展并汇报" },
      }),
      mkEntry("t2", "user", "收到，完成后顺便核一下总量。", {
        topic: "数据入库批次",
        re: { entry: "t1", who: "Calico", text: "批次进度已达 82%" },
      }),
      mkEntry("t3", "calico", "全部节点健康，无异常告警。", {
        topic: "夜间巡检",
        re: { who: "定时", text: "检查 worker:nightly-audit 进展并执行 calico status" },
      }),
      mkEntry("t4", "calico", "今日摘要无异常。", {
        topic: "每日晨报",
        re: { who: "定时", text: "【每日晨报】汇总昨夜变更" },
      }),
      mkEntry("t5", "calico", "静默检查无变化。", {
        re: { who: "timer", text: "check worker:sync-job --verbose" },
      }),
    ];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "t5",
      entries: timerEntries,
      topics: [{
        root_id: "t1",
        topic: "数据入库批次",
        title: "数据入库批次",
        total_count: 2,
        entry_ids: ["t1", "t2"],
        latest_id: "t2",
        latest_role: "user",
        latest_at: timerEntries[1].at,
      }],
      workers: [],
      pending: [],
      pinned: [],
    });
    E.flushRAF();
    const html = E.superThread.innerHTML;
    assert.equal(html.includes("worker:run-batch-v2"), false, "main timeline never leaks raw worker prompt");
    assert.equal(html.includes("calico status"), false, "main timeline never leaks raw CLI command");
    assert.equal(html.includes("worker:sync-job"), false, "main timeline never leaks English worker prompt");
    assert.ok(html.includes('<span class="re-topic">数据入库批次</span><span class="re-snip">夜间构建批次</span>'), "topic + bracket title renders cleanly");
    const t1Re = E.superThread.querySelector('.msg.assistant[data-id="t1"] > .re');
    assert.ok(t1Re && t1Re.tagName === "BUTTON" && t1Re.dataset.openThread && t1Re.querySelector(".re-tail"), "multi-turn timer thread preserves clickable button + .re-tail count: " + t1Re?.outerHTML);
    assert.ok(html.includes('<span class="re-topic">夜间巡检</span><span class="re-snip">定时巡检</span>'), "topic + raw command collapses to topic · 定时巡检");
    assert.ok(html.includes('<span class="re-topic">每日晨报</span><span class="re-snip">定时巡检</span>'), "redundant topic+title falls back to topic · 定时巡检");
    assert.ok(html.includes('<span class="re-who">定时巡检</span>'), "untagged raw command collapses to 定时巡检");

    // Thread Drawer root quote also denoises timer prompt
    E.T.openThreadDrawer(t1Re.dataset.openThread, "t1");
    E.flushRAF();
    const tdHtml = E.tdList.innerHTML;
    assert.equal(tdHtml.includes("worker:run-batch-v2"), false, "Thread Drawer never leaks raw worker prompt");
    assert.ok(tdHtml.includes('<span class="re-who">定时巡检</span><span class="re-snip">夜间构建批次</span>'), "Thread Drawer renders denoised timer root quote");
  }

  // ─── 3. Historical message text-selection in-place quote (Calico + pending decision + User + bottom-most fallback) ───
  {
    const entries = [
      mkEntry("e1", "user", "请把历史划词原位引用和指标降字号做成零视觉破坏修补", { topic: "交互精修" }),
      mkEntry("e2", "calico", "已拍板：保留绿爪印与现网风格，仅做三项零破坏修补，并补齐双端截图验收。", {
        topic: "交互精修",
        options: ["按三项精准落地", "延后再看"],
        pick: { state: "picked", text: "按三项精准落地", at: "2026-12-17T09:03:00.000Z" },
      }),
      mkEntry("e3", "calico", "这条是历史待拍板卡片，正文也可以被划词原位引用而不误触选项提交。", {
        topic: "发布窗口",
        options: ["今晚发版", "明早发版"],
      }),
      mkEntry("e4", "calico", "这是最底末条消息，划词引用应当落入底部主输入框避免叠罗汉。", { topic: "发布窗口" }),
    ];
    const E = createEnv({ sayEntryId: "e951" });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e4",
      entries,
      workers: [],
      pending: [{ id: "e3", options: ["今晚发版", "明早发版"] }],
      pinned: [],
    });
    E.flushRAF();

    // 3a) Historical settled Calico card e2 opens borderless inline quote input
    assert.equal(E.T.openInlineQuoteComment(entries[1], "保留绿爪印与现网风格"), true);
    E.flushRAF();
    const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    const form2 = msg2.querySelector('form.reply-inline.is-comment.has-quote[data-inline-box="e2"]');
    assert.ok(form2, "mounts borderless .reply-inline.is-comment.has-quote");
    assert.equal(form2.querySelector(".ri-box"), null, "no boxed .ri-box wrapper (stays consistent with existing borderless comment input)");
    assert.equal(form2.querySelector(".ri-quote-txt")?.textContent, "“保留绿爪印与现网风格”");
    assert.ok(msg2.querySelector("details.reply-receipt .rr-ico"), "settled decision card preserves green paw icon");
    assert.equal(msg2.querySelector("details.reply-receipt .rr-lbl")?.textContent, "已选：");

    // 3b) Typing draft + re-selecting a new quote updates .ri-quote-txt in place without losing draft
    const ta2 = form2.querySelector('textarea[data-inline-input="e2"]');
    ta2.value = "确认下细节";
    E.fireDoc("input", { target: ta2 });
    assert.equal(E.T.openInlineQuoteComment(entries[1], "仅做三项零破坏修补"), true);
    E.flushRAF();
    assert.equal(msg2.querySelector(".ri-quote-txt")?.textContent, "“仅做三项零破坏修补”", "re-selection updates excerpt in place");
    assert.equal(msg2.querySelector('textarea[data-inline-input="e2"]').value, "确认下细节", "typed draft survives quote update");

    // 3c) Clicking × with active draft removes quote strip only & preserves draft
    E.clickOn(msg2.querySelector('[data-inline-quote-clear="e2"]'));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "e2", "clearing quote with non-empty draft keeps box open");
    assert.equal(msg2.querySelector(".ri-quote"), null, "quote strip removed");
    assert.equal(msg2.querySelector('textarea[data-inline-input="e2"]').value, "确认下细节", "draft preserved");

    // 3d) Re-apply quote & submit -> sends in_place=true + quote_text, renders .ir-quote alongside green paw 已回复：
    assert.equal(E.T.openInlineQuoteComment(entries[1], "补齐双端截图验收"), true);
    E.flushRAF();
    E.fireDoc("submit", { target: msg2.querySelector('form.reply-inline.is-comment[data-inline-box="e2"]') });
    await E.flushMicrotasks(24);
    E.flushRAF();
    const say2 = E.fetchLog.find((c) => c.url.includes("/api/super/say"));
    assert.ok(say2 && say2.body.in_place === true && say2.body.re === "e2" && say2.body.quote_text === "补齐双端截图验收",
      "inline quote submits in_place=true + re=e2 + quote_text");
    const rec2 = msg2.querySelector('button.inplace-receipt[data-focus-msg="e951"]');
    assert.ok(rec2 && rec2.querySelector(".rr-ico"), "in-place receipt keeps green brand paw");
    assert.equal(rec2.querySelector(".ir-lbl")?.textContent, "已回复：");
    assert.equal(rec2.querySelector(".ir-quote")?.textContent, "“补齐双端截图验收”");

    // 3e) Historical pending decision card e3: quote opens .is-comment without colliding with hidden decision inline box
    assert.equal(E.T.openInlineQuoteComment(entries[2], "正文也可以被划词原位引用"), true);
    E.flushRAF();
    const msg3 = E.superThread.querySelector('.msg.assistant[data-id="e3"]');
    const decBox3 = msg3.querySelector('.decision-wrap form.reply-inline[data-inline-box="e3"]');
    const cmtBox3 = msg3.querySelector('form.reply-inline.is-comment.has-quote[data-inline-box="e3"]');
    assert.ok(decBox3 && decBox3.hidden === true, "decision card supplement box stays hidden while quoting");
    assert.ok(cmtBox3 && cmtBox3.hidden === false, "in-place quote box opens cleanly below action bar");
    assert.equal(E.document.activeElement, cmtBox3.querySelector('textarea[data-inline-input="e3"]'), "focus lands on visible quote textarea, not hidden decision textarea");

    // 3f) Historical user message e1: opens in-place quote box, preserves draft on ×, closes when empty
    assert.equal(E.T.openInlineQuoteComment(entries[0], "零视觉破坏修补"), true);
    E.flushRAF();
    const mine1 = E.superThread.querySelector('.msg.user[data-id="e1"]').closest(".mine");
    const form1 = mine1.querySelector('form.reply-inline.is-comment.has-quote[data-inline-box="e1"]');
    assert.ok(form1, "historical user message opens in-place quote box");
    const ta1 = form1.querySelector('textarea[data-inline-input="e1"]');
    ta1.value = "顺便补充说明";
    E.fireDoc("input", { target: ta1 });
    E.clickOn(form1.querySelector('[data-inline-quote-clear="e1"]'));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "e1", "user message keeps inline box open when draft is non-empty");
    assert.ok(mine1.querySelector('form.reply-inline.is-comment[data-inline-box="e1"]'), "user inline form remains mounted with draft");
    // Now clear draft, re-quote, and click × -> closes cleanly
    ta1.value = "";
    E.fireDoc("input", { target: ta1 });
    assert.equal(E.T.openInlineQuoteComment(entries[0], "指标降字号"), true);
    E.flushRAF();
    E.clickOn(mine1.querySelector('[data-inline-quote-clear="e1"]'));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "empty-draft × closes user inline quote box cleanly");
    assert.equal(mine1.querySelector('form.reply-inline.is-comment'), null, "user inline form unmounted");

    // 3g) Bottom-most message e4 refuses inline quote so caller routes to bottom main composer
    assert.equal(E.T.canOpenInlineQuoteComment(entries[3]), false, "bottom-most message is ineligible for inline quote");
    assert.equal(E.T.openInlineQuoteComment(entries[3], "最底末条消息"), false, "bottom-most message routes to bottom composer");
  }

  console.log("ALL_SURGICAL_UX_POLISH_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("surgical ux polish test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
