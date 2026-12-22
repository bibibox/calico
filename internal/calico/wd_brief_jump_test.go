package calico

import (
	"path/filepath"
	"testing"
)

func TestWorkerDrawerBriefNoUnexpectedJump(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Static contracts ───
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function shouldAutoExpandStartupBrief("), name + " must define shouldAutoExpandStartupBrief");
  assert.ok(src.includes("function isMatureLiveWorker("), name + " must define isMatureLiveWorker");
  assert.ok(src.includes("_hadRealProgress"), name + " must track _hadRealProgress across SSE resets");
  assert.ok(src.includes("_matureStartupGraceTimer"), name + " must guard mature live workers during transient startup meta/empty patch");
  assert.ok(!src.includes("else if (!curExp && nextExp && nextFold.classList.contains(\"is-startup-open\"))"), name + " must never auto-re-expand a collapsed task brief in patchTurnInPlace");
  assert.ok(src.includes("function migrateTlStateOnPrepend("), name + " must define migrateTlStateOnPrepend");
  assert.ok(src.includes("function isExplicitTaskBriefText("), name + " must define isExplicitTaskBriefText");
  assert.ok(src.includes("function findNodeByStepAnchor("), name + " must define findNodeByStepAnchor");
  assert.ok(src.includes("function syncWdSummaryBar(") && !src.includes("wdMpSummary"), name + " must keep top #wd-summary hidden and omit redundant #wd-mp-summary from slimmed More menu");
}

function createHarness({ width = 1194, height = 834, coarse = true, hoverNone = true, reducedMotion = false } = {}) {
  let nowMs = 1000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const mkResp = (obj) => {
    const raw = JSON.stringify(obj);
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => obj, text: async () => raw };
  };
  let fetchHandler = async (u) => {
    if (u.includes("/api/session")) return { ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
    return mkResp({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [], earlier: 0, models: [], hubs: [] });
  };

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) {
        set.clear();
        for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c);
        sync();
      },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const src = String(html || "");
    const tagRe = /<\/?([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>/g;
    const stack = [parent];
    let m;
    while ((m = tagRe.exec(src))) {
      const full = m[0];
      const tag = m[1].toUpperCase();
      const attrStr = m[2] || "";
      const isClose = full.startsWith("</");
      const isSelfClose = full.endsWith("/>") || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH";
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
      }
      const top = stack[stack.length - 1];
      top.appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }

  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement;
        let ti = tokens.length - 2;
        while (cur && ti >= 0) {
          if (matchesSimple(cur, tokens[ti])) ti--;
          cur = cur.parentElement;
        }
        if (ti < 0) return true;
        continue;
      }
      let ok = true;
      let rest = part;
      const attrMatches = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrMatches.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) {
        if (node.id !== idM[1]) ok = false;
        rest = rest.replace(idM[0], "");
      }
      const clsMatches = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clsMatches) {
        if (!node.classList?.contains(cm.slice(1))) ok = false;
        rest = rest.replace(cm, "");
      }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrMatches) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) {
          ok = false;
        }
      }
      if (ok) return true;
    }
    return false;
  }

  function walkDescendants(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walkDescendants(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collectDescendants(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collectDescendants(ch, pred, out);
    }
    return out;
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "";
    const el = {
      id, tagName, _className: "", value: "", textContent: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, scrollHeight: 1600, clientHeight: 720, scrollWidth: width, clientWidth: 620,
      offsetWidth: 620, offsetHeight: 720, offsetLeft: 0, offsetParent: {},
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", top: "", right: "", left: "", overflowAnchor: "", willChange: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) {
        _innerHTML = String(v);
        if (tagName === "TEMPLATE" || id === "wd-thread" || id === "thread") {
          parseHtmlInto(tagName === "TEMPLATE" ? el.content : el, _innerHTML);
        }
      },
      get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get outerHTML() { return "<" + tagName.toLowerCase() + ' class="' + el._className + '">' + _innerHTML + "</" + tagName.toLowerCase() + ">"; },
      setAttribute(k, v) {
        const val = String(v);
        attrs.set(k, val);
        if (k === "id") el.id = val;
        if (k === "class") el.classList._setFromString(val);
        if (k === "href") el.href = val;
        if (k === "title") el.title = val;
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[camel] = val;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((x) => x !== fn)); },
      dispatch(type, ev = {}) {
        const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      appendChild(c) {
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el; c.parentNode = el;
        el.children.push(c);
        return c;
      },
      insertBefore(c, ref) {
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el; c.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, c);
        else el.children.push(c);
        return c;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "DIV");
        parseHtmlInto(tmp, html);
        if (pos === "afterbegin") {
          for (let i = tmp.children.length - 1; i >= 0; i--) el.insertBefore(tmp.children[i], el.firstElementChild);
        } else {
          for (const ch of [...tmp.children]) el.appendChild(ch);
        }
      },
      removeChild(c) {
        const idx = el.children.indexOf(c);
        if (idx >= 0) el.children.splice(idx, 1);
        c.parentElement = null; c.parentNode = null;
        return c;
      },
      replaceWith(next) {
        const p = el.parentElement;
        if (!p) return;
        const idx = p.children.indexOf(el);
        if (idx >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          next.parentElement = p; next.parentNode = p;
          p.children.splice(idx, 1, next);
          el.parentElement = null; el.parentNode = null;
        }
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const rest = sel.slice(9).trim();
          const parts = rest.split(/\s+/);
          const direct = el.children.find((c) => matchesSimple(c, parts[0]));
          if (!direct) return null;
          return parts.length > 1 ? direct.querySelector(parts.slice(1).join(" ")) : direct;
        }
        const treeHit = walkDescendants(el, (n) => matchesSimple(n, sel));
        if (treeHit) return treeHit;
        if (sel === ".thread-skel") return _innerHTML.includes("thread-skel") ? makeEl("skel") : null;
        if (sel === ".wd-startup-note" || sel === ".wd-startup-fallback" || sel.includes("is-task-fold") || sel.includes("wd-startup-term")) return null;
        if (el._qs[sel]) return el._qs[sel];
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) {
        const treeHits = collectDescendants(el, (n) => matchesSimple(n, sel));
        if (treeHits.length) return treeHits;
        return el._qsa[sel] || [];
      },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentElement || cur.parentNode;
        }
        return null;
      },
      contains(node) { return node === el || !!walkDescendants(el, (n) => n === node); },
      after() {}, focus() {}, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      getBoundingClientRect() { return { top: 0, bottom: 56, left: 0, right: 480, width: 480, height: 56 }; },
    };
    el.classList = makeClassList(el);
    if (tagName === "TEMPLATE") el.content = makeEl("tpl-content", "FRAGMENT");
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const el = makeEl(id);
      if (id === "wd-thread" || id === "thread") el.classList.add("thread");
      el.parentElement = makeEl(id + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  for (const hiddenId of ["#worker-drawer", "#worker-scrim", "#thread-drawer", "#file-view", "#super-search", "#calico-menu", "#wd-live", "#live", "#wd-summary"]) {
    getEl(hiddenId).hidden = true;
  }

  const docListeners = new Map();
  const storage = new Map();
  const openedES = [];
  class FakeEventSource {
    constructor(url) { this.url = String(url); this.closed = false; this._ls = new Map(); openedES.push(this); }
    addEventListener(type, fn) { if (!this._ls.has(type)) this._ls.set(type, []); this._ls.get(type).push(fn); }
    emit(type, payload) {
      if (this.closed) return;
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of [...(this._ls.get(type) || [])]) fn({ type, data });
    }
    close() { this.closed = true; }
  }

  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
  };
  doc.activeElement = doc.body;

  const evalMQ = (q) => {
    if (q.includes("prefers-reduced-motion: reduce")) return reducedMotion;
    if (q.includes("prefers-reduced-motion: no-preference")) return !reducedMotion;
    if (q.includes("min-width: 1px")) return true;
    if (q.includes("min-width: 1281px") && q.includes("pointer: fine")) return width >= 1281 && !coarse && !hoverNone;
    if (q.includes("max-width: 1000px")) return width <= 1000;
    if (q.includes("max-width: 760px")) return width <= 760;
    return false;
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    CSS: { escape: (s) => String(s), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "wd-brief-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: FakeEventSource,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({ matches: evalMQ(q), addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: (url, init) => fetchHandler(String(url), init),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, setHist: (h) => { hist = h; }, openWorkerDrawer, closeWorkerDrawer, drawThread, threadCache, keepThread };\n})();",
  );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

  function flushRAF(rounds = 1) {
    for (let i = 0; i < rounds; i++) {
      nowMs += 16;
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const item of batch) item.fn(nowMs);
    }
  }
  function advanceTimers(ms) {
    nowMs += ms;
    let guard = 0;
    while (guard++ < 128) {
      const due = [...timers.values()].filter((t) => t.at <= nowMs).sort((a, b) => a.at - b.at || a.id - b.id);
      if (!due.length) break;
      const item = due[0];
      timers.delete(item.id);
      item.fn();
    }
  }
  function clickDoc(target) {
    const ev = { type: "click", target, currentTarget: doc, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
    for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
  }
  async function flushMicrotasks(n = 24) {
    for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r));
  }

  return { ctx, T: ctx.__test, getEl, openedES, flushRAF, advanceTimers, clickDoc, flushMicrotasks, mkResp, setFetch: (fn) => { fetchHandler = fn; } };
}

