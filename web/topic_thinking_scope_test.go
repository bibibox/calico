package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTopicThinkingIndicatorScope verifies that the bottom-left #super-working
// indicator ("Calico 在想…") is scoped to the active topic when in a topic view,
// stays fully visible in All view, handles multi-topic batches, optimistic sends,
// option picks, view switching, unnamed threads, and legacy servers without
// thinking_topics.
func TestTopicThinkingIndicatorScope(t *testing.T) {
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

const webAppSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

async function runSuite(label, appSrc) {
  let fakeNow = Date.parse("2026-12-24T12:00:00Z");
  let nextTimerId = 1;
  const timers = new Map();
  const realSetTimeout = (fn, ms = 0) => {
    const id = nextTimerId++;
    timers.set(id, { id, fn, at: fakeNow + Math.max(0, Number(ms) || 0), delay: Math.max(0, Number(ms) || 0) });
    return id;
  };
  const realClearTimeout = (id) => { timers.delete(id); };
  const advanceMs = (ms) => {
    const target = fakeNow + ms;
    while (true) {
      let earliest = null;
      for (const item of timers.values()) {
        if (item.at <= target && (!earliest || item.at < earliest.at || (item.at === earliest.at && item.id < earliest.id))) {
          earliest = item;
        }
      }
      if (!earliest) break;
      timers.delete(earliest.id);
      fakeNow = earliest.at;
      earliest.fn();
    }
    fakeNow = target;
  };
  const activeTimers = (delay) => [...timers.values()].filter((x) => delay === undefined || x.delay === delay);

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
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
      const hm = m[1].match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/", tag = hm[2].toUpperCase(), attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE";
      if (isClose) { if (stack.length > 1) stack.pop(); continue; }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) node.setAttribute(am[1], am[2] !== undefined ? am[2] : "");
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const raw of sel.split(",")) {
      const part = raw.trim().replace(/^:scope\s*>\s*/, "");
      if (!part) continue;
      const tokens = part.split(/\s+/).filter(Boolean);
      const leaf = tokens[tokens.length - 1];
      let ok = true, rest = leaf;
      rest = rest.replace(/\[[^\]]+\]/g, "");
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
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
  function setParent(ch, p) {
    Object.defineProperty(ch, "parentElement", { value: p, writable: true, configurable: true, enumerable: false });
    Object.defineProperty(ch, "parentNode", { value: p, writable: true, configurable: true, enumerable: false });
  }
  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, title: "", href: "",
      dataset: {}, children: [],
      scrollTop: 0, clientHeight: 720, scrollWidth: 640, clientWidth: 640, offsetWidth: 640, offsetHeight: 40,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 120); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() { return el.children.length ? el.children.map((c) => c.textContent).join("") : (el._textOnly || ""); },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : (el._textOnly || ""); },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get content() { return el.tagName === "TEMPLATE" ? { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } } : (el._metaContent || ""); },
      set content(v) { el._metaContent = String(v ?? ""); },
      animate() { return { cancel() {}, addEventListener() {}, finished: Promise.resolve() }; },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.appendChild(sub); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        setParent(child, el);
        el.children.push(child);
        return child;
      },
      append(...nodes) { for (const n of nodes) if (n && typeof n === "object") el.appendChild(n); },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        setParent(child, el);
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) { const idx = el.children.indexOf(child); if (idx >= 0) { el.children.splice(idx, 1); setParent(child, null); } return child; },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        setParent(next, el); setParent(old, null);
        el.children[idx] = next;
        return old;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      replaceChildren(...nodes) { for (const c of [...el.children]) setParent(c, null); el.children = []; el._textOnly = ""; for (const n of nodes) if (n && typeof n === "object") el.appendChild(n); },
      setAttribute(k, v) {
        const val = String(v ?? "");
        attrs.set(k, val);
        if (k === "id") el.id = val;
        else if (k === "class") el.classList._setFromString(val);
        else if (k === "hidden") el.hidden = true;
        else if (k.startsWith("data-")) el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = val;
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); if (k === "hidden") el.hidden = false; },
      addEventListener() {}, removeEventListener() {},
      closest(sel) { let cur = el; while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; } return null; },
      matches(sel) { return matchesSimple(el, sel); },
      querySelector(sel) { return walk(el, (n) => matchesSimple(n, sel)); },
      querySelectorAll(sel) { const out = []; (function collect(r) { for (const c of r.children || []) { if (matchesSimple(c, sel)) out.push(c); collect(c); } })(el); return out; },
      focus() {}, blur() {}, scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 640, width: 640, height: 40 }),
    };
    el.classList = makeClassList(el);
    setParent(el, null);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    const k = String(sel || "");
    if (!els.has(k)) els.set(k, makeEl(k.startsWith("#") ? k.slice(1) : "", k === "#super-input" ? "TEXTAREA" : "DIV"));
    return els.get(k);
  };
  const body = makeEl("body", "BODY"), htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico"), scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread"), wkEl = getEl("#super-working");
  wkEl.hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;
  getEl("#file-view").hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(wkEl);
  vCalico.appendChild(scroller);
  body.appendChild(vCalico);

  let sayDeferred = null;
  let saySeq = 100;
  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const DateShim = class extends Date {
    constructor(...args) { super(...(args.length ? args : [fakeNow])); }
    static now() { return fakeNow; }
  };
  const sandbox = {
    console, Math, JSON, Array, Object, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, Symbol,
    Date: DateShim,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent, URL, URLSearchParams,
    setTimeout: realSetTimeout, clearTimeout: realClearTimeout, setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(fakeNow); return 0; },
    cancelAnimationFrame: () => {},
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => false },
    localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", href: "http://127.0.0.1:7799/#/calico", origin: "http://127.0.0.1:7799", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7799" },
    history: { replaceState(_, __, url) { const i = String(url || "").indexOf("#"); sandbox.location.hash = i >= 0 ? String(url).slice(i) : ""; }, pushState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { close() {} addEventListener() {} },
    AbortController: globalThis.AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestIdleCallback: (fn) => realSetTimeout(() => fn({ didTimeout: false, timeRemaining: () => 50 }), 0),
    cancelIdleCallback: realClearTimeout,
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    HTMLDialogElement: { prototype: {} },
    fetch: async (url, init) => {
      const u = String(url || "");
      if (u.startsWith("/api/super/say")) {
        if (sayDeferred) { const p = sayDeferred.promise; sayDeferred = null; return p; }
        const eid = "e" + (++saySeq);
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: eid, trigger: "t" + saySeq }), text: async () => JSON.stringify({ entry: eid, trigger: "t" + saySeq }) };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    },
    document: {
      documentElement: htmlEl, body, head: makeEl("head", "HEAD"),
      hidden: false, visibilityState: "visible", title: "Calico", activeElement: null,
      getElementById: (id) => getEl("#" + id),
      querySelector: (sel) => {
        if (sel === "#re-draft button") return getEl("#re-draft-btn");
        if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes(",")) return getEl(sel);
        return walk(body, (n) => matchesSimple(n, sel));
      },
      querySelectorAll: (sel) => {
        const out = [];
        (function collect(r) { for (const c of r.children || []) { if (matchesSimple(c, sel)) out.push(c); collect(c); } })(body);
        return out;
      },
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener() {}, removeEventListener() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    innerWidth: 1280, innerHeight: 860,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    "globalThis.__T = {",
    "  setSup: (s) => { sup = normSup(s); liveSuperSynced = true; hydratedFromCache = false; },",
    "  applyLiveSuper, renderSuper, sendSuper,",
    "  enterTopicFilter, exitTopicFilter,",
    "  setView: (v) => { view = v; },",
    "  getActiveThreadRoot: () => activeThreadRoot,",
    "  getSuperBusyShown: () => superBusyShown,",
    "  getSuperWorkingTurnActive: () => superWorkingTurnActive,",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": IIFE tail found");
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(cacheSrc, ctx);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = sandbox.__T;
  sandbox.CalicoI18n.setLang("zh");
  T.setView("calico");

  const zhQuips = new Set(Object.entries(sandbox.CalicoI18n.D.zh).filter(([k]) => k.startsWith("calico.banner.wk.")).map(([, v]) => v));

  const baseEntries = [
    { id: "e1", role: "user", topic: "Topic A", text: "A 话题第一句", at: "2026-12-24T11:50:00Z" },
    { id: "e2", role: "calico", topic: "Topic A", text: "A 话题回复", re: { entry: "e1", who: "你", text: "A 话题第一句" }, at: "2026-12-24T11:50:10Z" },
    { id: "e10", role: "user", topic: "Topic B", text: "B 话题第一句", at: "2026-12-24T11:51:00Z" },
    { id: "e11", role: "calico", topic: "Topic B", text: "B 话题回复", re: { entry: "e10", who: "你", text: "B 话题第一句" }, at: "2026-12-24T11:51:10Z" },
    { id: "e20", role: "user", topic: "Topic C", text: "C 话题第一句", at: "2026-12-24T11:52:00Z" },
    { id: "e21", role: "calico", topic: "Topic C", text: "C 话题回复", re: { entry: "e20", who: "你", text: "C 话题第一句" }, at: "2026-12-24T11:52:10Z" },
    { id: "e30", role: "user", text: "无标题线程起点", at: "2026-12-24T11:53:00Z" },
    { id: "e31", role: "calico", text: "无标题线程回复", re: { entry: "e30", who: "你", text: "无标题线程起点" }, at: "2026-12-24T11:53:10Z" },
    { id: "e40", role: "user", text: "另一个无标题线程", at: "2026-12-24T11:54:00Z" },
    { id: "e41", role: "calico", text: "另一个回复", re: { entry: "e40", who: "你", text: "另一个无标题线程" }, at: "2026-12-24T11:54:10Z" },
  ];
  const baseTopics = [
    { root_id: "e1", latest_id: "e2", latest_role: "calico", topic: "Topic A", total_count: 2, entry_ids: ["e1", "e2"] },
    { root_id: "e10", latest_id: "e11", latest_role: "calico", topic: "Topic B", total_count: 2, entry_ids: ["e10", "e11"] },
    { root_id: "e20", latest_id: "e21", latest_role: "calico", topic: "Topic C", total_count: 2, entry_ids: ["e20", "e21"] },
    { root_id: "e30", latest_id: "e31", latest_role: "calico", topic: "", total_count: 2, entry_ids: ["e30", "e31"] },
    { root_id: "e40", latest_id: "e41", latest_role: "calico", topic: "", total_count: 2, entry_ids: ["e40", "e41"] },
  ];
  const makeSnap = (router, extra = {}) => ({
    router: { alive: true, status: "idle", ...router },
    entries: extra.entries || baseEntries,
    topics: extra.topics || baseTopics,
    threads: extra.threads || [],
    msg_states: extra.msg_states || {},
    workers: [], pending: [], pinned: [],
  });

  // ── 1. All view (总会话视图) stays unchanged for single-topic & untagged general messages ──
  T.setSup(makeSnap({ status: "idle" }));
  T.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, label + ": idle starts hidden");

  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }));
  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": All view shows #super-working when Topic B is thinking");
  assert.ok(zhQuips.has(wkEl.textContent), label + ": All view rotates thinking copy");

  // Untagged general main-chat message (thinking_topics: ["e99"] or []) MUST still show in All view!
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e99"] }));
  assert.equal(wkEl.hidden, false, label + ": All view shows #super-working for untagged general entry e99");
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: [] }));
  assert.equal(wkEl.hidden, false, label + ": All view shows #super-working for unattributed [] chat turn");

  // ── 2. Cross-topic suppression + 0ms clean view switching ──
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }));
  assert.equal(wkEl.hidden, false, label + ": All view visible before entering Topic A");

  // Switch All -> Topic A while Topic B is thinking -> MUST hide in 0ms with zero lingering timers!
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(T.getActiveThreadRoot(), "e1", label + ": entered Topic A");
  assert.equal(wkEl.hidden, true, label + ": Topic A hides #super-working immediately (0ms) when only Topic B is thinking");
  assert.equal(T.getSuperWorkingTurnActive(), false, label + ": Topic A clears superWorkingTurnActive");
  assert.equal(activeTimers(3500).length, 0, label + ": Topic A stops rotation timer");

  // Untagged general message (["e99"] / []) and queued chat on Topic B stay hidden in Topic A!
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e99"] }));
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": untagged general message stays hidden in Topic A");
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: [] }));
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": empty thinking_topics [] stays hidden in Topic A");
  T.applyLiveSuper(makeSnap({ status: "idle", queued_chat: true, thinking_topics: ["e10", "topic b"] }));
  assert.equal(wkEl.hidden, true, label + ": queued chat on Topic B stays hidden in Topic A");
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "background", queued_chat: false }));
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": background timer/system turn stays hidden in Topic A");

  // Cross-topic silent_ack for Topic B must NOT flash "已记下" in Topic A!
  T.applyLiveSuper(makeSnap({ status: "idle", silent_ack: { seq: 1, entries: ["e11"] } }));
  assert.equal(wkEl.hidden, true, label + ": Topic B silent_ack does not flash in Topic A");

  // Switch Topic A -> Topic B (currently thinking) -> shows IMMEDIATELY at 0ms!
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }));
  assert.equal(wkEl.hidden, true, label + ": still hidden in Topic A");
  T.enterTopicFilter("e10", "", "e11", { immediate: true, _loaded: true, fallbackTopic: "Topic B" });
  assert.equal(wkEl.hidden, false, label + ": switching into thinking Topic B mounts #super-working at 0ms");
  assert.ok(zhQuips.has(wkEl.textContent), label + ": Topic B shows thinking copy");

  // Switch back Topic B -> Topic A -> hides at 0ms; then exit to All -> shows at 0ms!
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, true, label + ": switching Topic B -> Topic A hides at 0ms");
  T.exitTopicFilter({ immediate: true });
  assert.equal(T.getActiveThreadRoot(), null, label + ": exited back to All view");
  assert.equal(wkEl.hidden, false, label + ": exiting to All view restores #super-working at 0ms");

  // ── 3. Multi-topic batch {Topic A, Topic B} vs unrelated Topic C + mid-turn partial reply + full clear ──
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e1", "e10", "topic a", "topic b"] }));
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, false, label + ": multi-topic batch shows in Topic A");
  T.enterTopicFilter("e10", "", "e11", { immediate: true, _loaded: true, fallbackTopic: "Topic B" });
  assert.equal(wkEl.hidden, false, label + ": multi-topic batch shows in Topic B");
  T.enterTopicFilter("e20", "", "e21", { immediate: true, _loaded: true, fallbackTopic: "Topic C" });
  assert.equal(wkEl.hidden, true, label + ": multi-topic batch stays hidden in unrelated Topic C");

  // Mid-turn: Topic A answered -> thinking_topics shrinks to Topic B only!
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, false, label + ": Topic A visible before mid-turn reply");
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }));
  assert.equal(wkEl.hidden, true, label + ": Topic A hides in 0ms once answered mid-turn while Topic B continues");

  // Topic B stays visible until full turn finishes -> then cleanly extinguishes with zero residue!
  T.enterTopicFilter("e10", "", "e11", { immediate: true, _loaded: true, fallbackTopic: "Topic B" });
  assert.equal(wkEl.hidden, false, label + ": Topic B still visible while unanswered");
  T.applyLiveSuper(makeSnap({ status: "working", replied: true, turn_kind: "", queued_chat: false }));
  assert.equal(wkEl.hidden, true, label + ": Topic B hides in 0ms on replied=true");
  assert.equal(activeTimers(3500).length, 0, label + ": rotation timer cleanly cleared after reply");
  T.applyLiveSuper(makeSnap({ status: "idle" }));
  assert.equal(wkEl.hidden, true, label + ": zero residue on idle");

  // ── 4. Optimistic local send in Topic A while Topic B is busy + cross-topic switch + queued->processing handoff ──
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }));
  assert.equal(wkEl.hidden, true, label + ": Topic A hidden while Topic B is thinking");

  let resolveSayA;
  sayDeferred = {
    promise: new Promise((res) => {
      resolveSayA = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e50", trigger: "t50" }), text: async () => '{"entry":"e50","trigger":"t50"}' });
    }),
  };
  const sendAP = T.sendSuper("查一下 Topic A 的日志", { entry: "e2", who: "Calico", text: "A 话题回复", topic: "Topic A" }, false, "cid-a-1", { topic: "Topic A" });
  assert.equal(wkEl.hidden, false, label + ": optimistic send in Topic A immediately shows #super-working at 0ms");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": optimistic send in Topic A shows received copy");

  // Unrelated SSE while Topic B is still working (and even a Calico reply to Topic B!) must NOT clear Topic A's optimistic state!
  const entriesWithBReply = [
    ...baseEntries,
    { id: "e49", role: "calico", topic: "Topic B", text: "B 话题先回一条", re: { entry: "e10", who: "你", text: "B 话题第一句" }, at: "2026-12-24T12:00:01Z" },
  ];
  T.applyLiveSuper(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e10", "topic b"] }, { entries: entriesWithBReply }));
  assert.equal(wkEl.hidden, false, label + ": unrelated Topic B SSE + reply must NOT drop Topic A optimistic thinking row");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": Topic A holds received stage steadily");

  // Switching to Topic C while Topic A send is in-flight -> Topic C stays hidden! Switching back to Topic A keeps it visible!
  T.enterTopicFilter("e20", "", "e21", { immediate: true, _loaded: true, fallbackTopic: "Topic C" });
  assert.equal(wkEl.hidden, true, label + ": in-flight local send in Topic A must NOT leak into Topic C");
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, false, label + ": returning to Topic A preserves in-flight optimistic indicator");

  // POST resolves + server SSE reports Topic A queued while Topic B still processing -> Topic A holds received stage (not Topic B's stuck/quips)!
  resolveSayA();
  await sendAP;
  const entriesWithU50 = [
    ...entriesWithBReply,
    { id: "e50", role: "user", topic: "Topic A", text: "查一下 Topic A 的日志", client_msg_id: "cid-a-1", re: { entry: "e2" }, at: "2026-12-24T12:00:02Z" },
  ];
  const topicsWithU50 = baseTopics.map((t) => t.root_id === "e1"
    ? { ...t, latest_id: "e50", latest_role: "user", total_count: 3, entry_ids: ["e1", "e2", "e50"], router_busy: false }
    : t.root_id === "e10"
      ? { ...t, latest_id: "e49", total_count: 3, entry_ids: ["e10", "e11", "e49"], router_busy: true }
      : t);
  T.applyLiveSuper(makeSnap(
    { status: "working", turn_kind: "chat", queued_chat: true, health: "slow", thinking_topics: ["e1", "e10", "topic a", "topic b"] },
    { entries: entriesWithU50, topics: topicsWithU50, msg_states: { e50: { state: "queued" }, e10: { state: "processing" } } }
  ));
  assert.equal(wkEl.hidden, false, label + ": queued Topic A stays visible when server takes over");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": queued Topic A stays in received stage instead of inheriting Topic B slow status");

  // Now Topic B finishes and Topic A becomes actively processing -> promotes to rotating quips!
  const topicsAProc = topicsWithU50.map((t) => t.root_id === "e1" ? { ...t, router_busy: true } : { ...t, router_busy: false });
  T.applyLiveSuper(makeSnap(
    { status: "working", turn_kind: "chat", queued_chat: false, thinking_topics: ["e1", "topic a"] },
    { entries: entriesWithU50, topics: topicsAProc, msg_states: { e50: { state: "processing" } } }
  ));
  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": Topic A processing visible after 180ms");
  assert.ok(zhQuips.has(wkEl.textContent), label + ": Topic A promotes to rotating thinking quips: " + wkEl.textContent);

  // Calico answers Topic A -> 0ms hide!
  const entriesADone = [
    ...entriesWithU50,
    { id: "e51", role: "calico", topic: "Topic A", text: "Topic A 日志正常。", re: { entry: "e50" }, at: "2026-12-24T12:00:05Z" },
  ];
  T.applyLiveSuper(makeSnap({ status: "working", replied: true, turn_kind: "" }, { entries: entriesADone }));
  assert.equal(wkEl.hidden, true, label + ": Topic A hides in 0ms once answered");

  // ── 5. Option pick (pick: true) in Topic A while Topic B has a newer Calico entry ──
  const entriesWithOpt = [
    ...baseEntries,
    { id: "e60", role: "calico", topic: "Topic A", text: "请选择方案", options: ["方案 1", "方案 2"], re: { entry: "e1" }, at: "2026-12-24T12:01:00Z" },
    { id: "e61", role: "calico", topic: "Topic B", text: "Topic B 较新的回复", re: { entry: "e10" }, at: "2026-12-24T12:01:05Z" },
  ];
  const topicsWithOpt = baseTopics.map((t) => t.root_id === "e1"
    ? { ...t, latest_id: "e60", total_count: 3, entry_ids: ["e1", "e2", "e60"] }
    : t.root_id === "e10"
      ? { ...t, latest_id: "e61", total_count: 3, entry_ids: ["e10", "e11", "e61"] }
      : t);
  T.setSup(makeSnap({ status: "idle" }, { entries: entriesWithOpt, topics: topicsWithOpt }));
  T.enterTopicFilter("e1", "", "e60", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, true, label + ": idle option card in Topic A starts hidden");
  let resolvePick;
  sayDeferred = {
    promise: new Promise((res) => {
      resolvePick = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e60", trigger: "t60" }), text: async () => '{"entry":"e60","trigger":"t60"}' });
    }),
  };
  const pickP = T.sendSuper("方案 1", { entry: "e60", who: "Calico", text: "请选择方案" }, false, "cid-pick-a", { pick: true });
  assert.equal(wkEl.hidden, false, label + ": option pick in Topic A shows #super-working at 0ms even when Topic B has newer Calico entry e61");
  resolvePick();
  await pickP;
  T.applyLiveSuper(makeSnap({ status: "idle", queued_chat: true, thinking_topics: ["e1", "topic a"] }, { entries: entriesWithOpt, topics: topicsWithOpt }));
  assert.equal(wkEl.hidden, false, label + ": option pick hands off seamlessly to server queued_chat");
  T.applyLiveSuper(makeSnap({ status: "idle", queued_chat: false }, { entries: entriesWithOpt, topics: topicsWithOpt }));
  assert.equal(wkEl.hidden, true, label + ": option pick clears on idle");

  // ── 6. Unnamed reply thread scoping (root_id only, topic === "") ──
  T.setSup(makeSnap({ status: "working", turn_kind: "chat", thinking_topics: ["e30"] }));
  T.enterTopicFilter("e30", "", "e31", { immediate: true, _loaded: true });
  assert.equal(wkEl.hidden, false, label + ": unnamed thread e30 shows when thinking_topics includes e30");
  T.enterTopicFilter("e40", "", "e41", { immediate: true, _loaded: true });
  assert.equal(wkEl.hidden, true, label + ": unrelated unnamed thread e40 stays hidden when only e30 is thinking");

  // ── 7. Backward compatibility when older hub omits router.thinking_topics ──
  // 7a: Legacy hub WITH router_busy on Topic B -> still hides in Topic A, shows in Topic B!
  const topicsLegacyBusyB = baseTopics.map((t) => ({ ...t, router_busy: t.root_id === "e10" }));
  T.setSup(makeSnap({ status: "working", turn_kind: "chat" }, { topics: topicsLegacyBusyB }));
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, true, label + ": legacy hub without thinking_topics uses router_busy to hide unrelated Topic A");
  T.enterTopicFilter("e10", "", "e11", { immediate: true, _loaded: true, fallbackTopic: "Topic B" });
  assert.equal(wkEl.hidden, false, label + ": legacy hub without thinking_topics shows busy Topic B");

  // 7b: Bare legacy hub with NO thinking_topics, NO msg_states, NO router_busy -> safe non-crashing fallback!
  T.setSup(makeSnap({ status: "working", turn_kind: "chat" }));
  T.enterTopicFilter("e1", "", "e2", { immediate: true, _loaded: true, fallbackTopic: "Topic A" });
  assert.equal(wkEl.hidden, false, label + ": bare legacy hub without any attribution degrades safely without crashing");
  T.applyLiveSuper(makeSnap({ status: "idle" }));
  advanceMs(400);
  assert.equal(wkEl.hidden, true, label + ": bare legacy hub clears cleanly on idle");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL TOPIC THINKING SCOPE JS TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("topic thinking scope JS test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
