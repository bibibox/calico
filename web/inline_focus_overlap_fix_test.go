package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestInlineFocusJumpAndMobileComposerOverlapFix verifies issue #2:
//  1. Focusing any main-feed inline comment or inline quote box hides
//     #super-jump smoothly (both desktop and mobile) so the floating ↓ button
//     never overlaps the inline input's bottom border.
//  2. On mobile (<=760px), focusing a main-feed inline box yields the redundant
//     bottom #super-composer (both pending dock and main composer) and reserves
//     comfortable scroll/bottom breathing room, while restoring cleanly on
//     blur, send, Esc, or cancel.
//  3. Pointerdown/mousedown blur-race guards keep .is-inline-focus active while
//     tapping send/attach/clear-quote/file-rm/cancel buttons (even across slow
//     iOS touch presses that blur the textarea before click), and immediately
//     restore once the action completes or focus leaves the inline box.
//  4. Existing brand visuals (green paw + "已回复：") and post-submit inline
//     collapse behavior remain untouched.
func TestInlineFocusJumpAndMobileComposerOverlapFix(t *testing.T) {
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

// ─── 1. Static CSS contracts ───
const INLINE_SEL = "#v-calico:is(.is-inline-focus, :has(#super-thread form.reply-inline[data-inline-box]:not([hidden]):focus-within))";
for (const [label, css] of [["web/app.css", cssSrc]]) {
  const jumpRuleIdx = css.indexOf(INLINE_SEL + " #super-jump {");
  assert.ok(jumpRuleIdx >= 0, label + ": hides #super-jump during inline focus");
  const jumpRule = css.slice(jumpRuleIdx, css.indexOf("}", jumpRuleIdx));
  assert.ok(jumpRule.includes("opacity: 0;"), label + ": jump hide fades opacity");
  assert.ok(jumpRule.includes("pointer-events: none;"), label + ": jump hide disables pointer events");
  assert.ok(jumpRule.includes("visibility: hidden;"), label + ": jump hide sets visibility hidden");

  assert.ok(css.includes("visibility 140ms,"), label + ": .super-jump transitions visibility cleanly alongside opacity");

  // <=760px routes replies to the bottom #re-draft (Calico's narrow fallback), so no inline-focus composer-hide CSS exists.
  assert.equal(css.includes(INLINE_SEL + " > #super-composer:not(:has(.sel-quote-bar.is-open, .chat-undo-bar.is-open, .pending-wrap.open)) {"), false,
    label + ": unreachable <=760px #super-composer inline-focus hide CSS is removed");

  // Brand red-line guards untouched
  const ipPawIdx = css.indexOf("\n.inplace-receipt .rr-ico {");
  assert.ok(ipPawIdx >= 0 && css.slice(ipPawIdx, css.indexOf("}", ipPawIdx)).includes("fill: var(--ok-muted)"),
    label + ": green paw preserved");
}
assert.ok(i18nSrc.includes('"calico.receiptInPlace": "已回复："'), "receipt copy untouched");

// ─── 2. Runtime VM tests ───
function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-17T10:00:00.000Z");
  let timerSeq = 1, rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map(), winListeners = new Map();
  const fetchLog = [];

  function escAttr(s) { return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }
  function decodeAttr(s) { return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&"); }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      add: (...cs) => { cs.forEach((c) => { if (c) set.add(c); }); sync(); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      _reset: (s) => { set.clear(); String(s || "").split(/\s+/).filter(Boolean).forEach((c) => set.add(c)); sync(); },
      toString: () => [...set].join(" "),
    };
  }
  const VOID_TAGS = new Set(["AREA","BASE","BR","COL","EMBED","HR","IMG","INPUT","LINK","META","PARAM","SOURCE","TRACK","WBR"]);

  function matchSimple(el, sel) {
    if (!el || el.nodeType !== 1) return false;
    sel = sel.trim();
    if (!sel) return false;
    const parts = [];
    let cur = "", depth = 0;
    for (let i = 0; i < sel.length; i++) {
      const ch = sel[i];
      if (ch === "(" || ch === "[") depth++;
      else if (ch === ")" || ch === "]") depth--;
      if (ch === ":" && depth === 0 && (sel.startsWith(":not(", i) || sel.startsWith(":scope", i))) {
        if (cur) parts.push(cur);
        cur = ch;
      } else cur += ch;
    }
    if (cur) parts.push(cur);
    let base = parts[0] || "";
    const pseudos = parts.slice(1);
    if (base === ":scope") base = "";
    for (const ps of pseudos) {
      if (ps === ":scope") continue;
      if (ps.startsWith(":not(") && ps.endsWith(")")) {
        const inner = ps.slice(5, -1).split(",").map((x) => x.trim()).filter(Boolean);
        if (inner.some((sub) => matchSimple(el, sub))) return false;
      }
    }
    if (!base) return true;
    const attrs = [];
    base = base.replace(/\[([^\]=]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g, (_, k, v1, v2, v3) => {
      attrs.push([k.trim(), v1 !== undefined ? v1 : v2 !== undefined ? v2 : v3]);
      return "";
    });
    const tokens = base.match(/^[a-zA-Z0-9_-]+|[#.][a-zA-Z0-9_-]+/g) || [];
    for (const tok of tokens) {
      if (tok[0] === "#") { if (el.id !== tok.slice(1)) return false; }
      else if (tok[0] === ".") { if (!el.classList.contains(tok.slice(1))) return false; }
      else { if (el.tagName !== tok.toUpperCase()) return false; }
    }
    for (const [k, v] of attrs) {
      if (k === "hidden") { if (!el.hidden) return false; continue; }
      if (k === "disabled") { if (!el.disabled) return false; continue; }
      if (k === "open") { if (!el.open) return false; continue; }
      const got = el.getAttribute(k);
      if (got === null) return false;
      if (v !== undefined && got !== v) return false;
    }
    return true;
  }
  function matchSelector(el, sel, scopeEl) {
    for (const branch of sel.split(",")) {
      const b = branch.trim();
      if (!b) continue;
      const steps = [];
      let buf = "", depth = 0, comb = " ";
      const flush = () => { if (buf.trim()) { steps.push({ comb, sel: buf.trim() }); buf = ""; } };
      for (let i = 0; i < b.length; i++) {
        const ch = b[i];
        if (ch === "(" || ch === "[") depth++;
        else if (ch === ")" || ch === "]") depth--;
        if (depth === 0 && ch === ">") { flush(); comb = ">"; }
        else if (depth === 0 && /\s/.test(ch)) {
          flush();
          if (comb !== ">") comb = " ";
        } else buf += ch;
      }
      flush();
      if (!steps.length) continue;
      const check = (node, idx) => {
        const st = steps[idx];
        if (st.sel === ":scope") return node === scopeEl;
        if (!matchSimple(node, st.sel)) return false;
        if (idx === 0) return true;
        const nextComb = st.comb;
        if (nextComb === ">") return !!node.parentElement && check(node.parentElement, idx - 1);
        let p = node.parentElement;
        while (p) { if (check(p, idx - 1)) return true; p = p.parentElement; }
        return false;
      };
      if (check(el, steps.length - 1)) return true;
    }
    return false;
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const stack = [parent];
    const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9_-]+)\s*>|<([a-zA-Z0-9_-]+)((?:\s+[^<>]*?)?)(\/?)\s*>|([^<]+)/g;
    let m;
    while ((m = re.exec(String(html || "")))) {
      const cur = stack[stack.length - 1];
      if (m[5] !== undefined) {
        if (!m[5]) continue;
        const txt = decodeAttr(m[5]);
        if (cur.children.length === 0 && !cur._textOnly) cur._textOnly = txt;
        else {
          const tn = makeEl("", "#TEXT");
          tn.nodeType = 3; tn._textOnly = txt;
          cur.appendChild(tn);
        }
      } else if (m[1]) {
        const closing = m[1].toUpperCase();
        for (let i = stack.length - 1; i >= 1; i--) {
          if (stack[i].tagName === closing) { stack.length = i; break; }
        }
      } else if (m[2]) {
        const tag = m[2].toUpperCase();
        const el = makeEl("", tag);
        const attrStr = m[3] || "";
        const are = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
        let am;
        while ((am = are.exec(attrStr))) {
          const k = am[1];
          const val = am[2] !== undefined ? decodeAttr(am[2]) : am[3] !== undefined ? decodeAttr(am[3]) : am[4] !== undefined ? decodeAttr(am[4]) : "";
          el.setAttribute(k, val);
        }
        cur.appendChild(el);
        if (!m[4] && !VOID_TAGS.has(tag)) stack.push(el);
      }
    }
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const dataset = new Proxy({}, {
      get: (_, k) => attrs.get("data-" + String(k).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase())),
      set: (_, k, v) => { attrs.set("data-" + String(k).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase()), String(v)); return true; },
      deleteProperty: (_, k) => { attrs.delete("data-" + String(k).replace(/[A-Z]/g, (c) => "-" + c.toLowerCase())); return true; },
    });
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, readOnly: false, open: false, tabIndex: 0,
      value: "", _textOnly: "", _className: "", title: "", href: "", type: "",
      children: [], parentElement: null,
      scrollTop: 0, scrollHeight: 1800, clientHeight: 460, scrollWidth: 390, clientWidth: 390,
      offsetHeight: 36, offsetWidth: 360,
      dataset,
      style: {
        setProperty: (k, v) => styles.set(k, String(v)),
        getPropertyValue: (k) => styles.get(k) || "",
        removeProperty: (k) => styles.delete(k),
      },
      get isConnected() { let cur = this; while (cur) { if (cur === document.body || cur === document.documentElement) return true; cur = cur.parentElement; } return false; },
      get className() { return this._className; },
      set className(v) { this.classList._reset(v); },
      get firstElementChild() { return this.children.find((c) => c.nodeType === 1) || null; },
      get lastElementChild() { for (let i = this.children.length - 1; i >= 0; i--) if (this.children[i].nodeType === 1) return this.children[i]; return null; },
      get nextElementSibling() {
        if (!this.parentElement) return null;
        const sibs = this.parentElement.children.filter((c) => c.nodeType === 1);
        const idx = sibs.indexOf(this);
        return idx >= 0 && idx + 1 < sibs.length ? sibs[idx + 1] : null;
      },
      appendChild(c) {
        if (!c) return c;
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = this;
        this.children.push(c);
        if (this.tagName === "TEXTAREA" && c.nodeType === 3) this.value = this.textContent;
        return c;
      },
      append(...nodes) {
        for (const n of nodes) {
          if (typeof n === "string") { const tn = makeEl("", "#TEXT"); tn.nodeType = 3; tn._textOnly = n; this.appendChild(tn); }
          else if (n) this.appendChild(n);
        }
      },
      prepend(...nodes) {
        for (let i = nodes.length - 1; i >= 0; i--) {
          const n = nodes[i];
          if (n) this.insertBefore(n, this.children[0] || null);
        }
      },
      insertBefore(c, ref) {
        if (!c) return c;
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = this;
        const idx = ref ? this.children.indexOf(ref) : -1;
        if (idx >= 0) this.children.splice(idx, 0, c);
        else this.children.push(c);
        return c;
      },
      removeChild(c) {
        const i = this.children.indexOf(c);
        if (i >= 0) { this.children.splice(i, 1); c.parentElement = null; }
        return c;
      },
      remove() { if (this.parentElement) this.parentElement.removeChild(this); },
      replaceChildren(...ns) { this.children.forEach((c) => { c.parentElement = null; }); this.children = []; ns.forEach((n) => this.appendChild(n)); },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "DIV");
        parseHtmlInto(tmp, html);
        const kids = tmp.children.slice();
        if (pos === "beforeend") kids.forEach((k) => this.appendChild(k));
        else if (pos === "afterbegin") {
          for (let i = kids.length - 1; i >= 0; i--) { kids[i].parentElement = this; this.children.unshift(kids[i]); }
        } else if (pos === "afterend" && this.parentElement) {
          const p = this.parentElement;
          let idx = p.children.indexOf(this) + 1;
          for (const k of kids) { k.parentElement = p; p.children.splice(idx++, 0, k); }
        }
      },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") this.id = sv;
        else if (k === "class") this.classList._reset(sv);
        else if (k === "hidden") this.hidden = true;
        else if (k === "disabled") this.disabled = true;
        else if (k === "open") this.open = true;
        else if (k === "title") this.title = sv;
        else if (k === "href") this.href = sv;
        else if (k === "type") this.type = sv;
        else if (k === "value") this.value = sv;
      },
      getAttribute(k) {
        if (k === "id") return this.id || null;
        if (k === "class") return this._className || null;
        if (k === "hidden") return this.hidden ? "" : null;
        if (k === "disabled") return this.disabled ? "" : null;
        if (k === "open") return this.open ? "" : null;
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return this.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") this.hidden = false;
        else if (k === "disabled") this.disabled = false;
        else if (k === "open") this.open = false;
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      dispatchEvent(ev) { for (const fn of (listeners.get(ev.type) || []).slice()) fn(ev); return !ev.defaultPrevented; },
      focus() {
        const prev = document.activeElement;
        if (prev && prev !== this) {
          fireDoc("focusout", { target: prev, relatedTarget: this });
        }
        document.activeElement = this;
        fireDoc("focusin", { target: this, relatedTarget: prev });
      },
      blur() {
        if (document.activeElement !== this) return;
        document.activeElement = document.body;
        fireDoc("focusout", { target: this, relatedTarget: null });
      },
      setSelectionRange() {},
      contains(node) { let cur = node; while (cur) { if (cur === this) return true; cur = cur.parentElement; } return false; },
      matches(sel) { return matchSelector(this, sel, this); },
      closest(sel) { let cur = this; while (cur && cur.nodeType === 1) { if (matchSelector(cur, sel, cur)) return cur; cur = cur.parentElement; } return null; },
      querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
      querySelectorAll(sel) {
        const out = [];
        const walk = (n) => {
          for (const c of n.children) {
            if (c.nodeType !== 1) continue;
            if (matchSelector(c, sel, this)) out.push(c);
            walk(c);
          }
        };
        walk(this);
        return out;
      },
      getBoundingClientRect() { return { top: 200, bottom: 260, left: 0, right: 390, width: 390, height: 60 }; },
      scrollTo(arg) { if (typeof arg === "object" && typeof arg.top === "number") this.scrollTop = arg.top; },
      getAnimations: () => [],
      get textContent() {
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

  const app = reg("app", "DIV");
  app.className = "app";
  const vCalico = reg("v-calico", "SECTION");
  vCalico.className = "view";
  const scroller = makeEl("", "DIV");
  scroller.className = "viewer chatbg";
  const superThread = reg("super-thread", "DIV");
  superThread.className = "thread";
  scroller.appendChild(superThread);
  vCalico.appendChild(scroller);

  const superComposer = reg("super-composer", "FORM");
  superComposer.className = "composer";
  const superJump = reg("super-jump", "BUTTON");
  superJump.className = "super-jump";
  superJump.hidden = true;
  const superJumpBadge = reg("super-jump-badge", "SPAN");
  superJumpBadge.className = "sj-badge";
  superJumpBadge.hidden = true;
  superJump.appendChild(superJumpBadge);
  const pendingWrap = reg("pending-wrap", "DIV");
  pendingWrap.className = "pending-wrap";
  const pendingList = reg("pending-list", "DIV");
  const pendingBar = reg("pending-bar", "DIV");
  pendingWrap.appendChild(pendingList);
  pendingWrap.appendChild(pendingBar);
  const cbox = makeEl("", "DIV");
  cbox.className = "cbox";
  const reDraft = reg("re-draft", "DIV");
  reDraft.appendChild(makeEl("", "BUTTON"));
  const superInput = reg("super-input", "TEXTAREA");
  const superSend = reg("super-send", "BUTTON");
  cbox.appendChild(reDraft);
  cbox.appendChild(superInput);
  cbox.appendChild(superSend);
  superComposer.appendChild(superJump);
  superComposer.appendChild(pendingWrap);
  superComposer.appendChild(cbox);
  vCalico.appendChild(superComposer);
  app.appendChild(vCalico);
  body.appendChild(app);

  const tdDrawer = reg("thread-drawer", "ASIDE");
  tdDrawer.hidden = true;
  const tdBody = reg("td-body", "DIV");
  const tdList = reg("td-list", "DIV");
  const tdInput = reg("td-input", "TEXTAREA");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  tdDrawer.appendChild(tdInput);
  body.appendChild(tdDrawer);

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
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createTextNode: (t) => { const n = makeEl("", "#TEXT"); n.nodeType = 3; n._textOnly = String(t ?? ""); return n; },
    addEventListener: (type, fn) => { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener: (type, fn) => { const a = docListeners.get(type); if (a) docListeners.set(type, a.filter((f) => f !== fn)); },
    getSelection: () => null,
  };
  function fireDoc(type, ev = {}) {
    const full = {
      type,
      target: ev.target || body,
      relatedTarget: ev.relatedTarget !== undefined ? ev.relatedTarget : null,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
      ...ev,
    };
    for (const fn of (docListeners.get(type) || []).slice()) fn(full);
    return full;
  }
  function clickOn(el) {
    const ev = {
      type: "click",
      target: el,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
    };
    let cur = el;
    while (cur) { cur.dispatchEvent(ev); cur = cur.parentElement; }
    fireDoc("click", ev);
    return ev;
  }
  function setTimer(fn, ms) {
    const id = timerSeq++;
    timers.set(id, { fn, due: fakeNow + Math.max(0, Number(ms) || 0) });
    return id;
  }
  function clearTimer(id) { timers.delete(id); }
  function advanceTime(ms) {
    fakeNow += ms;
    for (;;) {
      let nextId = null, nextDue = Infinity;
      for (const [id, rec] of timers.entries()) {
        if (rec.due <= fakeNow && rec.due < nextDue) { nextDue = rec.due; nextId = id; }
      }
      if (nextId === null) break;
      const rec = timers.get(nextId);
      timers.delete(nextId);
      rec.fn();
    }
  }
  function flushRAF(max = 20) {
    let n = 0;
    while (rafQueue.length && n++ < max) {
      const batch = rafQueue.splice(0);
      for (const item of batch) if (!item.canceled) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(n = 16) { for (let i = 0; i < n; i++) await Promise.resolve(); }

  let saySeq = 960;
  const ctx = {
    console, Math, Date, JSON, RegExp, Error, TypeError, Map, Set, WeakMap, Array, Object, Number, String, Boolean, Promise, URL, URLSearchParams, Intl, Symbol,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    document,
    navigator: { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1", language: "zh-CN", clipboard: {} },
    location: { href: "http://127.0.0.1:7788/", origin: "http://127.0.0.1:7788", protocol: "http:", host: "127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico" },
    history: { replaceState() {}, pushState() {}, state: null },
    innerWidth: opts.innerWidth || 390,
    innerHeight: opts.innerHeight || 844,
    devicePixelRatio: 3,
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || "").replace(/[^a-zA-Z0-9_-]/g, "\\$&"), supports: () => false },
    localStorage: { _m: new Map(), getItem(k) { return this._m.has(k) ? this._m.get(k) : null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
    sessionStorage: { _m: new Map(), getItem(k) { return this._m.has(k) ? this._m.get(k) : null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
    matchMedia: (q) => ({ matches: q.includes("max-width: 760px") ? (opts.innerWidth || 390) <= 760 : false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", overflowY: "auto" }),
    requestAnimationFrame: (fn) => { const item = { id: rafSeq++, fn, canceled: false }; rafQueue.push(item); return item.id; },
    cancelAnimationFrame: (id) => { const it = rafQueue.find((x) => x.id === id); if (it) it.canceled = true; },
    setTimeout: setTimer,
    clearTimeout: clearTimer,
    setInterval: () => 0,
    clearInterval: () => {},
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const a = winListeners.get(t); if (a) winListeners.set(t, a.filter((f) => f !== fn)); },
    dispatchEvent: (ev) => { for (const fn of (winListeners.get(ev?.type) || []).slice()) fn(ev); return true; },
    scrollTo() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    AbortController,
    HTMLElement: { prototype: {} },
    HTMLDialogElement: { prototype: {} },
    fetch: async (url, init = {}) => {
      const bodyObj = init.body && typeof init.body === "string" ? (() => { try { return JSON.parse(init.body); } catch { return init.body; } })() : init.body;
      fetchLog.push({ url: String(url), method: init.method || "GET", body: bodyObj });
      if (String(url).includes("/api/super/say")) {
        const sid = "e" + (saySeq++);
        return { ok: true, status: 200, headers: new Map([["content-type", "application/json"]]), text: async () => JSON.stringify({ ok: true, entry: sid }), json: async () => ({ ok: true, entry: sid }) };
      }
      return { ok: true, status: 200, headers: new Map([["content-type", "application/json"]]), text: async () => JSON.stringify({ ok: true }), json: async () => ({ ok: true }) };
    },
    EventSource: class { addEventListener() {} close() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "cache.js" });
  const instrumented = appSrc.replace(/boot\(\);\s*\n\}\)\(\);\s*$/, [
    '  window.__T = {',
    '    applyLiveSuper: (d) => { view = "calico"; $("#v-calico").hidden = false; sup = normSup(d); renderSuper({ force: true }); },',
    '    renderSuper: (o) => renderSuper(o),',
    '    openInlineQuoteComment: (e, ex, o) => openInlineQuoteComment(e, ex, o),',
    '    toggleInlineComment: (id, b) => toggleInlineComment(id, b),',
    '    syncCalicoInlineFocus: (o) => syncCalicoInlineFocus(o),',
    '    isCalicoInlineFocusHeld: () => isCalicoInlineFocusHeld(),',
    '    updateSuperJump: () => updateSuperJump(),',
    '    getInline: () => ({ openId: openInlineDecisionId || "" }),',
    '    getSuperJumpUpdateCount: () => _jumpUpdateCalls,',
    '  };',
    '})();',
  ].join("\n"));
  // Track updateSuperJump calls cleanly via wrapper right before __T
  let patched = instrumented.replace("function updateSuperJump(opts = {}) {", "let _jumpUpdateCalls = 0;\n  function updateSuperJump(opts = {}) { _jumpUpdateCalls++;");
  vm.runInNewContext(patched, ctx, { filename: "app.js" });
  return {
    T: ctx.__T, document, vCalico, scroller, superThread, superComposer, superJump, pendingWrap, tdDrawer, tdList,
    fireDoc, clickOn, flushRAF, advanceTime, flushMicrotasks, fetchLog,
  };
}

function mkEntry(id, role, text, extra = {}) {
  return { id, role, text, at: "2026-12-17T09:50:00.000Z", ...extra };
}

(async () => {
  const entries = [
    mkEntry("e1", "user", "第一条历史消息"),
    mkEntry("e2", "calico", "历史回复卡片，带已回复记录与评论按钮。"),
    mkEntry("e3", "user", "继续检查这一步", { in_place: true, re: { entry: "e2", who: "Calico", text: "历史回复卡片" } }),
    mkEntry("e4", "calico", "待拍板卡片正文，可测试划词引用与待拍板条。", {
      topic: "发布窗口",
      options: ["今晚发版", "明早发版"],
    }),
    mkEntry("e5", "calico", "最底末条消息，确保历史卡片可打开原地评论框。"),
  ];

  const E = createEnv({ innerWidth: 1024, innerHeight: 844 });
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    last_read_entry_id: "e5",
    entries,
    workers: [],
    pending: [{ id: "e4", options: ["今晚发版", "明早发版"] }],
    pinned: [],
  });
  E.flushRAF();
  // Scroll up well above bottom so #super-jump is active in DOM
  E.scroller.scrollTop = 200;
  E.T.updateSuperJump();
  assert.equal(E.superJump.hidden, false, "#super-jump is logically visible when scrolled up");
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, "starts without .is-inline-focus");

  // 2a) Opening inline comment focuses textarea and enables .is-inline-focus
  const reBtn = E.superThread.querySelector('.msg.assistant[data-id="e2"] .re-btn[data-re="e2"]');
  E.clickOn(reBtn);
  E.flushRAF();
  const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
  const form2 = msg2.querySelector('form.reply-inline.is-comment[data-inline-box="e2"]');
  const ta2 = form2.querySelector('textarea[data-inline-input="e2"]');
  const sendBtn2 = form2.querySelector('[data-inline-send="e2"]');
  const attachBtn2 = form2.querySelector('[data-inline-attach="e2"]');
  assert.equal(E.document.activeElement, ta2, "inline textarea receives focus on open");
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "#v-calico enters .is-inline-focus on inline open");

  // 2b) Desktop mousedown on send / attach buttons prevents textarea blur before click
  const mdSend = E.fireDoc("mousedown", { target: sendBtn2 });
  assert.equal(mdSend.defaultPrevented, true, "mousedown on [data-inline-send] calls preventDefault to avoid blur race");
  const mdAttach = E.fireDoc("mousedown", { target: attachBtn2 });
  assert.equal(mdAttach.defaultPrevented, true, "mousedown on [data-inline-attach] calls preventDefault to avoid blur race");

  // 2c) iOS touch blur-race guard: slow thumb press (>500ms) on send button blurs textarea BEFORE click
  ta2.value = "手机端发一条原地评论";
  E.fireDoc("input", { target: ta2 });
  assert.equal(sendBtn2.disabled, false, "send button enabled with draft");
  E.fireDoc("pointerdown", { target: sendBtn2 });
  E.advanceTime(600); // slow press > 450ms while finger is still down
  E.document.activeElement = E.document.body;
  E.fireDoc("focusout", { target: ta2, relatedTarget: null });
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "slow pointerdown hold keeps .is-inline-focus across iOS pre-click blur");
  E.fireDoc("pointerup", { target: sendBtn2 });
  E.advanceTime(120);
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "pointerup hold keeps .is-inline-focus until click fires");
  // Click send -> submits in_place, collapses form as before, and IMMEDIATELY restores composer & jump
  E.clickOn(sendBtn2);
  await E.flushMicrotasks(24);
  E.flushRAF();
  const say = E.fetchLog.find((c) => c.url.includes("/api/super/say"));
  assert.ok(say && say.body.in_place === true && say.body.re === "e2", "in-place comment submitted intact");
  assert.equal(E.T.getInline().openId, "", "item 1 preserved: inline box still auto-collapses after submit");
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, ".is-inline-focus clears immediately after send");
  assert.equal(E.T.isCalicoInlineFocusHeld(), false, "focus hold cleared after send");

  // 2d) Inline quote box focus -> outside tap blur -> restores immediately + refreshes #super-jump
  assert.equal(E.T.openInlineQuoteComment(entries[1], "带已回复记录与评论按钮"), true);
  E.flushRAF();
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "inline quote open enters .is-inline-focus");
  const qForm = E.superThread.querySelector('form.reply-inline.is-comment.has-quote[data-inline-box="e2"]');
  const qTa = qForm.querySelector('textarea[data-inline-input="e2"]');
  const qClear = qForm.querySelector('[data-inline-quote-clear="e2"]');
  assert.equal(E.fireDoc("mousedown", { target: qClear }).defaultPrevented, true, "mousedown on quote clear × prevents blur race");

  // Live renderSuper while typing must NOT flicker .is-inline-focus off
  E.T.renderSuper({ force: true });
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "renderSuper preserves .is-inline-focus while typing");

  // Tapping outside (message body) clears hold and blurs -> immediately clears .is-inline-focus & syncs #super-jump
  const jumpBeforeBlur = E.T.getSuperJumpUpdateCount();
  const msg2Cur = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
  E.fireDoc("pointerdown", { target: msg2Cur });
  qTa.blur();
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, "outside tap + blur immediately exits .is-inline-focus");
  E.flushRAF();
  assert.ok(E.T.getSuperJumpUpdateCount() > jumpBeforeBlur, "blur schedules updateSuperJump refresh for restored viewport");

  // Re-focusing the still-open inline box re-engages .is-inline-focus cleanly
  qTa.focus();
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "re-focusing open inline box re-engages .is-inline-focus");

  // Drag/pointercancel clears hold so .is-inline-focus never gets stuck
  E.fireDoc("pointerdown", { target: qClear });
  E.fireDoc("pointercancel", { target: qClear });
  assert.equal(E.T.isCalicoInlineFocusHeld(), false, "pointercancel clears focus hold");
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), true, "still focused textarea stays in .is-inline-focus after pointercancel");

  // Esc closes inline box and restores bottom composer + jump button
  E.fireDoc("keydown", { target: qTa, key: "Escape", isComposing: false, keyCode: 27 });
  E.flushRAF();
  assert.equal(E.T.getInline().openId, "", "Esc closes inline quote box");
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, "Esc clears .is-inline-focus");

  // 2e) Drawer inline input inside #thread-drawer must NOT toggle main #v-calico .is-inline-focus
  E.tdDrawer.hidden = false;
  E.tdList.innerHTML = '<form class="reply-inline" data-inline-box="e4"><textarea data-inline-input="e4"></textarea></form>';
  const drawerTa = E.tdList.querySelector('textarea[data-inline-input="e4"]');
  drawerTa.focus();
  assert.equal(E.vCalico.classList.contains("is-inline-focus"), false, "thread-drawer inline input never hides main #v-calico chrome");

  // 2f) Narrow phone (<=760px) routes reply/quote directly to bottom #re-draft without opening mid-stream inline box or .is-inline-focus
  const M = createEnv({ innerWidth: 390, innerHeight: 844 });
  M.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    last_read_entry_id: "e5",
    entries,
    workers: [],
    pending: [{ id: "e4", options: ["今晚发版", "明早发版"] }],
    pinned: [],
  });
  M.flushRAF();
  const mReBtn = M.superThread.querySelector('.msg.assistant[data-id="e2"] .re-btn[data-re="e2"]');
  M.clickOn(mReBtn);
  M.flushRAF();
  assert.equal(M.T.getInline().openId, "", "mobile <=760px never opens mid-stream inline comment box");
  assert.equal(M.vCalico.classList.contains("is-inline-focus"), false, "mobile <=760px never hides #super-composer via .is-inline-focus");
  assert.equal(M.document.querySelector("#re-draft").hidden, false, "mobile <=760px shows bottom #re-draft quote bar");
  assert.equal(M.document.activeElement, M.document.querySelector("#super-input"), "mobile <=760px focuses bottom #super-input");
  assert.equal(M.T.openInlineQuoteComment(entries[1], "带已回复记录与评论按钮"), false, "mobile <=760px refuses mid-stream inline quote box");

  console.log("ALL_INLINE_FOCUS_OVERLAP_FIX_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("inline focus overlap fix test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
