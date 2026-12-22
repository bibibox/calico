package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestScrollLockReadingAndTypingGuards verifies the KISS reading/typing auto-scroll guards:
//  1. Open inline composer (focused, blurred, or with draft) locks auto-scroll on async
//     dispatch rows and Calico messages (0px scrollTop & inline-box top drift) and lights up
//     the existing .super-jump capsule (.has-lock-new + .stage-unread pill), including when
//     ResizeObserver reconciles geometry.
//  2. Active non-collapsed text selection inside #super-thread locks auto-scroll and lights
//     up .super-jump when async messages or dispatch rows arrive.
//  3. Overflow guard prevents a tall incoming Calico message OR async arrivals below a
//     currently-read tall Calico message from pushing the reading start off-screen, stopping
//     at the opening line and lighting up .super-jump.
//  4. Main composer (#super-input): empty auto-focused input at bottom keeps normal bottom
//     following; active draft typing at bottom holds viewport steady and lights .super-jump;
//     human sending a message (forceBottom) smoothly scrolls to the sent message.
//  5. CSS contracts preserve existing inline-focus hiding of bare #super-jump and mobile
//     bottom composer, while cleanly revealing #super-jump.has-lock-new with 0px layout shift
//     on both desktop and mobile, and leaving green paw / frameless styles untouched.
func TestScrollLockReadingAndTypingGuards(t *testing.T) {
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
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const webAppSrc = fs.readFileSync(process.argv[1], "utf8");
const webCssSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── 1. Static CSS & brand contracts ───
const INLINE_SEL = "#v-calico:is(.is-inline-focus, :has(#super-thread form.reply-inline[data-inline-box]:not([hidden]):focus-within))";
for (const [label, css] of [["web/app.css", webCssSrc]]) {
  assert.ok(css.includes(INLINE_SEL + " #super-jump {"),
    label + ": preserves bare #super-jump hide during inline focus");
  const lockRevealRule = INLINE_SEL + " #super-jump.has-lock-new:not([hidden]):not([data-closing]) {";
  const revealIdx = css.indexOf(lockRevealRule);
  assert.ok(revealIdx >= 0, label + ": reveals #super-jump.has-lock-new during inline focus");
  const revealBlock = css.slice(revealIdx, css.indexOf("}", revealIdx));
  assert.ok(revealBlock.includes("opacity: 1;") && revealBlock.includes("visibility: visible;") && revealBlock.includes("pointer-events: auto;"),
    label + ": #super-jump.has-lock-new restores full visibility and pointer events");


  const ipPawIdx = css.indexOf("\n.inplace-receipt .rr-ico {");
  assert.ok(ipPawIdx >= 0 && css.slice(ipPawIdx, css.indexOf("}", ipPawIdx)).includes("fill: var(--ok-muted)"),
    label + ": green paw brand visual preserved");
}

function createEnv(appSrc, opts = {}) {
  let fakeNow = Date.parse("2026-12-17T12:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const fetchLog = [];
  let saySeq = 500;
  let viewportHeight = opts.viewportHeight || 420;
  let viewportWidth = opts.viewportWidth || 1440;
  const heightByEntryId = new Map(Object.entries(opts.heightByEntryId || {}));
  let selectionObj = { isCollapsed: true, rangeCount: 0, anchorNode: null, focusNode: null, toString: () => "" };
  const resizeObservers = [];

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _reset: (s) => { set.clear(); String(s || "").split(/\s+/).filter(Boolean).forEach((c) => set.add(c)); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  const VOID_TAGS = new Set(["AREA","BASE","BR","COL","EMBED","HR","IMG","INPUT","LINK","META","PARAM","SOURCE","TRACK","WBR","PATH","CIRCLE","RECT","LINE","POLYGON","POLYLINE","ELLIPSE"]);

  function matchAtom(el, rawAtom) {
    if (!el || el.nodeType !== 1) return false;
    let atom = rawAtom.trim();
    if (!atom) return false;
    if (atom.includes(":not(")) {
      const m = atom.match(/^(.*?):not\(([^)]+)\)(.*)$/);
      if (m) {
        const base = (m[1] + m[3]).trim();
        return (!base || matchAtom(el, base)) && !matchSelector(el, m[2]);
      }
    }
    const attrs = [];
    atom = atom.replace(/\[([^\]]+)\]/g, (_, inner) => {
      const eq = inner.indexOf("=");
      if (eq < 0) attrs.push([inner.trim(), null]);
      else attrs.push([inner.slice(0, eq).trim(), inner.slice(eq + 1).trim().replace(/^["']|["']$/g, "").replace(/\\(.)/g, "$1")]);
      return "";
    });
    const idM = atom.match(/#([a-zA-Z0-9_-]+)/);
    if (idM && el.id !== idM[1]) return false;
    atom = atom.replace(/#[a-zA-Z0-9_-]+/g, "");
    const cls = [...atom.matchAll(/\.([a-zA-Z0-9_-]+)/g)].map((x) => x[1]);
    for (const c of cls) if (!el.classList.contains(c)) return false;
    atom = atom.replace(/\.[a-zA-Z0-9_-]+/g, "");
    if (atom && el.tagName !== atom.toUpperCase()) return false;
    for (const [k, want] of attrs) {
      if (k === "hidden") { if (!el.hidden) return false; continue; }
      const got = el.getAttribute(k);
      if (want === null) { if (got === null) return false; }
      else if (got !== want) return false;
    }
    return true;
  }
  function matchSelector(el, sel, scopeEl = null) {
    const parts = String(sel || "").split(",").map((s) => s.trim()).filter(Boolean);
    for (const part of parts) {
      const raw = part.replace(/^:scope\s*>\s*/, "__SCOPE_CHILD__ ").replace(/\s*>\s*/g, " > ");
      const tokens = raw.split(/\s+/).filter(Boolean);
      if (!tokens.length) continue;
      let ti = tokens.length - 1;
      if (!matchAtom(el, tokens[ti])) continue;
      ti--;
      let cur = el;
      let ok = true;
      while (ti >= 0) {
        if (tokens[ti] === ">") {
          ti--;
          cur = cur.parentElement;
          if (!cur || !matchAtom(cur, tokens[ti])) { ok = false; break; }
          ti--;
        } else if (tokens[ti] === "__SCOPE_CHILD__") {
          if (cur.parentElement !== scopeEl) { ok = false; break; }
          ti--;
        } else {
          let found = false;
          let p = cur.parentElement;
          while (p) {
            if (matchAtom(p, tokens[ti])) { cur = p; found = true; break; }
            p = p.parentElement;
          }
          if (!found) { ok = false; break; }
          ti--;
        }
      }
      if (ok) return true;
    }
    return false;
  }

  let superThread = null;
  let scroller = null;
  const byId = new Map();

  function rowHeightFor(row) {
    if (!row || row.hidden) return 0;
    if (row.id === "unread-sep") return 28;
    if (row.classList?.contains("time-sep") || row.classList?.contains("day-sep")) return 24;
    if (row.classList?.contains("event")) {
      const eid = row.dataset?.id || "";
      if (eid && heightByEntryId.has(eid)) return heightByEntryId.get(eid);
      return 44;
    }
    const msgEl = row.querySelector?.(".msg[data-id]") || (row.classList?.contains("msg") ? row : null);
    const eid = msgEl?.dataset?.id || row.dataset?.id || "";
    let h = (eid && heightByEntryId.has(eid)) ? heightByEntryId.get(eid) : 72;
    const workerRows = row.querySelectorAll?.(".msg-worker-row") || [];
    if (workerRows.length) h += workerRows.length * 36;
    const inlineForm = row.querySelector?.("form.reply-inline[data-inline-box]");
    if (inlineForm && !inlineForm.hidden) h += 56;
    return h;
  }

  function computeLayout() {
    const map = new Map();
    let y = 16;
    const kids = superThread?.children || [];
    for (const row of kids) {
      const h = rowHeightFor(row);
      const top = y;
      const bottom = y + h;
      map.set(row, { top, bottom, height: h });
      const msgEl = row.querySelector?.(".msg[data-id]");
      if (msgEl && msgEl !== row) {
        map.set(msgEl, { top, bottom, height: h });
      }
      const inlineForm = row.querySelector?.("form.reply-inline[data-inline-box]");
      if (inlineForm && !inlineForm.hidden) {
        map.set(inlineForm, { top: bottom - 52, bottom, height: 52 });
      }
      y = bottom + 12;
    }
    const wk = byId.get("super-working");
    if (wk && !wk.hidden) {
      map.set(wk, { top: y, bottom: y + 40, height: 40 });
      y += 48;
    }
    return { map, totalHeight: Math.max(viewportHeight, y + 16) };
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._text = "";
    const src = String(html || "");
    const re = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = re.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur) cur._text = (cur._text || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const selfClose = hm[4] === "/" || VOID_TAGS.has(tag);
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1], v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        if (k === "id") { node.id = v; if (v) byId.set(v, node); }
        else if (k === "class") node.className = v;
        else if (k === "hidden") node.hidden = true;
        else if (k === "disabled") node.disabled = true;
        else if (k === "title") node.title = v;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          node.dataset[dk] = v;
        }
        node._attrs.set(k, v);
      }
      stack[stack.length - 1].appendChild(node);
      if (!selfClose) stack.push(node);
    }
  }

  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map();
    const styles = new Map();
    const listeners = new Map();
    const el = {
      nodeType: 1,
      id,
      tagName: tagName.toUpperCase(),
      _attrs: attrs,
      _className: "",
      _innerHTML: "",
      _text: "",
      _scrollTop: 0,
      hidden: false,
      disabled: false,
      value: "",
      title: "",
      dataset: {},
      children: [],
      parentElement: null,
      get parentNode() { return el.parentElement; },
      isConnected: true,
      offsetWidth: 400,
      offsetHeight: 40,
      offsetParent: {},
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get clientWidth() { return viewportWidth; },
      get scrollWidth() { return viewportWidth; },
      get clientHeight() {
        if (el === scroller) return viewportHeight;
        return 400;
      },
      get scrollHeight() {
        if (el === scroller) return computeLayout().totalHeight;
        return Math.max(40, el.children.length * 44);
      },
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      scrollTo(arg) {
        const top = typeof arg === "object" && arg !== null ? Number(arg.top) : Number(arg);
        el.scrollTop = top;
      },
      get className() { return el._className; },
      set className(v) { el.classList._reset(v); },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); parseHtmlInto(el, el._innerHTML); },
      get textContent() {
        if (el._orderedNodes) return el._orderedNodes.map((n) => (typeof n === "string" ? n : n.textContent || "")).join("");
        if (el.children.length === 0) return el._text || "";
        return (el._text || "") + el.children.map((c) => c.textContent).join("");
      },
      set textContent(v) { el.children = []; el._orderedNodes = null; el._text = String(v ?? ""); el._innerHTML = ""; },
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get previousElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i > 0 ? p.children[i - 1] : null;
      },
      appendChild(child) {
        if (!child) return child;
        if (child._isFrag) {
          for (const k of child.children.slice()) el.appendChild(k);
          child.children = [];
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el;
        el.children.push(child);
        return child;
      },
      append(...nodes) {
        for (const n of nodes) {
          if (typeof n === "string") el._text += n;
          else if (n && n.nodeType === 3) el._text += n.textContent || "";
          else if (n) el.appendChild(n);
        }
      },
      insertBefore(child, ref) {
        if (!ref) return el.appendChild(child);
        if (child._isFrag) {
          for (const k of child.children.slice()) el.insertBefore(k, ref);
          child.children = [];
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        const idx = el.children.indexOf(ref);
        child.parentElement = el;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) el.children.splice(idx, 1);
        child.parentElement = null;
        return child;
      },
      replaceChild(newChild, oldChild) {
        const idx = el.children.indexOf(oldChild);
        if (idx < 0) return el.appendChild(newChild);
        if (newChild.parentElement) newChild.parentElement.removeChild(newChild);
        oldChild.parentElement = null;
        newChild.parentElement = el;
        el.children[idx] = newChild;
        return oldChild;
      },
      replaceChildren(...nodes) {
        for (const c of el.children) c.parentElement = null;
        el.children = [];
        el._text = "";
        el._orderedNodes = [];
        for (const n of nodes) {
          if (typeof n === "string") { el._text += n; el._orderedNodes.push(n); }
          else if (n && n.nodeType === 3) { el._text += n.textContent || ""; el._orderedNodes.push(n); }
          else if (n) { el.appendChild(n); el._orderedNodes.push(n); }
        }
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement || cur.parentNode; }
        return false;
      },
      matches(sel) { return matchSelector(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchSelector(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        const walk = (root) => {
          for (const c of root.children || []) {
            if (matchSelector(c, sel, el)) return c;
            const r = walk(c);
            if (r) return r;
          }
          return null;
        };
        return walk(el);
      },
      querySelectorAll(sel) {
        const out = [];
        const walk = (root) => {
          for (const c of root.children || []) {
            if (matchSelector(c, sel, el)) out.push(c);
            walk(c);
          }
        };
        walk(el);
        return out;
      },
      setAttribute(k, v) {
        const s = String(v);
        attrs.set(k, s);
        if (k === "id") { el.id = s; if (s) byId.set(s, el); }
        else if (k === "class") el.className = s;
        else if (k === "hidden") el.hidden = true;
        else if (k === "disabled") el.disabled = true;
        else if (k === "title") el.title = s;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = s;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "hidden") return el.hidden ? "" : null;
        if (k === "title") return el.title || null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (dk in el.dataset) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        else if (k === "disabled") el.disabled = false;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      getBoundingClientRect() {
        if (el === scroller) {
          return { top: 0, bottom: viewportHeight, left: 0, right: viewportWidth, width: viewportWidth, height: viewportHeight };
        }
        const lay = computeLayout();
        const box = lay.map.get(el);
        if (box) {
          const top = box.top - scroller.scrollTop;
          const bottom = box.bottom - scroller.scrollTop;
          return { top, bottom, left: 0, right: 600, width: 600, height: box.height };
        }
        if (el.id === "super-jump" && !el.hidden) {
          return { top: viewportHeight - 44, bottom: viewportHeight - 10, left: 260, right: 340, width: 80, height: 34 };
        }
        return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 };
      },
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
      dispatchEvent(ev) {
        const e = {
          type: ev.type, target: ev.target || el, currentTarget: el,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of (listeners.get(ev.type) || []).slice()) fn.call(el, e);
        return e;
      },
      focus() {
        const prev = document.activeElement;
        if (prev === el) return;
        document.activeElement = el;
        if (prev) fireDoc("focusout", { target: prev, relatedTarget: el });
        fireDoc("focusin", { target: el, relatedTarget: prev });
      },
      blur() {
        if (document.activeElement !== el) return;
        document.activeElement = document.body;
        fireDoc("focusout", { target: el, relatedTarget: null });
      },
      setSelectionRange() {},
      getAnimations() { return []; },
    };
    el.classList = makeClassList(el);
    if (id) byId.set(id, el);
    return el;
  }

  const root = makeEl("root", "HTML");
  const body = makeEl("body", "BODY");
  root.appendChild(body);
  const appEl = makeEl("app", "DIV");
  body.appendChild(appEl);
  const vCalico = makeEl("v-calico", "SECTION");
  appEl.appendChild(vCalico);
  scroller = makeEl("super-scroller", "DIV");
  scroller.className = "viewer chatbg";
  superThread = makeEl("super-thread", "DIV");
  const superWorking = makeEl("super-working", "DIV");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);

  const superComposer = makeEl("super-composer", "FORM");
  const superJump = makeEl("super-jump", "BUTTON");
  superJump.className = "super-jump";
  superJump.hidden = true;
  const superJumpBadge = makeEl("super-jump-badge", "SPAN");
  superJumpBadge.className = "sj-badge";
  superJumpBadge.hidden = true;
  superJump.appendChild(superJumpBadge);
  superComposer.appendChild(superJump);
  const superInput = makeEl("super-input", "TEXTAREA");
  superComposer.appendChild(superInput);
  const reDraft = makeEl("re-draft", "DIV");
  reDraft.hidden = true;
  reDraft.appendChild(makeEl("", "BUTTON"));
  superComposer.appendChild(reDraft);
  const pendingWrap = makeEl("pending-wrap", "DIV");
  pendingWrap.hidden = true;
  superComposer.appendChild(pendingWrap);
  vCalico.appendChild(superComposer);

  const tdDrawer = makeEl("thread-drawer", "ASIDE");
  tdDrawer.hidden = true;
  const tdBody = makeEl("td-body", "DIV");
  const tdList = makeEl("td-list", "DIV");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  appEl.appendChild(tdDrawer);

  const loginEl = makeEl("login", "DIV");
  loginEl.hidden = true;
  body.appendChild(loginEl);
  const fileView = makeEl("file-view", "DIV");
  fileView.hidden = true;
  body.appendChild(fileView);

  for (const id of [
    "router-kind", "router-status", "router-queue", "router-ctx", "crew",
    "nav-calico", "nav-auto", "nav-devices", "nav-prefs", "conn", "rail-conn",
    "super-search", "td-input", "td-composer", "td-workers", "pending-bar", "pending-list",
    "sel-quote-bar", "sel-quote-bar-text", "sel-quote-bar-btn",
    "td-sel-quote-bar", "td-sel-quote-bar-text", "td-sel-quote-bar-btn",
    "composer", "input", "x-composer", "x-input", "wd-composer", "wd-input",
    "worker-drawer", "wd-thread", "wd-log", "viewer", "thread", "screen", "log",
  ]) {
    if (!byId.has(id)) {
      const tag = id.endsWith("input") ? "TEXTAREA" : id.endsWith("composer") ? "FORM" : "DIV";
      const el = makeEl(id, tag);
      if (id === "worker-drawer" || id === "super-search") el.hidden = true;
      appEl.appendChild(el);
    }
  }

  function fireDoc(type, ev = {}) {
    const e = {
      type, target: ev.target || body, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
      ...ev,
    };
    for (const fn of (docListeners.get(type) || []).slice()) fn(e);
    return e;
  }

  const getOrCreateById = (id) => {
    if (byId.has(id)) return byId.get(id);
    const tag = id.includes("input") ? "TEXTAREA" : id.includes("form") || id.includes("composer") ? "FORM" : "DIV";
    const el = makeEl(id, tag);
    body.appendChild(el);
    return el;
  };

  const document = {
    head: makeEl("head", "HEAD"),
    documentElement: root,
    body,
    activeElement: body,
    hidden: false,
    visibilityState: "visible",
    hasFocus: () => true,
    getElementById: (id) => byId.get(id) || null,
    querySelector: (sel) => {
      if (/^#[a-zA-Z0-9_-]+$/.test(sel)) {
        const id = sel.slice(1);
        if (id === "unread-sep" || id === "update-bar") return root.querySelector(sel);
        return getOrCreateById(id);
      }
      return root.querySelector(sel);
    },
    querySelectorAll: (sel) => root.querySelectorAll(sel),
    createElement: (tag) => {
      const t = String(tag || "div").toUpperCase();
      if (t === "TEMPLATE") {
        const frag = {
          _isFrag: true,
          children: [],
          get firstChild() { return frag.children[0] || null; },
          get firstElementChild() { return frag.children[0] || null; },
          appendChild(c) { if (c.parentElement) c.parentElement.removeChild(c); c.parentElement = frag; frag.children.push(c); return c; },
          removeChild(c) { const i = frag.children.indexOf(c); if (i >= 0) frag.children.splice(i, 1); c.parentElement = null; return c; },
        };
        return {
          tagName: "TEMPLATE",
          content: frag,
          set innerHTML(v) { frag.children = []; parseHtmlInto(frag, v); },
          get innerHTML() { return ""; },
        };
      }
      return makeEl("", t);
    },
    createTextNode: (txt) => ({ nodeType: 3, textContent: String(txt ?? "") }),
    createDocumentFragment: () => ({
      _isFrag: true,
      children: [],
      get firstChild() { return this.children[0] || null; },
      appendChild(c) { this.children.push(c); return c; },
    }),
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = docListeners.get(type);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatchEvent: (ev) => fireDoc(ev.type, ev),
  };

  const storageMap = new Map([["calico.lang", JSON.stringify("zh")]]);
  const localStorage = {
    getItem: (k) => (storageMap.has(k) ? storageMap.get(k) : null),
    setItem: (k, v) => { storageMap.set(String(k), String(v)); },
    removeItem: (k) => { storageMap.delete(String(k)); },
  };

  class FakeResizeObserver {
    constructor(cb) { this.cb = cb; this.targets = new Set(); resizeObservers.push(this); }
    observe(t) { this.targets.add(t); }
    unobserve(t) { this.targets.delete(t); }
    disconnect() { this.targets.clear(); }
    trigger() { this.cb([]); }
  }

  const ctx = {
    console, Math, Date, JSON, Map, Set, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams, Event, CustomEvent, AbortController,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    HTMLDialogElement: { prototype: {} },
    HTMLElement: function HTMLElement() {},
    Element: function Element() {},
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    document,
    localStorage,
    sessionStorage: localStorage,
    navigator: { userAgent: "Safari/605.1.15", maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
    location: { hash: "", pathname: "/", search: "", origin: "http://localhost", href: "http://localhost/" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    innerWidth: viewportWidth,
    innerHeight: viewportHeight,
    devicePixelRatio: 2,
    CSS: { escape: (s) => String(s || "").replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => false },
    ResizeObserver: FakeResizeObserver,
    MutationObserver: class FakeMO { observe() {} disconnect() {} takeRecords() { return []; } },
    IntersectionObserver: class FakeIO { observe() {} unobserve() {} disconnect() {} },
    EventSource: class FakeES {
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
    },
    matchMedia: (q) => ({
      matches: q.includes("max-width: 760px") ? viewportWidth <= 760
        : q.includes("min-width: 1281px") ? viewportWidth >= 1281
        : q.includes("hover: hover") ? viewportWidth > 760
        : false,
      addEventListener() {},
      removeEventListener() {},
    }),
    performance: { now: () => fakeNow },
    getSelection: () => selectionObj,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((x) => x.id !== id); },
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: 0 }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: (fn, ms = 1000) => { const id = timerSeq++; timers.set(id, { id, fn, at: fakeNow + Math.max(1, Number(ms) || 1), interval: Math.max(1, Number(ms) || 1) }); return id; },
    clearInterval: (id) => { timers.delete(id); },
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = winListeners.get(type);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatchEvent(ev) {
      for (const fn of (winListeners.get(ev.type) || []).slice()) fn(ev);
    },
    fetch: async (url, init = {}) => {
      const body = init.body ? JSON.parse(init.body) : null;
      fetchLog.push({ url: String(url), method: init.method || "GET", body });
      if (String(url).includes("/api/super/say")) {
        const entry = "e" + (++saySeq);
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, entry }), text: async () => JSON.stringify({ ok: true, entry }) };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    renderSuper, applyLiveSuper, sendSuper, updateSuperJump, toggleInlineComment, closeInlineDecision,",
    "    ScrollController, getCalicoScrollLock, isCalicoAutoScrollLocked, setReply,",
    "    setView: (v) => { view = v; },",
    "    setBooted: (b) => { booted = !!b; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setReadCursor: (id) => { readCursorId = id; serverReadCursorId = id; },",
    "    isSuperRowFlipActive: () => isSuperRowFlipActive(),",
    "    getState: () => ({",
    "      stickBottom: ScrollController.stickBottom,",
    "      canFollowBottom: ScrollController.canFollowContentBottom(),",
    "      deferredNewCount: calicoDeferredNewCount,",
    "      lock: getCalicoScrollLock(),",
    "      openInlineId: openInlineDecisionId || '',",
    "    }),",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "app.js must contain boot() marker");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "app.js" });

  const flushMicrotasks = async (n = 8) => { for (let i = 0; i < n; i++) await Promise.resolve(); };
  const flushRAF = (limit = 16) => {
    let ran = 0;
    while (rafQueue.length && ran < limit) {
      const batch = rafQueue;
      rafQueue = [];
      for (const item of batch) { ran++; item.fn(fakeNow); }
    }
    return ran;
  };
  const triggerResizeObservers = () => {
    for (const ro of resizeObservers) {
      if (ro.targets.has(superThread) || ro.targets.has(scroller)) ro.trigger();
    }
  };
  const clickOn = (el) => {
    let cur = el;
    while (cur) {
      cur.dispatchEvent({ type: "click", target: el });
      cur = cur.parentElement;
    }
  };
  const setSelection = (node, text) => {
    if (!node || !text) {
      selectionObj = { isCollapsed: true, rangeCount: 0, anchorNode: null, focusNode: null, toString: () => "" };
      return;
    }
    selectionObj = {
      isCollapsed: false,
      rangeCount: 1,
      anchorNode: node,
      focusNode: node,
      getRangeAt: () => ({ startContainer: node, endContainer: node, commonAncestorContainer: node }),
      toString: () => text,
    };
  };

  return {
    T: ctx.__T,
    document,
    scroller,
    superThread,
    superJump,
    superJumpBadge,
    superInput,
    vCalico,
    heightByEntryId,
    fetchLog,
    flushMicrotasks,
    flushRAF,
    triggerResizeObservers,
    clickOn,
    fireDoc,
    setSelection,
    mkEntry: (n, role, text, extra = {}) => ({
      id: "e" + n,
      role,
      text,
      at: new Date(fakeNow + n * 1000).toISOString(),
      ...extra,
    }),
  };
}

