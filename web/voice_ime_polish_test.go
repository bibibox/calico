package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestVoiceIMEPolishContracts verifies lightweight voice-input & IME support across
// web/app.js and web/app.css:
//  1. Unfocused global text paste 3-tier routing priority (inline > thread drawer > main)
//  2. No hijack when an editable element is focused, a modal/dialog/search/rename is open,
//     or the clipboard contains image/file attachments
//  3. Unified IME Enter guard (isComposing, keyCode===229, composingFlag, 80ms post-compositionend)
//     across all 3 composers (main, thread drawer, in-place comment)
//  4. Long-text compositionend/paste/input height sync, send-button state refresh, and
//     localStorage draft persistence + reload recovery
//  5. Mobile PWA zero-extra-tap synchronous focus in click gesture stack + multiline CSS caps
func TestVoiceIMEPolishContracts(t *testing.T) {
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

const webAppSrc = fs.readFileSync(process.argv[1], "utf8");
const webCssSrc = fs.readFileSync(process.argv[2], "utf8");
const webThreadSrc = fs.readFileSync(process.argv[3], "utf8");
const rootDir = path.resolve(process.cwd(), "..");
const webHtmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── 1. Static CSS & HTML guardrails (no extra mic button / ASR modal; mobile multiline caps; --kb-inset intact) ───
assert.equal(/id="[^"]*mic[^"]*"|data-voice-btn|voice-confirm-modal/i.test(webHtmlSrc), false, "HTML must not add mic buttons or ASR confirm modals");
for (const [label, css] of [["web/app.css", webCssSrc]]) {
  assert.ok(css.includes("@property --kb-inset"), label + ": preserves --kb-inset token contract");
  assert.ok(css.includes(".app > .main, .side-drawer { padding-top: var(--kb-top, 0px); padding-bottom: var(--kb-inset, 0px); }"), label + ": preserves --kb-inset layout rule");
  assert.ok(css.includes(".app.is-kb-open .td-ta { max-block-size: min(104px, 24dvh); }"), label + ": caps iPad keyboard-open thread drawer textarea height");
  assert.ok(css.includes(".app.is-kb-open .td-ta { max-block-size: min(56px, 22dvh); }"), label + ": caps ultra-short landscape thread drawer textarea height");
  assert.ok(css.includes("align-self: flex-end;"), label + ": anchors capsule send/attach buttons to bottom edge on multiline voice input");
}

function makeStorage(seed = null) {
  const map = new Map(seed ? Object.entries(seed) : []);
  return {
    _map: map,
    getItem(k) { return map.has(k) ? map.get(k) : null; },
    setItem(k, v) { map.set(String(k), String(v)); },
    removeItem(k) { map.delete(String(k)); },
    clear() { map.clear(); },
    snapshot() { return Object.fromEntries(map.entries()); },
  };
}

function createHarness(appSrc, opts = {}) {
  let fakeNow = opts.startNow || Date.parse("2026-12-17T09:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const storage = opts.storage || makeStorage();
  const fetchCalls = [];
  let isNarrow = !!opts.narrow;
  let coarse = !!opts.coarse;
  let fieldSizingSupported = !!opts.fieldSizing;

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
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
        if (cur) {
          const decoded = decodeAttr(m[2]);
          cur._textOnly = (cur._textOnly || "") + decoded;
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
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "RECT";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        node.setAttribute(k, v);
        if (k === "disabled") node.disabled = true;
        if (k === "hidden") node.hidden = true;
        if (k === "open") node.open = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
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
        } else {
          const k = am.trim();
          if (k === "open") { if (!node.open && !node.hasAttribute("open")) ok = false; }
          else if (k === "hidden") { if (!node.hidden && !node.hasAttribute("hidden")) ok = false; }
          else if (!node.hasAttribute(k)) ok = false;
        }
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

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const e = makeEl(id, sel.includes("input") ? "TEXTAREA" : "DIV");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  const bodyEl = makeEl("body", "BODY");
  const rootEl = makeEl("html", "HTML");
  rootEl.appendChild(bodyEl);
  const doc = {
    head: makeEl("head", "HEAD"),
    documentElement: rootEl,
    body: bodyEl,
    title: "Calico",
    hidden: false,
    visibilityState: "visible",
    activeElement: bodyEl,
    hasFocus: () => true,
    getElementById: (id) => walk(bodyEl, (n) => n.id === id) || els.get("#" + id) || null,
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
    createDocumentFragment: () => makeEl("", "FRAGMENT"),
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const l = docListeners.get(type);
      if (l) docListeners.set(type, l.filter((x) => x !== fn));
    },
    dispatchEvent(ev) {
      const e = {
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        stopImmediatePropagation() {},
        target: ev.target || doc.activeElement || bodyEl,
        currentTarget: doc,
        ...ev,
      };
      for (const fn of [...(docListeners.get(e.type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (els.has(sel)) return els.get(sel);
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",") && !sel.includes(":")) {
        return getEl(sel);
      }
      return walk(bodyEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) {
      const res = collect(bodyEl, (n) => matchesSimple(n, sel));
      return res;
    },
  };

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _val = "";
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      _className: "", _textOnly: "",
      type: tagName === "INPUT" ? "text" : "",
      hidden: false, inert: false, disabled: false, readOnly: false, open: false, checked: false,
      isContentEditable: false, tabIndex: 0, title: "", href: "",
      dataset: {}, children: [], parentElement: null, _files: [],
      selectionStart: 0, selectionEnd: 0,
      scrollTop: 0, clientHeight: 500, clientWidth: 420, offsetWidth: 420,
      get value() { return _val; },
      set value(v) { _val = String(v ?? ""); },
      get scrollHeight() {
        if (el.tagName === "TEXTAREA") {
          const lines = Math.max(1, String(_val || "").split("\n").length, Math.ceil(String(_val || "").length / 26));
          return Math.max(36, lines * 24 + 12);
        }
        return Math.max(el.clientHeight, (el.children.length || 1) * 100);
      },
      get offsetHeight() {
        if (el.tagName === "TEXTAREA") return el.scrollHeight;
        return 80;
      },
      isConnected: true,
      style: {
        height: "", width: "", transform: "", opacity: "", transition: "", maxHeight: "", minHeight: "36px",
        lineHeight: "24px", boxSizing: "border-box", paddingTop: "6px", paddingBottom: "6px",
        paddingLeft: "10px", paddingRight: "10px", borderTopWidth: "0px", borderBottomWidth: "0px",
        borderLeftWidth: "0px", borderRightWidth: "0px", borderStyle: "none", fontFamily: "sans-serif",
        fontSize: "14px", fontWeight: "400", fontStyle: "normal", letterSpacing: "0px", textIndent: "0px",
        wordBreak: "normal", overflowWrap: "break-word", whiteSpace: "pre-wrap",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      classList: null,
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML || "").join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch.parentElement && ch.parentElement.children) {
          const i = ch.parentElement.children.indexOf(ch);
          if (i >= 0) ch.parentElement.children.splice(i, 1);
        }
        ch.parentElement = el;
        el.children.push(ch);
        return ch;
      },
      append(...nodes) { for (const n of nodes) if (n && typeof n === "object") el.appendChild(n); },
      prepend(...nodes) { for (const n of nodes.reverse()) if (n && typeof n === "object") { n.parentElement = el; el.children.unshift(n); } },
      insertBefore(n, ref) {
        if (!n) return n;
        const idx = ref ? el.children.indexOf(ref) : -1;
        n.parentElement = el;
        if (idx >= 0) el.children.splice(idx, 0, n);
        else el.children.push(n);
        return n;
      },
      replaceChildren(...nodes) { el.children = []; el.append(...nodes); },
      after() {},
      removeChild(ch) {
        const i = el.children.indexOf(ch);
        if (i >= 0) el.children.splice(i, 1);
        ch.parentElement = null;
        return ch;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "id") { el.id = String(v); els.set("#" + v, el); }
        else if (k === "class") el.classList._setFromString(v);
        else if (k === "hidden") el.hidden = true;
        else if (k === "open") el.open = true;
        else if (k === "contenteditable") el.isContentEditable = (v === "" || v === "true" || v === "plaintext-only");
        else if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[camel] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (camel in el.dataset) return el.dataset[camel];
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        if (k === "open") el.open = false;
      },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatchEvent(ev) {
        const e = {
          defaultPrevented: false,
          bubbles: !!ev.bubbles,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() { this._stopped = true; },
          stopImmediatePropagation() { this._stopped = true; },
          target: ev.target || el,
          currentTarget: el,
          ...ev,
        };
        for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
        if (e.bubbles && !e._stopped) {
          let p = el.parentElement;
          while (p && !e._stopped) {
            for (const fn of [...(p._listeners?.get(e.type) || [])]) fn({ ...e, currentTarget: p, preventDefault() { e.preventDefault(); }, stopPropagation() { e.stopPropagation(); } });
            p = p.parentElement;
          }
          if (!e._stopped) {
            for (const fn of [...(docListeners.get(e.type) || [])]) fn(e);
          }
        }
        return e;
      },
      _listeners: listeners,
      querySelector(s) { return walk(el, (n) => matchesSimple(n, s)); },
      querySelectorAll(s) { return collect(el, (n) => matchesSimple(n, s)); },
      matches(s) { return matchesSimple(el, s); },
      closest(s) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, s)) return cur; cur = cur.parentElement; }
        return null;
      },
      contains(n) {
        let cur = n;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      setRangeText(rep, start = el.selectionStart, end = el.selectionEnd, mode = "end") {
        const s = Math.max(0, Math.min(el.value.length, Number(start) || 0));
        const e = Math.max(s, Math.min(el.value.length, Number(end) || 0));
        const r = String(rep ?? "");
        el.value = el.value.slice(0, s) + r + el.value.slice(e);
        if (mode === "end") { el.selectionStart = s + r.length; el.selectionEnd = s + r.length; }
      },
      setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
      focus() {
        el._focusCount = (el._focusCount || 0) + 1;
        doc.activeElement = el;
        el.dispatchEvent({ type: "focusin", bubbles: true, target: el });
      },
      blur() {
        if (doc.activeElement === el) {
          doc.activeElement = bodyEl;
          el.dispatchEvent({ type: "blur", bubbles: false, target: el });
          el.dispatchEvent({ type: "focusout", bubbles: true, target: el });
        }
      },
      requestSubmit() { return el.dispatchEvent({ type: "submit", bubbles: true, target: el }); },
      getBoundingClientRect() { return { top: 100, bottom: 180, left: 0, right: 420, width: 420, height: 80 }; },
      scrollTo(a, b) { if (typeof a === "object" && a) el.scrollTop = a.top ?? el.scrollTop; else if (typeof b === "number") el.scrollTop = b; },
    };
    el.classList = makeClassList(el);
    if (id) els.set("#" + id, el);
    return el;
  }

  function addEl(parent, id, tag = "DIV", cls = "") {
    const e = makeEl(id, tag);
    if (cls) e.className = cls;
    parent.appendChild(e);
    return e;
  }

  // Build minimal realistic Calico DOM tree
  const loginEl = addEl(bodyEl, "login", "DIV", "login");
  loginEl.hidden = true;
  addEl(loginEl, "login-error", "DIV");
  const appEl = addEl(bodyEl, "app", "DIV", "app");
  const sideEl = addEl(appEl, "side", "ASIDE", "side");
  addEl(sideEl, "side-scroll", "DIV", "side-scroll");
  addEl(sideEl, "list", "DIV");
  const mainEl = addEl(appEl, "main", "MAIN", "main");
  const vCalico = addEl(mainEl, "v-calico", "SECTION", "view");
  const calicoScroller = addEl(vCalico, "super-scroller", "DIV", "viewer chatbg");
  const superThread = addEl(calicoScroller, "super-thread", "DIV", "thread");
  addEl(vCalico, "super-jump", "BUTTON", "super-jump").hidden = true;
  addEl(vCalico, "super-jump-badge", "SPAN").hidden = true;
  addEl(vCalico, "super-working", "DIV").hidden = true;
  addEl(vCalico, "pending-wrap", "DIV").hidden = true;
  addEl(vCalico, "pending-list", "DIV").hidden = true;
  addEl(vCalico, "pending-bar", "DIV");
  const superForm = addEl(vCalico, "super-composer", "FORM", "composer");
  const superCbox = addEl(superForm, "", "DIV", "cbox");
  const reDraft = addEl(superCbox, "re-draft", "DIV", "re-draft");
  reDraft.hidden = true;
  addEl(reDraft, "", "SPAN", "re-who");
  addEl(reDraft, "", "SPAN", "re-topic").hidden = true;
  addEl(reDraft, "", "SPAN", "re-t");
  addEl(reDraft, "", "BUTTON");
  addEl(superCbox, "", "DIV", "files").hidden = true;
  const superInput = addEl(superCbox, "super-input", "TEXTAREA");
  const superCbar = addEl(superCbox, "", "DIV", "cbar");
  const superSend = addEl(superCbar, "super-send", "BUTTON", "send");
  const superPicker = addEl(superForm, "", "INPUT");
  superPicker.type = "file";
  superPicker.setAttribute("type", "file");

  for (const vid of ["v-auto", "v-devices", "v-prefs", "v-ext", "detail", "v-file"]) {
    addEl(mainEl, vid, "SECTION", "view").hidden = true;
  }
  const detailForm = addEl(els.get("#detail"), "composer", "FORM", "composer");
  addEl(detailForm, "", "DIV", "files").hidden = true;
  addEl(detailForm, "input", "TEXTAREA");
  addEl(detailForm, "", "BUTTON", "send");
  const dPick = addEl(detailForm, "", "INPUT"); dPick.type = "file"; dPick.setAttribute("type", "file");
  addEl(els.get("#detail"), "keys", "DIV");
  addEl(els.get("#detail"), "gone", "DIV").hidden = true;
  addEl(els.get("#detail"), "log", "DIV");
  addEl(els.get("#detail"), "thread", "DIV");

  const xForm = addEl(els.get("#v-ext"), "x-composer", "FORM", "composer");
  addEl(xForm, "", "DIV", "files").hidden = true;
  addEl(xForm, "x-input", "TEXTAREA");
  addEl(xForm, "", "BUTTON", "send");
  const xPick = addEl(xForm, "", "INPUT"); xPick.type = "file"; xPick.setAttribute("type", "file");

  const tdScrim = addEl(appEl, "thread-scrim", "DIV", "thread-scrim"); tdScrim.hidden = true;
  const tdDrawer = addEl(appEl, "thread-drawer", "ASIDE", "threadpane side-drawer");
  tdDrawer.hidden = true;
  tdDrawer.inert = true;
  addEl(tdDrawer, "td-title", "H2");
  addEl(tdDrawer, "td-meta", "SPAN");
  addEl(tdDrawer, "td-workers", "NAV").hidden = true;
  addEl(tdDrawer, "td-locate-root", "BUTTON").hidden = true;
  addEl(tdDrawer, "td-widen", "BUTTON");
  addEl(tdDrawer, "td-close", "BUTTON");
  addEl(tdDrawer, "td-grip", "DIV");
  addEl(tdDrawer, "td-handle", "BUTTON");
  const tdBody = addEl(tdDrawer, "td-body", "DIV", "td-body");
  const tdList = addEl(tdBody, "td-list", "DIV", "td-list");
  const tdForm = addEl(tdDrawer, "td-composer", "FORM", "td-foot");
  const tdCbox = addEl(tdForm, "", "DIV", "td-cbox");
  addEl(tdCbox, "td-target-text", "SPAN");
  addEl(tdCbox, "td-target-reset", "BUTTON").hidden = true;
  addEl(tdCbox, "", "DIV", "files td-files").hidden = true;
  const tdInput = addEl(tdCbox, "td-input", "TEXTAREA", "td-ta");
  const tdCbar = addEl(tdCbox, "", "DIV", "td-cbar");
  addEl(tdCbar, "td-hint", "SPAN");
  const tdSend = addEl(tdCbar, "td-send", "BUTTON", "send");
  tdSend.disabled = true;
  const tdPicker = addEl(tdForm, "", "INPUT"); tdPicker.type = "file"; tdPicker.setAttribute("type", "file");

  const wdDrawer = addEl(appEl, "worker-drawer", "ASIDE", "workerpane side-drawer");
  wdDrawer.hidden = true;
  const fileView = addEl(appEl, "file-view", "ASIDE", "filepane side-drawer");
  fileView.hidden = true;
  const notesPane = addEl(appEl, "notes-pane", "ASIDE", "notepane");
  notesPane.hidden = true;
  const searchEl = addEl(bodyEl, "super-search", "SEARCH", "super-search");
  searchEl.hidden = true;
  searchEl.setAttribute("role", "dialog");
  searchEl.setAttribute("aria-modal", "true");
  const intModal = addEl(bodyEl, "int-modal", "DIALOG", "sheet");
  const launchDlg = addEl(bodyEl, "launch", "DIALOG", "sheet");
  const lightboxDlg = addEl(bodyEl, "lightbox", "DIALOG", "lightbox");
  addEl(bodyEl, "toasts", "DIV", "toasts");
  addEl(bodyEl, "cite-suggest", "DIV", "cite-suggest").hidden = true;

  class FakeDate extends Date {
    constructor(...args) { super(...(args.length ? args : [fakeNow])); }
    static now() { return fakeNow; }
  }
  class FakeEvent {
    constructor(type, init = {}) {
      this.type = type;
      this.bubbles = !!init.bubbles;
      this.cancelable = !!init.cancelable;
      this.defaultPrevented = false;
    }
    preventDefault() { this.defaultPrevented = true; }
    stopPropagation() { this._stopped = true; }
  }
  class FakeCustomEvent extends FakeEvent {
    constructor(type, init = {}) { super(type, init); this.detail = init.detail; }
  }
  class FakeXMLHttpRequest {
    constructor() { this.upload = {}; this.status = 200; this.responseText = JSON.stringify({ path: "/tmp/uploads/pasted-1.png" }); }
    open(m, u) { this._method = m; this._url = u; }
    setRequestHeader() {}
    send() {
      fetchCalls.push({ url: this._url, method: this._method, body: "[upload]" });
      Promise.resolve().then(() => { this.onload?.(); });
    }
    abort() {}
  }

  const sandbox = {
    console,
    Date: FakeDate,
    Event: FakeEvent,
    CustomEvent: FakeCustomEvent,
    XMLHttpRequest: FakeXMLHttpRequest,
    URL,
    URLSearchParams,
    TextEncoder,
    TextDecoder,
    Uint8Array,
    Blob,
    Promise,
    Map,
    Set,
    WeakMap,
    WeakSet,
    JSON,
    Math,
    Number,
    String,
    Array,
    Object,
    RegExp,
    Error,
    localStorage: storage,
    sessionStorage: makeStorage(),
    document: doc,
    navigator: { platform: "MacIntel", userAgent: "Mozilla/5.0", maxTouchPoints: coarse ? 5 : 0 },
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://localhost", href: "http://localhost/#/calico" },
    history: { state: null, replaceState() {}, pushState() {} },
    innerWidth: isNarrow ? 390 : 1280,
    innerHeight: isNarrow ? 844 : 800,
    devicePixelRatio: 2,
    CSS: {
      escape: (s) => String(s || "").replace(/[^a-zA-Z0-9_-]/g, "\\$&"),
      supports: (prop, val) => prop === "field-sizing" && val === "content" ? fieldSizingSupported : false,
    },
    getComputedStyle: (el) => el.style,
    matchMedia: (q) => ({
      matches:
        (q.includes("max-width: 760px") && isNarrow) ||
        (q.includes("pointer: coarse") && coarse) ||
        (q.includes("prefers-reduced-motion: reduce")),
      addEventListener() {},
      removeEventListener() {},
    }),
    performance: { now: () => fakeNow },
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((x) => x.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, ms) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; },
    clearInterval() {},
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = winListeners.get(t); if (l) winListeners.set(t, l.filter((x) => x !== fn)); },
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev?.type) || [])]) fn(ev); return true; },
    scrollTo() {},
    confirm: () => true,
    fetch: async (url, reqOpts = {}) => {
      fetchCalls.push({ url: String(url), method: reqOpts.method || (reqOpts.body ? "POST" : "GET"), body: reqOpts.body || "" });
      const u = String(url);
      if (u.startsWith("/api/super/say")) {
        return { ok: true, status: 200, headers: new Map(), json: async () => ({ entry: "e" + (900 + fetchCalls.length) }), text: async () => "{}" };
      }
      if (u.startsWith("/api/session")) {
        return { ok: true, status: 200, headers: new Map(), json: async () => ({ ok: true }), text: async () => "{}" };
      }
      return { ok: true, status: 200, headers: new Map(), json: async () => ({}), text: async () => "{}" };
    },
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    AbortController: class { constructor() { this.signal = { aborted: false, addEventListener() {} }; } abort() { this.signal.aborted = true; } },
    HTMLElement: class {},
    HTMLDialogElement: class {},
    Element: class {},
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    atob: (s) => Buffer.from(s, "base64").toString("binary"),
    btoa: (s) => Buffer.from(s, "binary").toString("base64"),
    crypto: { randomUUID: () => "uuid-" + (++timerSeq) },
    getSelection: () => ({ isCollapsed: true, rangeCount: 0, toString: () => "" }),
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;
  sandbox.URL.createObjectURL = () => "blob:mock-1";
  sandbox.URL.revokeObjectURL = () => {};

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });
  const instrumented = appSrc.replace(
    /\}\)\(\);\s*$/,
    "  globalThis.__test = {\n" +
    "    setView: (v) => { view = v; },\n" +
    "    setSup: (s) => { sup = normSup(s); },\n" +
    "    renderSuper,\n" +
    "    openThreadDrawer,\n" +
    "    closeThreadDrawer,\n" +
    "    toggleInlineComment,\n" +
    "    closeInlineDecision,\n" +
    "    getOpenInline: () => openInlineDecisionId,\n" +
    "    getActiveThreadRoot: () => activeThreadRoot,\n" +
    "    getInlineDraft,\n" +
    "    setInlineDraft,\n" +
    "    setThreadDraft,\n" +
    "    mountAppThreadIfRegistered,\n" +
    "    getMainComposerDraft,\n" +
    "    setMainComposerDraft,\n" +
    "    setSuperSearchOpen: (v) => { superSearchOpen = !!v; const s = $(\"#super-search\"); if (s) s.hidden = !v; },\n" +
    "  };\n" +
    "})();"
  );
  vm.runInContext(instrumented, ctx, { filename: "app.js" });
  const tSrc = webThreadSrc.replace(
    "  return __threadExport;\n};",
    "  Object.assign(globalThis.__test, { getThreadDraft: () => getThreadDraftMap().get(_tdDraftKey) || \"\" });\n  return __threadExport;\n};"
  );
  vm.runInContext(tSrc, ctx, { filename: "app-thread.js" });
  ctx.__test.mountAppThreadIfRegistered();

  const T = ctx.__test;
  const entries = [
    { id: "e1", role: "calico", text: "请确认语音输入法适配方案", at: "2026-12-17T08:00:00Z" },
    { id: "e2", role: "user", text: "好的，覆盖手机与桌面语音输入法。", re: { entry: "e1", who: "Calico", text: "请确认语音输入法适配方案" }, at: "2026-12-17T08:01:00Z" },
    { id: "e3", role: "calico", text: "第二个话题已准备就绪。", at: "2026-12-17T08:02:00Z" },
    { id: "e4", role: "user", text: "收到，检查第二个话题。", re: { entry: "e3", who: "Calico", text: "第二个话题已准备就绪。" }, at: "2026-12-17T08:03:00Z" },
    { id: "e5", role: "calico", text: "最新一条收尾消息（位于底部）。", at: "2026-12-17T08:04:00Z" },
  ];
  const threads = [
    { root_id: "e1", latest_id: "e2", entry_ids: ["e1", "e2"], total_count: 2, title: "语音输入法适配" },
    { root_id: "e3", latest_id: "e4", entry_ids: ["e3", "e4"], total_count: 2, title: "第二个话题" },
  ];
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries, threads, topics: threads, workers: [], pending: [], pinned: [] });
  T.renderSuper({ force: true });

  return {
    T, doc, bodyEl, appEl, superThread, superForm, superInput, superSend,
    tdDrawer, tdForm, tdInput, tdSend, tdList,
    intModal, launchDlg, lightboxDlg, searchEl,
    storage, fetchCalls,
    getNow: () => fakeNow,
    advanceNow: (ms) => { fakeNow += ms; },
    flushRAF: () => { const q = rafQueue.slice(); rafQueue = []; for (const r of q) r.fn(fakeNow); },
    pendingRAFCount: () => rafQueue.length,
    pendingTimerCount: () => timers.size,
    makePasteEvent: ({ plain = "", html = "", files = [], target = bodyEl } = {}) => ({
      type: "paste",
      target,
      clipboardData: {
        files,
        items: files.map((f) => ({ kind: "file", type: f.type, getAsFile: () => f })),
        getData: (t) => (t === "text/plain" ? plain : t === "text/html" ? html : ""),
      },
    }),
  };
}

