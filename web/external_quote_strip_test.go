package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalQuoteStripRenderExpandAndDrawerParity(t *testing.T) {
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

function createEnv() {
  let fakeNow = Date.parse("2026-12-14T11:00:00.000Z");
  let timerSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const apiCalls = [];
  const toasts = [];
  let copiedText = "";
  let selectionText = "";

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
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
        if (cur) cur._textOnly = (cur._textOnly || "") + decodeAttr(m[2]);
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
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim().replace(/^:scope\s*>\s*/, "");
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
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName: tagName.toUpperCase(), _className: "", _innerHTML: "", _textOnly: "",
      children: [], parentElement: null, hidden: false, disabled: false, open: false, value: "",
      scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetHeight: 40, offsetWidth: 320,
      isConnected: true, dataset: {},
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get parentNode() { return el.parentElement; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) {
        el._innerHTML = String(v || "");
        parseHtmlInto(el, el._innerHTML);
      },
      get textContent() {
        let out = el._textOnly || "";
        for (const ch of el.children) out += ch.textContent;
        return out;
      },
      set textContent(v) { el.children = []; el._innerHTML = String(v || ""); el._textOnly = String(v || ""); },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch.parentElement && ch.parentElement !== el) ch.parentElement.removeChild(ch);
        ch.parentElement = el;
        el.children.push(ch);
        return ch;
      },
      insertBefore(ch, ref) {
        if (!ch) return ch;
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        ch.parentElement = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, ch);
        else el.children.push(ch);
        return ch;
      },
      removeChild(ch) {
        const i = el.children.indexOf(ch);
        if (i >= 0) { el.children.splice(i, 1); ch.parentElement = null; }
        return ch;
      },
      replaceChild(next, old) {
        const i = el.children.indexOf(old);
        if (i >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          next.parentElement = el;
          old.parentElement = null;
          el.children[i] = next;
        }
        return old;
      },
      remove() { el.parentElement?.removeChild(el); },
      setAttribute(k, v) {
        const val = String(v);
        attrs.set(k, val);
        if (k === "id") el.id = val;
        else if (k === "class") el.className = val;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = val;
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className || null;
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
      querySelector(sel) { return walk(el, (n) => matchesSimple(n, sel)); },
      querySelectorAll(sel) { return collect(el, (n) => matchesSimple(n, sel)); },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentElement;
        }
        return null;
      },
      getBoundingClientRect() {
        const h = el.classList.contains("is-expanded") ? 140 : 42;
        return { top: 120, bottom: 120 + h, left: 0, right: 320, width: 320, height: h };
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
      focus() {},
      scrollIntoView() {},
      scrollTo() {},
    };
    el.classList = makeClassList(el);
    return el;
  }

  const rootDoc = makeEl("root-doc", "BODY");
  const appEl = makeEl("app", "DIV");
  const vCalico = makeEl("v-calico", "SECTION");
  const superViewer = makeEl("super-viewer", "DIV");
  superViewer.className = "viewer chatbg";
  const superThread = makeEl("super-thread", "DIV");
  superViewer.appendChild(superThread);
  vCalico.appendChild(superViewer);
  const tdPane = makeEl("thread-drawer", "ASIDE");
  tdPane.className = "threadpane";
  const tdBody = makeEl("td-body", "DIV");
  tdBody.className = "td-body";
  const tdList = makeEl("td-list", "DIV");
  tdBody.appendChild(tdList);
  tdPane.appendChild(tdBody);
  const tdTitle = makeEl("td-title", "DIV");
  const tdMeta = makeEl("td-meta", "DIV");
  const tdCount = makeEl("td-count", "SPAN");
  const tdTopic = makeEl("td-topic", "SPAN");
  const tdInput = makeEl("td-input", "TEXTAREA");
  const tdForm = makeEl("td-form", "FORM");
  const toastEl = makeEl("toast", "DIV");
  appEl.appendChild(vCalico);
  appEl.appendChild(tdPane);
  appEl.appendChild(tdTitle);
  appEl.appendChild(tdMeta);
  appEl.appendChild(tdCount);
  appEl.appendChild(tdTopic);
  appEl.appendChild(tdInput);
  appEl.appendChild(tdForm);
  appEl.appendChild(toastEl);
  rootDoc.appendChild(appEl);

  const byId = new Map();
  const register = (el) => {
    if (el.id) byId.set(el.id, el);
    for (const ch of el.children) register(ch);
  };
  register(rootDoc);

  const document = {
    documentElement: makeEl("html", "HTML"),
    body: rootDoc,
    visibilityState: "visible",
    hidden: false,
    activeElement: null,
    getElementById(id) { return byId.get(id) || null; },
    querySelector(sel) {
      if (/^#[a-zA-Z0-9_-]+$/.test(sel)) return byId.get(sel.slice(1)) || rootDoc.querySelector(sel);
      return rootDoc.querySelector(sel);
    },
    querySelectorAll(sel) { return rootDoc.querySelectorAll(sel); },
    createElement(tag) { return makeEl("", tag); },
    createRange() { return {}; },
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
    execCommand() { return false; },
  };
  const storage = new Map();
  const localStorage = {
    getItem(k) { return storage.has(k) ? storage.get(k) : null; },
    setItem(k, v) { storage.set(k, String(v)); },
    removeItem(k) { storage.delete(k); },
  };
  const win = {
    document, localStorage, location: { hash: "#/calico", pathname: "/", search: "", origin: "http://127.0.0.1" },
    history: { replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      clipboard: { writeText: async (t) => { copiedText = String(t || ""); } },
    },
    innerWidth: 1440, innerHeight: 900, scrollY: 0,
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ toString: () => selectionText }),
    addEventListener() {}, removeEventListener() {},
    requestAnimationFrame(cb) { rafQueue.push(cb); return rafQueue.length; },
    cancelAnimationFrame() {},
    setTimeout(fn) { const id = timerSeq++; timers.set(id, fn); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; },
    clearInterval() {},
    fetch: async (url) => {
      apiCalls.push(String(url));
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entries: [] }), text: async () => "{}" };
    },
    CSS: { escape: (s) => String(s || "").replace(/[^a-zA-Z0-9_-]/g, "\\$&") },
    URL, URLSearchParams, Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    performance: { now: () => fakeNow },
    Date,
  };
  win.window = win;
  win.globalThis = win;
  const ctx = vm.createContext(win);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

  // Expose internal helpers from inside the IIFE for deterministic unit testing.
  const instrumented = appSrc.replace(
    /\}\)\(\);\s*$/,
    "  window.__testHooks = {\n" +
    "    isStructuredExternalQuote,\n" +
    "    isExternalQuoteExpandable,\n" +
    "    renderExternalQuoteHtml,\n" +
    "    setExternalQuoteExpanded,\n" +
    "    expandedExternalQuoteKeys,\n" +
    "    buildSuperQuoteInfo,\n" +
    "    analyzeSuperQuote,\n" +
    "    renderSuperQuoteHtml,\n" +
    "    buildSuperUserItem,\n" +
    "    drawSuper,\n" +
    "    openThreadDrawer,\n" +
    "    drawThreadDrawer,\n" +
    "    setSup: (next) => { sup = next; },\n" +
    "    getSup: () => sup,\n" +
    "    setView: (v) => { view = v; },\n" +
    "    setToastSpy: (fn) => { const orig = toast; toast = (...a) => { fn(...a); return orig(...a); }; },\n" +
    "  };\n})();\n"
  );
  vm.runInContext(instrumented, ctx, { filename: "app.js" });
  const hooks = win.__testHooks;
  hooks.setToastSpy((msg, kind) => toasts.push({ msg, kind }));

  const dispatchDocClick = (target) => {
    const ev = {
      type: "click",
      target,
      detail: 1,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
    };
    for (const fn of (docListeners.get("click") || [])) fn(ev);
    return ev;
  };

  return {
    hooks,
    superThread,
    tdList,
    apiCalls,
    toasts,
    dispatchDocClick,
    getCopiedText: () => copiedText,
    setSelectionText: (s) => { selectionText = s; },
  };
}

