package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTopicQuoteClickJumpAndPerViewScrollMemory(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-24T04:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map(), winKeydown = [];
  const apiCalls = [];
  const topicResponses = new Map(Object.entries(opts.topicResponses || {}));
  const rowHeight = opts.rowHeight || 180;
  const viewportH = opts.viewportH || 600;

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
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
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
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
      if (part.includes(":hover") || part.includes(":focus-visible") || part.includes(":popover-open")) continue;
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

  let superThread = null;
  let scroller = null;

  function rowOffsetTop(el) {
    if (!superThread) return 0;
    let cur = el;
    while (cur && cur.parentElement && cur.parentElement !== superThread) cur = cur.parentElement;
    if (!cur || cur.parentElement !== superThread) return 0;
    let y = 0;
    for (const ch of superThread.children) {
      if (ch === cur) return y;
      y += ch.hidden ? 0 : rowHeight;
    }
    return y;
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _scrollTop = 0;
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      clientHeight: viewportH, scrollWidth: 680, clientWidth: 680, offsetWidth: 680,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get scrollTop() { return _scrollTop; },
      set scrollTop(v) {
        const maxT = Math.max(0, el.scrollHeight - el.clientHeight);
        _scrollTop = Math.max(0, Math.min(maxT, Number(v) || 0));
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return el.parentElement === superThread ? rowHeight : 40; },
      get scrollHeight() {
        if (el === scroller && superThread) {
          const visRows = superThread.children.filter((c) => !c.hidden).length;
          return Math.max(el.clientHeight, visRows * rowHeight);
        }
        return Math.max(el.clientHeight, (el.children.length || 1) * rowHeight);
      },
      get isConnected() { return true; },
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
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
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
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.appendChild(sub);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      append(...cs) { for (const c of cs) el.appendChild(c); },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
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
        old.parentElement = null; old.parentNode = null;
        el.children[idx] = next;
        return old;
      },
      remove() { el.parentElement?.removeChild(el); },
      replaceChildren(...cs) { for (const c of [...el.children]) el.removeChild(c); for (const c of cs) el.appendChild(c); },
      setAttribute(k, v) {
        const sv = String(v ?? "");
        attrs.set(k, sv);
        if (k === "id") el.id = sv;
        else if (k === "class") el.classList._setFromString(sv);
        else if (k === "title") el.title = sv;
        else if (k === "href") el.href = sv;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (Object.prototype.hasOwnProperty.call(el.dataset, dk)) return String(el.dataset[dk]);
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
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      querySelector(sel) {
        const own = /^:scope > (\S+)$/.exec(sel);
        return own ? el.children.find((n) => matchesSimple(n, own[1])) || null : walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) { return collect(el, (n) => matchesSimple(n, sel)); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((x) => x !== fn)); },
      dispatchEvent(ev) {
        const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, target: el, currentTarget: el, ...ev };
        for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
        return e;
      },
      getBoundingClientRect() {
        if (el === scroller) return { top: 0, bottom: viewportH, left: 0, right: 680, width: 680, height: viewportH };
        if (superThread && superThread.contains(el) && el !== superThread) {
          const y = rowOffsetTop(el) - scroller.scrollTop;
          return { top: y, bottom: y + rowHeight, left: 0, right: 680, width: 680, height: rowHeight };
        }
        return { top: 0, bottom: 40, left: 0, right: 680, width: 680, height: 40 };
      },
      getAnimations() { return []; },
      scrollTo(o) {
        if (o && typeof o === "object" && typeof o.top === "number") el.scrollTop = o.top;
      },
      scrollIntoView(o) {
        if (scroller && superThread && superThread.contains(el)) {
          const y = rowOffsetTop(el);
          scroller.scrollTop = Math.max(0, y - Math.round((viewportH - rowHeight) / 2));
        }
      },
      focus() {}, blur() {}, select() {},
      showModal() { el.open = true; }, close() { el.open = false; },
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
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  scroller = makeEl("super-scroller", "DIV");
  scroller.className = "super-body";
  superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  body.appendChild(vCalico);

  const topicCrumb = getEl("#topic-crumb");
  topicCrumb.hidden = true;
  const tsbPill = getEl("#tsb-pill");
  const tsbTitle = getEl("#tsb-title");
  tsbPill.appendChild(tsbTitle);
  topicCrumb.append(getEl("#tsb-mob-back"), tsbPill, getEl("#tsb-rename-form"), getEl("#tsb-more-btn"), getEl("#tsb-more-menu"), getEl("#tsb-exit-btn"));
  vCalico.appendChild(topicCrumb);

  for (const s of [
    "#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump",
    "#np-threads-cnt", "#calico-threads-list", "#pending-wrap", "#pending-bar", "#pending-list",
    "#notes-pane", "#nav-calico", "#rail-calico",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", documentElement: htmlEl, body,
    title: "Calico", activeElement: null,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) { docListeners.set(type, (docListeners.get(type) || []).filter((x) => x !== fn)); },
  };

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
    window: null, self: null, globalThis: null, document,
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: (q) => ({ matches: q === "(prefers-reduced-motion: reduce)" ? true : false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { return timerSeq++; },
    clearInterval() {},
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch {}
      apiCalls.push({ url, method: init.method || (init.body ? "POST" : "GET"), body });
      const mkResp = (obj, status = 200) => {
        const raw = JSON.stringify(obj);
        return {
          ok: status >= 200 && status < 300, status,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj, text: async () => raw,
        };
      };
      const own = await opts.onFetch?.(String(url), body);
      if (own) return mkResp(own.body, own.status);
      if (String(url).startsWith("/api/super/topics/view")) {
        const u = new URL(url, "http://localhost");
        const entry = u.searchParams.get("entry") || "";
        const topic = u.searchParams.get("topic") || "";
        const hit = topicResponses.get(entry) || topicResponses.get("topic:" + topic);
        if (hit) return mkResp(hit);
        return mkResp({ error: "not found" }, 404);
      }
      return mkResp({ ok: true });
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = (type, fn) => { if (type === "keydown") winKeydown.push(fn); };
  ctx.window.removeEventListener = () => {};
  ctx.window.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    getActiveThread: () => activeThreadRoot,",
    "    getTopicHiddenHead: () => _topicHiddenHead,",
    "    getActiveJump: () => activeJump ? { seq: activeJump.seq, sourceId: activeJump.sourceId, targetId: activeJump.targetId, phase: activeJump.phase } : null,",
    "    getJumpReturnOrigin: () => jumpReturnOrigin ? { ...jumpReturnOrigin } : null,",
    "    getSavedMainPos: () => _topicFilterSavedMainPos ? { ..._topicFilterSavedMainPos } : null,",
    "    getSavedTopicPos: (r, t) => getSavedTopicScrollPos(r, t),",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    enterTopicFilter: (...a) => enterTopicFilter(...a),",
    "    exitTopicFilter: (...a) => exitTopicFilter(...a),",
    "    openThreadDrawer: (...a) => openThreadDrawer(...a),",
    "    openTopicByTitle: (...a) => openTopicByTitle(...a),",
    "    jumpToEntry: (...a) => jumpToEntry(...a),",
    "    captureCalicoAnchor: () => captureCalicoAnchor(viewScroller('calico')),",
    "    sendSuper: (...a) => sendSuper(...a),",
    "    sendContext: () => getActiveTopicSendContext(),",
    "    canLoadOlder: () => canLoadOlder(),",
    "    inOldWindow: () => !!anchorWin,",
    "    hasParkedDraft: () => superComposerCtrl.hasParkedDraft('main') || hasParkedReply(),",
    "    skippedUnread: () => skippedUnreadReturn,",
    "    popups: (i) => { if (i === 0) pendingOpen = true; else if (i === 1) chpOpen = true; else if (i === 2) targetExpanded = true; return pendingOpen || chpOpen || targetExpanded; },",
    "    setReply: (id) => setReply(id ? findChatEntryById(id) : null),",
    "    leavePage: () => { drawerShell().closeAllForRouteLeave(); view = 'prefs'; },",
    "    draftKey: () => superDraftKey,",
    "    route: () => route(),",
    "    readByScroll: () => maybeAdvanceReadByScroll(),",
    "    readCursor: () => readCursorId,",
    "    openToday: () => openToday(),",
    "    closeToday: () => closeToday(),",
    "    recordSlides: (log) => { playTfAnim = (box, dir) => { log.push(box.id + ' ' + dir); }; },",
    "    recentTopic: () => [lastUnpinnedTopicMeta?.topic || '', localStorage.getItem('calico.lastUnpinnedTopicRoot')],",
    "    togglePin: (root, topic) => toggleTopicPin('', root, topic),",
    "    closeTopic: (topic) => toggleTopicClosed(topic, true),",
    "    renameTopic: (rootId, fromTopic, to) => submitTopicRename('notes', { rootId, fromTopic }, to),",
    "    todayOpen: () => todayOpen,",
    "    mainPlace: () => scrollByRoute.get('calico'),",
    "    readingPlace: () => ScrollController.readingPosition,",
    "    storeDraft: (key, text, root) => { writeDraftMapToStore('draft.threads', getThreadDraftMap().set(key, text)); writeDraftMapToStore('draft.threads.roots', readDraftMapFromStore('draft.threads.roots').set(key, root)); },",
    "    storedDraft: (key) => getThreadDraftMap().get(key),",
    "    isUnread: (root) => isTopicUnread(computeReplyThreads(allKnownEntries()).allThreads.get(root)),",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "failed to locate final boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });

  function flushRAF() {
    for (let guard = 0; guard < 12 && rafQueue.length; guard++) {
      const q = rafQueue;
      rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(rounds = 8) {
    for (let i = 0; i < rounds; i++) await Promise.resolve();
  }
  function advanceTime(ms) {
    fakeNow += ms;
    for (const [id, t] of [...timers.entries()]) {
      if (t.at <= fakeNow) {
        timers.delete(id);
        t.fn();
      }
    }
  }
  function clickOnElement(target) {
    const ev = {
      type: "click",
      target,
      button: 0,
      detail: 1,
      metaKey: false,
      ctrlKey: false,
      shiftKey: false,
      altKey: false,
      defaultPrevented: false,
      propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
    };
    let cur = target;
    while (cur && !ev.propagationStopped) {
      cur.dispatchEvent(ev);
      cur = cur.parentElement;
    }
    if (!ev.propagationStopped) {
      for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
    }
    return ev;
  }

  ctx.__T.setView("calico");
  function pressEscape() {
    const ev = { type: "keydown", key: "Escape", target: ctx.document.body, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {} };
    for (const fn of [...(docListeners.get("keydown") || []), ...winKeydown]) fn(ev); // those of the window come last
    flushRAF();
  }

  return { ctx, T: ctx.__T, getEl, scroller, superThread, apiCalls, flushRAF, flushMicrotasks, advanceTime, clickOnElement, pressEscape, document };
}

function topicRow(title, ids, latest, parentIds, extra = {}) {
  return {
    root_id: ids[0],
    latest_id: latest.id,
    latest_at: latest.at,
    latest_role: latest.role,
    title,
    topic: title,
    total_count: ids.length,
    entry_ids: ids,
    parent_ids: parentIds,
    ...extra,
  };
}

function isoAt(min) {
  return new Date(Date.parse("2026-12-24T03:00:00.000Z") + min * 60000).toISOString();
}

(async () => {
  // ─── Case 1: Same-topic single-line quote bar click stays inside topic, scrolls & flashes target (not self) ───
  {
    const E = createEnv();
    const entries = [];
    const parentIds = {};
    for (let i = 0; i < 12; i++) {
      const id = "e" + (10 + i);
      const isUser = i % 2 === 0;
      const re = i === 11
        ? { entry: "e12", who: "你", text: "请判断这些 minhash 选优是否一定要改" }
        : (i > 0 ? { entry: "e" + (9 + i), who: isUser ? "Calico" : "你", text: "消息 " + (i - 1) } : undefined);
      entries.push({
        id,
        role: isUser ? "user" : "calico",
        topic: "书签",
        text: i === 2 ? "请判断这些 minhash 选优是否一定要改" : ("书签话题第 " + i + " 条消息"),
        ...(re ? { re } : {}),
        at: isoAt(i),
      });
      if (re) parentIds[id] = re.entry;
    }
    const ids = entries.map((x) => x.id);
    E.T.applyLiveSuper({
      chat_revision: 1,
      router: { alive: true, status: "idle" },
      entries,
      topics: [topicRow("书签", ids, entries.at(-1), parentIds)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // First verify in Main Chat clicking button.re still opens the topic as before.
    const mainQuoteBtn = E.superThread.querySelector('.say button.re[data-focus-msg="e21"][data-goto="e12"]');
    assert.ok(mainQuoteBtn, "main chat renders button.re with data-open-thread, data-focus-msg=e21, data-goto=e12");
    E.clickOnElement(mainQuoteBtn);
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e10", "clicking button.re in main chat enters topic e10");

    // Scroll to bottom inside topic e10 and click the single-line quote bar on e21 pointing to e12.
    E.scroller.scrollTop = E.scroller.scrollHeight;
    E.advanceTime(500);
    const topicQuoteBtn = E.superThread.querySelector('.say button.re[data-focus-msg="e21"][data-goto="e12"]');
    assert.ok(topicQuoteBtn, "topic view renders single-line quote button.re with data-goto=e12");
    assert.equal(topicQuoteBtn.innerHTML.includes("re-topic"), false, "same-topic quote hides redundant topic title");
    const stBefore = E.scroller.scrollTop;

    const ev = E.clickOnElement(topicQuoteBtn);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();

    assert.equal(ev.defaultPrevented, true, "clicking quote bar prevents default");
    assert.equal(E.T.getActiveThread(), "e10", "clicking same-topic quote bar MUST stay inside topic e10");
    assert.equal(E.scroller.scrollTop < stBefore, true, "clicking earlier quote bar scrolls upward to target e12");
    const targetE12 = E.superThread.querySelector('.msg[data-id="e12"]');
    const selfE21 = E.superThread.querySelector('.msg[data-id="e21"]');
    assert.ok(targetE12 && targetE12.classList.contains("flash"), "quoted target e12 receives flash highlight");
    assert.equal(selfE21.classList.contains("flash"), false, "origin Calico message e21 must NOT be hijacked/flashed");
    const retOrig = E.T.getJumpReturnOrigin();
    assert.ok(retOrig && retOrig.entryId === "e21", "jumpReturnOrigin records origin e21 for return");
  }

  // ─── Case 2: Long topic (46 msgs, tail-20 mounted): clicking quote to deferred head stays in topic & reveals head ───
  {
    const E = createEnv();
    const entries = [];
    const parentIds = {};
    for (let i = 0; i < 46; i++) {
      const id = "e" + (500 + i);
      const isUser = i % 2 === 0;
      const re = i === 45
        ? { entry: "e504", who: "你", text: "早期需求约定 #4" }
        : (i > 0 ? { entry: "e" + (499 + i), who: isUser ? "Calico" : "你", text: "长话题 #" + (i - 1) } : undefined);
      entries.push({
        id,
        role: isUser ? "user" : "calico",
        topic: "超长话题",
        text: i === 4 ? "早期需求约定 #4" : ("长话题内容 #" + i),
        ...(re ? { re } : {}),
        at: isoAt(i),
      });
      if (re) parentIds[id] = re.entry;
    }
    const ids = entries.map((x) => x.id);
    E.T.applyLiveSuper({
      chat_revision: 2,
      router: { alive: true, status: "idle" },
      entries,
      topics: [topicRow("超长话题", ids, entries.at(-1), parentIds)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.enterTopicFilter("e500", "", "e545", { defaultBottom: true });
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e500", "entered long topic e500");
    assert.equal(E.T.getTopicHiddenHead(), 26, "tail-20 mount defers first 26 entries");
    assert.equal(Boolean(E.superThread.querySelector('.msg[data-id="e504"]')), false, "e504 is initially deferred in memory");

    const quoteToHead = E.superThread.querySelector('.say button.re[data-focus-msg="e545"][data-goto="e504"]');
    assert.ok(quoteToHead, "tail reply e545 renders quote pointing to deferred e504");
    E.apiCalls.length = 0;
    E.clickOnElement(quoteToHead);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();

    assert.equal(E.T.getActiveThread(), "e500", "clicking quote to deferred-head target MUST stay inside topic e500 (zero exitTopicFilter)");
    assert.equal(E.T.getTopicHiddenHead(), 0, "_topicHiddenHead expands to mount e504");
    assert.equal(E.apiCalls.filter((c) => c.url.startsWith("/api/super/topics/view")).length, 0, "revealing in-memory deferred target requires 0 topic view network requests");
    const targetE504 = E.superThread.querySelector('.msg[data-id="e504"]');
    assert.ok(targetE504 && targetE504.classList.contains("flash"), "deferred-head target e504 is mounted and flashed");
    const retOrig = E.T.getJumpReturnOrigin();
    assert.ok(retOrig && retOrig.entryId === "e545" && retOrig.dir === "down", "jumpReturnOrigin points down to e545 after prepend");
  }

  // ─── Case 3: Server-paged topic (has_older=true): clicking quote loads centered topic page without exiting topic ───
  {
    const olderPageEntries = [
      { id: "e100", role: "user", topic: "分页长话题", text: "远古根消息", at: isoAt(0) },
      { id: "e102", role: "user", topic: "分页长话题", text: "远古关键提问", re: { entry: "e100", who: "你", text: "远古根消息" }, at: isoAt(1) },
      { id: "e103", role: "calico", topic: "分页长话题", text: "远古回复", re: { entry: "e102", who: "你", text: "远古关键提问" }, at: isoAt(2) },
    ];
    const tailPageEntries = [
      { id: "e180", role: "user", topic: "分页长话题", text: "最新追问", at: isoAt(80) },
      { id: "e181", role: "calico", topic: "分页长话题", text: "引用远古关键提问回答", re: { entry: "e102", who: "你", text: "远古关键提问" }, at: isoAt(81) },
    ];
    const E = createEnv({
      topicResponses: {
        e181: {
          topic: topicRow("分页长话题", ["e180", "e181"], tailPageEntries[1], { e181: "e102" }, { root_id: "e100", total_count: 82 }),
          entries: tailPageEntries,
          has_older: true,
          has_newer: false,
        },
        e102: {
          topic: topicRow("分页长话题", ["e100", "e102", "e103"], olderPageEntries[2], { e102: "e100", e103: "e102" }, { root_id: "e100", latest_id: "e181", total_count: 82 }),
          entries: olderPageEntries,
          has_older: false,
          has_newer: true,
        },
      },
    });
    E.T.applyLiveSuper({
      chat_revision: 3,
      earlier: true,
      router: { alive: true, status: "idle" },
      entries: tailPageEntries,
      topics: [topicRow("分页长话题", ["e180", "e181"], tailPageEntries[1], { e181: "e102" }, { root_id: "e100", total_count: 82 })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.enterTopicFilter("e100", "", "e181", { defaultBottom: true, fallbackTopic: "分页长话题" });
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e100", "entered paged topic e100");

    const quoteOlder = E.superThread.querySelector('.say button.re[data-focus-msg="e181"][data-goto="e102"]');
    assert.ok(quoteOlder, "tail entry e181 renders quote pointing to older server page entry e102");
    E.clickOnElement(quoteOlder);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();

    assert.equal(E.T.getActiveThread(), "e100", "clicking server-paged same-topic quote stays inside topic e100");
    assert.ok(E.apiCalls.some((c) => c.url.includes("/api/super/topics/view?entry=e102")), "fetches centered topic slice for e102");
    const targetE102 = E.superThread.querySelector('.msg[data-id="e102"]');
    assert.ok(targetE102 && targetE102.classList.contains("flash"), "older server-paged entry e102 renders and flashes in-place");
    const retOrig = E.T.getJumpReturnOrigin();
    assert.ok(retOrig && retOrig.entryId === "e181" && retOrig.fromTopicWindow === true, "records fromTopicWindow for returning to tail page");
  }

  // ─── Case 4: Same-topic timer quote (no data-goto) is a clean no-op; cross-topic quote switches directly to target topic; untagged parent included ───
  {
    const E = createEnv();
    const uUntagged = { id: "e300", role: "user", text: "未带 topic 标签的父提问", at: isoAt(0) };
    const cTopicA = { id: "e301", role: "calico", topic: "话题甲", text: "话题甲的回复", re: { entry: "e300", who: "你", text: uUntagged.text }, at: isoAt(1) };
    const cTimerA = { id: "e302", role: "calico", topic: "话题甲", text: "定时巡检摘要", re: { who: "定时巡检", text: "每日巡检" }, at: isoAt(2) };
    const uTopicB = { id: "e400", role: "user", topic: "话题乙", text: "话题乙根消息", at: isoAt(3) };
    const cTopicB = { id: "e401", role: "calico", topic: "话题乙", text: "话题乙回复", re: { entry: "e400", who: "你", text: uTopicB.text }, at: isoAt(4) };
    const cCross = { id: "e303", role: "calico", topic: "话题甲", text: "引用话题乙结论", re: { entry: "e400", who: "你", text: uTopicB.text }, at: isoAt(5) };

    // Deliberately omit untagged uUntagged from topic A entry_ids to verify resolveFilteredSuperEntries rescues it.
    E.T.applyLiveSuper({
      chat_revision: 4,
      router: { alive: true, status: "idle" },
      entries: [uUntagged, cTopicA, cTimerA, uTopicB, cTopicB, cCross],
      topics: [
        topicRow("话题甲", ["e301", "e302", "e303"], cCross, { e301: "e300", e303: "e400" }),
        topicRow("话题乙", ["e400", "e401"], cTopicB, { e401: "e400" }),
      ],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.enterTopicFilter("e301", "", "e303", { defaultBottom: true });
    E.flushRAF();
    assert.ok(E.superThread.querySelector('.msg[data-id="e300"]'), "untagged in_reply_to parent e300 is included in topic A filtered stream");

    // Clicking timer quote inside same active topic must be a no-op (no jump/re-entry).
    E.scroller.scrollTop = 120;
    const timerBtn = E.superThread.querySelector('.say button.re.is-timer-quote[data-focus-msg="e302"]');
    assert.ok(timerBtn, "timer quote button renders in topic A");
    E.clickOnElement(timerBtn);
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e301", "clicking same-topic timer quote keeps topic A active");
    assert.equal(E.scroller.scrollTop, 120, "clicking same-topic timer quote does not jump scrollTop");

    // Clicking cross-topic quote pointing to Topic B (e400) switches directly to Topic B focused on e400 (does not dump to Main).
    const crossBtn = E.superThread.querySelector('.say button.re[data-focus-msg="e303"][data-goto="e400"]');
    assert.ok(crossBtn, "cross-topic quote button renders with data-goto=e400");
    E.clickOnElement(crossBtn);
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e400", "clicking cross-topic quote switches cleanly to target topic B (e400) instead of exiting to main");
    assert.ok(E.superThread.querySelector('.msg[data-id="e400"]')?.classList.contains("flash"), "cross-topic target e400 flashes in Topic B");
    const savedA = E.T.getSavedTopicPos("e301", "话题甲");
    assert.ok(savedA && savedA.snap && savedA.snap.scrollTop === 120, "leaving Topic A via cross-topic quote saves Topic A scroll position");
  }

  // ─── Case 5: Per-view independent reading scroll position memory (Main <-> Topic A <-> Topic B) + bottom arrivals + explicit jump priority ───
  {
    const E = createEnv({ rowHeight: 180, viewportH: 600 });
    const entries = [];
    const topicAIds = [];
    const topicAParents = {};
    const topicBIds = [];
    const topicBParents = {};
    let seq = 1;
    for (let i = 0; i < 16; i++) {
      const idA = "e" + (seq++);
      entries.push({
        id: idA, role: i % 2 === 0 ? "user" : "calico", topic: "话题Alpha",
        text: "Alpha 消息 #" + i,
        ...(topicAIds.length ? { re: { entry: topicAIds.at(-1), who: "对方", text: "prev" } } : {}),
        at: isoAt(seq),
      });
      if (topicAIds.length) topicAParents[idA] = topicAIds.at(-1);
      topicAIds.push(idA);

      const idB = "e" + (seq++);
      entries.push({
        id: idB, role: i % 2 === 0 ? "user" : "calico", topic: "话题Beta",
        text: "Beta 消息 #" + i,
        ...(topicBIds.length ? { re: { entry: topicBIds.at(-1), who: "对方", text: "prev" } } : {}),
        at: isoAt(seq),
      });
      if (topicBIds.length) topicBParents[idB] = topicBIds.at(-1);
      topicBIds.push(idB);
    }

    const buildPayload = (rev, extra = []) => {
      const all = entries.concat(extra);
      const aIds = topicAIds.concat(extra.filter((x) => x.topic === "话题Alpha").map((x) => x.id));
      const bIds = topicBIds.concat(extra.filter((x) => x.topic === "话题Beta").map((x) => x.id));
      const aLatest = all.findLast((x) => x.topic === "话题Alpha");
      const bLatest = all.findLast((x) => x.topic === "话题Beta");
      return {
        chat_revision: rev,
        router: { alive: true, status: "idle" },
        entries: all,
        topics: [
          topicRow("话题Alpha", aIds, aLatest, topicAParents),
          topicRow("话题Beta", bIds, bLatest, topicBParents),
        ],
        workers: [], pending: [], pinned: [],
      };
    };

    E.T.applyLiveSuper(buildPayload(10));
    E.flushRAF();

    // 1) Main chat: scroll up to middle (~row 10, exact pixel offset).
    E.scroller.scrollTop = 1835;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.flushRAF();
    const mainAncBefore = E.T.captureCalicoAnchor();
    assert.ok(mainAncBefore && mainAncBefore.anchorId, "main chat captures visible top anchor");
    const mainTopBefore = E.scroller.scrollTop;

    // 2) Switch Main -> Topic Alpha: first visit starts at bottom.
    E.T.enterTopicFilter(topicAIds[0], "", topicAIds.at(-1), { defaultBottom: true, fallbackTopic: "话题Alpha" });
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), topicAIds[0], "entered Topic Alpha");
    const alphaMax1 = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
    assert.ok(Math.abs(E.scroller.scrollTop - alphaMax1) <= 2, "first entry to Topic Alpha pins to bottom");

    // 3) Scroll up in Topic Alpha to middle (~row 5).
    E.scroller.scrollTop = 925;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.flushRAF();
    const alphaAncBefore = E.T.captureCalicoAnchor();
    assert.ok(alphaAncBefore && alphaAncBefore.anchorId, "Topic Alpha captures visible top anchor");
    const alphaTopBefore = E.scroller.scrollTop;

    // 4) Switch Topic Alpha -> Topic Beta (first visit -> bottom).
    E.T.enterTopicFilter(topicBIds[0], "", topicBIds.at(-1), { defaultBottom: true, fallbackTopic: "话题Beta" });
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), topicBIds[0], "entered Topic Beta");
    const betaMax1 = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
    assert.ok(Math.abs(E.scroller.scrollTop - betaMax1) <= 2, "first entry to Topic Beta pins to bottom");

    // 5) New messages arrive at the bottom of BOTH Topic Alpha and Main while user is in Topic Beta!
    const newAlpha = { id: "e90", role: "calico", topic: "话题Alpha", text: "离线新到达 Alpha", re: { entry: topicAIds.at(-1), who: "对方", text: "prev" }, at: isoAt(90) };
    const newBeta = { id: "e91", role: "calico", topic: "话题Beta", text: "离线新到达 Beta", re: { entry: topicBIds.at(-1), who: "对方", text: "prev" }, at: isoAt(91) };
    E.T.applyLiveSuper(buildPayload(11, [newAlpha, newBeta]));
    E.flushRAF();

    // 6) Switch Topic Beta -> Topic Alpha: MUST restore exact Alpha mid-history anchor despite new bottom message!
    E.T.enterTopicFilter(topicAIds[0], "", "e90", { defaultBottom: true, fallbackTopic: "话题Alpha" });
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), topicAIds[0], "returned to Topic Alpha");
    const alphaAncAfter = E.T.captureCalicoAnchor();
    assert.equal(alphaAncAfter.anchorId, alphaAncBefore.anchorId, "Topic Alpha restores exact anchored message ID");
    assert.ok(Math.abs(alphaAncAfter.anchorOffset - alphaAncBefore.anchorOffset) <= 1, "Topic Alpha restores exact pixel offset");
    assert.ok(Math.abs(E.scroller.scrollTop - alphaTopBefore) <= 1, "Topic Alpha scrollTop unaffected by new bottom arrival");

    // 7) Switch Topic Alpha -> Main: MUST restore exact Main mid-history anchor despite new bottom messages!
    E.T.exitTopicFilter();
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), null, "returned to Main chat");
    const mainAncAfter = E.T.captureCalicoAnchor();
    assert.equal(mainAncAfter.anchorId, mainAncBefore.anchorId, "Main chat restores exact anchored message ID");
    assert.ok(Math.abs(mainAncAfter.anchorOffset - mainAncBefore.anchorOffset) <= 1, "Main chat restores exact pixel offset");
    assert.ok(Math.abs(E.scroller.scrollTop - mainTopBefore) <= 1, "Main chat scrollTop unaffected by new bottom arrivals");

    // 8) Explicit jump target beats saved mid-history position for Topic Alpha!
    E.T.openThreadDrawer(topicAIds[0], "e90", "e90");
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), topicAIds[0], "explicit target entered Topic Alpha");
    assert.ok(E.superThread.querySelector('.msg[data-id="e90"]')?.classList.contains("flash"), "explicit target e90 wins over saved mid-history position");

    // 9) Scroll both Main and Topic Alpha to bottom -> switching back & forth keeps both pinned at latest bottom!
    E.scroller.scrollTop = E.scroller.scrollHeight;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.flushRAF();
    E.T.exitTopicFilter();
    E.flushRAF();
    E.scroller.scrollTop = E.scroller.scrollHeight;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.flushRAF();

    // Arrive one more message in Alpha & Main while switching back and forth.
    E.T.enterTopicFilter(topicAIds[0], "", "e90", { defaultBottom: true, fallbackTopic: "话题Alpha" });
    E.flushRAF();
    const alphaBotMax = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
    assert.ok(Math.abs(E.scroller.scrollTop - alphaBotMax) <= 2, "Topic Alpha left at bottom returns pinned at bottom");

    const newAlpha2 = { id: "e92", role: "calico", topic: "话题Alpha", text: "最新到达 Alpha #2", re: { entry: "e90", who: "Calico", text: "prev" }, at: isoAt(92) };
    E.T.applyLiveSuper(buildPayload(12, [newAlpha, newBeta, newAlpha2]));
    E.flushRAF();

    E.T.exitTopicFilter();
    E.flushRAF();
    const mainBotMax = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
    assert.ok(Math.abs(E.scroller.scrollTop - mainBotMax) <= 2, "Main left at bottom returns pinned at latest bottom after new message");

    // 10) Returning to Topic Beta (which was left at bottom) stays pinned at Beta's latest bottom too.
    E.T.enterTopicFilter(topicBIds[0], "", "e91", { defaultBottom: true, fallbackTopic: "话题Beta" });
    E.flushRAF();
    const betaBotMax = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
    assert.ok(Math.abs(E.scroller.scrollTop - betaBotMax) <= 2, "Topic Beta left at bottom returns pinned at latest bottom");
  }

  // ─── Case 6: The bar's tabs, and what is read: a topic says nothing of the rest of the chat, the end of the main chat nothing of the topics ───
  {
    const E = createEnv();
    const said = (n, topic, role = "calico") => ({ id: "e" + n, role, ...(topic ? { topic } : {}), text: (topic || "闲聊") + " " + n, at: isoAt(n) });
    const all = [said(1, "话题甲", "user"), said(2, "话题甲"), said(3, "话题乙", "user"), said(4, "话题乙"), said(5, "", "user"), said(6)];
    let rev = 1;
    const show = (...more) => {
      all.push(...more);
      const row = (topic) => { const l = all.filter((e) => e.topic === topic); return topicRow(topic, l.map((e) => e.id), l.at(-1), {}, { unread: l.at(-1).role === "calico" && Number(l.at(-1).id.slice(1)) > 6 }); };
      E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: all.slice(), topics: [row("话题甲"), row("话题乙")], workers: [], pending: [], pinned: [],
        pinned_topics: ["话题乙"], last_read_entry_id: "e6", topic_read_floor: "e6", state_revision: rev++ });
      E.flushRAF();
    };
    const tabs = () => E.getEl("#tc-track").children.filter((b) => b.classList.contains("tc-pin-item")).map((b) => (b.classList.contains("is-selected") ? "*" : "") + b.dataset.tcTopic);
    const reads = () => E.apiCalls.filter((c) => c.url.startsWith("/api/chat/read")).map((c) => c.body);
    show();
    assert.deepEqual(tabs(), ["话题乙"], "the pinned topic has a tab");
    assert.equal(E.getEl("#tc-main-btn").getAttribute("aria-pressed"), "true", "the main chat is shown");
    E.T.enterTopicFilter("e1", "", "e2", { defaultBottom: true, fallbackTopic: "话题甲" });
    E.flushRAF();
    assert.deepEqual(tabs(), ["话题乙", "*话题甲"], "the topic shown has one too, though not pinned");
    assert.equal(E.getEl("#tc-main-btn").getAttribute("aria-pressed"), "false");
    assert.match(E.getEl("#super-input").placeholder, /话题甲/, "the composer says where a message goes");
    show(said(7, "话题甲"), said(8, "话题乙"), said(9));
    E.advanceTime(2000);
    await E.flushMicrotasks();
    assert.ok(reads().length > 0 && reads().every((r) => r.topic && r.entry_id === "e7"), "only the topic shown is read: " + JSON.stringify(reads()));
    const before = reads().length;
    E.T.exitTopicFilter();
    E.flushRAF();
    assert.deepEqual(tabs(), ["话题乙", "话题甲"], "left, its tab stays");
    E.advanceTime(1000);
    E.scroller.scrollTop = E.scroller.scrollHeight - E.scroller.clientHeight;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.flushRAF();
    E.advanceTime(1000);
    E.advanceTime(1000);
    await E.flushMicrotasks();
    const main = reads().slice(before).filter((r) => !r.topic);
    assert.ok(main.length > 0 && main.every((r) => r.timeline_only === true), "the main chat's end is read alone: " + JSON.stringify(reads()));
  }

  // ─── Case 6b: After the four pinned topics, one tab more for the topic last opened (or written to) that has none ───
  {
    let say = { body: { ok: true, entry: "e90" } };
    const E = createEnv({ onFetch: (url, body) => (url === "/api/super/say" ? say : url === "/api/super/topics/organize" ? { body: { to: body.to, root_id: "e13" } } : null) });
    const names = [..."甲乙丙丁戊己庚"], root = (t) => "e" + (2 * names.indexOf(t) + 1);
    let all = names.flatMap((t, i) => ["user", "calico"].map((role, k) => ({ id: "e" + (2 * i + 1 + k), role, topic: t, text: t, at: isoAt(2 * i + 1 + k) }))), rev = 1;
    const show = (pins, more = {}) => {
      const topics = [...new Set(all.map((e) => e.topic))].map((t) => { const l = all.filter((e) => e.topic === t); return topicRow(t, l.map((e) => e.id), l.at(-1), {}); });
      E.T.applyLiveSuper({ chat_revision: 1, router: { alive: true, status: "idle" }, entries: all.slice(), topics, workers: [], pending: [], pinned: [], pinned_topics: pins, last_read_entry_id: "e14", topic_read_floor: "e14", state_revision: rev++, ...more });
      E.flushRAF();
    };
    const pins = () => E.getEl("#tc-track").children.filter((b) => b.classList.contains("tc-pin-item"));
    const tabs = () => pins().map((b) => (b.classList.contains("is-selected") ? "*" : "") + b.dataset.tcTopic).join("");
    const clock = () => pins().map((b) => (b._parts[3].hidden ? "-" : "c")).join(""), line = () => !E.getEl("#tc-recent-sep").hidden;
    const open = (t) => { E.T.enterTopicFilter(root(t), "", "e" + (2 * names.indexOf(t) + 2), { defaultBottom: true, fallbackTopic: t }); E.flushRAF(); };
    const main = () => { E.T.exitTopicFilter(); E.flushRAF(); };
    const five = ["乙", "丙", "丁", "戊", "己"], recent = () => [...E.T.recentTopic()];

    show(five);
    assert.deepEqual([tabs(), line()], ["乙丙丁戊", false]);
    open("甲");
    assert.deepEqual([tabs(), clock(), line(), pins()[4].title], ["乙丙丁戊*甲", "----c", true, "最近打开 · 甲"]);
    const tab = pins()[4];
    main();
    assert.deepEqual([tabs(), pins()[4] === tab, recent()], ["乙丙丁戊甲", true, ["甲", "e1"]], "left for the main chat, it stays, over a reload too");
    E.T.openToday(); E.flushRAF();
    assert.equal(tabs(), "乙丙丁戊甲", "for Today");
    open("丙");
    assert.equal(tabs(), "乙*丙丁戊甲", "for a pinned topic");
    open("庚");
    assert.equal(tabs(), "乙丙丁戊*庚", "another takes its place");
    open("己"); main();
    assert.deepEqual([tabs(), clock(), line()], ["乙丙丁戊己", "-----", true], "a pinned topic with no tab of its own takes it too, without the clock");

    open("甲"); main();
    say = { status: 500, body: { error: "no" } };
    await assert.rejects(E.T.sendSuper("好", { entry: "e13", who: "你", text: "庚" }));
    assert.equal(tabs(), "乙丙丁戊甲", "not sent: as before");
    say = { body: { ok: true, entry: "e90" } };
    await E.T.sendSuper("好", { entry: "e13", who: "你", text: "庚" }); E.flushRAF();
    assert.equal(tabs(), "乙丙丁戊庚", "an answer to it from the main chat counts as opening it");

    assert.equal(await E.T.renameTopic("e13", "庚", "辛"), true);
    all = all.map((e) => (e.topic === "庚" ? { ...e, topic: "辛" } : e));
    show(five, { chat_revision: 2 });
    assert.deepEqual([tabs(), recent()[0]], ["乙丙丁戊辛", "辛"], "renamed, it goes on");
    await E.T.togglePin("e13", "辛"); E.flushRAF();
    assert.deepEqual([tabs(), recent()], ["辛乙丙丁", ["", null]], "pinned, it is one of those");
    show(five, { chat_revision: 2 });
    open("乙"); await E.T.togglePin("e3", "乙"); E.flushRAF();
    assert.equal(tabs(), "丙丁戊己*乙", "unpinned while shown, it moves there");
    main();
    assert.equal(tabs(), "丙丁戊己乙");
    await E.T.closeTopic("乙"); E.flushRAF();
    assert.deepEqual([tabs(), recent()], ["丙丁戊己", ["", null]], "closed, it goes");
    open("甲"); main();
    all = all.filter((e) => e.topic !== "甲");
    show(five.slice(1), { chat_revision: 3, deleted_entries: ["e1", "e2"] });
    assert.deepEqual([tabs(), recent()], ["丙丁戊己", ["", null]], "deleted, it goes");
    show([], { chat_revision: 3 });
    open("丙"); main();
    assert.deepEqual([tabs(), line(), E.getEl("#tc-main-sep").hidden], ["丙", false, false], "nothing pinned: one line, not two");

    open("己");
    all = all.map((e) => (e.topic === "己" ? { ...e, topic: "丁" } : e));
    show([], { chat_revision: 4 });
    main();
    assert.deepEqual([tabs(), recent()], ["丁", ["丁", "e7"]], "merged into another while shown, that one is the last opened");
    open("乙"); main();
    all = all.filter((e) => e.topic !== "乙");
    show([], { chat_revision: 4, earlier: true });
    assert.equal(tabs(), "乙", "older than what the page holds, it stays");
    show([], { chat_revision: 5, earlier: true, deleted_entries: ["e3", "e4"] });
    assert.deepEqual([tabs(), recent()], ["", ["", null]], "until it is deleted");

    // Each view slides in once, from the side its tab is on.
    const slides = [], slid = (go) => { slides.length = 0; go(); E.flushRAF(); return slides.join(); };
    const today = () => E.T.openToday(), leaveToday = () => E.T.closeToday();
    E.T.recordSlides(slides);
    show(["丙", "丁"], { chat_revision: 5 });
    assert.deepEqual([() => open("戊"), () => open("丙"), () => open("丁"), main, today, () => open("丙"), today, leaveToday, () => open("戊"), () => open("戊")].map(slid),
      ["super-thread next", "super-thread prev", "super-thread next", "super-thread prev", "today-pane next", "super-thread next", "today-pane prev", "super-thread prev", "super-thread next", ""]);
  }

  // ─── Case 7: A later reply to an earlier message is one jump away, with a dot until its topic is read ───
  {
    const E = createEnv();
    const e = (n, role, topic, more) => ({ id: "e" + n, role, topic, text: topic + " " + n, at: isoAt(n), ...more });
    const all = [e(1, "user", "话题甲"), e(2, "calico", "话题乙"), e(3, "calico", "话题乙"), e(4, "calico", "话题乙"), e(5, "calico", "话题甲", { re: { entry: "e1", who: "你", text: "话题甲 1" } })];
    const show = (cursors, unread, rev) => {
      E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: all, topics: [topicRow("话题甲", ["e1", "e5"], all[4], { e5: "e1" }, { unread }), topicRow("话题乙", ["e2", "e3", "e4"], all[3], {})],
        workers: [], pending: [], pinned: [], last_read_entry_id: "e5", topic_read_floor: "e4", topic_read_cursors: cursors, state_revision: rev });
      E.flushRAF();
    };
    const jump = () => E.superThread.querySelector('.mine-reply-jump[data-goto="e5"]');
    show({}, true, 1);
    assert.ok(jump()?.classList.contains("is-unread") && jump().querySelector(".mrj-dot"), "unread: a dot");
    show({ 话题甲: "e5" }, false, 2);
    assert.ok(jump() && !jump().classList.contains("is-unread") && !jump().querySelector(".mrj-dot"), "read, on this page or another: none");
  }

  // ─── Case 8: A topic cited with # opens in place at the message cited, on the page or not; another citation goes to its message ───
  {
    const cold = [{ id: "e20", role: "user", topic: "旧话题", text: "旧的起点", at: isoAt(0) }, { id: "e21", role: "calico", topic: "旧话题", text: "旧的结论", at: isoAt(1) }];
    const E = createEnv({ topicResponses: { e21: { topic: topicRow("旧话题", ["e20", "e21"], cold[1], {}), entries: cold, has_older: false, has_newer: false } } });
    const all = [
      { id: "e301", role: "user", topic: "话题甲", text: "甲的问题", at: isoAt(100) }, { id: "e302", role: "calico", topic: "话题甲", text: "甲的回答", at: isoAt(101) },
      { id: "e303", role: "user", text: "看 [话题甲](#e302)，再看 [甲的回答](#e302) 和 [旧话题](#e21)", at: isoAt(102) },
    ];
    E.T.applyLiveSuper({ chat_revision: 1, earlier: true, router: { alive: true, status: "idle" }, entries: all, topics: [topicRow("话题甲", ["e301", "e302"], all[1], {})], workers: [], pending: [], pinned: [] });
    E.flushRAF();
    const follow = async (label) => {
      E.clickOnElement(E.superThread.querySelectorAll(".msg[data-id=\"e303\"] a.cite-pill").find((a) => a.querySelector(".cite-lbl").textContent === label));
      for (let i = 0; i < 3; i++) { await E.flushMicrotasks(); E.flushRAF(); }
    };
    await follow("话题甲");
    assert.equal(E.T.getActiveThread(), "e301", "cited by its title: the topic opens");
    assert.ok(E.superThread.querySelector('.msg[data-id="e302"]').classList.contains("flash"), "at the message cited");
    E.T.exitTopicFilter(); E.flushRAF();
    await follow("甲的回答");
    assert.equal(E.T.getActiveThread(), null, "a message cited by its words is gone to in the main chat");
    await follow("旧话题");
    assert.equal(E.T.getActiveThread(), "e20", "a topic not on the page is fetched");
    assert.ok(E.superThread.querySelector('.msg[data-id="e21"]').classList.contains("flash"), "and opens at its message");
  }

  // The page after what it was just told or asked for.
  const settle = async (E, ms = 0) => { for (let i = 0; i < 6; i++) { await E.flushMicrotasks(); E.flushRAF(); if (ms) E.advanceTime(ms); } };
  const clickJump = async (E) => { E.clickOnElement(E.getEl("#super-jump")); await settle(E, 100); };
  const reads = (E) => E.apiCalls.filter((c) => c.url.startsWith("/api/chat/read")).map((c) => c.body);
  const typed = (E, v) => { const el = E.getEl("#super-input"); if (v !== undefined) { el.value = v; el.dispatchEvent({ type: "input" }); } return el.value; };
  const msg = (n, topic, role = "calico", text = "") => ({ id: "e" + n, role, ...(topic ? { topic } : {}), text: text || (topic || "闲聊") + " " + n, at: isoAt(n) });
  const live = (entries, topics, more) => ({ chat_revision: 1, earlier: true, router: { alive: true, status: "idle" }, entries, topics, workers: [], pending: [], pinned: [], last_read_entry_id: entries.at(-1).id, topic_read_floor: "e1", ...more });

  // ─── Case 9: A long topic open at an older page: a message sent goes to its last one, and sending or the jump button shows its end ───
  {
    const mid = [msg(100, "长话题", "user"), msg(101, "长话题"), msg(102, "长话题")], tail = [msg(180, "长话题", "user"), msg(181, "长话题", "calico", "最后一条")];
    const row = (page) => topicRow("长话题", page.map((e) => e.id), tail[1], {}, { root_id: "e100", total_count: 82 });
    const page = (list, has_older, has_newer) => ({ topic: row(list), entries: list, has_older, has_newer });
    const E = createEnv({ topicResponses: { e102: page(mid, false, true), e181: page(tail, true, false) }, onFetch: (url) => (url === "/api/super/say" ? { body: { ok: true, entry: "e200" } } : null) });
    E.T.applyLiveSuper(live([msg(190), msg(191, "别的"), msg(192)], [{ ...topicRow("长话题", [], tail[1], {}, { root_id: "e100", total_count: 82, preview: "最后一条", preview_role: "calico" }) }]));
    E.flushRAF();
    const openMid = async () => { E.T.openThreadDrawer("e100", "e102", "e102", { fallbackTopic: "长话题" }); await settle(E); };
    await openMid();
    assert.ok(E.superThread.querySelector('.msg[data-id="e102"]') && !E.superThread.querySelector('.msg[data-id="e181"]'), "open at an older page");
    const to = E.T.sendContext();
    assert.deepEqual([to.topic, to.replyTo, to.re.entry], ["长话题", "e181", "e181"], "a message typed there goes to the topic's last one");
    await E.T.sendSuper("从中间说一句", to.re, true, "c1", { topic: to.topic, replyTo: to.replyTo });
    await settle(E);
    assert.ok(E.superThread.querySelector('.msg[data-id="e181"]'), "sent: the end of the topic is shown");
    assert.match(E.superThread.textContent, /从中间说一句/, "with the message sent");
    E.T.exitTopicFilter();
    await openMid();
    assert.ok(!E.superThread.querySelector('.msg[data-id="e181"]'), "at the older page again");
    await clickJump(E);
    assert.ok(E.superThread.querySelector('.msg[data-id="e181"]'), "the jump button goes to the topic's end, not the page's");
    E.scroller.scrollTop = 0;
    await clickJump(E);
    assert.ok(reads(E).every((r) => r.topic), "and says nothing of the main chat: " + JSON.stringify(reads(E)));
  }

  // ─── Case 10: The main chat left at an old part of its history: back at it, or its older messages in reach after a jump, or its end once topics changed ───
  {
    const old = [msg(1), msg(2), msg(3), msg(4)], all = [msg(501, "话题甲", "user"), msg(502, "话题甲"), msg(503), msg(504)];
    const E = createEnv({ onFetch: (url) => (url.startsWith("/api/super/earlier") ? { body: { entries: old, has_older: false, has_newer: true } } : null) });
    const topics = [topicRow("话题甲", ["e501", "e502"], all[1], {})];
    E.T.applyLiveSuper(live(all, topics, { state_revision: 1 }));
    E.flushRAF();
    const toOld = async () => { void E.T.jumpToEntry("e2"); await settle(E, 50); assert.ok(E.T.inOldWindow() && !E.T.canLoadOlder(), "at the start of the history"); };
    const toTopic = async () => { E.T.enterTopicFilter("e501", "", "e502", { defaultBottom: true, fallbackTopic: "话题甲" }); await settle(E, 50); };
    await toOld();
    await toTopic();
    E.T.exitTopicFilter(); await settle(E, 50);
    assert.ok(E.T.inOldWindow() && !E.T.canLoadOlder() && E.superThread.querySelector('.msg[data-id="e2"]'), "back: the same part of the history");
    await toTopic();
    void E.T.jumpToEntry("e503"); await settle(E, 50);
    assert.equal(E.T.getActiveThread(), null);
    assert.ok(!E.T.inOldWindow() && E.T.canLoadOlder(), "after a jump out of the topic to a latest message, older ones can be loaded");
    await toOld();
    await toTopic();
    E.T.applyLiveSuper(live(all, topics, { chat_revision: 2, state_revision: 2 })); await settle(E, 50);
    E.T.exitTopicFilter(); await settle(E, 50);
    assert.ok(!E.T.inOldWindow() && E.superThread.querySelector('.msg[data-id="e504"]'), "that part no longer kept");
    assert.ok(E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight <= 42, "the main chat is at its end, not where that part was left: " + E.scroller.scrollTop);
  }

  // ─── Case 11: A topic still on its way: what is typed or sent is meant for it, a jump calls it off, one that doesn't exist gives the text back ───
  {
    const cold = [msg(20, "慢话题", "user"), msg(21, "慢话题")];
    let answer = null;
    const E = createEnv({ onFetch: (url) => (url.startsWith("/api/super/topics/view") ? new Promise((done) => { answer = done; }) : null) });
    E.T.applyLiveSuper(live([msg(501), msg(502)], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })]));
    E.flushRAF();
    const open = async () => { E.T.enterTopicFilter("e20", "", "e21", { defaultBottom: true, fallbackTopic: "慢话题" }); await settle(E); };
    const arrive = async (r) => { answer(r || { body: { topic: topicRow("慢话题", ["e20", "e21"], cold[1], {}), entries: cold, has_older: false, has_newer: false } }); await settle(E); };
    typed(E, "主对话的草稿");
    await open();
    assert.equal(E.T.getActiveThread(), null, "not here yet");
    assert.equal(typed(E), "", "its own draft at once");
    assert.match(E.getEl("#super-input").placeholder, /慢话题/);
    typed(E, "给慢话题的");
    assert.deepEqual([E.T.sendContext().topic, E.T.sendContext().replyTo], ["慢话题", ""], "sent now, it goes to the topic");
    E.T.applyLiveSuper(live([msg(501), msg(502), msg(503)], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { state_revision: 5 })); await settle(E);
    assert.equal(typed(E), "给慢话题的", "and stays while other messages come in");
    await arrive();
    assert.deepEqual([E.T.getActiveThread(), typed(E)], ["e20", "给慢话题的"], "there with its text");
    E.T.exitTopicFilter(); await settle(E);
    assert.equal(typed(E), "主对话的草稿", "the main chat's kept");
    E.T.applyLiveSuper(live([msg(501), msg(502), msg(503)], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { chat_revision: 2, state_revision: 6 })); await settle(E);
    await open();
    void E.T.jumpToEntry("e501"); await settle(E, 50);
    await arrive();
    assert.deepEqual([E.T.getActiveThread(), typed(E)], [null, "主对话的草稿"], "a jump meanwhile stays where it went");
    await open();
    typed(E, "没处去的");
    await arrive({ status: 404, body: { error: "not found" } });
    await arrive({ status: 404, body: { error: "not found" } }); // asked again by its title
    assert.deepEqual([E.T.getActiveThread(), typed(E)], [null, "没处去的\n主对话的草稿"], "a topic that is gone gives its text to the main chat");
    assert.ok(!E.T.hasParkedDraft(), "none of it left out of reach");
    await open();
    E.advanceTime(200); // the skeleton is up
    E.T.applyLiveSuper(live([msg(501), msg(502), msg(503), msg(504)], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { chat_revision: 2, state_revision: 7, last_read_entry_id: "e503" })); await settle(E);
    E.T.leavePage();
    assert.ok(!E.superThread.querySelector('.msg[data-id="e504"]'), "nor is what came under the skeleton drawn on leaving, it would count as read");
    await arrive();
    E.T.setView("calico"); await settle(E);
    assert.deepEqual([E.T.getActiveThread(), E.T.draftKey()], [null, "main"], "the page left meanwhile: it is not opened behind the human's back");
    void E.T.openTopicByTitle("慢话题"); await settle(E);
    E.T.applyLiveSuper(live([msg(501), msg(502), msg(503), msg(504)], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { chat_revision: 3, state_revision: 8 })); await settle(E);
    await arrive();
    assert.equal(E.T.getActiveThread(), null, "an answer from before other topics changed");
    await arrive();
    assert.equal(E.T.getActiveThread(), "e20", "asked for again by its title");
  }

  // ─── Case 12: The last message of the topic shown is deleted: back to the main chat with its draft, without a complaint ───
  {
    const E = createEnv();
    const all = [msg(501), msg(502, "只此一条"), msg(503)];
    E.T.applyLiveSuper(live(all, [topicRow("只此一条", ["e502"], all[1], {})], { state_revision: 1 }));
    E.flushRAF();
    E.T.enterTopicFilter("e502", "", "e502", { defaultBottom: true, fallbackTopic: "只此一条" }); await settle(E);
    typed(E, "没发的话");
    E.T.applyLiveSuper(live([all[0], all[2]], [], { chat_revision: 2, state_revision: 2, deleted_entries: ["e502"] })); await settle(E);
    assert.deepEqual([E.T.getActiveThread(), typed(E), E.T.hasParkedDraft()], [null, "没发的话", false]);
    assert.doesNotMatch(E.getEl("#toasts").textContent || "", /未找到/, "its own deletion is no surprise");
  }

  // ─── Case 13: What the main chat has unread is not told in a topic, and waits there untouched ───
  {
    const E = createEnv();
    const topic = Array.from({ length: 12 }, (_, i) => msg(10 + i, "话题甲", i % 2 ? "calico" : "user"));
    const news = Array.from({ length: 5 }, (_, i) => msg(30 + i, "", "calico"));
    const at = (last, more) => live([...topic, ...news], [topicRow("话题甲", topic.map((e) => e.id), topic.at(-1), {})], { last_read_entry_id: last, topic_read_floor: last, ...more });
    E.T.applyLiveSuper(at("e21", { state_revision: 1 }));
    E.flushRAF();
    E.T.enterTopicFilter("e10", "", "e21", { defaultBottom: true, fallbackTopic: "话题甲" }); await settle(E);
    E.scroller.scrollTop = 0;
    E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 50);
    const label = () => String(E.getEl("#super-jump").getAttribute("aria-label"));
    assert.equal(E.getEl("#super-jump").hidden, false);
    assert.equal(label(), "跳到最新", "no unread count of another view");
    const to = E.T.sendContext();
    await E.T.sendSuper("话题里说一句", to.re, true, "c2", { topic: to.topic, replyTo: to.replyTo }); await settle(E, 50);
    assert.doesNotMatch(label(), /未读/, "nor after sending");
    assert.equal(E.T.skippedUnread(), null, "nor a way back to them in the main chat, which didn't move");
    assert.ok(reads(E).every((r) => r.topic), "the main chat isn't read by it: " + JSON.stringify(reads(E)));
    // A single untitled message has no topic to open: the main chat read past it reads it.
    assert.equal(E.T.isUnread("e34"), true);
    E.T.applyLiveSuper(at("e34", { topic_read_floor: "e21", state_revision: 2 })); await settle(E);
    assert.equal(E.T.isUnread("e34"), false);
  }

  // ─── Case 14: Escape closes what is open over the topic first, and only the next one leaves it ───
  {
    const E = createEnv();
    const all = [msg(501, "话题甲", "user"), msg(502, "话题甲")];
    E.T.applyLiveSuper(live(all, [topicRow("话题甲", ["e501", "e502"], all[1], {})]));
    E.flushRAF();
    E.T.enterTopicFilter("e501", "", "e502", { defaultBottom: true, fallbackTopic: "话题甲" }); await settle(E);
    for (const i of [0, 1, 2]) { // the pending list, the header's popover, the task options
      E.T.popups(i);
      E.pressEscape();
      assert.deepEqual([E.T.popups(), E.T.getActiveThread()], [false, "e501"]);
    }
    const late = (ev) => ev.preventDefault(); // one that came to the document later, as the selection's buttons do
    E.document.addEventListener("keydown", late);
    E.pressEscape();
    assert.equal(E.T.getActiveThread(), "e501");
    E.document.removeEventListener("keydown", late);
    const query = E.document.querySelector; // a toast is up: an open popover as well, but nothing to close first
    E.document.querySelector = (sel) => (sel.includes(":popover-open") && !sel.includes(":not(#toasts") ? E.getEl("#toasts") : query.call(E.document, sel));
    E.pressEscape();
    assert.equal(E.T.getActiveThread(), null);
  }

  // ─── Case 15: The main chat left at its end is back at it, or at what is new, whatever its composer or the topic's holds ───
  {
    const E = createEnv();
    const topic = [msg(1, "话题甲", "user"), msg(2, "话题甲")], talk = Array.from({ length: 30 }, (_, i) => msg(10 + i));
    let rev = 0;
    const show = (more = []) => E.T.applyLiveSuper(live([...topic, ...talk, ...more], [topicRow("话题甲", ["e1", "e2"], topic[1], {})], { state_revision: ++rev, last_read_entry_id: "e39", topic_read_floor: "e39" }));
    const dist = () => E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight;
    const enter = async () => { E.T.enterTopicFilter("e1", "", "e2", { defaultBottom: true, fallbackTopic: "话题甲" }); await settle(E, 50); };
    show(); await settle(E, 50);
    E.T.renderSuper({ scrollBottom: true }); await settle(E, 100);
    E.T.setReply("e39");
    // Only its stream came back, the chat was there all along: what is being replied to holds the place.
    const at = E.scroller.scrollTop;
    show(Array.from({ length: 4 }, (_, i) => msg(40 + i))); await settle(E, 50);
    E.T.renderSuper({ unreadAnchor: true }); await settle(E, 50);
    assert.equal(E.scroller.scrollTop, at, "a reconnect");
    show(); await settle(E, 50);
    await enter();
    E.T.exitTopicFilter(); await settle(E, 50);
    assert.ok(dist() <= 2, "with a message replied to in the main chat: " + dist());
    await enter();
    E.T.leavePage();
    E.T.route(); await settle(E, 50);
    assert.ok(E.T.getActiveThread() === null && dist() <= 2, "the same by way of another page: " + dist());
    await enter();
    E.T.exitTopicFilter();
    E.scroller.scrollTop -= 21; // the browser's, as the composer shrinks
    E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 50);
    assert.ok(dist() <= 2, "with the composer's height changing: " + dist());
    await enter();
    show(Array.from({ length: 12 }, (_, i) => msg(40 + i))); await settle(E, 50);
    E.T.exitTopicFilter(); await settle(E, 50);
    const sep = E.superThread.querySelector("#unread-sep");
    assert.ok(sep && Math.abs(sep.getBoundingClientRect().top) <= 60, "what is new comes first: " + sep?.getBoundingClientRect().top);
  }

  // ─── Case 16: Another client renames the topic shown while another is on its way, and deletes one that has a draft ───
  {
    const a = [msg(1, "话题甲", "user"), msg(2, "话题甲")], b = [msg(20, "慢话题", "user"), msg(21, "慢话题")], c = [msg(3, "小话题")], rest = [msg(30), msg(31)];
    const answers = [], slow = () => ({ ...topicRow("慢话题", [], b[1], {}), root_id: "e20", total_count: 2, preview: "…" });
    const E = createEnv({ onFetch: (url) => (url.startsWith("/api/super/topics/view") ? new Promise((done) => { answers.push(done); }) : null) });
    const rename = (t) => a.map((e) => ({ ...e, topic: t }));
    E.T.applyLiveSuper(live([...a, ...c, ...rest], [topicRow("话题甲", ["e1", "e2"], a[1], {}), topicRow("小话题", ["e3"], c[0], {}), slow()], { state_revision: 1 }));
    E.flushRAF();
    typed(E, "主对话的");
    E.T.enterTopicFilter("e3", "", "e3", { defaultBottom: true, fallbackTopic: "小话题" }); await settle(E);
    typed(E, "给小话题的");
    E.T.enterTopicFilter("e1", "", "e2", { defaultBottom: true, fallbackTopic: "话题甲" }); await settle(E);
    E.T.enterTopicFilter("e20", "", "e21", { defaultBottom: true, fallbackTopic: "慢话题" }); await settle(E);
    typed(E, "给慢话题的");
    const page = { body: { topic: topicRow("慢话题", ["e20", "e21"], b[1], {}), entries: b, has_older: false, has_newer: false } };
    const renamed = [topicRow("话题乙", ["e1", "e2"], rename("话题乙")[1], {}), slow()];
    E.T.applyLiveSuper(live([...rename("话题乙"), ...c, ...rest], [...renamed, topicRow("小话题", ["e3"], c[0], {})], { chat_revision: 2, state_revision: 2 })); await settle(E);
    assert.equal(typed(E), "给慢话题的", "the composer stays the clicked topic's");
    while (answers.length) answers.shift()(page);
    await settle(E);
    while (answers.length) answers.shift()(page);
    await settle(E);
    assert.deepEqual([E.T.getActiveThread(), typed(E)], ["e20", "给慢话题的"], "it opens all the same");
    E.T.applyLiveSuper(live([...rename("话题乙"), ...rest], renamed, { chat_revision: 3, state_revision: 3, deleted_entries: ["e3"] })); await settle(E);
    while (answers.length) answers.shift()(page);
    await settle(E);
    E.T.exitTopicFilter(); await settle(E);
    assert.equal(typed(E), "给小话题的\n主对话的", "the text for a topic deleted unseen is in the main chat");
    // The same rename with the other topic come to by Back: the address stays that one's.
    E.T.enterTopicFilter("e1", "", "e2", { defaultBottom: true, fallbackTopic: "话题乙" }); await settle(E);
    while (answers.length) answers.shift()({ body: { topic: renamed[0], entries: rename("话题乙"), has_older: false, has_newer: false } });
    await settle(E);
    assert.equal(E.T.getActiveThread(), "e1");
    E.T.applyLiveSuper(live([...rename("话题乙"), ...rest], renamed, { chat_revision: 4, state_revision: 4 })); await settle(E); // nothing kept of the other
    E.ctx.location.hash = "#/calico?topic=e20";
    E.ctx.history.replaceState = (_, __, url) => { E.ctx.location.hash = url; };
    E.T.openThreadDrawer("e20", "", "e20", { defaultBottom: true, skipHash: true }); await settle(E);
    E.T.applyLiveSuper(live([...rename("话题丙"), ...rest], [topicRow("话题丙", ["e1", "e2"], rename("话题丙")[1], {}), slow()], { chat_revision: 5, state_revision: 5 })); await settle(E);
    while (answers.length) answers.shift()(page);
    await settle(E);
    assert.deepEqual([E.T.getActiveThread(), E.ctx.location.hash], ["e20", "#/calico?topic=e20"]);
    // Called off instead: the address is that of what is shown.
    E.T.exitTopicFilter(); await settle(E);
    E.T.applyLiveSuper(live([...rename("话题丙"), ...rest], [topicRow("话题丙", ["e1", "e2"], rename("话题丙")[1], {}), slow()], { chat_revision: 6, state_revision: 6 })); await settle(E);
    E.ctx.location.hash = "#/calico?topic=e20";
    E.T.openThreadDrawer("e20", "", "e20", { defaultBottom: true, skipHash: true }); await settle(E);
    E.pressEscape();
    assert.deepEqual([E.T.getActiveThread(), E.ctx.location.hash], [null, "#/calico"]);
  }

  // ─── Case 17: Going to another view calls off a jump, still loading or not yet at rest ───
  {
    const cold = [msg(20, "慢话题", "user"), msg(21, "慢话题")], topic = Array.from({ length: 12 }, (_, i) => msg(501 + i, "话题甲", i % 2 ? "calico" : "user")), talk = Array.from({ length: 20 }, (_, i) => msg(520 + i));
    const waits = [];
    const E = createEnv({ onFetch: (url) => (/earlier|topics\/view/.test(url) ? new Promise((done) => { waits.push(() => done({ body: url.includes("earlier") ? { entries: [msg(1), msg(2), msg(3)], has_older: false, has_newer: true } : { topic: topicRow("慢话题", ["e20", "e21"], cold[1], {}), entries: cold, has_older: false, has_newer: false } })); }) : null) });
    E.T.applyLiveSuper(live([...topic, ...talk], [topicRow("话题甲", topic.map((e) => e.id), topic.at(-1), {}), topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { state_revision: 1 }));
    E.flushRAF();
    E.T.renderSuper({ scrollBottom: true }); await settle(E, 100);
    const arrive = async () => { while (waits.length) { waits.shift()(); await settle(E); } };
    const atEnd = (why) => assert.ok(!E.T.inOldWindow() && E.scroller.scrollHeight - E.scroller.scrollTop - E.scroller.clientHeight <= 2, why);
    const toA = () => E.T.enterTopicFilter("e501", "", "e512", { fallbackTopic: "话题甲" });
    toA(); await settle(E, 50);
    E.scroller.scrollTop = 0; E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 100);
    E.T.exitTopicFilter(); await settle(E, 50); atEnd("the main chat at its end");
    void E.T.jumpToEntry("e2"); await settle(E);
    E.T.enterTopicFilter("e20", "", "e21", { defaultBottom: true, fallbackTopic: "慢话题" }); await settle(E);
    await arrive();
    assert.equal(E.T.getActiveThread(), "e20");
    E.T.exitTopicFilter(); await settle(E, 50); atEnd("a topic to be fetched, clicked meanwhile");
    void E.T.jumpToEntry("e2"); await settle(E);
    toA(); await settle(E);
    await arrive();
    assert.equal(E.T.getActiveThread(), "e501");
    void E.T.jumpToEntry("e503"); await E.flushMicrotasks();
    E.T.exitTopicFilter(); await settle(E, 50); atEnd("one at hand, and a jump in it");
  }

  const workersOnly = Object.fromEntries(["查慢查询", "定位慢查询"].map((t) => ["topic:" + t, { topic: { root_id: "topic:" + t, latest_id: "", topic: t, title: t, total_count: 0, reply_count: 0, workers: ["w1"], active_workers: ["w1"] }, entries: [], has_older: false, has_newer: false }]));
  // ─── Case 18: A topic of workers alone, renamed by another client: shown under its new name, with its draft ───
  {
    const E = createEnv({ topicResponses: workersOnly });
    const at = (t, rev) => live([msg(501), msg(502)], [], { chat_revision: rev, state_revision: rev, workers: [{ name: "w1", topic: t, status: "working" }] });
    E.T.applyLiveSuper(at("查慢查询", 1));
    E.flushRAF();
    E.T.enterTopicFilter("topic:查慢查询", "", "", { defaultBottom: true, fallbackTopic: "查慢查询" }); await settle(E);
    typed(E, "给它们的");
    E.T.applyLiveSuper(at("定位慢查询", 2)); await settle(E);
    assert.deepEqual([E.T.getActiveThread(), E.T.draftKey(), typed(E)], ["topic:定位慢查询", "#定位慢查询", "给它们的"]);
  }

  // ─── Case 19: Drafts of topics not shown, as another client changes them: each stays with what is left of its topic, and another window's alone ───
  {
    const E = createEnv({ topicResponses: workersOnly });
    const a = [msg(1, "话题甲", "user"), msg(2, "话题甲")], u = [msg(5, "", "user"), { ...msg(6), re: { entry: "e5", who: "你", text: "" } }], c = [msg(8, "别的窗口")], rest = [msg(30), msg(31)];
    const row = (t, list) => topicRow(t, list.map((e) => e.id), list.at(-1), {});
    const at = (rev, lists, t, more) => live([...lists.flat(), ...rest], lists.filter((l) => l[0]?.topic).map((l) => row(l[0].topic, l)), { chat_revision: rev, state_revision: rev, threads: lists.filter((l) => l[0] && !l[0].topic).map((l) => row("", l)), workers: [{ name: "w1", topic: t, status: "working" }], ...more });
    E.T.applyLiveSuper(at(1, [a, u, c], "查慢查询")); E.flushRAF();
    const visit = async (root, title, text) => { E.T.enterTopicFilter(root, "", "", { defaultBottom: true, fallbackTopic: title }); await settle(E); if (text) typed(E, text); return typed(E); };
    typed(E, "主对话的");
    await visit("e1", "话题甲", "给甲的");
    await visit("e5", "", "给未命名的");
    E.T.storeDraft("#别的窗口", "另一个窗口的", "e8");
    await visit("topic:查慢查询", "查慢查询", "给它们的");
    E.T.exitTopicFilter(); await settle(E);
    const now = at(1, [a, u, c], "查慢查询", { state_revision: 2 });
    now.topics[0].entry_ids = []; // the first topic's messages have moved out of the snapshot: its title tells
    E.T.applyLiveSuper(now); await settle(E);
    E.T.applyLiveSuper(at(3, [[a[1]], [{ ...u[1], re: null }]], "定位慢查询", { deleted_entries: ["e1", "e5", "e8"] })); await settle(E);
    assert.equal(typed(E), "主对话的", "nothing of them comes to the main chat");
    assert.deepEqual([await visit("e2", "话题甲"), await visit("e6", ""), await visit("topic:定位慢查询", "定位慢查询")], ["给甲的", "给未命名的", "给它们的"]);
    assert.equal(E.T.storedDraft("#别的窗口"), "另一个窗口的", "the other window sees to its own");
    E.T.exitTopicFilter(); await settle(E);
    const first = [msg(40, "定位慢查询")];
    E.T.applyLiveSuper(at(3, [[a[1]], first], "定位慢查询", { state_revision: 4 })); await settle(E);
    E.T.applyLiveSuper(at(5, [[a[1]], first], "话题甲")); await settle(E);
    assert.equal(await visit("e40", "定位慢查询"), "给它们的", "its worker given another topic, it still has its draft");
  }

  // ─── Case 19: A topic on its way covers the chat: nothing under the skeleton is read, its place is kept, and what calls the topic off sets the address right ───
  {
    const cold = [msg(20, "慢话题", "user"), msg(21, "慢话题")], talk = Array.from({ length: 30 }, (_, i) => msg(501 + i));
    const answers = [], E = createEnv({ onFetch: (url) => (url.startsWith("/api/super/topics/view") ? new Promise((done) => { answers.push(done); }) : null) });
    const at = () => E.ctx.location.hash, go = (h) => { E.ctx.location.hash = h; };
    E.ctx.history.replaceState = E.ctx.history.pushState = (_, __, url) => { if (url) go(url); };
    E.T.applyLiveSuper(live(talk, [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { last_read_entry_id: "e525", topic_read_floor: "e525" })); await settle(E, 100);
    const show = (n) => E.T.applyLiveSuper(live([...talk, ...Array.from({ length: n }, (_, i) => msg(531 + i))], [topicRow("慢话题", [], cold[1], {}, { root_id: "e20", total_count: 2, preview: "…" })], { last_read_entry_id: "e525", topic_read_floor: "e525", state_revision: 1 + n }));
    const back = async () => { go("#/calico?topic=" + encodeURIComponent("慢话题")); E.T.route(); await settle(E); E.advanceTime(200); }; // Back came to its address; the skeleton is up
    const arrive = async () => { while (answers.length) answers.shift()({ body: { topic: topicRow("慢话题", ["e20", "e21"], cold[1], {}), entries: cold, has_older: false, has_newer: false } }); await settle(E); };
    E.scroller.scrollTop = 300; E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 100);
    const place = E.scroller.scrollTop, read = E.T.readCursor();
    await back();
    E.scroller.scrollTop = E.scroller.scrollHeight; // the skeleton is short: the list stands at its end
    E.advanceTime(500); E.T.readByScroll(); await settle(E, 100);
    assert.equal(E.T.readCursor(), read, "what is below the chat's place isn't read by it");
    void E.T.jumpToEntry("e510"); await settle(E, 50);
    assert.equal(at(), "#/calico", "a jump leaves the chat's address, a reload stays in it");
    await arrive();
    await back();
    void E.T.openTopicByTitle("别的话题"); await settle(E);
    while (answers.length) answers.shift()({ status: 500, body: { error: "down" } });
    await settle(E);
    assert.deepEqual([E.T.getActiveThread(), at()], [null, "#/calico"], "nor that of the one called off for another, which failed");
    E.scroller.scrollTop = place; E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 100);
    await back();
    E.scroller.scrollTop = 0; E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 100);
    E.pressEscape(); await settle(E, 100);
    assert.ok(Math.abs(E.T.readingPlace().scrollTop - place) <= 4 && Math.abs(E.scroller.scrollTop - place) <= 4, "called off: the chat goes on from its place, not the skeleton's: " + [E.T.readingPlace().scrollTop, E.scroller.scrollTop, place]);
    await arrive();
    await back();
    show(1); await settle(E); // under the skeleton
    void E.T.openTopicByTitle("别的话题"); await settle(E); // its own skeleton isn't up yet
    E.scroller.scrollTop = E.scroller.scrollHeight;
    E.advanceTime(20); E.T.readByScroll(); E.advanceTime(120); await settle(E);
    assert.equal(E.T.readCursor(), read, "nor from one topic on its way to the next");
    E.advanceTime(200); E.pressEscape(); await settle(E);
    assert.ok(E.superThread.querySelector('.msg[data-id="e531"]'), "what came under the first skeleton is drawn once the second is called off");
    await arrive();
    E.scroller.scrollTop = place; E.scroller.dispatchEvent({ type: "scroll" }); await settle(E, 100);
    await back();
    E.scroller.scrollTop = 0;
    go("#/prefs"); E.T.route();
    assert.ok(!E.T.mainPlace().atBottom && Math.abs(E.T.mainPlace().scrollTop - place) <= 4, "left for another page: the chat's place, not the skeleton's: " + JSON.stringify(E.T.mainPlace()));
    await arrive();
    go("#/calico"); E.T.route(); await settle(E, 50);
    E.T.openToday(); await settle(E);
    await back();
    go("#/calico?view=today"); E.T.route(); // Forward
    await arrive();
    assert.deepEqual([E.T.todayOpen(), E.T.getActiveThread(), at()], [true, null, "#/calico?view=today"], "Forward to Today: the topic doesn't take its place");
  }

  console.log("ALL_TOPIC_QUOTE_JUMP_AND_SCROLL_MEMORY_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("topic quote jump & scroll memory test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