const taskGoalText = [
  "请先阅读 ~/.agents/skills/guide/SKILL.md 规范。",
  "",
  "### 任务目标",
  "排查并根治 iPad Worker 抽屉打开与切换时任务目标跳出来的问题。",
  "",
  "### 验收要求",
  "1. 已有对话的 Worker 打开时任务背景保持折叠且贴底。",
  "2. 刚派出的新 Worker 首条进展落地后平滑收起。",
].join("\n");

(async () => {
  // ─── Case 1: Mature live worker receiving meta{structured:false} + log holds skeleton 950ms, never expands brief ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    const oldCreatedAt = new Date(Date.now() - 6 * 60_000).toISOString();
    H.T.setView("calico");
    H.T.setState({
      agents: [{ pane_id: "w1:p1", name: "wk-mature", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-mature", pane_id: "w1:p1", kind: "codex", status: "working", task: taskGoalText, created_at: oldCreatedAt, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });

    H.T.openWorkerDrawer({ worker: "wk-mature" });
    const wd = H.getEl("#worker-drawer");
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];

    // Tick 1 emits structured:false + log while /chat attaches transcript
    es.emit("meta", { kind: "codex", status: "working", structured: false });
    es.emit("log", { text: "still connecting..." });
    H.flushRAF(2);
    wd.dispatch("transitionend", { propertyName: "transform" });
    assert.ok(th.querySelector(".thread-skel"), "mature live worker holds calm skeleton during transient structured:false grace window");
    assert.equal(th.querySelector(".msg.user.is-task-fold"), null, "mature live worker does NOT flash task brief before real transcript tick");

    // Tick 2 (700ms) emits reset + structured patch with real messages -> mounts directly collapsed
    H.advanceTimers(700);
    es.emit("reset", {});
    es.emit("meta", { kind: "codex", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0,
      msgs: [
        { kind: "user", turn_id: "t1", text: taskGoalText },
        { kind: "tool", turn_id: "t1", step_id: "s1", name: "Read", category: "read", input: "web/app.js", output: "ok" },
        { kind: "assistant", turn_id: "t1", phase: "interim", text: "已经定位关键调用链，正在验证修复方案。" },
      ],
    });
    H.flushRAF(1);
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold, "real transcript renders folded task brief row");
    assert.equal(fold.classList.contains("is-expanded"), false, "mature worker task brief stays collapsed on arrival");
    assert.equal(fold.classList.contains("is-startup-open"), false, "mature worker task brief never gets is-startup-open");
    assert.equal(th._hadRealProgress, true, "real transcript marks _hadRealProgress");

    // Even if a subsequent SSE reconnect emits reset + structured:false + empty patch, brief never pops open!
    es.emit("reset", {});
    es.emit("meta", { kind: "codex", status: "working", structured: false });
    es.emit("patch", { base: 0, from: 0, msgs: [] });
    H.flushRAF(1);
    H.advanceTimers(1000);
    const foldAfterGrace = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(foldAfterGrace, "after grace expiry without transcript, fallback task brief renders");
    assert.equal(foldAfterGrace.classList.contains("is-expanded"), false, "mature worker grace fallback keeps task brief calmly collapsed (never auto-expanded)");
    assert.equal(foldAfterGrace.classList.contains("is-startup-open"), false, "mature worker grace fallback carries no is-startup-open");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 2: Mature live worker receiving empty patch([]) during iPad is-sheet-prep does NOT flash brief ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    const oldCreatedAt = new Date(Date.now() - 8 * 60_000).toISOString();
    H.T.setView("calico");
    H.T.setState({
      agents: [{ pane_id: "w2:p1", name: "wk-empty", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-empty", pane_id: "w2:p1", kind: "claude", status: "working", task: taskGoalText, created_at: oldCreatedAt, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-empty" });
    const wd = H.getEl("#worker-drawer");
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "iPad open begins in is-sheet-prep");

    es.emit("meta", { kind: "claude", status: "working", structured: true });
    es.emit("patch", { base: 0, from: 0, msgs: [] });
    assert.ok(th.querySelector(".thread-skel"), "empty patch during is-sheet-prep keeps Frame-0 skeleton");
    assert.equal(th.querySelector(".wd-startup-note"), null, "empty patch on mature worker never mounts startup note immediately");
    H.flushRAF(2);
    wd.dispatch("transitionend", { propertyName: "transform" });
    assert.ok(th.querySelector(".thread-skel"), "skeleton remains calm while real messages arrive within grace window");

    H.advanceTimers(500);
    es.emit("patch", {
      base: 0, from: 0,
      msgs: [
        { kind: "user", turn_id: "t1", text: taskGoalText },
        { kind: "assistant", turn_id: "t1", phase: "final", text: "修复验证通过。" },
      ],
    });
    H.flushRAF(1);
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold && !fold.classList.contains("is-expanded"), "real patch renders collapsed brief with zero pop-out");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 3: Booting worker receiving bulk/completed transcript directly mounts collapsed without +317px re-expand ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    const freshCreatedAt = new Date(Date.now() - 2000).toISOString();
    H.T.setView("calico");
    H.T.setState({
      agents: [{ pane_id: "w3:p1", name: "wk-boot-bulk", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-boot-bulk", pane_id: "w3:p1", kind: "claude", status: "starting", task: taskGoalText, created_at: freshCreatedAt, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-boot-bulk", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];

    es.emit("meta", { kind: "claude", status: "starting", structured: false });
    const fold0 = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.equal(fold0.classList.contains("is-expanded"), true, "truly booting worker still auto-expands brief while empty");

    // Bulk transcript with reply lands -> must NOT re-expand via scheduleStartupBriefAutoCollapse!
    es.emit("reset", {});
    es.emit("patch", {
      base: 0, from: 0,
      msgs: [
        { kind: "user", turn_id: "t1", text: taskGoalText },
        { kind: "tool", turn_id: "t1", step_id: "s1", name: "Read", category: "read", input: "a.go", output: "ok" },
        { kind: "tool", turn_id: "t1", step_id: "s2", name: "Read", category: "read", input: "b.go", output: "ok" },
        { kind: "assistant", turn_id: "t1", phase: "final", text: "已经完成全部改动并跑通测试。" },
      ],
    });
    H.flushRAF(1);
    const fold1 = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.equal(fold1.classList.contains("is-expanded"), false, "bulk/completed transcript mounts directly collapsed without Frame-0 re-expand");
    assert.equal(fold1.classList.contains("is-startup-open"), false, "bulk/completed transcript never attaches is-startup-open");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 4: patchTurnInPlace never auto-re-expands an already collapsed brief on idle -> working status flip ───
  {
    const H = createHarness({ width: 1440, height: 900, coarse: false, hoverNone: false });
    H.T.setView("calico");
    H.T.setState({
      agents: [{ pane_id: "w4:p1", name: "wk-flip", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-flip", pane_id: "w4:p1", kind: "claude", status: "idle", task: taskGoalText, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-flip", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];

    es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "t1", text: taskGoalText }] });
    H.flushRAF(1);
    const foldIdle = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.equal(foldIdle.classList.contains("is-expanded"), false, "idle [user]-only turn starts collapsed");

    // Flip worker to working -> patchTurnInPlace must NEVER auto-pop-open the already-collapsed fold!
    H.T.setState({
      agents: [{ pane_id: "w4:p1", name: "wk-flip", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-flip", pane_id: "w4:p1", kind: "claude", status: "working", task: taskGoalText, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    es.emit("live", { status: "working", tail: "thinking" });
    await H.flushMicrotasks();
    const foldAfterFlip = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.equal(foldAfterFlip.classList.contains("is-expanded"), false, "status flip idle->working must NOT auto-re-expand a collapsed task brief");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 5: Ended worker before /api/history refreshes never splashes raw supW.task as assistant bubble ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    let resolveHist;
    const histPromise = new Promise((r) => { resolveHist = r; });
    H.setFetch(async (url) => {
      if (url.includes("/api/history")) {
        const sessions = await histPromise;
        return H.mkResp({ stream: "hist-a", revision: 1, sessions });
      }
      if (url.includes("/api/transcript")) {
        return H.mkResp({
          messages: [
            { kind: "user", turn_id: "e1", text: taskGoalText },
            { kind: "assistant", turn_id: "e1", phase: "final", text: "历史记录加载完成。" },
          ],
          earlier: 0,
        });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: [] });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-slow-hist", kind: "claude", status: "done", task: taskGoalText, last_report: "", cwd: "/tmp/demo", ended: true }],
      entries: [],
    });

    H.T.openWorkerDrawer({ worker: "wk-slow-hist" });
    const wd = H.getEl("#worker-drawer");
    const th = H.getEl("#wd-thread");
    assert.ok(th.querySelector(".thread-skel"), "ended worker without last_report holds calm skeleton while /api/history catches up");
    assert.equal(th.innerHTML.includes("任务目标"), false, "raw supW.task must NEVER flash as assistant message before /api/history resolves");

    H.flushRAF(2);
    wd.dispatch("transitionend", { propertyName: "transform" });
    resolveHist([{ id: "h-slow", name: "wk-slow-hist", kind: "claude", session: "s-slow", cwd: "/tmp/demo", title: "慢历史" }]);
    await H.flushMicrotasks(12);
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold && !fold.classList.contains("is-expanded"), "resolved history mounts cleanly with collapsed task brief");
    H.T.closeWorkerDrawer({ immediate: true });

    // Subcase 5b: when /api/history confirms genuinely no transcript and no last_report, supW.task renders collapsed (not raw assistant msg)
    H.setFetch(async () => H.mkResp({ stream: "hist-a", revision: 2, sessions: [] }));
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-no-hist", kind: "claude", status: "done", task: taskGoalText, last_report: "", cwd: "/tmp/demo", ended: true }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-no-hist", immediate: true });
    await H.flushMicrotasks(12);
    assert.equal(th.querySelector(":scope > .msg.assistant"), null, "missing-history fallback never renders supW.task as an assistant bubble");
    const foldFallback = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(foldFallback && !foldFallback.classList.contains("is-expanded"), "missing-history fallback renders supW.task cleanly collapsed");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 6: #wd-summary stability on iPad (no flash on empty supW.task cold open or preamble notebook title) ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    H.setFetch(async (url) => {
      if (url.includes("/api/transcript")) {
        return H.mkResp({
          messages: [
            { kind: "user", turn_id: "h1", text: taskGoalText },
            { kind: "assistant", turn_id: "h1", phase: "final", text: "完成。" },
          ],
          earlier: 0,
        });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: [] });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([{ id: "h-notask", name: "wk-notask", kind: "claude", session: "s-notask", cwd: "/tmp/demo", title: "无任务字段" }]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [
        { name: "wk-notask", kind: "claude", status: "done", task: "", last_report: "任务目标：修复头部摘要闪现", cwd: "/tmp/demo", ended: true },
        { name: "wk-preamble", kind: "claude", status: "done", task: taskGoalText, last_report: "已完成", cwd: "/tmp/demo", ended: true },
      ],
      entries: [],
    });
    const wdSummary = H.getEl("#wd-summary");
    H.T.openWorkerDrawer({ worker: "wk-notask" });
    assert.equal(wdSummary.hidden, true, "cold open of history worker without supW.task keeps #wd-summary hidden during load (0 header flash)");
    H.flushRAF(2);
    H.getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
    await H.flushMicrotasks(12);
    assert.equal(wdSummary.hidden, true, "#wd-summary stays hidden after transcript renders 任务背景 fold row");
    H.T.closeWorkerDrawer({ immediate: true });

    // Notebook click whose title matches the extracted 任务目标 inside a preamble-prefixed supW.task -> hidden from Frame 0
    H.T.openWorkerDrawer({ worker: "wk-preamble", title: "排查并根治 iPad Worker 抽屉打开与切换时任务目标跳出来的问题。" });
    assert.equal(wdSummary.hidden, true, "notebook title matching extractCleanIntent(supW.task) hides duplicate #wd-summary from Frame 0");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 7: iPad warm reopen after display:none scrollTop=0 reset keeps _fresh=true & resume pins on rAF #1 ───
  {
    const H = createHarness({ width: 1194, height: 834 });
    H.T.setView("calico");
    H.T.setState({
      agents: [{ pane_id: "w7:p1", name: "wk-warm", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-warm", pane_id: "w7:p1", kind: "claude", status: "working", task: taskGoalText, created_at: new Date(Date.now() - 5 * 60_000).toISOString(), cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    const wd = H.getEl("#worker-drawer");
    const th = H.getEl("#wd-thread");
    H.T.openWorkerDrawer({ worker: "wk-warm" });
    const es1 = H.openedES[H.openedES.length - 1];
    H.flushRAF(2);
    wd.dispatch("transitionend", { propertyName: "transform" });
    es1.emit("patch", {
      base: 0, from: 0,
      msgs: [
        { kind: "user", turn_id: "t1", text: taskGoalText },
        { kind: "assistant", turn_id: "t1", phase: "interim", text: "第一段输出" },
      ],
    });
    H.flushRAF(1);
    assert.equal(th.scrollTop, th.scrollHeight, "initial open pins to bottom");

    // Close completely (display:none resets scrollTop to 0 on WebKit/Safari)
    H.T.closeWorkerDrawer();
    wd.dispatch("transitionend", { propertyName: "transform" });
    assert.equal(wd.hidden, true, "drawer hidden after close");
    th.scrollTop = 0;

    // Warm reopen -> _fresh restored to true so an SSE patch before pin finishes still sticks to bottom
    H.T.openWorkerDrawer({ worker: "wk-warm" });
    assert.equal(th._fresh, true, "warm reopen sets _fresh=true when trackedAtBottom so display:none scrollTop=0 cannot stall at top");
    H.flushRAF(1);
    assert.equal(th.scrollTop, th.scrollHeight, "rAF #1 prep frame pins warm reopen back to bottom before slide");
    H.flushRAF(1);
    wd.dispatch("transitionend", { propertyName: "transform" });

    // Mid-close reopen (resume: true) -> rAF #1 pins immediately instead of waiting 270ms
    H.T.closeWorkerDrawer();
    H.advanceTimers(80);
    th.scrollTop = 0;
    H.T.openWorkerDrawer({ worker: "wk-warm" });
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "mid-close reopen uses resume path");
    H.flushRAF(1);
    assert.equal(th.scrollTop, th.scrollHeight, "mid-close resume pins to bottom on rAF #1");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  console.log("ALL_WD_BRIEF_JUMP_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker drawer brief jump regression test failed: %v\n%s", err, out)
	}
	t.Log(string(out))
}

func TestWorkerDrawerLoadEarlierBriefAndAnchor(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

function createEarlierHarness() {
  let nowMs = 1000;
  let timerSeq = 1;
  const timers = new Map();
  const mkResp = (obj) => {
    const raw = JSON.stringify(obj);
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => obj, text: async () => raw };
  };
  let fetchHandler = async (u) => {
    if (u.includes("/api/session")) return { ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
    return mkResp({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [], earlier: 0, models: [], hubs: [] });
  };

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

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const src = String(html || "");
    const tagRe = /<\/?([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>/g;
    const stack = [parent];
    let m;
    while ((m = tagRe.exec(src))) {
      const full = m[0], tag = m[1].toUpperCase(), attrStr = m[2] || "";
      const isClose = full.startsWith("</");
      const isSelfClose = full.endsWith("/>") || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH";
      if (isClose) { if (stack.length > 1) stack.pop(); continue; }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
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

  // Deterministic vertical geometry for #wd-thread so anchor math is exact to 0.0px.
  function blockHeight(n) {
    if (!n) return 0;
    if (n.classList.contains("earlier-row")) return 34;
    if (n.classList.contains("tl-step")) return 30;
    if (n.classList.contains("tl-capsule")) {
      const headH = n.classList.contains("is-live") ? 80 : 28;
      if (!n.classList.contains("is-expanded")) return headH;
      const rail = n.querySelector(".tl-rail-inner");
      const stepsH = rail ? rail.children.reduce((s, c) => s + blockHeight(c), 0) : 0;
      return headH + stepsH;
    }
    if (n.classList.contains("msg")) {
      if (n.classList.contains("is-task-fold")) return n.classList.contains("is-expanded") ? 280 : 34;
      if (n.classList.contains("user")) return 48;
      if (n.classList.contains("assistant")) return n.classList.contains("is-interim") ? 44 : 420;
    }
    if (n.classList.contains("turn")) {
      return n.children.reduce((s, c) => s + blockHeight(c), 0);
    }
    return 24;
  }

  function rectInThread(node) {
    const th = getEl("#wd-thread");
    if (node === th) return { top: 0, bottom: th.clientHeight, height: th.clientHeight, left: 0, right: 620, width: 620 };
    let y = 0;
    const findY = (parent, target, baseY) => {
      let curY = baseY;
      for (const ch of parent.children || []) {
        if (ch === target) return curY;
        if (ch.classList.contains("turn")) {
          const hit = findY(ch, target, curY);
          if (hit !== null) return hit;
        } else if (ch.classList.contains("tl-capsule")) {
          const headH = ch.classList.contains("is-live") ? 80 : 28;
          const rail = ch.querySelector(".tl-rail-inner");
          if (rail) {
            const hit = findY(rail, target, curY + headH);
            if (hit !== null) return hit;
          }
        }
        curY += blockHeight(ch);
      }
      return null;
    };
    const found = findY(th, node, 0);
    if (found !== null) y = found;
    const h = blockHeight(node);
    const top = y - th.scrollTop;
    return { top, bottom: top + h, height: h, left: 0, right: 620, width: 620 };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "";
    const el = {
      id, tagName, _className: "", value: "", textContent: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 400, scrollWidth: 620, clientWidth: 620, offsetWidth: 620,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get offsetHeight() { return el.id === "wd-thread" ? el.clientHeight : blockHeight(el); },
      get scrollHeight() {
        if (el.id === "wd-thread") {
          const sum = el.children.reduce((s, c) => s + blockHeight(c), 0);
          return Math.max(el.clientHeight, sum);
        }
        return blockHeight(el);
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) { _innerHTML = String(v || ""); parseHtmlInto(el, _innerHTML); },
      get outerHTML() { return _innerHTML; },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "class") el.classList._setFromString(v);
        else if (k === "id") el.id = String(v);
        else if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[ck] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          if (ck in el.dataset) return String(el.dataset[ck]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return attrs.has(k) || (k.startsWith("data-") && k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase()) in el.dataset); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(child) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child); return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child); else el.children.push(child);
        return child;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "TEMPLATE");
        parseHtmlInto(tmp, html);
        const nodes = [...tmp.children];
        if (pos === "afterbegin") {
          const first = el.children[0] || null;
          for (const n of nodes) el.insertBefore(n, first);
        } else {
          for (const n of nodes) el.appendChild(n);
        }
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) { el.children.splice(i, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      replaceWith(next) {
        const p = el.parentElement; if (!p) return;
        const i = p.children.indexOf(el);
        if (i >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          p.children[i] = next; next.parentElement = p; next.parentNode = p;
          el.parentElement = null; el.parentNode = null;
        }
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn); },
      removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
      dispatch(type, extra = {}) {
        const ev = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra };
        for (const fn of [...(listeners.get(type) || [])]) fn(ev);
      },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          if (sub.includes(" ")) {
            const sp = sub.indexOf(" ");
            const direct = sub.slice(0, sp), rest = sub.slice(sp + 1).trim();
            for (const c of el.children) if (matchesSimple(c, direct)) { const h = c.querySelector(rest); if (h) return h; }
            return null;
          }
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      getBoundingClientRect() { return rectInThread(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() {}, blur() {}, scrollTo() {},
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  function getEl(sel) {
    if (!els.has(sel)) {
      const e = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      e.parentElement = makeEl(e.id + ":parent");
      els.set(sel, e);
    }
    return els.get(sel);
  }
  const body = getEl("#body"); body.id = "body";
  const htmlEl = getEl("#html"); htmlEl.id = "html";
  const appEl = getEl("#app");
  const wdEl = getEl("#worker-drawer"); wdEl.hidden = true;
  const wdTopEl = makeEl("wd-top"); wdTopEl.className = "wd-top"; wdEl.appendChild(wdTopEl);
  const wdSummaryEl = getEl("#wd-summary"); wdSummaryEl.hidden = true; wdTopEl.appendChild(wdSummaryEl);
  const wdSummaryTextEl = getEl("#wd-summary-text"); wdSummaryEl.appendChild(wdSummaryTextEl);
  const wdViewerEl = getEl("#wd-viewer"); wdViewerEl.dataset.mode = "chat"; wdEl.appendChild(wdViewerEl);
  const wdChatEl = getEl("#wd-chat"); wdViewerEl.appendChild(wdChatEl);
  const wdThreadEl = getEl("#wd-thread"); wdThreadEl.className = "thread wd-thread"; wdChatEl.appendChild(wdThreadEl);
  const wdLiveEl = getEl("#wd-live"); wdLiveEl.hidden = true; wdChatEl.appendChild(wdLiveEl);
  const wdGoneEl = getEl("#wd-gone"); wdGoneEl.hidden = true; wdViewerEl.appendChild(wdGoneEl);
  const wdModeSeg = getEl("#wd-mode-seg");
  const wdChatTab = makeEl("wd-tab-chat", "BUTTON"); wdChatTab.dataset.wdMode = "chat"; wdChatTab.className = "on";
  wdModeSeg.appendChild(wdChatTab);

  const doc = {
    body, documentElement: htmlEl, hidden: false, visibilityState: "visible", title: "Calico", activeElement: null,
    querySelector: (s) => getEl(s),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => {
      const n = makeEl("", String(tag || "DIV").toUpperCase());
      if (n.tagName === "TEMPLATE") {
        n.content = { get children() { return n.children; } };
      }
      return n;
    },
    addEventListener() {}, removeEventListener() {},
  };

  const openedES = [];
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = 1; this._h = new Map(); openedES.push(this); }
    addEventListener(type, fn) { if (!this._h.has(type)) this._h.set(type, new Set()); this._h.get(type).add(fn); }
    removeEventListener(type, fn) { this._h.get(type)?.delete(fn); }
    emit(type, payload) {
      const ev = { type, data: typeof payload === "string" ? payload : JSON.stringify(payload) };
      for (const fn of [...(this._h.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = 2; }
  }

  const ctx = {
    window: null, self: null, globalThis: null, document: doc, Element: Object, Node: { ELEMENT_NODE: 1 },
    location: { href: "http://localhost/#/calico", hash: "#/calico", origin: "http://localhost", pathname: "/", search: "", protocol: "http:" },
    history: { replaceState() {}, pushState() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", userAgent: "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X)", clipboard: { writeText: async () => {} } },
    isSecureContext: true,
    CSS: { escape: (s) => String(s), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "wd-earlier-uuid" },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    innerWidth: 1194, innerHeight: 834,
    visualViewport: { height: 834, width: 1194, offsetTop: 0, addEventListener() {} },
    devicePixelRatio: 2,
    matchMedia: (q) => ({ matches: /pointer:\s*coarse|hover:\s*none|min-width:\s*1px|prefers-reduced-motion:\s*no-preference/.test(String(q || "")), addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ overflowY: "auto", display: "block", paddingTop: "0px", getPropertyValue: () => "" }),
    performance: { now: () => nowMs },
    Date, Math, JSON, Number, String, Boolean, Array, Object, Map, Set, RegExp, Error, Promise, URLSearchParams, URL,
    encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: () => 0, cancelAnimationFrame: () => {},
    queueMicrotask: (fn) => Promise.resolve().then(fn),
    fetch: (url, opts) => fetchHandler(String(url || ""), opts || {}),
    EventSource: FakeEventSource,
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Event: class { constructor(t) { this.type = t; } },
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const exportHook = "\nwindow.__test = {\n  openWorkerDrawer, closeWorkerDrawer, loadEarlier, drawThread, resetEarlier, threadMsgs, earlierCursor,\n  getThreadTurnNodes, findEarlierRow, syncWdSummaryBar,\n  setState: (s) => { state = s; },\n  setSup: (s) => { sup = s; },\n  setHist: (h) => { hist = h; },\n  setView: (v) => { view = v; },\n};\n";
  const marker = "})();";
  const cut = appSrc.lastIndexOf(marker);
  vm.runInContext(appSrc.slice(0, cut) + exportHook + appSrc.slice(cut), ctx, { filename: "web/app.js" });
  ctx.CalicoI18n.setLang("zh-CN", { persist: false });

  async function flushMicrotasks(n = 24) {
    for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r));
  }
  return { T: ctx.__test, getEl, openedES, flushMicrotasks, mkResp, setFetch: (fn) => { fetchHandler = fn; } };
}

const BRIEF_BODY = "### 任务目标\n彻底根治 Worker 抽屉 loadEarlier 翻页时任务目标跳出或视口失锚问题。";
const BRIEF_WRAPPED = BRIEF_BODY + '\n\nLocal collaboration notes for worker "wk-test" (thread chat:main):\n- Run calico report when done.';

function mkSteps(from, to, tid, prefix) {
  const out = [];
  for (let i = from; i <= to; i++) {
    out.push({ kind: "thought", turn_id: tid, step_id: prefix + "-th-" + i, summary: "步骤 " + i, text: "分析 " + i, started_at: 1700000000000 + i * 1000 });
    out.push({ kind: "tool", turn_id: tid, step_id: prefix + "-tl-" + i, name: "Bash", category: "command", input: "go test #" + i, output: "PASS", started_at: 1700000000000 + i * 1000 + 200 });
  }
  return out;
}

(async () => {
  // ─── Case L1: Single-turn expanded done capsule preserves open state across turn-0 -> turn-128 shift with 0px drift and zero #wd-summary flash ───
  {
    const H = createEarlierHarness();
    const l1Hist = [{ id: "h-l1", name: "wk-l1", kind: "claude", session: "s-l1", cwd: "/tmp/demo", title: "单轮历史" }];
    H.setFetch(async (url) => {
      if (url.includes("/api/history")) {
        return H.mkResp({ sessions: l1Hist });
      }
      if (url.includes("/api/transcript") && !url.includes("before=")) {
        return H.mkResp({
          messages: [...mkSteps(25, 34, "turn-0", "l1"), { kind: "assistant", turn_id: "turn-0", phase: "final", text: "最终长报告。" }],
          earlier: 2000,
        });
      }
      if (url.includes("before=2000")) {
        return H.mkResp({ messages: mkSteps(13, 24, "turn-0", "l1"), earlier: 1000 });
      }
      if (url.includes("before=1000")) {
        return H.mkResp({ messages: [{ kind: "user", turn_id: "turn-128", text: BRIEF_WRAPPED }, ...mkSteps(1, 12, "turn-128", "l1")], earlier: 0 });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: l1Hist });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist(l1Hist);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-l1", kind: "claude", status: "done", task: "", last_report: "任务目标：验证单轮历史翻页", cwd: "/tmp/demo", ended: true }],
      entries: [],
    });

    H.T.openWorkerDrawer({ worker: "wk-l1", immediate: true });
    await H.flushMicrotasks();
    const th = H.getEl("#wd-thread");
    const sum = H.getEl("#wd-summary");
    assert.equal(sum.hidden, true, "L1: #wd-summary starts hidden on truncated history worker");

    // Expand the done capsule via click handler on #wd-thread
    const capBtn = th.querySelector(".tl-capsule .tl-cap-head");
    assert.ok(capBtn, "L1: done capsule head exists");
    th.dispatch("click", { target: capBtn });
    assert.equal(th.querySelector(".tl-capsule").classList.contains("is-expanded"), true, "L1: capsule expanded");

    // Page 1 (turn-0 -> turn-0)
    th.scrollTop = 10;
    const step25 = th.querySelector('.tl-step[data-step-id="l1-th-25"]');
    assert.ok(step25, "L1: step 25 exists inside expanded capsule");
    const step25TopBefore = step25.getBoundingClientRect().top;
    await H.T.loadEarlier(th);
    assert.equal(sum.hidden, true, "L1: #wd-summary MUST stay hidden on Page 1 (earlier=1000)");
    assert.equal(th.querySelector(".tl-capsule").classList.contains("is-expanded"), true, "L1: capsule stays expanded on Page 1");
    assert.equal(step25.getBoundingClientRect().top, step25TopBefore, "L1: exact 0.0px drift on step 25 after Page 1");

    // Page 2 (turn-0 -> turn-128 + msgs[0] initial brief!)
    th.scrollTop = 10;
    const step13 = th.querySelector('.tl-step[data-step-id="l1-th-13"]');
    assert.ok(step13, "L1: step 13 exists inside expanded capsule");
    const step13TopBefore = step13.getBoundingClientRect().top;
    await H.T.loadEarlier(th);
    assert.equal(sum.hidden, true, "L1: #wd-summary stays hidden on Page 2 (earlier=0)");
    const capAfter = th.querySelector(".tl-capsule");
    assert.equal(capAfter.dataset.capsule, "turn-128", "L1: capsule migrated to turn-128");
    assert.equal(capAfter.classList.contains("is-expanded"), true, "L1: capsule MUST stay expanded across turn-0 -> turn-128 shift");
    assert.equal(step13.getBoundingClientRect().top, step13TopBefore, "L1: exact 0.0px drift on step 13 after Page 2");
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold, "L1: initial task brief mounted");
    assert.equal(fold.classList.contains("is-expanded"), false, "L1: initial task brief stays collapsed");
    assert.equal(fold.classList.contains("is-entering"), false, "L1: initial task brief never gets tail-append .is-entering");
    assert.ok(fold.getBoundingClientRect().bottom <= 0, "L1: initial task brief remains offscreen above viewport");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case L2: Same turn_id ("turn-0") active single-turn prepend skips canPatchInPlace and keeps 0px drift on shifted active capAnchor ───
  {
    const H = createEarlierHarness();
    H.setFetch(async (url) => {
      if (url.includes("/earlier?before=1000")) {
        return H.mkResp({ messages: [{ kind: "user", turn_id: "turn-0", text: BRIEF_WRAPPED }, ...mkSteps(1, 10, "turn-0", "l2")], earlier: 0 });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: [] });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w2:p1", name: "wk-l2", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-l2", pane_id: "w2:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 10 * 60_000).toISOString(), cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-l2", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "claude", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0, earlier: 1000,
      msgs: [...mkSteps(11, 22, "turn-0", "l2"), { kind: "tool", turn_id: "turn-0", step_id: "l2-run", name: "Bash", category: "command", input: "go test", status: "running", started_at: Date.now() - 1000 }],
    });
    th.dispatch("click", { target: th.querySelector(".tl-capsule .tl-cap-head") });
    assert.equal(th.querySelector(".tl-capsule").classList.contains("is-expanded"), true, "L2: live capsule expanded");

    th.scrollTop = 10;
    const step11 = th.querySelector('.tl-step[data-step-id="l2-th-11"]');
    const step11TopBefore = step11.getBoundingClientRect().top;
    await H.T.loadEarlier(th);
    assert.equal(step11.getBoundingClientRect().top, step11TopBefore, "L2: exact 0.0px drift when same-turn_id active capsule shifts capAnchor");
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold && !fold.classList.contains("is-expanded") && !fold.classList.contains("is-entering"), "L2: task brief stays collapsed without tail-append .is-entering");
    assert.ok(fold.getBoundingClientRect().bottom <= 0, "L2: task brief stays offscreen above viewport");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case L3: Collapsed single-turn active capsule (no sibling below, capAnchor shifts) skips mutated turnNodes[0] and uses shDelta ───
  {
    const H = createEarlierHarness();
    H.setFetch(async (url) => {
      if (url.includes("/earlier?before=1000")) {
        return H.mkResp({
          messages: [
            { kind: "user", turn_id: "turn-128", text: BRIEF_WRAPPED },
            { kind: "assistant", turn_id: "turn-128", phase: "interim", text: "早期阶段进展说明，占足够高度。" },
            ...mkSteps(1, 4, "turn-128", "l3"),
          ],
          earlier: 0,
        });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: [] });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w3:p1", name: "wk-l3", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-l3", pane_id: "w3:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 10 * 60_000).toISOString(), cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-l3", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "claude", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0, earlier: 1000,
      msgs: [...mkSteps(10, 14, "turn-0", "l3"), { kind: "tool", turn_id: "turn-0", step_id: "l3-run", name: "Bash", category: "command", input: "go test", status: "running", started_at: Date.now() - 1000 }],
    });
    // Ensure tall enough not to auto-load by checking scrollTop compensation on mutated single turn
    th.clientHeight = 60;
    th.scrollTop = 10;
    const capTopBefore = th.querySelector(".tl-capsule").getBoundingClientRect().top;
    await H.T.loadEarlier(th);
    const capAfter = th.querySelector(".tl-capsule");
    assert.equal(capAfter.getBoundingClientRect().top, capTopBefore, "L3: mutated single-turn prepend skips turnNodes[0] anchor trap and holds 0.0px drift via shDelta");
    assert.ok(th.scrollTop > 10, "L3: scrollTop compensated downward instead of stalling at 10");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case L4: Multi-turn worker with notebook wdTaskTitle keeps #wd-summary hidden across follow-up loadEarlier pages ───
  {
    const H = createEarlierHarness();
    H.setFetch(async (url) => {
      if (url.includes("/earlier?before=2000")) {
        return H.mkResp({
          messages: [
            { kind: "user", turn_id: "mt-1", text: "补充追问：请再排查一下第二个子模块的表现。" },
            { kind: "assistant", turn_id: "mt-1", phase: "final", text: "已排查第二个子模块。" },
          ],
          earlier: 1000,
        });
      }
      if (url.includes("/earlier?before=1000")) {
        return H.mkResp({
          messages: [
            { kind: "user", turn_id: "mt-0", text: BRIEF_WRAPPED },
            { kind: "assistant", turn_id: "mt-0", phase: "final", text: "初始排查完成。" },
          ],
          earlier: 0,
        });
      }
      return H.mkResp({ ok: true, agents: [], shells: [], machines: [], hubs: [], sessions: [] });
    });
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w4:p1", name: "wk-l4", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/demo" }], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-l4", pane_id: "w4:p1", kind: "codex", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 10 * 60_000).toISOString(), cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-l4", title: "彻底根治 Worker 抽屉 loadEarlier 翻页时任务目标跳出或视口失锚问题。", immediate: true });
    const th = H.getEl("#wd-thread");
    const sum = H.getEl("#wd-summary");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "codex", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0, earlier: 2000,
      msgs: [
        { kind: "tool", turn_id: "turn-0", step_id: "l4-tl", name: "Bash", category: "command", input: "check", output: "ok" },
        { kind: "assistant", turn_id: "turn-0", phase: "final", text: "尾部最新回复。" },
      ],
    });
    assert.equal(sum.hidden, true, "L4: #wd-summary hidden on initial tail");
    th.scrollTop = 10;
    await H.T.loadEarlier(th);
    assert.equal(sum.hidden, true, "L4: mid-session follow-up user turn on Page 1 (earlier=1000) must NOT pollute _taskBriefPreview or flash #wd-summary");
    th.scrollTop = 10;
    await H.T.loadEarlier(th);
    assert.equal(sum.hidden, true, "L4: #wd-summary stays hidden after Page 2 loads msgs[0]");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case L5: Explicit Calico spawn brief renders as 任务背景 even when earlier > 0 due to leading session meta bytes ───
  {
    const H = createEarlierHarness();
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w5:p1", name: "wk-l5", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-l5", pane_id: "w5:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 10 * 60_000).toISOString(), cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.openWorkerDrawer({ worker: "wk-l5", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "claude", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0, earlier: 256,
      msgs: [
        { kind: "user", turn_id: "turn-256", text: BRIEF_WRAPPED },
        { kind: "assistant", turn_id: "turn-256", phase: "final", text: "执行完成。" },
      ],
    });
    const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold, "L5: explicit spawn brief with leading metadata earlier=256 renders with data-initial-task=1 (任务背景, not 追发指令)");
    assert.equal(fold.classList.contains("is-followup"), false, "L5: explicit spawn brief is NOT marked is-followup");
    assert.equal(fold.classList.contains("is-expanded"), false, "L5: explicit spawn brief stays collapsed");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  console.log("ALL_WD_LOAD_EARLIER_BRIEF_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker drawer loadEarlier regression test failed: %v\n%s", err, out)
	}
	t.Log(string(out))
}