async function runSuite(label, appSrc) {
  // ── A. Unfocused global paste 3-tier routing priority (inline > thread drawer > main) ──
  {
    const H = createHarness(appSrc);
    // Priority 3: neither inline comment nor thread drawer open -> routes to #super-input
    H.doc.activeElement = H.bodyEl;
    const evMain = H.doc.dispatchEvent(H.makePasteEvent({ plain: "无焦点语音第一句，自动进入主输入框。\n第二行自动撑高。" }));
    assert.equal(evMain.defaultPrevented, true, label + ": global unfocused text paste calls preventDefault");
    assert.equal(H.doc.activeElement, H.superInput, label + ": Priority 3 focuses #super-input");
    assert.equal(H.superInput.value, "无焦点语音第一句，自动进入主输入框。\n第二行自动撑高。", label + ": Priority 3 inserts text into #super-input");
    assert.ok(parseInt(H.superInput.style.height, 10) > 36, label + ": Priority 3 recalculates #super-input height immediately");
    assert.equal(H.T.getMainComposerDraft(), H.superInput.value, label + ": Priority 3 persists main draft to localStorage");

    // Appending a second unfocused voice paste appends at end rather than prepending
    H.superInput.blur();
    H.superInput.setSelectionRange(0, 0); // simulate untouched/reset selection
    H.doc.dispatchEvent(H.makePasteEvent({ plain: "\n第三句继续追加。" }));
    assert.equal(
      H.superInput.value,
      "无焦点语音第一句，自动进入主输入框。\n第二行自动撑高。\n第三句继续追加。",
      label + ": second unfocused paste appends cleanly at end"
    );

    // Priority 2: thread drawer open (inline closed) -> routes to #td-input
    H.T.openThreadDrawer("e1", "e2", "e2");
    assert.equal(H.doc.activeElement, H.tdInput, label + ": openThreadDrawer synchronously focuses #td-input");
    H.tdInput.blur();
    assert.equal(H.tdSend.disabled, true, label + ": empty #td-send starts disabled");
    const evDrawer = H.doc.dispatchEvent(H.makePasteEvent({ plain: "桌面语音输入法落入话题抽屉\n多行内容验证高度与发送键" }));
    assert.equal(evDrawer.defaultPrevented, true, label + ": Priority 2 intercepts unfocused paste for thread drawer");
    assert.equal(H.doc.activeElement, H.tdInput, label + ": Priority 2 focuses #td-input");
    assert.equal(H.tdInput.value, "桌面语音输入法落入话题抽屉\n多行内容验证高度与发送键", label + ": Priority 2 inserts text into #td-input");
    assert.equal(H.tdSend.disabled, false, label + ": Priority 2 immediately enables #td-send");
    assert.ok(parseInt(H.tdInput.style.height, 10) > 36, label + ": Priority 2 recalculates #td-input height immediately");
    assert.equal(H.T.getThreadDraft("e1"), H.tdInput.value, label + ": Priority 2 persists thread draft");

    // Priority 1: in-place comment box open EVEN WHILE thread drawer is also open -> routes to inline input
    H.T.toggleInlineComment("e3");
    const inlineTa = H.superThread.querySelector('[data-inline-input="e3"]');
    const inlineBox = H.superThread.querySelector('[data-inline-box="e3"]');
    const inlineSend = inlineBox.querySelector("[data-inline-send]");
    assert.ok(inlineTa, label + ": inline comment textarea mounted");
    assert.equal(H.doc.activeElement, inlineTa, label + ": toggleInlineComment synchronously focuses inline textarea");
    inlineTa.blur();
    assert.equal(inlineSend.disabled, true, label + ": empty inline send starts disabled");
    const evInline = H.doc.dispatchEvent(H.makePasteEvent({ plain: "原地评论框优先接管无焦点粘贴\n第二行撑高" }));
    assert.equal(evInline.defaultPrevented, true, label + ": Priority 1 intercepts unfocused paste for inline box");
    assert.equal(H.doc.activeElement, inlineTa, label + ": Priority 1 focuses inline textarea over thread drawer");
    assert.equal(inlineTa.value, "原地评论框优先接管无焦点粘贴\n第二行撑高", label + ": Priority 1 inserts text into inline textarea");
    assert.equal(inlineSend.disabled, false, label + ": Priority 1 enables inline send button immediately");
    assert.equal(inlineBox.classList.contains("is-multiline"), true, label + ": Priority 1 marks multiline inline box");
    assert.equal(inlineTa.parentElement.dataset.replicatedValue, inlineTa.value, label + ": Priority 1 updates replicatedValue for fallback auto-height");
    assert.equal(H.T.getInlineDraft("e3"), inlineTa.value, label + ": Priority 1 persists inline draft");
  }

  // ── B. No hijack when focused on editable OR blocking modal/dialog/search/rename open ──
  {
    const H = createHarness(appSrc);
    // B1: Focused <input>
    const otherInput = H.doc.createElement("INPUT");
    H.bodyEl.appendChild(otherInput);
    otherInput.focus();
    const evFocusedInput = H.doc.dispatchEvent(H.makePasteEvent({ plain: "不应该被劫持到主框", target: otherInput }));
    assert.equal(evFocusedInput.defaultPrevented, false, label + ": focused <input> is never hijacked");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched when another <input> is focused");

    // B2: Focused contentEditable
    const ceDiv = H.doc.createElement("DIV");
    ceDiv.setAttribute("contenteditable", "true");
    H.bodyEl.appendChild(ceDiv);
    ceDiv.focus();
    const evCE = H.doc.dispatchEvent(H.makePasteEvent({ plain: "富文本聚焦时不劫持", target: ceDiv }));
    assert.equal(evCE.defaultPrevented, false, label + ": focused contentEditable is never hijacked");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched when contentEditable is focused");
    ceDiv.blur();

    // B2b: Focused #td-input while inline comment is also open must NOT be hijacked to inline box
    H.T.openThreadDrawer("e1", "e2", "e2");
    H.T.toggleInlineComment("e3");
    const inlineWhileTd = H.superThread.querySelector('[data-inline-input="e3"]');
    H.tdInput.focus();
    const evTdFocused = H.doc.dispatchEvent(H.makePasteEvent({ plain: "抽屉框已有焦点时不劫持给原地框", target: H.tdInput }));
    assert.equal(evTdFocused.defaultPrevented, false, label + ": focused #td-input is never hijacked to inline box");
    assert.equal(inlineWhileTd.value, "", label + ": inline box untouched when #td-input is focused");
    H.T.closeInlineDecision("e3");
    H.T.closeThreadDrawer({ immediate: true });
    H.doc.activeElement = H.bodyEl;

    // B3: Open <dialog open>
    H.intModal.open = true;
    H.intModal.setAttribute("open", "");
    const evDlg = H.doc.dispatchEvent(H.makePasteEvent({ plain: "模态框打开时不劫持" }));
    assert.equal(evDlg.defaultPrevented, false, label + ": open <dialog open> blocks global paste hijack");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched while <dialog open>");
    H.intModal.open = false;
    H.intModal.removeAttribute("open");

    // B4: Search modal open
    H.T.setSuperSearchOpen(true);
    const evSearch = H.doc.dispatchEvent(H.makePasteEvent({ plain: "搜索层打开时不劫持" }));
    assert.equal(evSearch.defaultPrevented, false, label + ": open search dialog blocks global paste hijack");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched while search open");
    H.T.setSuperSearchOpen(false);

    // B5: Inline rename editor visible
    const renameInp = H.doc.createElement("INPUT");
    renameInp.className = "dev-rename-input";
    H.bodyEl.appendChild(renameInp);
    const evRename = H.doc.dispatchEvent(H.makePasteEvent({ plain: "重命名输入框打开时不劫持" }));
    assert.equal(evRename.defaultPrevented, false, label + ": visible rename editor blocks global paste hijack");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched while rename editor visible");
    renameInp.remove();

    // B6: Non-Calico view (e.g. settings/prefs)
    H.T.setView("prefs");
    const evPrefs = H.doc.dispatchEvent(H.makePasteEvent({ plain: "设置页不劫持" }));
    assert.equal(evPrefs.defaultPrevented, false, label + ": non-calico view does not hijack paste");
    assert.equal(H.superInput.value, "", label + ": #super-input untouched outside calico view");
  }

  // ── C. Image paste compatibility (unfocused & focused pure-image paste untouched/working) ──
  {
    const H = createHarness(appSrc);
    const pngFile = new Blob([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00])], { type: "image/png" });
    pngFile.name = "clip.png";
    // Unfocused image file paste (even if OS also puts filename in text/plain) -> global text router ignores
    H.doc.activeElement = H.bodyEl;
    const evImgUnfocused = H.doc.dispatchEvent(H.makePasteEvent({ plain: "clip.png", files: [pngFile] }));
    assert.equal(evImgUnfocused.defaultPrevented, false, label + ": unfocused image file paste is NOT hijacked as plain text");
    assert.equal(H.superInput.value, "", label + ": image filename not inserted into #super-input");

    // Unfocused HTML-only <img> paste (empty plain text) -> ignored
    const evHtmlImg = H.doc.dispatchEvent(H.makePasteEvent({ plain: "", html: '<img src="data:image/png;base64,iVBORw0KGgo=">' }));
    assert.equal(evHtmlImg.defaultPrevented, false, label + ": unfocused HTML-only <img> paste is NOT hijacked as text");

    // Focused main composer image paste still queues attachment cleanly (no duplicate)
    H.superInput.focus();
    const evFocusedImg = H.superInput.dispatchEvent({
      ...H.makePasteEvent({ plain: "", files: [pngFile], target: H.superInput }),
      bubbles: true,
    });
    assert.equal(evFocusedImg.defaultPrevented, true, label + ": focused #super-input image paste handled by existing attachment handler");
    assert.equal(H.superForm._files.length, 1, label + ": focused image paste adds exactly 1 attachment");

    // Focused thread drawer & inline comment image paste also work cleanly without text-route conflict
    H.T.openThreadDrawer("e1", "e2", "e2");
    H.tdInput.focus();
    const evTdImg = H.tdInput.dispatchEvent({
      ...H.makePasteEvent({ plain: "", files: [pngFile], target: H.tdInput }),
      bubbles: true,
    });
    assert.equal(evTdImg.defaultPrevented, true, label + ": focused #td-input image paste handled by attachment handler");
    assert.equal(H.tdForm._files.length, 1, label + ": focused #td-input image paste adds exactly 1 attachment");
    H.T.closeThreadDrawer({ immediate: true });

    H.T.toggleInlineComment("e3");
    const inlineImgTa = H.superThread.querySelector('[data-inline-input="e3"]');
    inlineImgTa.focus();
    const evInlineImg = inlineImgTa.dispatchEvent({
      ...H.makePasteEvent({ plain: "", files: [pngFile], target: inlineImgTa }),
      bubbles: true,
    });
    assert.equal(evInlineImg.defaultPrevented, true, label + ": focused inline comment image paste handled by inline attachment handler");
    assert.equal(inlineImgTa.value, "", label + ": inline image paste does not inject text");
  }

  // ── D. Unified IME Enter guard (isComposing / keyCode=229 / composingFlag / 80ms post-compositionend) on ALL 3 inputs ──
  {
    const H = createHarness(appSrc);

    // D1: Main composer (#super-input)
    let mainSubmits = 0;
    H.superForm.addEventListener("submit", () => { mainSubmits++; });
    H.superInput.focus();
    H.superInput.value = "桌面语音输入法流式上屏测试";
    // isComposing=true -> blocked without preventDefault
    let ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: true, keyCode: 13 });
    assert.equal(ev.defaultPrevented, false, label + ": main isComposing Enter ignored for IME");
    assert.equal(mainSubmits, 0, label + ": main isComposing must not submit");
    // keyCode===229 -> blocked without preventDefault
    ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 229 });
    assert.equal(ev.defaultPrevented, false, label + ": main keyCode=229 Enter ignored for IME");
    assert.equal(mainSubmits, 0, label + ": main keyCode=229 must not submit");
    // composingFlag active (compositionstart + compositionupdate) with isComposing=false/keyCode=13 -> blocked
    H.superInput.dispatchEvent({ type: "compositionstart" });
    H.superInput.dispatchEvent({ type: "compositionupdate" });
    ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(ev.defaultPrevented, false, label + ": main composingFlag Enter ignored");
    assert.equal(mainSubmits, 0, label + ": main composingFlag must not submit");
    // compositionend triggers immediate height + draft sync AND starts 80ms Date.now() guard window
    H.superInput.value = "第一行语音识别结果\n第二行确认上屏\n第三行高度立即重算";
    H.superInput.dispatchEvent({ type: "compositionend" });
    assert.ok(parseInt(H.superInput.style.height, 10) > 36, label + ": main compositionend recalculates height immediately");
    assert.equal(H.T.getMainComposerDraft(), H.superInput.value, label + ": main compositionend persists draft immediately");
    // 0ms & 79ms after compositionend -> swallowed (preventDefault=true, no submit)
    ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(ev.defaultPrevented, true, label + ": main 0ms post-compositionend Enter prevented");
    assert.equal(mainSubmits, 0, label + ": main 0ms post-compositionend must not submit");
    H.advanceNow(79);
    ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(ev.defaultPrevented, true, label + ": main 79ms post-compositionend Enter prevented");
    assert.equal(mainSubmits, 0, label + ": main 79ms post-compositionend must not submit");
    // 80ms after compositionend -> submits normally and clears draft!
    H.advanceNow(1);
    ev = H.superInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(ev.defaultPrevented, true, label + ": main >=80ms Enter triggers submit");
    assert.equal(mainSubmits, 1, label + ": main >=80ms Enter submits once");
    assert.equal(H.T.getMainComposerDraft(), "", label + ": main submit clears persisted draft");

    // D2: Thread drawer composer (#td-input)
    H.T.openThreadDrawer("e1", "e2", "e2");
    let tdSubmits = 0;
    H.tdForm.addEventListener("submit", () => { tdSubmits++; });
    H.tdInput.value = "抽屉语音半句";
    ev = H.tdInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: true, keyCode: 13 });
    assert.equal(tdSubmits, 0, label + ": drawer isComposing must not submit");
    ev = H.tdInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 229 });
    assert.equal(tdSubmits, 0, label + ": drawer keyCode=229 must not submit");
    H.tdInput.dispatchEvent({ type: "compositionstart" });
    H.tdInput.dispatchEvent({ type: "compositionupdate" });
    ev = H.tdInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(tdSubmits, 0, label + ": drawer composingFlag must not submit");
    H.tdInput.value = "抽屉语音整段\n第二行确认\n第三行高度撑开";
    H.tdInput.dispatchEvent({ type: "compositionend" });
    assert.equal(H.tdSend.disabled, false, label + ": drawer compositionend immediately enables #td-send");
    assert.ok(parseInt(H.tdInput.style.height, 10) > 36, label + ": drawer compositionend recalculates height");
    assert.equal(H.T.getThreadDraft("e1"), H.tdInput.value, label + ": drawer compositionend persists thread draft");
    H.advanceNow(60);
    ev = H.tdInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(ev.defaultPrevented, true, label + ": drawer 60ms post-compositionend Enter prevented");
    assert.equal(tdSubmits, 0, label + ": drawer 60ms post-compositionend must not submit");
    H.advanceNow(25);
    ev = H.tdInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13 });
    assert.equal(tdSubmits, 1, label + ": drawer >=80ms Enter submits once");
    assert.equal(H.T.getThreadDraft("e1"), "", label + ": drawer submit clears thread draft");
    H.T.closeThreadDrawer({ immediate: true });

    // D3: In-place comment box ([data-inline-input]) — even if compositionstart arrives before focusin!
    H.T.toggleInlineComment("e3");
    const inlineTa = H.superThread.querySelector('[data-inline-input="e3"]');
    const inlineBox = H.superThread.querySelector('[data-inline-box="e3"]');
    const inlineSend = inlineBox.querySelector("[data-inline-send]");
    let inlineSubmits = 0;
    inlineBox.requestSubmit = () => { inlineSubmits++; };
    // Simulate brand-new untracked tracker check
    delete inlineTa._imeTracker;
    inlineTa.value = "原地评论语音半句";
    inlineTa.dispatchEvent({ type: "compositionstart", bubbles: true });
    inlineTa.dispatchEvent({ type: "compositionupdate", bubbles: true });
    ev = inlineTa.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13, bubbles: true });
    assert.equal(inlineSubmits, 0, label + ": inline composingFlag blocks Enter even without prior focusin");
    ev = inlineTa.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 229, bubbles: true });
    assert.equal(inlineSubmits, 0, label + ": inline keyCode=229 blocks Enter");
    inlineTa.value = "原地评论完整多行语音\n第二行确认上屏";
    inlineTa.dispatchEvent({ type: "compositionend", bubbles: true });
    assert.equal(inlineSend.disabled, false, label + ": inline compositionend enables send button immediately");
    assert.equal(inlineBox.classList.contains("is-multiline"), true, label + ": inline compositionend updates multiline state");
    assert.equal(H.T.getInlineDraft("e3"), inlineTa.value, label + ": inline compositionend persists draft");
    H.advanceNow(70);
    ev = inlineTa.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13, bubbles: true });
    assert.equal(ev.defaultPrevented, true, label + ": inline 70ms post-compositionend Enter prevented");
    assert.equal(inlineSubmits, 0, label + ": inline 70ms post-compositionend must not submit");
    H.advanceNow(15);
    ev = inlineTa.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13, bubbles: true });
    assert.equal(inlineSubmits, 1, label + ": inline >=80ms Enter submits once");

    // Safari inverted timeStamp (-4ms) guard on inline box
    inlineTa.dispatchEvent({ type: "compositionstart", timeStamp: 5000, bubbles: true });
    inlineTa.dispatchEvent({ type: "compositionend", timeStamp: 5050, bubbles: true });
    ev = inlineTa.dispatchEvent({ type: "keydown", key: "Enter", isComposing: false, keyCode: 13, timeStamp: 5046, bubbles: true });
    assert.equal(ev.defaultPrevented, true, label + ": inline Safari inverted timestamp (-4ms) prevented");
    assert.equal(inlineSubmits, 1, label + ": inline Safari inverted timestamp must not submit");
  }

  // ── E. Reload zero-loss draft persistence + per-thread draft switching + Mobile PWA zero-extra-tap sync focus ──
  {
    const sharedStorage = makeStorage();
    const H1 = createHarness(appSrc, { storage: sharedStorage, narrow: true, coarse: true });

    // 1) Main draft saved on input
    H1.superInput.value = "刷新前主框语音长草稿\n第二行";
    H1.superInput.dispatchEvent({ type: "input", bubbles: true });

    // 2) Mobile PWA openThreadDrawer must NOT force-pop keyboard (shouldAutoFocusInput() guard),
    //    while desktop openThreadDrawer still focuses #td-input synchronously inside user gesture stack.
    H1.T.openThreadDrawer("e1", "e2", "e2");
    assert.notEqual(H1.doc.activeElement, H1.tdInput, label + ": mobile PWA openThreadDrawer must not force-pop #td-input keyboard");
    H1.tdInput.value = "话题一未发送语音草稿";
    H1.tdInput.dispatchEvent({ type: "input", bubbles: true });
    // Switch to topic e3 -> saves e1 draft, clears e3 input, still does not force-pop mobile keyboard
    H1.T.openThreadDrawer("e3", "e4", "e4");
    assert.notEqual(H1.doc.activeElement, H1.tdInput, label + ": mobile switching thread drawer does not force-pop #td-input keyboard");
    assert.equal(H1.tdInput.value, "", label + ": switching to fresh topic clears previous topic draft from view");
    assert.equal(H1.tdSend.disabled, true, label + ": fresh topic send button disabled");
    H1.tdInput.value = "话题二语音草稿";
    H1.tdInput.dispatchEvent({ type: "input", bubbles: true });
    // Passive restore (focusInput: false) must NOT force-focus keyboard
    H1.tdInput.blur();
    H1.T.openThreadDrawer("e1", "e2", "e2", { focusInput: false });
    assert.notEqual(H1.doc.activeElement, H1.tdInput, label + ": passive route restore (focusInput:false) does not force-focus keyboard");
    assert.equal(H1.tdInput.value, "话题一未发送语音草稿", label + ": switching back restores topic e1 draft");
    assert.equal(H1.tdSend.disabled, false, label + ": restored topic draft enables #td-send");
    H1.T.closeThreadDrawer({ immediate: true });

    // 2b) Desktop (non-narrow, fine pointer) openThreadDrawer focuses #td-input synchronously
    const HDesk = createHarness(appSrc, { storage: makeStorage(), narrow: false, coarse: false });
    HDesk.T.openThreadDrawer("e1", "e2", "e2");
    assert.equal(HDesk.doc.activeElement, HDesk.tdInput, label + ": desktop openThreadDrawer focuses #td-input synchronously inside user gesture stack");
    assert.equal(HDesk.tdInput._focusCount >= 1, true, label + ": desktop #td-input focus count incremented synchronously");
    HDesk.T.closeThreadDrawer({ immediate: true });

    // 3) Mobile narrow (<=760px) toggleInlineComment routes to bottom #re-draft and synchronously focuses #super-input (no mid-stream inline box)
    H1.T.toggleInlineComment("e3");
    assert.equal(H1.superThread.querySelector('[data-inline-input="e3"]'), null, label + ": mobile narrow <=760px never mounts mid-stream inline comment box");
    assert.equal(H1.doc.activeElement, H1.superInput, label + ": mobile narrow <=760px focuses #super-input synchronously before any rAF");
    assert.equal(H1.superInput.value, "刷新前主框语音长草稿\n第二行", label + ": mobile narrow <=760px quote routing preserves existing main composer draft");

    // 3b) Wide touch (>760px, e.g. iPad PWA) inline comment synchronous focus & draft persistence across reload
    const wideStorage = makeStorage();
    const HW1 = createHarness(appSrc, { storage: wideStorage, narrow: false, coarse: true });
    const rafBeforeWide = HW1.pendingRAFCount();
    HW1.T.toggleInlineComment("e3");
    const inlineTa1 = HW1.superThread.querySelector('[data-inline-input="e3"]');
    assert.ok(inlineTa1, label + ": wide (>760px) PWA inline comment mounts synchronously");
    assert.equal(HW1.doc.activeElement, inlineTa1, label + ": wide (>760px) PWA toggleInlineComment focuses inline input synchronously before any rAF");
    assert.ok(HW1.pendingRAFCount() >= rafBeforeWide, label + ": focus happened before any deferred rAF ran");
    inlineTa1.value = "原地评论刷新零丢字草稿\n第二行";
    inlineTa1.dispatchEvent({ type: "input", bubbles: true });

    // 4) Simulate full page reload with same localStorage!
    const H2 = createHarness(appSrc, { storage: makeStorage(sharedStorage.snapshot()), narrow: true, coarse: true });
    assert.equal(H2.superInput.value, "刷新前主框语音长草稿\n第二行", label + ": reload restores main composer draft verbatim");
    assert.ok(parseInt(H2.superInput.style.height, 10) > 36, label + ": reload restores main composer multiline height");

    H2.T.openThreadDrawer("e1", "e2", "e2");
    assert.equal(H2.tdInput.value, "话题一未发送语音草稿", label + ": reload restores thread e1 draft verbatim");
    assert.equal(H2.tdSend.disabled, false, label + ": reload enables #td-send for restored thread draft");
    H2.T.openThreadDrawer("e3", "e4", "e4");
    assert.equal(H2.tdInput.value, "话题二语音草稿", label + ": reload restores thread e3 draft verbatim");
    H2.T.closeThreadDrawer({ immediate: true });

    const HW2 = createHarness(appSrc, { storage: makeStorage(wideStorage.snapshot()), narrow: false, coarse: true });
    assert.equal(HW2.T.getInlineDraft("e3"), "原地评论刷新零丢字草稿\n第二行", label + ": reload hydrates inline draft map");
    HW2.T.toggleInlineComment("e3");
    const inlineTa2 = HW2.superThread.querySelector('[data-inline-input="e3"]');
    const inlineBox2 = HW2.superThread.querySelector('[data-inline-box="e3"]');
    assert.equal(inlineTa2.value, "原地评论刷新零丢字草稿\n第二行", label + ": reload restores inline comment textarea value");
    assert.equal(inlineBox2.classList.contains("is-multiline"), true, label + ": reload marks multiline inline comment box");
    assert.equal(inlineBox2.querySelector("[data-inline-send]").disabled, false, label + ": reload enables inline send button");
  }
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL_VOICE_IME_POLISH_TESTS_OK");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, ".", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("voice IME polish tests failed: %v\n%s", err, string(out))
	}
	if string(out) == "" {
		t.Fatal("empty node output")
	}
	t.Log(string(out))
}