(async () => {
  const env = createEnv();
  const { hooks, superThread, tdList } = env;

  const shortQuote = { who: "Alice", text: "今晚 8 点前可以发版吗？" };
  const longQuote = {
    who: "Bob",
    text: "线上告警汇总（P1）：\n1. gateway 502 错误率升至 3.4%\n2. 上游超时集中在 eu-west 节点\n3. 建议先切流量到备用集群，再排查连接池耗尽问题",
  };
  const quoteOnly = {
    who: "Carol",
    text: "第一行：评审记录\n第二行：接口契约确认\n第三行：回归用例全绿",
  };

  // 1) Expandability heuristic tests.
  assert.equal(hooks.isStructuredExternalQuote(shortQuote), true);
  assert.equal(hooks.isStructuredExternalQuote({ entry: "e1", who: "Calico", text: "in-app" }), false);
  assert.equal(hooks.isStructuredExternalQuote({ worker: "wk1", who: "wk1", text: "worker" }), false);
  assert.equal(hooks.isStructuredExternalQuote({ excerpt: true, who: "Calico", text: "excerpt" }), false);
  assert.equal(hooks.isExternalQuoteExpandable(shortQuote.who, shortQuote.text), false, "short 1-line external quote should not require expand button");
  assert.equal(hooks.isExternalQuoteExpandable(longQuote.who, longQuote.text), true, "multi-line external quote should be expandable");
  assert.equal(hooks.isExternalQuoteExpandable("Alice", "a".repeat(120)), true, "long single-line external quote should be expandable");

  // 2) Render main timeline containing short external quote, long external quote (with a Calico reply making a 2-message topic thread!),
  //    and a quote-only user entry with empty text.
  hooks.setView("calico");
  hooks.setSup({
    router: { alive: true, status: "idle", kind: "claude" },
    entries: [
      { id: "e10", role: "user", at: "2026-12-14T10:00:00Z", text: "可以，我来盯着。", re: shortQuote },
      { id: "e11", role: "user", at: "2026-12-14T10:01:00Z", topic: "网关 502 排查", text: "先切备用集群，同时拉日志看连接池。", re: longQuote },
      { id: "e12", role: "calico", at: "2026-12-14T10:02:00Z", topic: "网关 502 排查", text: "已切流并开始排查连接池指标。", re: { entry: "e11", who: "你", text: "先切备用集群，同时拉日志看连接池。" } },
      { id: "e13", role: "user", at: "2026-12-14T10:03:00Z", topic: "网关 502 排查", text: "", re: quoteOnly },
    ],
    pending: [],
    pinned: [],
    pinned_topics: [],
    workers: [],
  });
  hooks.drawSuper();

  const mines = superThread.querySelectorAll(".mine");
  assert.equal(mines.length, 3, "expected 3 user entries rendered in main timeline");

  // 2a) Short external quote: non-interactive div, clean user bubble.
  const q10 = mines[0].querySelector(".re.is-ext-quote");
  assert.ok(q10, "e10 should render .re.is-ext-quote");
  assert.equal(q10.tagName, "DIV", "short external quote should be a quiet non-button div");
  assert.equal(q10.hasAttribute("data-goto"), false, "external quote must never have data-goto");
  assert.equal(q10.hasAttribute("data-open-thread"), false, "external quote must never have data-open-thread");
  assert.equal(q10.querySelector(".re-who")?.textContent, "Alice");
  assert.equal(q10.querySelector(".re-ext-txt")?.textContent, shortQuote.text);
  assert.equal(mines[0].querySelector(".msg.user")?.textContent, "可以，我来盯着。");

  // 2b) Long external quote on a multi-message named topic thread: stays expandable external quote button, NOT hijacked by topic/thread button!
  const q11 = mines[1].querySelector("button.re.is-ext-quote.is-expandable");
  assert.ok(q11, "e11 should render expandable external quote button even after Calico replies in same topic");
  assert.equal(q11.getAttribute("data-ext-quote-toggle"), "main:e11");
  assert.equal(q11.getAttribute("aria-expanded"), "false");
  assert.equal(q11.hasAttribute("data-goto"), false, "must never jump to an in-app message ID");
  assert.equal(q11.hasAttribute("data-open-thread"), false, "must not be overwritten by open-thread");
  assert.equal(q11.querySelector(".re-who")?.textContent, "Bob");
  assert.equal(mines[1].querySelector(".msg.user")?.textContent, "先切备用集群，同时拉日志看连接池。");

  // Click to expand in place.
  const ev1 = env.dispatchDocClick(q11);
  assert.equal(ev1.defaultPrevented, true);
  assert.equal(q11.classList.contains("is-expanded"), true);
  assert.equal(q11.getAttribute("aria-expanded"), "true");
  assert.equal(env.apiCalls.length, 0, "clicking external quote must not call backend /api/super/earlier");
  assert.equal(env.toasts.length, 0, "clicking external quote must not show not-found toast");

  // Re-rendering timeline preserves expanded state.
  hooks.drawSuper();
  const q11After = superThread.querySelector('button[data-ext-quote-toggle="main:e11"]');
  assert.ok(q11After?.classList.contains("is-expanded"), "expanded state must survive re-render");

  // Active text selection inside expanded quote must not accidentally collapse it.
  env.setSelectionText("eu-west 节点");
  env.dispatchDocClick(q11After);
  assert.equal(q11After.classList.contains("is-expanded"), true, "text selection click must keep quote expanded");
  env.setSelectionText("");

  // Click again to collapse cleanly.
  env.dispatchDocClick(q11After);
  assert.equal(q11After.classList.contains("is-expanded"), false);
  assert.equal(q11After.getAttribute("aria-expanded"), "false");

  // 2c) Quote-only user message (empty text): graceful muted placeholder, no empty dark bubble, copy falls back to quoted text.
  const m13 = mines[2];
  assert.equal(m13.classList.contains("is-quote-only"), true, "quote-only entry must have .is-quote-only class");
  const bubble13 = m13.querySelector(".msg.user.is-quote-only");
  assert.ok(bubble13, "quote-only entry should render graceful .msg.user.is-quote-only placeholder");
  assert.equal(bubble13.textContent, "引用了以上消息");
  const q13 = m13.querySelector('button.re.is-ext-quote[data-ext-quote-toggle="main:e13"]');
  assert.ok(q13, "quote-only entry should render expandable external quote above placeholder");
  const copyBtn13 = m13.querySelector('button[data-copy="e13"]');
  assert.ok(copyBtn13, "quote-only entry keeps copy button");
  env.dispatchDocClick(copyBtn13);
  await Promise.resolve();
  assert.equal(env.getCopiedText(), quoteOnly.text, "copying quote-only entry copies quoted text");

  // 3) Thread drawer parity: BOTH root (e11) AND non-root (e13) external quotes render identically and toggle in place.
  hooks.openThreadDrawer("e11", "e11", "e11");
  const tdQ11 = tdList.querySelector('button.re.is-ext-quote[data-ext-quote-toggle="td:e11"]');
  const tdQ13 = tdList.querySelector('button.re.is-ext-quote[data-ext-quote-toggle="td:e13"]');
  assert.ok(tdQ11, "thread drawer root message e11 must render external quote toggle");
  assert.ok(tdQ13, "thread drawer non-root message e13 must ALSO render external quote toggle");
  assert.equal(tdQ11.hasAttribute("data-jump-drawer"), false);
  assert.equal(tdQ11.hasAttribute("data-goto"), false);
  assert.equal(tdQ11.getAttribute("aria-expanded"), "false");

  env.dispatchDocClick(tdQ11);
  assert.equal(tdQ11.classList.contains("is-expanded"), true, "drawer external quote expands in place");
  assert.equal(tdQ11.getAttribute("aria-expanded"), "true");
  env.dispatchDocClick(tdQ11);
  assert.equal(tdQ11.classList.contains("is-expanded"), false, "drawer external quote collapses cleanly");

  const tdPlaceholder13 = tdList.querySelector(".td-quote-only");
  assert.ok(tdPlaceholder13 && tdPlaceholder13.textContent === "引用了以上消息", "thread drawer quote-only message renders graceful placeholder");
  assert.equal(env.apiCalls.filter((u) => u.includes("/earlier")).length, 0, "no spurious /earlier lookups");

  // 4) Direct-message source_label deduplication vs group chat preservation + width estimation.
  //    Text of 80 ASCII cols: without "Alice · " (80 <= 84 -> 2 lines, NOT expandable),
  //    with "Alice · " (80 + 8 = 88 > 84 -> 3 lines, expandable).
  const borderQuote = { who: "Alice", text: "x".repeat(80) };
  const dmHtml = hooks.renderExternalQuoteHtml(borderQuote, "main:dm1", "飞书·Alice");
  assert.ok(dmHtml.startsWith('<div class="re is-ext-quote">'), "1v1 DM dedup drops redundant who so 80-col text fits in 2 lines without expand button: " + dmHtml);
  assert.equal(dmHtml.includes("re-who"), false, "1v1 DM dedup must omit .re-who");
  assert.equal(dmHtml.includes("re-ext-sep"), false, "1v1 DM dedup must omit .re-ext-sep");
  const dmSpacedHtml = hooks.renderExternalQuoteHtml({ who: "Alice Lee", text: "收到，下午对齐" }, "main:dm2", "飞书 · Alice Lee");
  assert.equal(dmSpacedHtml.includes("re-who"), false, "1v1 DM dedup matches after trimming spaces around ·");
  const grpHtml = hooks.renderExternalQuoteHtml(borderQuote, "main:grp1", "飞书 · 产品讨论群");
  assert.ok(grpHtml.startsWith('<button type="button" class="re is-ext-quote is-expandable"'), "group chat keeps who so 80-col + who overflows 2 lines and stays expandable: " + grpHtml);
  assert.ok(grpHtml.includes('<span class="re-who">Alice</span><span class="re-ext-sep"'), "group chat keeps .re-who and .re-ext-sep");

  // Main timeline & thread drawer both pass entry.source_label to renderExternalQuoteHtml.
  hooks.setSup({
    router: { alive: true, status: "idle", kind: "claude" },
    entries: [
      { id: "e20", role: "user", at: "2026-12-14T11:00:00Z", topic: "私聊去重验证", source_label: "飞书·Alice", text: "好的收到", re: { who: "Alice", text: "hdfs://cluster/data/2026/12/very_long_unspaced_segment_for_wrap_test.parquet" } },
      { id: "e21", role: "calico", at: "2026-12-14T11:01:00Z", topic: "私聊去重验证", text: "已记录。", re: { entry: "e20", who: "你", text: "好的收到" } },
      { id: "e22", role: "user", at: "2026-12-14T11:02:00Z", topic: "私聊去重验证", source_label: "飞书 · 产品讨论群", text: "群里也同步一下", re: { who: "Alice", text: "hdfs://cluster/data/2026/12/very_long_unspaced_segment_for_wrap_test.parquet" } },
    ],
    pending: [],
    pinned: [],
    pinned_topics: [],
    workers: [],
  });
  hooks.drawSuper();
  const dedupMines = superThread.querySelectorAll(".mine");
  assert.equal(dedupMines.length, 2, "expected 2 user entries in dedup check");
  const qDmMain = dedupMines[0].querySelector(".re.is-ext-quote");
  const qGrpMain = dedupMines[1].querySelector(".re.is-ext-quote");
  assert.equal(qDmMain?.querySelector(".re-who"), null, "main timeline 1v1 DM omits duplicate .re-who");
  assert.equal(qDmMain?.querySelector(".re-ext-sep"), null, "main timeline 1v1 DM omits duplicate .re-ext-sep");
  assert.ok(qDmMain?.querySelector(".re-ext-txt")?.textContent.startsWith("hdfs://"), "main timeline 1v1 DM still shows quote text");
  assert.equal(qGrpMain?.querySelector(".re-who")?.textContent, "Alice", "main timeline group chat preserves .re-who");
  assert.ok(qGrpMain?.querySelector(".re-ext-sep"), "main timeline group chat preserves .re-ext-sep");

  hooks.openThreadDrawer("e20", "e20", "e20");
  const tdNodes = tdList.querySelectorAll(".td-node");
  const tdDmQuote = tdNodes[0]?.querySelector(".re.is-ext-quote");
  const tdGrpQuote = tdNodes[2]?.querySelector(".re.is-ext-quote");
  assert.equal(tdDmQuote?.querySelector(".re-who"), null, "thread drawer 1v1 DM omits duplicate .re-who");
  assert.equal(tdDmQuote?.querySelector(".re-ext-sep"), null, "thread drawer 1v1 DM omits duplicate .re-ext-sep");
  assert.equal(tdGrpQuote?.querySelector(".re-who")?.textContent, "Alice", "thread drawer group chat preserves .re-who");
})();
`
	runNodeScript(t, "", script, appJSPath)

	// Static CSS check (Plan A: pure hairline, no grey box/pill).
	css := string(AppCSS())
	for _, needle := range []string{
		"#v-calico .re.is-ext-quote",
		"#v-calico .mine > .re.is-ext-quote",
		"padding: 1px 9px 1px 0;",
		"border-right: 2px solid var(--line-2);",
		"border-radius: 0;",
		"background: transparent;",
		"-webkit-line-clamp: 2",
		"#v-calico .re.is-ext-quote:not(.is-expanded) .re-ext-txt",
		"word-break: break-all;",
		"#v-calico .re.is-ext-quote.is-expanded .re-ext-txt",
		".td-text .re.is-ext-quote:not(.is-expanded) .re-ext-txt",
		"#v-calico .msg.user.is-quote-only",
		"#v-calico .mine.in-active-thread .msg.user:not(.is-media-only, .is-quote-only)",
		"padding: 0 2px; border-radius: 0;",
		"background: transparent; box-shadow: none;",
		".td-text .re.is-ext-quote",
		"margin: 0 0 6px; padding: 1px 0 1px 9px;",
		"interpolate-size: allow-keywords",
		"@media (prefers-reduced-motion: no-preference)",
	} {
		if !strings.Contains(css, needle) {
			t.Fatalf("AppCSS() missing expected external-quote rule %q", needle)
		}
	}
	for _, decl := range parseCSSDecls("app.css", css) {
		if strings.Contains(decl.selector, ".is-ext-quote") {
			if decl.prop == "background" || decl.prop == "background-color" {
				if decl.val != "transparent" && decl.val != "none" {
					t.Fatalf("Plan A forbids grey box background on %q: %s: %s", decl.selector, decl.prop, decl.val)
				}
			}
			if decl.prop == "border-radius" && decl.val != "0" {
				t.Fatalf("Plan A forbids rounded box on %q: border-radius: %s", decl.selector, decl.val)
			}
		}
		if strings.Contains(decl.selector, ".msg.user.is-quote-only") {
			if (decl.prop == "background" || decl.prop == "background-color") && decl.val != "transparent" && decl.val != "none" {
				t.Fatalf("Plan A forbids grey pill background on %q: %s: %s", decl.selector, decl.prop, decl.val)
			}
			if decl.prop == "box-shadow" && decl.val != "none" {
				t.Fatalf("Plan A forbids pill outline shadow on %q: box-shadow: %s", decl.selector, decl.val)
			}
		}
	}
}