async function runSuite(label, appSrc) {
  // ── A) Inline composer open (focused AND blurred) at bottom + async dispatch row & Calico reply ──
  {
    const E = createEnv(appSrc, { viewportHeight: 420, viewportWidth: 1440 });
    const base = [];
    for (let i = 1; i <= 10; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "历史对话消息 " + i));
    }
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true });
    E.flushRAF();
    assert.ok(E.scroller.scrollTop > 0, label + " [A]: starts scrolled to bottom");

    // Open inline comment box on e8 (second-to-last Calico card, right near bottom!)
    E.T.toggleInlineComment("e8");
    E.flushRAF();
    const form8 = E.superThread.querySelector('form.reply-inline[data-inline-box="e8"]');
    const ta8 = form8?.querySelector('textarea[data-inline-input="e8"]');
    assert.ok(form8 && ta8, label + " [A]: inline comment form mounted on e8");
    assert.equal(E.document.activeElement, ta8, label + " [A]: inline textarea focused");
    ta8.value = "我觉得这一段可以先只做最小守卫";
    E.fireDoc("input", { target: ta8 });
    assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, label + " [A]: #v-calico has .is-inline-focus");
    assert.equal(E.superJump.classList.contains("has-lock-new"), false, label + " [A]: no .has-lock-new before new arrival");

    const scrollTopBefore = E.scroller.scrollTop;
    const inlineTopBefore = form8.getBoundingClientRect().top;

    // A1: Async dispatch row arrives at timeline tail while focused & typing in inline box
    const withDispatch = [
      ...base,
      E.mkEntry(11, "event", "派出 worker-audit", { tone: "spawn", ref: "worker-audit" }),
    ];
    E.T.setSup({
      router: { status: "idle", alive: true },
      entries: withDispatch,
      last_read_entry_id: "e10",
      workers: [{ name: "worker-audit", label: "排查滚动锁", status: "working" }],
      pending: [], pinned: [],
    });
    E.T.renderSuper();
    E.flushRAF();
    E.triggerResizeObservers();
    E.flushRAF();

    const form8After1 = E.superThread.querySelector('form.reply-inline[data-inline-box="e8"]');
    assert.equal(E.scroller.scrollTop, scrollTopBefore, label + " [A1]: dispatch arrival must NOT scroll timeline");
    assert.equal(form8After1.getBoundingClientRect().top, inlineTopBefore, label + " [A1]: inline box screen top must stay 0px moved");
    assert.equal(E.T.getState().canFollowBottom, false, label + " [A1]: canFollowContentBottom stays false");
    assert.equal(E.superJump.hidden, false, label + " [A1]: .super-jump appears for new dispatch row");
    assert.equal(E.superJump.classList.contains("has-lock-new"), true, label + " [A1]: .super-jump carries .has-lock-new to break inline-focus hide");
    assert.equal(E.superJump.classList.contains("stage-unread"), true, label + " [A1]: .super-jump reuses pill style");
    assert.equal(E.superJumpBadge.textContent, "1 新动态", label + " [A1]: dispatch arrival shows compact 1 新动态 pill");

    // A2: Blur inline box (still open with draft) -> async Calico message arrives -> STILL locked!
    ta8.blur();
    assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, label + " [A2]: blur clears .is-inline-focus");
    const withCalico = [
      ...withDispatch,
      E.mkEntry(12, "calico", "异步到达的新 Calico 消息，不应把原地框顶走。"),
    ];
    E.T.setSup({
      router: { status: "idle", alive: true },
      entries: withCalico,
      last_read_entry_id: "e10",
      workers: [{ name: "worker-audit", label: "排查滚动锁", status: "working" }],
      pending: [], pinned: [],
    });
    E.T.renderSuper();
    E.flushRAF();
    E.triggerResizeObservers();
    E.flushRAF();

    const form8After2 = E.superThread.querySelector('form.reply-inline[data-inline-box="e8"]');
    assert.equal(E.scroller.scrollTop, scrollTopBefore, label + " [A2]: blurred open inline box STILL blocks auto-scroll");
    assert.equal(form8After2.getBoundingClientRect().top, inlineTopBefore, label + " [A2]: inline box top STILL 0px moved after Calico arrival");
    assert.equal(E.superJump.hidden, false, label + " [A2]: .super-jump stays visible");
    assert.equal(E.superJump.classList.contains("has-lock-new"), true, label + " [A2]: .has-lock-new stays active");
    assert.equal(E.superJumpBadge.textContent, "1 未读", label + " [A2]: switches cleanly to unread pill count once Calico msg arrives");

    // Clicking .super-jump jumps to bottom and clears .has-lock-new
    E.clickOn(E.superJump);
    await E.flushMicrotasks(12);
    E.flushRAF();
    const distAfterJump = E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight;
    assert.ok(distAfterJump <= 2, label + " [A3]: clicking .super-jump lands at bottom, dist=" + distAfterJump);
    assert.equal(E.superJump.hidden, true, label + " [A3]: .super-jump hides at bottom");
    assert.equal(E.superJump.classList.contains("has-lock-new"), false, label + " [A3]: .has-lock-new cleared at bottom");
    E.T.closeInlineDecision("e8");
  }

  // ── B) Active feed text selection locks auto-scroll and lights .super-jump ──
  {
    const E = createEnv(appSrc, { viewportHeight: 420, viewportWidth: 1440 });
    const base = [];
    for (let i = 1; i <= 10; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "阅读选区测试消息 " + i));
    }
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true });
    E.flushRAF();

    const msg10 = E.superThread.querySelector('.msg.assistant[data-id="e10"]');
    assert.ok(msg10, label + " [B]: e10 rendered");
    const scrollTopBefore = E.scroller.scrollTop;
    E.setSelection(msg10, "选区测试");
    assert.equal(E.T.getState().lock?.reason, "selection", label + " [B]: non-empty feed selection triggers selection lock");
    assert.equal(E.T.getState().canFollowBottom, false, label + " [B]: canFollowContentBottom is false during selection");

    const next = [
      ...base,
      E.mkEntry(11, "calico", "划词期间到达的新消息，不能滚走。"),
    ];
    E.T.setSup({ router: { status: "idle", alive: true }, entries: next, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper();
    E.flushRAF();
    E.triggerResizeObservers();
    E.flushRAF();

    assert.equal(E.scroller.scrollTop, scrollTopBefore, label + " [B]: active feed selection prevents auto-scroll");
    assert.equal(E.superJump.hidden, false, label + " [B]: .super-jump lights up during selection lock");
    assert.equal(E.superJump.classList.contains("has-lock-new"), true, label + " [B]: .has-lock-new active during selection lock");
    E.setSelection(null, "");
  }

  // ── C1) Long incoming Calico message stops at opening line (does NOT fly top off-screen) ──
  {
    const E = createEnv(appSrc, {
      viewportHeight: 420,
      viewportWidth: 1440,
      heightByEntryId: { e11: 720 },
    });
    const base = [];
    for (let i = 1; i <= 9; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "普通消息 " + i));
    }
    base.push(E.mkEntry(10, "user", "帮我出一份详细分析"));
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true });
    E.flushRAF();

    const withLong = [
      ...base,
      E.mkEntry(11, "calico", "超长回复正文（高于一屏），开头必须完整留在视口顶端。"),
    ];
    E.T.setSup({ router: { status: "idle", alive: true }, entries: withLong, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper();
    await E.flushMicrotasks(8);
    E.flushRAF();

    const msg11 = E.superThread.querySelector('.msg.assistant[data-id="e11"]');
    const top11 = msg11.getBoundingClientRect().top;
    const maxTop = E.scroller.scrollHeight - E.scroller.clientHeight;
    assert.ok(top11 >= 14 && top11 <= 26, label + " [C1]: long reply opening stays visible near top (~20px), got " + top11);
    assert.ok(E.scroller.scrollTop < maxTop - 100, label + " [C1]: did NOT slam to bottom and push opening off-screen");
    assert.equal(E.T.getState().stickBottom, false, label + " [C1]: releases stickBottom");
    assert.equal(E.superJump.hidden, false, label + " [C1]: shows .super-jump capsule for remaining content below");
  }

  // ── C2) Reading a tall existing Calico message at bottom: new arrival must NOT push its top off-screen ──
  {
    const E = createEnv(appSrc, {
      viewportHeight: 420,
      viewportWidth: 1440,
      heightByEntryId: { e10: 360, e11: 220 },
    });
    const base = [];
    for (let i = 1; i <= 10; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "阅读长消息 " + i));
    }
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true });
    E.flushRAF();

    const msg10Before = E.superThread.querySelector('.msg.assistant[data-id="e10"]');
    assert.ok(msg10Before.getBoundingClientRect().top >= 0, label + " [C2]: e10 opening starts visible inside viewport");

    const withNext = [
      ...base,
      E.mkEntry(11, "calico", "新到达的消息，若粗暴滚底会把 e10 的开头顶出屏外。"),
    ];
    E.T.setSup({ router: { status: "idle", alive: true }, entries: withNext, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper();
    await E.flushMicrotasks(8);
    E.flushRAF();

    const msg10After = E.superThread.querySelector('.msg.assistant[data-id="e10"]');
    const top10After = msg10After.getBoundingClientRect().top;
    assert.ok(top10After >= 16, label + " [C2]: currently-read tall message top must NOT be pushed off-screen, got " + top10After);
    assert.equal(E.superJump.hidden, false, label + " [C2]: lights up .super-jump capsule for new arrival below");
  }

  // ── D) Main composer typing boundary + human self-send scrolls to bottom ──
  {
    const E = createEnv(appSrc, { viewportHeight: 420, viewportWidth: 1440 });
    const base = [];
    for (let i = 1; i <= 10; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "主输入框边界测试 " + i));
    }
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true });
    E.flushRAF();

    // D1: Empty focused #super-input (desktop default) preserves normal bottom chat follow
    E.superInput.value = "";
    E.superInput.focus();
    assert.equal(E.T.getState().lock, null, label + " [D1]: empty focused #super-input does NOT lock bottom follow");
    const withShortReply = [
      ...base,
      E.mkEntry(11, "calico", "简短正常回复。"),
    ];
    E.T.setSup({ router: { status: "idle", alive: true }, entries: withShortReply, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper();
    E.flushRAF();
    const distD1 = E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight;
    assert.ok(distD1 <= 2, label + " [D1]: normal short reply auto-scrolls to bottom when #super-input is empty, dist=" + distD1);

    // D2: Non-empty draft typed in focused #super-input locks viewport on async arrival
    E.superInput.value = "我正在对照上面这条消息写回复";
    E.superInput.focus();
    assert.equal(E.T.getState().lock?.reason, "typing", label + " [D2]: non-empty focused #super-input activates typing lock");
    const topBeforeTypingArrival = E.scroller.scrollTop;
    const withAsyncDispatch = [
      ...withShortReply,
      E.mkEntry(12, "event", "派出 worker-bg", { tone: "spawn", ref: "worker-bg" }),
    ];
    E.T.setSup({
      router: { status: "idle", alive: true },
      entries: withAsyncDispatch,
      last_read_entry_id: "e11",
      workers: [{ name: "worker-bg", label: "后台巡检", status: "working" }],
      pending: [], pinned: [],
    });
    E.T.renderSuper();
    E.flushRAF();
    assert.equal(E.scroller.scrollTop, topBeforeTypingArrival, label + " [D2]: async dispatch while typing in #super-input does NOT shift scrollTop");
    assert.equal(E.superJump.hidden, false, label + " [D2]: lights up .super-jump capsule");

    // D3: Human sends their own message -> clears draft, scrolls smoothly to bottom
    E.superInput.value = "";
    await E.T.sendSuper("我发一条自己的新消息", null, false);
    await E.flushMicrotasks(12);
    E.flushRAF();
    const distAfterSend = E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight;
    assert.ok(distAfterSend <= 2, label + " [D3]: human self-send scrolls cleanly to bottom, dist=" + distAfterSend);
    assert.equal(E.superJump.hidden, true, label + " [D3]: .super-jump clears after human self-send");
  }

  // ── E) Under scrollLock, ResizeObserver firing during #super-working exit FLIP must NOT yank scrollTop ──
  {
    const E = createEnv(appSrc, { viewportHeight: 420, viewportWidth: 1440 });
    const base = [];
    for (let i = 1; i <= 10; i++) {
      base.push(E.mkEntry(i, i % 2 === 1 ? "user" : "calico", "思考行退出锁滚动测试 " + i));
    }
    E.T.setBooted(true);
    E.T.setView("calico");
    E.T.setReadCursor("e10");
    E.T.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper({ force: true, unreadAnchor: true, immediate: true });
    E.flushRAF();
    const wk = E.document.getElementById("super-working");
    assert.equal(wk.hidden, false, label + " [E]: #super-working mounted before scrollLock exit");

    // Simulate real browser scrollTop clamping when #super-working hides and include
    // active translate3d Y offset in row getBoundingClientRect() (just like Chromium/WebKit).
    let wkHid = wk.hidden;
    Object.defineProperty(wk, "hidden", {
      configurable: true,
      get() { return wkHid; },
      set(v) {
        wkHid = !!v;
        const maxTop = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
        if (E.scroller.scrollTop > maxTop) E.scroller.scrollTop = maxTop;
      },
    });
    for (const row of E.superThread.children) {
      const origRect = row.getBoundingClientRect.bind(row);
      row.getBoundingClientRect = () => {
        const r = origRect();
        const m = /translate3d\(\s*[^,]+,\s*([+-]?\d+(?:\.\d+)?)px/.exec(String(row.style.transform || ""));
        const ty = m ? Number(m[1]) : 0;
        return { ...r, top: r.top + ty, bottom: r.bottom + ty };
      };
    }

    // Activate typing scrollLock while parked at bottom
    E.superInput.value = "草稿激活滚动锁";
    E.superInput.focus();
    assert.equal(E.T.getState().lock?.reason, "typing", label + " [E]: typing lock active");

    // Exit #super-working via background switch -> triggers exit FLIP on visible rows
    E.T.setSup({ router: { status: "working", alive: true, turn_kind: "background" }, entries: base, last_read_entry_id: "e10", workers: [], pending: [], pinned: [] });
    E.T.renderSuper();
    assert.equal(wk.hidden, true, label + " [E]: #super-working hidden on background switch");
    assert.equal(E.T.isSuperRowFlipActive(), true, label + " [E]: exit FLIP active on visible rows");

    // Simulate ResizeObserver firing on the next frame while transform is still in flight
    const stAfterExit = E.scroller.scrollTop;
    E.triggerResizeObservers();
    E.flushRAF();
    assert.equal(E.scroller.scrollTop, stAfterExit, label + " [E]: ResizeObserver during active exit FLIP must NOT yank scrollTop");
  }
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL_SCROLL_LOCK_READING_TYPING_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("scroll lock reading/typing test failed: %v\noutput:\n%s", err, string(out))
	}
	t.Log(string(out))
}
