package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestInlineReplySendFlashFix verifies the complete anti-flash and smooth
// transition contract for in-place comment sends:
//  1. Static CSS: no unconditional .inplace-receipt mount fade; one-shot
//     .inplace-receipt[data-just-sent="1"] uses pure-opacity cm-inplace-settle
//     starting at .45 (zero blank-void frame); folded .ip-older replies do not
//     replay; green paw + borderless 1px underline stay untouched.
//  2. First inline comment (0 -> 1): optimistic _pN receipt promotes to server
//     entry ID in-place (exact same rail/threadlet/button DOM nodes), keeping
//     .is-sending continuous across the HTTP->SSE gap into .is-processing, and
//     wrapping reactions without replaying entrance animation.
//  3. Multi-round folded rail (1 -> 2 .has-older): promotion, msg_states, and
//     Calico reply updates patch the folded rail in-place without DOM teardown.
//  4. Multiline inline comment collapse drives pure GPU translate3d FLIP on
//     follower rows below while keeping the commented card pixel-pinned.
//  5. Decision card bare .reply-receipt -> .reply-receipt-wrap upgrade strips
//     data-just-settled before re-parenting so cm-receipt-in never replays.
//  6. Rollback clears animation/pending gates so retry animates once, and
//     entries stay JSON-serializable with a 1500ms SSE-lag failsafe.
func TestInlineReplySendFlashFix(t *testing.T) {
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
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── 1. Static CSS & brand contracts ───
for (const [label, css] of [["web/app.css", cssSrc]]) {
  assert.equal(
    /\.inplace-receipt,\s*\n\s*\.inplace-reply\s*\{\s*animation:\s*reply-picked-in/.test(css),
    false,
    label + ": bare .inplace-receipt must NOT carry unconditional mount animation"
  );
  assert.ok(
    css.includes('.inplace-receipt[data-just-sent="1"] { animation: cm-inplace-settle 140ms var(--ease-out-expo, ease-out); }'),
    label + ": one-shot .inplace-receipt[data-just-sent=1] animation rule exists"
  );
  assert.ok(
    css.includes('.inplace-receipts.has-older > .ip-older .inplace-reply { animation: none; }'),
    label + ": folded .ip-older replies suppress replay animation"
  );
  const kfM = css.match(/@keyframes\s+cm-inplace-settle\s*\{([\s\S]*?)\n\}/);
  assert.ok(kfM, label + ": @keyframes cm-inplace-settle defined");
  assert.ok(kfM[1].includes("opacity: .45") && kfM[1].includes("opacity: 1"), label + ": cm-inplace-settle starts at .45 opacity (zero blank frame)");
  assert.equal(/translate|scale|opacity:\s*0\b/i.test(kfM[1]), false, label + ": cm-inplace-settle is pure non-zero opacity (no blank void or translate/scale)");

  // Brand red lines preserved
  const pawStart = css.indexOf("\n.inplace-receipt .rr-ico {");
  assert.ok(pawStart >= 0 && css.slice(pawStart, css.indexOf("}", pawStart)).includes("fill: var(--ok-muted)"), label + ": green paw preserved");
  const formStart = css.indexOf("\n.reply-inline.is-comment {");
  const formBody = css.slice(formStart, css.indexOf("}", formStart));
  assert.ok(formBody.includes("border: 0") && formBody.includes("border-radius: 12px") && formBody.includes("box-shadow: none"), label + ": borderless tinted paper inline comment style preserved");
  const rowStart = css.indexOf("\n.reply-inline.is-comment .ri-row {");
  assert.ok(css.slice(rowStart, css.indexOf("}", rowStart)).includes("border-bottom: 0"), label + ": inline comment row omits bottom hairline");
}

// ─── 2. Hand-rolled VM harness with accurate form/receipt heights & transform tracking ───
function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-17T10:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const viewportHeight = opts.viewportHeight || 520;
  const baseRowH = opts.baseRowH || 100;
  const formH = opts.formH || 30;
  const receiptH = opts.receiptH || 28;
  const fetchLog = [];
  const flipEvents = [];
  let superThread = null;
  let scroller = null;

  function escAttr(s) { return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }
  function decodeAttr(s) { return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&"); }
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
        if (cur && cur.children.length === 0) {
          cur._textOnly = (cur._textOnly || "") + m[2];
          if (cur.tagName === "TEXTAREA") cur.value = cur._textOnly;
        }
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
      if (isClose) { if (stack.length > 1) stack.pop(); continue; }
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
      if (!part || part.includes(":hover")) continue;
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
  function rowHeightOf(row) {
    if (!row) return baseRowH;
    if (row.classList?.contains("reply-inline") && row.classList?.contains("is-comment")) return formH;
    if (row.classList?.contains("decision-wrap")) return 54;
    if (row.classList?.contains("reply-receipt") || row.classList?.contains("reply-receipt-wrap")) return 28;
    if (row.classList?.contains("time-sep") || row.classList?.contains("day-sep")) return 24;
    const forms = collect(row, (n) => n.tagName === "FORM" && n.classList?.contains("reply-inline") && n.classList?.contains("is-comment") && !n.hidden);
    const rails = collect(row, (n) => n.classList?.contains("inplace-receipts"));
    const railExtra = rails.reduce((acc, r) => acc + (r.classList.contains("has-older") ? 56 : receiptH), 0);
    const decs = collect(row, (n) => n.classList?.contains("decision-wrap"));
    const recs = collect(row, (n) => n.classList?.contains("reply-receipt") || n.classList?.contains("reply-receipt-wrap"));
    return baseRowH + forms.length * formH + railExtra + decs.length * 54 + (recs.length ? 28 : 0);
  }
  function rowTopAndHeight(target) {
    if (!superThread) return { top: 0, height: baseRowH };
    if (target.classList?.contains("reply-inline") && target.classList?.contains("is-comment")) {
      const row = target.closest(".say, .mine");
      const r = row ? rowTopAndHeight(row) : { top: 0, height: baseRowH };
      return { top: r.top + r.height - formH, height: formH };
    }
    if (target.classList?.contains("decision-wrap")) {
      const row = target.closest(".say, .mine");
      const r = row ? rowTopAndHeight(row) : { top: 0, height: baseRowH };
      return { top: r.top + r.height - 54, height: 54 };
    }
    const rows = superThread.children || [];
    let row = target;
    if (!rows.includes(row)) row = target.closest(".say, .mine, .unread-sep, .time-sep, .day-sep");
    let y = 0;
    for (const r of rows) {
      const h = rowHeightOf(r);
      if (r === row) return { top: y, height: h };
      y += h + 20;
    }
    return { top: 0, height: baseRowH };
  }
  function totalThreadHeight() {
    if (!superThread) return viewportHeight;
    let y = 0;
    for (const r of superThread.children || []) y += rowHeightOf(r) + 20;
    return Math.max(viewportHeight, y);
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _transform = "", _transition = "";
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      _scrollTop: 0, clientHeight: viewportHeight, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      style: {
        opacity: "", overflowAnchor: "", willChange: "", width: "", height: "", overflow: "",
        get transform() { return _transform; },
        set transform(v) {
          _transform = String(v || "");
          if (_transform.startsWith("translate3d(")) {
            flipEvents.push({ row: el.querySelector?.(".msg")?.dataset?.id || el.className, transform: _transform, transition: _transition });
          }
        },
        get transition() { return _transition; },
        set transition(v) { _transition = String(v || ""); },
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) {
          styles.delete(k);
          if (k === "transform") _transform = "";
          if (k === "transition") _transition = "";
        },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return rowHeightOf(el); },
      get scrollHeight() {
        if (el.id === "super-scroller" || el.id === "super-thread") return totalThreadHeight();
        return Math.max(el.clientHeight, (el.children.length || 1) * baseRowH);
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "super-thread" || cur.id === "v-calico" || cur === doc.body) return true;
          cur = cur.parentElement;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get previousElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx > 0 ? p.children[idx - 1] : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() { return el.children.length ? el.children.map((c) => c.textContent).join("") : (el._textOnly || ""); },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : (el._textOnly || ""); },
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
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.appendChild(sub); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.insertBefore(sub, ref); return child; }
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
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") el.title = sv;
        if (k === "hidden") el.hidden = true;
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
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k === "hidden") el.hidden = false;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) { let cur = el; while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; } return null; },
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
      dispatchEvent(ev) { for (const fn of [...(listeners.get(ev.type) || [])]) fn(ev); },
      getAnimations() { return []; },
      scrollTo(arg) { el.scrollTop = typeof arg === "object" ? Number(arg.top) : Number(arg); },
      getBoundingClientRect() {
        if (el.id === "super-scroller") {
          return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        }
        const geom = rowTopAndHeight(el);
        const top = geom.top - scroller.scrollTop;
        return { top, bottom: top + geom.height, left: 40, right: 560, width: 520, height: geom.height };
      },
      focus() { doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = doc.body; },
      setSelectionRange() {},
      scrollIntoView() {},
      showModal() { el.open = true; },
      close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
    });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      els.set(sel, makeEl(id, sel.includes("input") ? "TEXTAREA" : "DIV"));
    }
    return els.get(sel);
  };
  const docBody = makeEl("doc-body", "BODY");
  const docEl = makeEl("doc-html", "HTML");
  docEl.appendChild(docBody);
  const vCalico = getEl("#v-calico");
  scroller = makeEl("super-scroller", "DIV");
  scroller.className = "viewer chatbg";
  superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const superJump = getEl("#super-jump");
  superJump.hidden = true;
  superJump.getBoundingClientRect = () => ({ top: viewportHeight - 40, bottom: viewportHeight - 12, left: 250, right: 350, width: 100, height: 28 });
  superJump.appendChild(makeEl("super-jump-badge", "SPAN"));
  docBody.appendChild(vCalico);
  docBody.appendChild(superJump);
  for (const s of [
    "#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view",
    "#thread-drawer", "#td-body", "#td-list", "#td-title", "#td-meta", "#td-locate-root",
    "#td-input", "#td-send", "#td-workers", "#td-target", "#td-target-text", "#td-target-reset",
    "#td-close", "#td-scrim", "#td-handle", "#td-widen", "#np-threads-cnt", "#calico-threads-list",
    "#worker-drawer",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) docBody.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#thread-drawer").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const doc = {
    head: makeEl("head", "HEAD"),
    body: docBody,
    documentElement: docEl,
    activeElement: docBody,
    hidden: false,
    visibilityState: "visible",
    hasFocus: () => true,
    getElementById: (id) => walk(docEl, (n) => n.id === id),
    querySelector: (sel) => {
      if (sel === "#unread-sep") return walk(docEl, (n) => n.id === "unread-sep");
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",") && !sel.includes(">")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(docEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll: (sel) => collect(docEl, (n) => matchesSimple(n, sel)),
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createTextNode: (txt) => { const n = makeEl("", "#TEXT"); n._textOnly = String(txt ?? ""); return n; },
    createDocumentFragment: () => makeEl("", "FRAGMENT"),
    addEventListener: (type, fn) => { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener: (type, fn) => { const a = docListeners.get(type); if (a) docListeners.set(type, a.filter((f) => f !== fn)); },
  };

  const storage = new Map([["calico.lang", JSON.stringify("zh")]]);
  let nextSayHandler = opts.sayHandler || ((body) => Promise.resolve({ ok: true, entry: opts.sayEntryId || "e900" }));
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
    window: null, self: null, globalThis: null, document: doc,
    console, setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((x) => x.id !== id); },
    performance: { now: () => fakeNow },
    Date: FakeDate,
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => { storage.set(k, String(v)); },
      removeItem: (k) => { storage.delete(k); },
    },
    sessionStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    location: { protocol: "http:", host: "127.0.0.1:7788", hostname: "127.0.0.1", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico", reload() {} },
    history: { replaceState() {}, pushState() {} },
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    CSS: { escape: (s) => String(s), supports: () => true },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: (el) => ({ transform: el?.style?.transform || "none", display: el?.hidden ? "none" : "block", getPropertyValue: () => "" }),
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 1, scrollTo() {}, confirm: () => true,
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const a = winListeners.get(t); if (a) winListeners.set(t, a.filter((f) => f !== fn)); },
    dispatchEvent: () => {},
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    ResizeObserver: class FakeRO { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class FakeIO { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class FakeMO { observe() {} disconnect() {} },
    AbortController: class FakeAC { constructor() { this.signal = {}; } abort() {} },
    URL, URLSearchParams, Map, Set, WeakMap, WeakSet, Promise, JSON, Math, RegExp, Array, Object, String, Number, Boolean, Error, TypeError,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      const body = init.body ? JSON.parse(init.body) : null;
      fetchLog.push({ url: u, method: init.method || "GET", body });
      if (u.includes("/api/super/say")) {
        const res = await nextSayHandler(body);
        if (res && res.error) {
          return { ok: false, status: 500, headers: { get: () => "application/json" }, json: async () => ({ error: res.error }), text: async () => JSON.stringify({ error: res.error }) };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => res, text: async () => JSON.stringify(res) };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    },
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });
  const hook =
    "  globalThis.__T = { setView: (v) => { view = v; }, applyLiveSuper, renderSuper, patchInPlaceReceiptsInPlace, patchDecisionWrapInPlace, " +
    "getPendingSays: () => pendingSays, getSup: () => sup, " +
    "getInline: () => ({ openId: openInlineDecisionId || '', replyEntry: replyTo?.entry || '' }) };\n})();\n";
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), "app.js ends with boot()");
  const patchedApp = appSrc.replace(marker, hook);
  vm.runInContext(patchedApp, ctx, { filename: "app.js" });
  ctx.__T.setView("calico");

  return {
    ctx, doc, superThread, scroller, fetchLog, flipEvents,
    T: ctx.__T,
    setSayHandler(fn) { nextSayHandler = fn; },
    flushRAF() {
      for (let g = 0; g < 12 && rafQueue.length; g++) {
        const q = rafQueue; rafQueue = [];
        for (const r of q) r.fn(fakeNow);
      }
    },
    async flushMicrotasks(n = 10) { for (let i = 0; i < n; i++) await Promise.resolve(); },
    advanceTime(ms) {
      const target = fakeNow + ms;
      while (true) {
        let nextId = null, nextDue = Infinity;
        for (const [id, rec] of timers.entries()) {
          if (rec.due <= target && rec.due < nextDue) { nextDue = rec.due; nextId = id; }
        }
        if (nextId === null) break;
        const rec = timers.get(nextId);
        timers.delete(nextId);
        fakeNow = rec.due;
        rec.fn();
      }
      fakeNow = target;
    },
    fireDoc(type, ev) {
      const e = Object.assign({ type, defaultPrevented: false, propagationStopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.propagationStopped = true; } }, ev);
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
    clickOn(target) {
      const e = { type: "click", target, button: 0, detail: 1, defaultPrevented: false, propagationStopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.propagationStopped = true; } };
      let cur = target;
      while (cur && !e.propagationStopped) { cur.dispatchEvent(e); cur = cur.parentElement; }
      if (!e.propagationStopped) {
        for (const fn of [...(docListeners.get("click") || [])]) fn(e);
      }
      return e;
    },
  };
}

