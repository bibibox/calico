package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepliedPillCrossTopicJumpAndDrawerSupersededGoto(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-07T08:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const apiCalls = [];
  const scrollToCalls = [];
  const earlierResponses = new Map(Object.entries(opts.earlierResponses || {}));
  const topicResponses = new Map(Object.entries(opts.topicResponses || {}));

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
      if (part.includes(":hover")) continue;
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
        const prefixEq = am.indexOf("^=");
        if (prefixEq >= 0) {
          const k = am.slice(0, prefixEq).trim();
          const v = am.slice(prefixEq + 2).trim().replace(/^["']|["']$/g, "");
          if (!String(node.getAttribute(k) || "").startsWith(v)) ok = false;
          continue;
        }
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
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 160); },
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
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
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
        el.children[idx] = next;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") { el.title = sv; }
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
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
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
      dispatchEvent(ev) {
        const arr = listeners.get(ev.type) || [];
        for (const fn of [...arr]) fn(ev);
      },
      getAnimations() { return []; },
      scrollTo(arg) {
        const top = typeof arg === "object" ? Number(arg.top) : Number(arg);
        const behavior = typeof arg === "object" ? (arg.behavior || "auto") : "auto";
        scrollToCalls.push({ elId: el.id, top, behavior });
        el.scrollTop = top;
      },
      getBoundingClientRect() {
        if (el.id === "super-scroller" || el.id === "td-body") {
          return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        }
        if (el.classList.contains("msg") && el.dataset?.id) {
          const row = el.closest(".say, .mine");
          const rows = superThread.children || [];
          const idx = rows.indexOf(row);
          const docTop = (idx >= 0 ? idx : 0) * 180;
          const top = docTop - scroller.scrollTop;
          return { top, bottom: top + 60, left: 40, right: 560, width: 520, height: 60 };
        }
        if (el.classList.contains("td-node")) {
          const idx = tdList.children.indexOf(el);
          const docTop = (idx >= 0 ? idx : 0) * 120;
          const top = docTop - tdBody.scrollTop;
          return { top, bottom: top + 60, left: 0, right: 420, width: 420, height: 60 };
        }
        return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 };
      },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
      [Symbol.for("nodejs.util.inspect.custom")]: {
        value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + (el._className ? "." + el._className : "") + ">",
        enumerable: false,
        configurable: true,
      },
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
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const tdDrawer = getEl("#thread-drawer");
  tdDrawer.hidden = true;
  const tdHead = makeEl("", "DIV");
  tdHead.className = "td-head";
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdHead);
  tdDrawer.appendChild(tdBody);
  body.appendChild(vCalico);
  body.appendChild(tdDrawer);
  for (const s of [
    "#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump",
    "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#td-send", "#td-workers",
    "#td-target", "#td-target-text", "#td-target-reset", "#td-close", "#td-scrim", "#td-handle", "#td-widen",
    "#np-threads-cnt", "#calico-threads-list",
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
    removeEventListener() {},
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
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch {}
      apiCalls.push({ url, method: init.method || (init.body ? "POST" : "GET"), body });
      const mkResp = (obj) => {
        const raw = JSON.stringify(obj);
        return {
          ok: true, status: 200,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj, text: async () => raw,
        };
      };
      if (String(url).startsWith("/api/super/topics/view")) {
        const entry = new URL(url, "http://localhost").searchParams.get("entry");
        return mkResp(topicResponses.get(entry) || {});
      }
      if (String(url).startsWith("/api/super/earlier")) {
        const parsed = new URL(url, "http://127.0.0.1:7788");
        const anchor = parsed.searchParams.get("anchor") || "";
        const payload = earlierResponses.get(anchor) || { entries: [] };
        return mkResp(payload);
      }
      return mkResp({ ok: true });
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = () => {};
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
    "    getChatEntries: () => liveChatEntries().map((e) => e.id),",
    "    getActiveJump: () => activeJump ? { seq: activeJump.seq, sourceId: activeJump.sourceId, targetId: activeJump.targetId, phase: activeJump.phase } : null,",
    "    getJumpSeq: () => ScrollController.progSeq,",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "    closeThreadDrawer: (o) => closeThreadDrawer(o),",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "failed to locate final boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
  vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });

  function flushRAF() {
    for (let guard = 0; guard < 12 && rafQueue.length; guard++) {
      const q = rafQueue;
      rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(rounds = 8) {
    for (let i = 0; i < rounds; i++) {
      await Promise.resolve();
    }
  }
  function clickOnElement(target, elToDispatch = null) {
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
    if (elToDispatch) {
      elToDispatch.dispatchEvent(ev);
    } else {
      let cur = target;
      while (cur && !ev.propagationStopped) {
        cur.dispatchEvent(ev);
        cur = cur.parentElement;
      }
      if (!ev.propagationStopped) {
        for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
      }
    }
    return ev;
  }

  ctx.__T.setView("calico");
  return { ctx, T: ctx.__T, getEl, apiCalls, scrollToCalls, flushRAF, flushMicrotasks, clickOnElement };
}

(async () => {
  const t0 = "2026-12-07T07:50:00.000Z";
  const t1 = "2026-12-07T07:52:00.000Z";
  const t2 = "2026-12-07T07:54:00.000Z";
  const t3 = "2026-12-07T07:56:00.000Z";

  // ─── Case 1: Cross-topic in_place reply switches & focuses when original topic drawer is already open ───
  function topicRow(title, ids, latest, parentIds, extra = {}) {
    return { root_id: ids[0], latest_id: latest.id, latest_at: latest.at, latest_role: latest.role,
      title, topic: title, total_count: ids.length, entry_ids: ids, parent_ids: parentIds, ...extra };
  }

  {
    const E = createEnv();
    const box = E.getEl("#super-thread");
    const tdList = E.getEl("#td-list");

    const topicBRoot = { id: "e5", role: "user", topic: "登录超时", text: "登录接口偶尔超时", at: t0 };
    const topicBReply = { id: "e6", role: "calico", topic: "登录超时", text: "正在核对登录链路日志", re: { entry: "e5", who: "你", text: topicBRoot.text }, at: t0 };
    const topicARoot = { id: "e10", role: "calico", topic: "发布准备", text: "夜间基线已通过，准备发版吗？", at: t1 };
    const topicAReply1 = { id: "e11", role: "user", topic: "发布准备", text: "等回归报告出来再切", re: { entry: "e10", who: "Calico", text: topicARoot.text }, at: t1 };
    const topicAReply2 = { id: "e12", role: "calico", topic: "发布准备", text: "好的，报告出来我通知你", re: { entry: "e11", who: "你", text: topicAReply1.text }, at: t2 };
    const inPlaceBeforeTopic = { id: "e13", role: "user", in_place: true, text: "顺手跟进下登录超时那条", re: { entry: "e10", who: "Calico", text: topicARoot.text }, at: t2 };

    // Step 1a: Initially in_place reply has no explicit topic yet -> points to e10
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [topicBRoot, topicBReply, topicARoot, topicAReply1, topicAReply2, inPlaceBeforeTopic],
      topics: [topicRow("登录超时", ["e5", "e6"], topicBReply, { e6: "e5" }),
        topicRow("发布准备", ["e10", "e11", "e12", "e13"], inPlaceBeforeTopic, { e11: "e10", e12: "e11", e13: "e10" }, { has_in_place: true })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const msgE10 = box.querySelector('.msg.assistant[data-id="e10"]');
    const pillBefore = msgE10?.querySelector('button.inplace-receipt[data-focus-msg="e13"]');
    assert.equal(Boolean(pillBefore), true, "e10 renders .inplace-receipt for e13");
    assert.equal(pillBefore.dataset.openThread, "e10", "before topic backfill, capsule targets e10");

    // Step 1b: Backend asynchronously backfills topic="登录超时" onto e13 -> patches data-open-thread in-place without DOM replacement
    const inPlaceCrossTopic = { ...inPlaceBeforeTopic, topic: "登录超时" };
    const topicBFollowUp = { id: "e14", role: "calico", topic: "登录超时", text: "收到，已合并进登录超时排查", re: { entry: "e13", who: "你", text: inPlaceCrossTopic.text }, at: t3 };
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [topicBRoot, topicBReply, topicARoot, topicAReply1, topicAReply2, inPlaceCrossTopic, topicBFollowUp],
      topics: [topicRow("登录超时", ["e5", "e6", "e13", "e14"], topicBFollowUp, { e6: "e5", e13: "e10", e14: "e13" }, { has_in_place: true }),
        topicRow("发布准备", ["e10", "e11", "e12"], topicAReply2, { e11: "e10", e12: "e11" })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const pillAfter = box.querySelector('.msg.assistant[data-id="e10"] button.inplace-receipt[data-focus-msg="e13"]');
    assert.equal(pillAfter === pillBefore, true, "topic backfill patches data-open-thread on exact button DOM node in-place without replay");
    assert.equal(pillAfter.dataset.openThread, "e5", "cross-topic in_place capsule resolves data-open-thread to reply's topic root e5");
    assert.equal(pillAfter.getAttribute("data-open-thread"), "e5", "data-open-thread attribute synced to e5");

    // Step 1c: Open original topic A drawer (e10), then click .inplace-receipt -> must switch to e5 and focus e13
    E.T.openThreadDrawer("e10");
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e10", "original topic A drawer is open");
    assert.equal(Boolean(tdList.querySelector('.td-node[data-td-id="e13"]')), false, "topic A drawer does not contain cross-topic reply e13");

    const ev = E.clickOnElement(pillAfter);
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(ev.defaultPrevented, true, "clicking .inplace-receipt prevents default");
    assert.equal(E.T.getActiveThread(), "e5", "clicking cross-topic .inplace-receipt while original topic drawer is open switches to topic B (e5)");
    const focusedE13 = tdList.querySelector('.td-node[data-td-id="e13"]');
    assert.equal(Boolean(focusedE13), true, "topic B drawer renders target reply e13");
    assert.equal(focusedE13.classList.contains("is-focused"), true, "target reply e13 receives is-focused highlight");

    // Step 1d: Even with a stale rootId hint (e10) passed to openThreadDrawer("e10", "e13", "e13"), focusMsgId redirects to e5
    E.T.openThreadDrawer("e10");
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e10", "re-opened original topic A drawer");
    E.T.openThreadDrawer("e10", "e13", "e13");
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e5", "openThreadDrawer redirects stale rootId to focusMsgId topic root e5");
    const focusedStale = tdList.querySelector('.td-node[data-td-id="e13"]');
    assert.equal(Boolean(focusedStale), true, "redirected drawer contains e13");
    assert.equal(focusedStale.classList.contains("is-focused"), true, "redirected drawer focuses e13");
  }

  // ─── Case 2: Target reply fetched via the topic endpoint automatically switches topic and focuses ───
  {
    const earlierBatch = [
      { id: "e30", role: "user", topic: "历史告警", text: "上周的慢查询告警再看一眼", at: t0 },
      { id: "e35", role: "user", in_place: true, topic: "历史告警", text: "这条是跨到历史告警话题的回复", re: { entry: "e50", who: "Calico", text: "主话题确认" }, at: t1 },
      { id: "e36", role: "calico", topic: "历史告警", text: "好的，已归档到历史告警排查", re: { entry: "e35", who: "你", text: "这条是跨到历史告警话题的回复" }, at: t1 },
    ];
    const E = createEnv({
      topicResponses: {
        e35: { entries: earlierBatch, topic: topicRow("历史告警", ["e30", "e35", "e36"], earlierBatch[2], { e35: "e50", e36: "e35" }, { has_in_place: true }) },
      },
    });
    const tdList = E.getEl("#td-list");

    const curRoot = { id: "e50", role: "calico", topic: "主话题确认", text: "主话题确认，今天推进哪一步？", at: t2 };
    const curReply1 = { id: "e51", role: "user", topic: "主话题确认", text: "先跑完压测", re: { entry: "e50", who: "Calico", text: curRoot.text }, at: t2 };
    const curReply2 = { id: "e52", role: "calico", topic: "主话题确认", text: "收到，跑完汇报", re: { entry: "e51", who: "你", text: curReply1.text }, at: t3 };

    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: [curRoot, curReply1, curReply2],
      topics: [topicRow("主话题确认", ["e50", "e51", "e52"], curReply2, { e51: "e50", e52: "e51" })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Resolve the unloaded focus before opening the drawer.
    E.T.openThreadDrawer("e50", "e35", "e35");
    assert.equal(E.T.getActiveThread(), null, "drawer waits for the requested topic");

    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();

    assert.equal(
      E.apiCalls.some((c) => c.url.includes("/api/super/topics/view?entry=e35")),
      true,
      "missing focusMsgId requests its topic from the server",
    );
    assert.equal(E.T.getActiveThread(), "e30", "the server maps the focus to topic e30");
    const focusedE35 = tdList.querySelector('.td-node[data-td-id="e35"]');
    assert.equal(Boolean(focusedE35), true, "switched drawer renders fetched target e35");
    assert.equal(focusedE35.classList.contains("is-focused"), true, "switched drawer focuses fetched target e35");
    assert.deepEqual(Array.from(E.T.getChatEntries()), ["e50", "e51", "e52"], "drawer history stays out of the main chat window");
  }

  // ─── Case 3: Clicking [data-superseded-goto] inside thread drawer triggers jumpToEntry ───
  {
    const E = createEnv();
    const box = E.getEl("#super-thread");
    const tdList = E.getEl("#td-list");

    const e70 = { id: "e70", role: "user", topic: "部署确认", text: "准备做灰度发布", at: t0 };
    const e71 = {
      id: "e71",
      role: "calico",
      topic: "部署确认",
      text: "旧版确认：选哪套方案？",
      options: ["方案 A", "方案 B"],
      pick: { state: "superseded", by: "e73", at: t2 },
      re: { entry: "e70", who: "你", text: e70.text },
      at: t1,
    };
    const e72 = { id: "e72", role: "user", topic: "部署确认", text: "加上回滚方案再问一次", re: { entry: "e71", who: "Calico", text: e71.text }, at: t1 };
    const e73 = {
      id: "e73",
      role: "calico",
      topic: "部署确认",
      text: "新版确认：已补回滚方案，选哪套？",
      options: ["方案 A + 回滚", "方案 B + 回滚"],
      re: { entry: "e72", who: "你", text: e72.text },
      at: t2,
    };

    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [e70, e71, e72, e73],
      topics: [topicRow("部署确认", ["e70", "e71", "e72", "e73"], e73, { e71: "e70", e72: "e71", e73: "e72" }, { pending_ids: ["e73"], pending_kind: "opt" })],
      workers: [], pending: [{ id: "e73", at: t2, summary: e73.text, options: e73.options }], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("e70");
    E.flushRAF();
    assert.equal(E.T.getActiveThread(), "e70", "topic drawer for e70 is open");

    const gotoBtn = tdList.querySelector('button[data-superseded-goto="e73"]');
    assert.equal(Boolean(gotoBtn), true, "drawer renders superseded receipt [data-superseded-goto=\"e73\"] button");
    const arrowSpan = gotoBtn.querySelector(".rr-goto-arrow");
    assert.equal(Boolean(arrowSpan), true, "superseded goto button renders nested .rr-goto-arrow span");

    const seqBefore = E.T.getJumpSeq();
    // Click on inner span to verify closest("[data-superseded-goto]") forwarding in #td-list
    const ev = E.clickOnElement(arrowSpan, tdList);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();

    assert.equal(ev.defaultPrevented, true, "drawer click on [data-superseded-goto] prevents default");
    assert.equal(E.T.getJumpSeq() > seqBefore, true, "drawer [data-superseded-goto] triggers jumpToEntry");
    assert.equal(E.T.getActiveJump()?.targetId, "e73", "jumpToEntry targets superseded replacement e73");
    const targetMsgEl = box.querySelector('.msg.assistant[data-id="e73"]');
    assert.equal(Boolean(targetMsgEl), true, "target e73 exists in main stream");
    assert.equal(targetMsgEl.classList.contains("flash"), true, "jumpToEntry flashes target e73 in main stream");
  }

  console.log("ALL_REPLIED_PILL_CROSS_TOPIC_AND_SUPERSEDED_GOTO_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, threadJSPath)
	if err != nil {
		t.Fatalf("replied pill cross-topic jump test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