function mkEntry(id, role, text, extra = {}) {
  return Object.assign({ id, role, text, at: "2026-12-17T09:00:00.000Z" }, extra);
}
function baseFeed(n = 10) {
  const out = [];
  for (let i = 1; i <= n; i++) out.push(mkEntry("e" + i, i % 2 ? "user" : "calico", (i % 2 ? "问题 " : "回答 ") + i));
  return out;
}
function liveSup(entries, extra = {}) {
  return Object.assign({ router: { alive: true, status: "idle" }, last_read_entry_id: entries[entries.length - 1].id, entries, workers: [], pending: [], pinned: [], msg_states: {} }, extra);
}
function scrollToCard(E, id) {
  E.advanceTime(2500);
  const msg = E.superThread.querySelector('.msg.assistant[data-id="' + id + '"]');
  const docTop = msg.getBoundingClientRect().top + E.scroller.scrollTop;
  E.scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
  E.scroller.scrollTop = Math.max(0, docTop - 40);
  E.scroller.dispatchEvent({ type: "scroll" });
  E.advanceTime(250);
  return msg;
}

(async () => {
  // ─── 2. First inline comment (0 -> 1): zero DOM teardown on promotion, continuous paw, reaction wrap ───
  {
    const entries = baseFeed(10);
    let resolveSay = null;
    const E = createEnv({
      viewportHeight: 360,
      formH: 72,
      sayHandler: () => new Promise((r) => { resolveSay = r; }),
    });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    const msg4 = scrollToCard(E, "e4");
    const y0 = msg4.getBoundingClientRect().top;

    // Open comment box and type multiline comment
    E.clickOn(msg4.querySelector('.msg-acts .re-btn[data-re="e4"]'));
    E.flushRAF();
    const form = msg4.querySelector('form.reply-inline.is-comment[data-inline-box="e4"]');
    assert.ok(form, "inline comment form opened");
    const ta = form.querySelector('[data-inline-input="e4"]');
    ta.value = "第一行\n第二行\n第三行多行评论";
    E.fireDoc("input", { target: ta });

    // Submit: optimistic receipt mounts immediately with data-just-sent="1" + is-sending
    E.flipEvents.length = 0;
    E.fireDoc("submit", { target: form });
    await E.flushMicrotasks(5);
    E.flushRAF();

    const rail1 = msg4.querySelector(":scope > .inplace-receipts");
    const tl1 = rail1?.querySelector(":scope > .inplace-threadlet");
    const btn1 = tl1?.querySelector("button.inplace-receipt");
    assert.ok(rail1 && tl1 && btn1, "optimistic rail/threadlet/button mounted");
    assert.equal(btn1.getAttribute("data-just-sent"), "1", "newly submitted receipt carries one-shot data-just-sent=1");
    assert.equal(btn1.classList.contains("is-sending"), true, "optimistic receipt starts in is-sending");
    const localFocus = btn1.getAttribute("data-focus-msg");
    assert.ok(localFocus.startsWith("_p"), "optimistic focus id is local _pN: " + localFocus);
    assert.equal(msg4.getBoundingClientRect().top, y0, "commented card stays pixel-pinned");
    // Multiline height drop (72 -> 28 = 44px) triggered pure GPU FLIP on follower rows below!
    assert.ok(E.flipEvents.some((ev) => ev.transform.startsWith("translate3d(0, ") && ev.transform !== "translate3d(0, 0, 0)"), "multiline collapse triggers GPU translate3d FLIP on follower rows");
    assert.ok(E.flipEvents.some((ev) => ev.transform === "translate3d(0, 0, 0)"), "GPU FLIP animates cleanly to translate3d(0, 0, 0)");

    // Server HTTP /api/super/say returns e900 BEFORE SSE arrives
    resolveSay({ ok: true, entry: "e900" });
    await E.flushMicrotasks(15);
    E.flushRAF();

    // Pending entry stays plain JSON-serializable (no circular Timeout attached)
    assert.doesNotThrow(() => JSON.stringify(E.T.getPendingSays()), "pendingSays stays JSON-serializable");

    // Exact same DOM nodes reused in place across _p1 -> e900 promotion!
    assert.equal(msg4.querySelector(":scope > .inplace-receipts"), rail1, "rail DOM node reused across HTTP promotion");
    assert.equal(rail1.querySelector(":scope > .inplace-threadlet"), tl1, "threadlet DOM node reused across HTTP promotion");
    assert.equal(msg4.querySelector("button.inplace-receipt"), btn1, "button DOM node reused across HTTP promotion (zero flash/replay)");
    assert.equal(btn1.getAttribute("data-focus-msg"), "e900", "button data-focus-msg promoted in-place to e900");
    assert.equal(tl1.getAttribute("data-focus-msg"), "e900", "threadlet data-focus-msg promoted in-place to e900");
    assert.equal(btn1.classList.contains("is-sending"), true, "is-sending stays continuous while awaiting SSE (zero paw blink)");

    // SSE delivers persisted e900 + processing msg_state -> seamless is-sending -> is-processing on same node
    const serverE900 = mkEntry("e900", "user", "第一行\n第二行\n第三行多行评论", { in_place: true, re: { entry: "e4", who: "Calico", text: "回答 4" } });
    E.T.applyLiveSuper(liveSup([...entries, serverE900], { msg_states: { e900: { state: "processing" } } }));
    E.flushRAF();
    assert.equal(msg4.querySelector("button.inplace-receipt"), btn1, "SSE reconciliation preserves exact button node");
    assert.equal(btn1.classList.contains("is-sending"), false, "is-sending clears on SSE");
    assert.equal(btn1.classList.contains("is-processing"), true, "is-processing activates synchronously on same node");

    // 260ms cleanup timer strips data-just-sent from promoted e900
    E.advanceTime(280);
    assert.equal(btn1.getAttribute("data-just-sent"), null, "data-just-sent cleaned up after settle window");

    // Reaction arrives on e900 -> button is wrapped into .inplace-receipt-row WITHOUT recreating button
    const serverE900React = Object.assign({}, serverE900, { reactions: [{ kind: "ack", by: "calico" }] });
    E.T.applyLiveSuper(liveSup([...entries, serverE900React], { msg_states: {} }));
    E.flushRAF();
    assert.equal(msg4.querySelector(".inplace-receipt-row > button.inplace-receipt"), btn1, "reaction wrap reuses exact live button node");
    assert.equal(btn1.getAttribute("data-just-sent"), null, "reaction wrap never re-arms data-just-sent");
  }

  // ─── 3. Second inline comment (1 -> 2 folded .has-older rail): zero teardown on promotion/SSE/reply ───
  {
    const entries = [
      ...baseFeed(10),
      mkEntry("e800", "user", "首轮已有评论", { in_place: true, re: { entry: "e6", who: "Calico", text: "回答 6" } }),
    ];
    let resolveSay = null;
    const E = createEnv({
      viewportHeight: 360,
      formH: 38,
      sayHandler: () => new Promise((r) => { resolveSay = r; }),
    });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    const msg6 = scrollToCard(E, "e6");

    E.clickOn(msg6.querySelector('.msg-acts .re-btn[data-re="e6"]'));
    E.flushRAF();
    const form = msg6.querySelector('form.reply-inline.is-comment[data-inline-box="e6"]');
    const ta = form.querySelector('[data-inline-input="e6"]');
    ta.value = "第二轮追评";
    E.fireDoc("input", { target: ta });
    E.fireDoc("submit", { target: form });
    await E.flushMicrotasks(5);
    E.flushRAF();

    const wrap = msg6.querySelector(":scope > .inplace-receipts.has-older");
    const moreBtn = wrap?.querySelector(":scope > button.ip-more");
    const olderBtn = wrap?.querySelector(".ip-older button.inplace-receipt");
    const latestTl = wrap?.querySelector(":scope > .inplace-threadlet");
    const latestBtn = latestTl?.querySelector("button.inplace-receipt");
    assert.ok(wrap && moreBtn && olderBtn && latestBtn, "2nd comment builds folded .has-older rail");
    assert.equal(olderBtn.getAttribute("data-just-sent"), null, "older folded receipt never gets data-just-sent");
    assert.equal(latestBtn.getAttribute("data-just-sent"), "1", "new latest receipt gets one-shot data-just-sent=1");

    // HTTP promotion _pN -> e901
    resolveSay({ ok: true, entry: "e901" });
    await E.flushMicrotasks(15);
    E.flushRAF();
    assert.equal(msg6.querySelector(":scope > .inplace-receipts.has-older"), wrap, "folded .has-older rail preserved on HTTP promotion");
    assert.equal(wrap.querySelector(":scope > button.ip-more"), moreBtn, "ip-more button preserved on HTTP promotion");
    assert.equal(wrap.querySelector(":scope > .inplace-threadlet"), latestTl, "latest threadlet preserved on HTTP promotion");
    assert.equal(latestTl.querySelector("button.inplace-receipt"), latestBtn, "latest button preserved on HTTP promotion");
    assert.equal(latestBtn.getAttribute("data-focus-msg"), "e901", "folded latest focus id promoted in-place");

    // SSE delivers e901 (queued) + Calico reply e902 -> still exact same DOM nodes!
    const e901 = mkEntry("e901", "user", "第二轮追评", { in_place: true, re: { entry: "e6", who: "Calico", text: "回答 6" } });
    const e902 = mkEntry("e902", "calico", "收到第二轮追评", { re: { entry: "e901", who: "你", text: "第二轮追评" } });
    E.T.applyLiveSuper(liveSup([...entries, e901], { msg_states: { e901: { state: "queued" } } }));
    E.flushRAF();
    assert.equal(msg6.querySelector(":scope > .inplace-receipts.has-older"), wrap, "folded rail preserved on SSE msg_state");
    assert.equal(wrap.querySelector(":scope > .inplace-threadlet")?.querySelector("button.inplace-receipt"), latestBtn, "latest button preserved on SSE msg_state");
    assert.equal(latestBtn.classList.contains("is-queued"), true, "is-queued applied in-place");

    E.T.applyLiveSuper(liveSup([...entries, e901, e902], { msg_states: {} }));
    E.flushRAF();
    assert.equal(msg6.querySelector(":scope > .inplace-receipts.has-older"), wrap, "folded rail preserved when Calico reply arrives");
    assert.equal(wrap.querySelector(":scope > .inplace-threadlet")?.querySelector("button.inplace-receipt"), latestBtn, "latest button preserved when Calico reply arrives");
    assert.ok(latestTl.querySelector('a.inplace-reply[data-goto="e902"]'), "Calico reply link appended inside preserved threadlet");
  }

  // ─── 4. Decision card .reply-receipt -> .reply-receipt-wrap strips data-just-settled before re-parenting ───
  {
    const entries = [
      mkEntry("e1", "user", "开始"),
      mkEntry("e2", "calico", "选哪个方案？", { options: ["方案 A", "方案 B"] }),
      mkEntry("e3", "calico", "补充说明"),
    ];
    let resolveSay = null;
    const E = createEnv({
      viewportHeight: 360,
      sayHandler: () => new Promise((r) => { resolveSay = r; }),
    });
    E.T.applyLiveSuper(liveSup(entries, { pending: [{ id: "e2", options: ["方案 A", "方案 B"] }], hasPending: true }));
    E.flushRAF();
    const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    E.clickOn(msg2.querySelector('[data-toggle-inline="e2"]'));
    E.flushRAF();
    const form = msg2.querySelector('form.reply-inline[data-inline-box="e2"]');
    const ta = form.querySelector('[data-inline-input="e2"]');
    ta.value = "按方案 A 补充执行";
    E.fireDoc("input", { target: ta });
    E.fireDoc("submit", { target: form });
    await E.flushMicrotasks(5);
    E.flushRAF();

    const rec = msg2.querySelector("details.reply-receipt");
    assert.ok(rec, "decision custom reply mounts bare details.reply-receipt");
    assert.equal(rec.getAttribute("data-just-settled"), "1", "bare receipt initially carries data-just-settled=1");

    // Within 200ms (still inside 440ms settle window), SSE arrives with queued msg_state wrapping into .reply-receipt-wrap
    resolveSay({ ok: true, entry: "e910" });
    await E.flushMicrotasks(10);
    const e2Picked = mkEntry("e2", "calico", "选哪个方案？", { options: ["方案 A", "方案 B"], pick: { state: "custom", entry: "e910", text: "按方案 A 补充执行", in_place: true, at: "2026-12-17T10:00:00.000Z" } });
    const e910 = mkEntry("e910", "user", "按方案 A 补充执行", { in_place: true, re: { entry: "e2", who: "Calico", text: "选哪个方案？" } });
    E.T.applyLiveSuper(liveSup([entries[0], e2Picked, entries[2], e910], { paused: true, msg_states: { e2: { state: "queued", reason: "paused" } } }));
    E.flushRAF();

    const wrap = msg2.querySelector(".reply-receipt-wrap");
    assert.ok(wrap, "receipt upgraded to .reply-receipt-wrap when msg_state arrives");
    assert.equal(wrap.querySelector("details.reply-receipt"), rec, "exact <details> node preserved across wrap");
    assert.equal(rec.getAttribute("data-just-settled"), null, "data-just-settled cleared before re-parenting so cm-receipt-in never replays");
  }

  // ─── 5. Rollback clears gates for retry + 1500ms SSE-lag failsafe clears is-sending ───
  {
    const entries = baseFeed(10);
    const E = createEnv({
      viewportHeight: 360,
      sayHandler: () => Promise.resolve({ error: "network down" }),
    });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    const msg4 = scrollToCard(E, "e4");
    E.clickOn(msg4.querySelector('.msg-acts .re-btn[data-re="e4"]'));
    E.flushRAF();
    const form = msg4.querySelector('form.reply-inline.is-comment[data-inline-box="e4"]');
    const ta = form.querySelector('[data-inline-input="e4"]');
    ta.value = "先失败再重试";
    E.fireDoc("input", { target: ta });
    E.fireDoc("submit", { target: form });
    await E.flushMicrotasks(15);
    E.flushRAF();
    assert.equal(msg4.querySelector(".inplace-receipts"), null, "failed send rolls back optimistic receipt");

    // Retry succeeds without SSE arriving: data-just-sent=1 plays once and 1500ms failsafe clears is-sending
    E.setSayHandler(() => Promise.resolve({ ok: true, entry: "e920" }));
    E.clickOn(msg4.querySelector('.msg-acts .re-btn[data-re="e4"]'));
    E.flushRAF();
    const form2 = msg4.querySelector('form.reply-inline.is-comment[data-inline-box="e4"]');
    E.fireDoc("submit", { target: form2 });
    await E.flushMicrotasks(15);
    E.flushRAF();
    const btn = msg4.querySelector('button.inplace-receipt[data-focus-msg="e920"]');
    assert.ok(btn, "retried comment promoted to e920");
    assert.equal(btn.getAttribute("data-just-sent"), "1", "retried comment gets one-shot data-just-sent=1");
    assert.equal(btn.classList.contains("is-sending"), true, "is-sending held briefly awaiting SSE");
    E.advanceTime(1600);
    E.flushRAF();
    assert.equal(btn.classList.contains("is-sending"), false, "1500ms SSE-lag failsafe clears is-sending cleanly");
  }

  console.log("ALL_INLINE_REPLY_SEND_FLASH_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("inline reply send flash test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
