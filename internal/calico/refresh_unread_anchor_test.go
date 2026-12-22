package calico

import (
	"path/filepath"
	"testing"
)

func TestRefreshUnreadAnchorRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const rootDir = process.argv[1];
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");

function mkRes(status, body) {
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 200 ? "OK" : "ERR",
    headers: { get: () => null },
    text: async () => JSON.stringify(body),
    json: async () => body,
  };
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function makeEntries(from, to) {
  const out = [];
  for (let i = from; i <= to; i++) {
    out.push({
      id: "e" + i,
      role: i % 2 === 1 ? "user" : "calico",
      text: (i % 2 === 1 ? "用户提问 " : "Calico 回复 ") + i,
      topic: "专题-" + ((Math.floor(i / 4) % 20) + 1),
      at: new Date(1795790000000 + i * 60000).toISOString(),
    });
  }
  return out;
}

function createHarness(appSrc, { clientH = 600, rowH = 80 } = {}) {
  const storageMap = new Map();
  const elements = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const resizeObservers = [];
  let nowMs = 10000;
  let curClientH = clientH;
  let scrollTopVal = 0;

  function makeClassList(initial = "") {
    const set = new Set(String(initial || "").split(/\s+/).filter(Boolean));
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); },
      remove: (...cs) => { for (const c of cs) set.delete(c); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function parseTopLevelNodes(html) {
    const out = [];
    const s = String(html || "").trim();
    if (!s) return out;
    let i = 0;
    const voidTags = new Set(["img", "br", "hr", "input", "path", "circle", "rect", "line", "polygon", "ellipse"]);
    while (i < s.length) {
      const lt = s.indexOf("<", i);
      if (lt < 0) break;
      const openM = /^<([a-zA-Z0-9-]+)([^>]*)>/.exec(s.slice(lt));
      if (!openM) break;
      const tag = openM[1].toLowerCase();
      let depth = 1;
      let pos = lt + openM[0].length;
      if (!openM[0].endsWith("/>") && !voidTags.has(tag)) {
        const tagRe = /<\/?([a-zA-Z0-9-]+)(?:\s[^>]*)?\/?>/g;
        tagRe.lastIndex = pos;
        let m;
        while ((m = tagRe.exec(s)) && depth > 0) {
          const full = m[0];
          const tn = m[1].toLowerCase();
          if (full.startsWith("</")) depth--;
          else if (!full.endsWith("/>") && !voidTags.has(tn)) depth++;
          pos = tagRe.lastIndex;
        }
      }
      const chunk = s.slice(lt, pos);
      const el = makeNode(tag);
      el._rawHtml = chunk;
      const clsM = /^<[a-z0-9-]+[^>]*\bclass="([^"]*)"/i.exec(chunk);
      if (clsM) el.className = clsM[1];
      const idM = /^<[a-z0-9-]+[^>]*\bid="([^"]*)"/i.exec(chunk);
      if (idM) el.setAttribute("id", idM[1]);
      const dataIdM = /\bdata-id="([^"]+)"/.exec(chunk);
      if (dataIdM) el._entryId = dataIdM[1];
      const firstUnM = /\bdata-first-unread="([^"]+)"/.exec(chunk);
      if (firstUnM) el.dataset.firstUnread = firstUnM[1];
      if (el.classList.contains("say")) {
        const msgA = makeNode("DIV");
        msgA.className = "msg assistant";
        if (dataIdM) msgA.dataset.id = dataIdM[1];
        el._msgAssistant = msgA;
      } else if (el.classList.contains("mine")) {
        const msgU = makeNode("DIV");
        msgU.className = "msg user";
        if (dataIdM) msgU.dataset.id = dataIdM[1];
        el._msgUser = msgU;
      }
      out.push(el);
      i = pos;
    }
    return out;
  }

  function makeNode(tag = "DIV", id = "") {
    const attrs = new Map();
    const listeners = new Map();
    let cls = makeClassList();
    let innerHTMLVal = "";
    let textContentVal = "";
    if (id) attrs.set("id", id);

    const node = {
      nodeType: 1,
      tagName: String(tag).toUpperCase(),
      id,
      hidden: false,
      disabled: false,
      open: false,
      value: "",
      dataset: {},
      style: {
        setProperty() {},
        removeProperty() {},
      },
      children: [],
      parentElement: null,
      parentNode: null,
      get classList() { return cls; },
      get className() { return cls.toString(); },
      set className(v) { cls = makeClassList(v); },
      get firstElementChild() { return node.children[0] || null; },
      get firstChild() { return node.children[0] || null; },
      get lastElementChild() { return node.children[node.children.length - 1] || null; },
      get nextSibling() {
        const p = node.parentNode;
        if (!p || !Array.isArray(p.children)) return null;
        const idx = p.children.indexOf(node);
        return idx >= 0 && idx + 1 < p.children.length ? p.children[idx + 1] : null;
      },
      get nextElementSibling() { return node.nextSibling; },
      get childElementCount() { return node.children.length; },
      get innerHTML() { return innerHTMLVal; },
      set innerHTML(v) {
        innerHTMLVal = String(v ?? "");
        if (node.tagName === "TEMPLATE") {
          const parsed = parseTopLevelNodes(innerHTMLVal);
          node.content.children = parsed;
          for (const c of parsed) { c.parentNode = node.content; c.parentElement = null; }
        } else if (node.id === "#super-thread") {
          node.children = parseTopLevelNodes(innerHTMLVal);
          for (const c of node.children) { c.parentNode = node; c.parentElement = node; }
        }
      },
      get textContent() { return textContentVal; },
      set textContent(v) { textContentVal = String(v ?? ""); },
      get scrollHeight() {
        if (node === scroller) return Math.max(curClientH, getEl("#super-thread").children.length * rowH);
        if (node.id === "#super-thread") return node.children.length * rowH;
        return curClientH;
      },
      get clientHeight() { return node === scroller ? curClientH : (curClientH > 0 ? curClientH : 0); },
      get clientWidth() { return curClientH > 0 ? 900 : 0; },
      get offsetWidth() { return curClientH > 0 ? 900 : 0; },
      get offsetHeight() { return curClientH > 0 ? 56 : 0; },
      get scrollTop() { return node === scroller ? scrollTopVal : 0; },
      set scrollTop(v) {
        if (node !== scroller) return;
        const maxTop = Math.max(0, node.scrollHeight - node.clientHeight);
        scrollTopVal = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      scrollLeft: 0,
      scrollWidth: 900,
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "id") node.id = String(v); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch._isFrag) {
          const list = ch.children.slice();
          ch.children.length = 0;
          for (const c of list) node.appendChild(c);
          return ch;
        }
        if (ch.parentNode && ch.parentNode !== node && Array.isArray(ch.parentNode.children)) {
          const idx = ch.parentNode.children.indexOf(ch);
          if (idx >= 0) ch.parentNode.children.splice(idx, 1);
        }
        const curIdx = node.children.indexOf(ch);
        if (curIdx >= 0) node.children.splice(curIdx, 1);
        node.children.push(ch);
        ch.parentNode = node;
        ch.parentElement = node;
        return ch;
      },
      append(...items) { for (const c of items) if (c && typeof c === "object") node.appendChild(c); },
      prepend(...items) { for (const c of items.reverse()) if (c && typeof c === "object") node.insertBefore(c, node.firstChild); },
      remove() { if (node.parentNode?.removeChild) node.parentNode.removeChild(node); },
      insertBefore(ch, ref) {
        if (!ref) return node.appendChild(ch);
        if (ch._isFrag) {
          const list = ch.children.slice();
          ch.children.length = 0;
          for (const c of list) node.insertBefore(c, ref);
          return ch;
        }
        if (ch.parentNode && Array.isArray(ch.parentNode.children)) {
          const oldIdx = ch.parentNode.children.indexOf(ch);
          if (oldIdx >= 0) ch.parentNode.children.splice(oldIdx, 1);
        }
        const idx = node.children.indexOf(ref);
        if (idx < 0) node.children.push(ch);
        else node.children.splice(idx, 0, ch);
        ch.parentNode = node;
        ch.parentElement = node;
        return ch;
      },
      removeChild(ch) {
        const idx = node.children.indexOf(ch);
        if (idx >= 0) node.children.splice(idx, 1);
        if (ch.parentNode === node) { ch.parentNode = null; ch.parentElement = null; }
        return ch;
      },
      replaceChild(next, old) {
        const idx = node.children.indexOf(old);
        if (idx >= 0) {
          node.children[idx] = next;
          next.parentNode = node;
          next.parentElement = node;
          old.parentNode = null;
          old.parentElement = null;
        }
        return old;
      },
      addEventListener(t, fn) { (listeners.get(t) || listeners.set(t, []).get(t)).push(fn); },
      removeEventListener(t, fn) { const a = listeners.get(t); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
      dispatch(t, ev = {}) { for (const fn of (listeners.get(t) || []).slice()) fn({ target: node, ...ev }); },
      querySelector(sel) {
        if (sel === "#unread-sep") {
          return node.children.find((c) => c.id === "unread-sep" || c._rawHtml?.includes('id="unread-sep"')) || null;
        }
        if (sel === ".msg.assistant") return node._msgAssistant || null;
        if (sel === ".msg.user") return node._msgUser || null;
        if (sel === "button[type='submit']") return getEl("#login-submit");
        if (sel.includes(".msg[data-id=")) {
          const m = /data-id="([^"]+)"/.exec(sel);
          if (m) return node.children.find((c) => c._entryId === m[1]) || null;
          return null;
        }
        if (sel.startsWith(":scope") || sel === ".pin-ind" || sel === ".thread-entry" || sel === ".clap-btn[data-clap]" || sel === ".pin-btn.on" || sel === ".focus-btn" || sel === ".dot" || sel === ".wstate" || sel === ".avatar") {
          return null;
        }
        return getEl((id || tag) + ":" + sel);
      },
      querySelectorAll(sel) {
        if (sel === ".msg[data-id], .event[data-id]") return node.children.filter((c) => !!c._entryId);
        return [];
      },
      closest() { return null; },
      contains(other) { return node === other || node.children.includes(other); },
      focus() {},
      blur() {},
      click() {},
      scrollIntoView() {},
      getBoundingClientRect() {
        if (node === scroller) {
          return { top: 0, bottom: curClientH, left: 0, right: 900, width: 900, height: curClientH };
        }
        const box = getEl("#super-thread");
        const idx = box.children.indexOf(node);
        const top = idx >= 0 ? (idx * rowH - scroller.scrollTop) : 0;
        return { top, bottom: top + rowH, left: 0, right: 900, width: 900, height: rowH };
      },
    };
    if (node.tagName === "TEMPLATE") {
      node.content = { children: [], get firstElementChild() { return this.children[0] || null; } };
    }
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(node, _k, Object.prototype.hasOwnProperty.call(node, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(node, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (node.tagName || "") + (node.id ? "#" + node.id : "") + ">", enumerable: false, configurable: true });
    return node;
  }

  const scroller = makeNode("DIV", "#super-scroller");
  function getEl(sel) {
    if (!elements.has(sel)) {
      const el = makeNode("DIV", sel);
      if (sel === "#super-thread") {
        el.parentElement = scroller;
        el.parentNode = scroller;
        scroller.children.push(el);
      } else {
        el.parentElement = makeNode("DIV", sel + ":parent");
      }
      elements.set(sel, el);
    }
    return elements.get(sel);
  }
  getEl("#super-thread");
  getEl("#login").hidden = true;
  getEl("#app").hidden = true;

  const storage = {
    get length() { return storageMap.size; },
    key(i) { return [...storageMap.keys()][i] ?? null; },
    getItem(k) { return storageMap.has(k) ? storageMap.get(k) : null; },
    setItem(k, v) { storageMap.set(k, String(v)); },
    removeItem(k) { storageMap.delete(k); },
  };

  let fetchHandler = async () => mkRes(200, { ok: true });
  const readCalls = [];

  class MockEventSource {
    constructor(url) { this.url = url; this.readyState = 1; this._l = new Map(); }
    addEventListener(t, fn) { (this._l.get(t) || this._l.set(t, []).get(t)).push(fn); }
    close() { this.readyState = 2; }
  }
  MockEventSource.CONNECTING = 0;
  MockEventSource.OPEN = 1;
  MockEventSource.CLOSED = 2;

  class MockResizeObserver {
    constructor(cb) { this.cb = cb; this.targets = new Set(); resizeObservers.push(this); }
    observe(el) { this.targets.add(el); }
    unobserve(el) { this.targets.delete(el); }
    disconnect() { this.targets.clear(); }
  }

  const doc = {
    hidden: false,
    documentElement: makeNode("HTML", "html"),
    body: makeNode("BODY", "body"),
    title: "Calico",
    hasFocus: () => true,
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeNode(tag),
    createDocumentFragment: () => ({ _isFrag: true, children: [], get firstChild() { return this.children[0] || null; }, appendChild(c) { this.children.push(c); return c; } }),
    addEventListener(t, fn) { (docListeners.get(t) || docListeners.set(t, []).get(t)).push(fn); },
    removeEventListener() {},
  };

  const sandbox = {
    console,
    TextEncoder,
    Uint8Array,
    Uint32Array,
    DataView,
    Map,
    Set,
    WeakMap,
    WeakSet,
    Date,
    Math,
    JSON,
    Object,
    Array,
    String,
    Number,
    Boolean,
    Error,
    RegExp,
    Promise,
    URL,
    URLSearchParams,
    AbortController,
    AbortSignal,
    DOMException,
    Event,
    encodeURIComponent,
    decodeURIComponent,
    CSS: { escape: (s) => String(s), supports: () => false },
    setTimeout: (fn, ms) => {
      const delay = (ms || 0) <= 600 ? Math.min(ms || 0, 20) : (ms || 0);
      const id = globalThis.setTimeout(fn, delay);
      id.unref?.();
      return id;
    },
    clearTimeout: (id) => globalThis.clearTimeout(id),
    setInterval: () => 1,
    clearInterval: () => {},
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame: () => {},
    performance: { now: () => nowMs },
    crypto: { randomUUID: () => "refresh-anchor-uuid" },
    HTMLDialogElement: { prototype: {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    ResizeObserver: MockResizeObserver,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    innerWidth: 1440,
    innerHeight: 900,
    localStorage: storage,
    navigator: { userAgent: "Mozilla/5.0 Chrome/130.0" },
    location: { origin: "http://127.0.0.1:7788", protocol: "http:", host: "127.0.0.1:7788", hostname: "127.0.0.1", pathname: "/", search: "", hash: "#/calico", reload() {} },
    history: { state: null, replaceState() {}, pushState() {} },
    document: doc,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    addEventListener(t, fn) { (winListeners.get(t) || winListeners.set(t, []).get(t)).push(fn); },
    removeEventListener() {},
    dispatchEvent() {},
    confirm: () => true,
    fetch: async (url, init) => {
      const u = String(url);
      if (u === "/api/chat/read") {
        let body = {};
        try { body = JSON.parse(init?.body || "{}"); } catch {}
        const eid = body.entry_id || body.last_read_entry_id || "";
        readCalls.push(eid);
        return mkRes(200, { ok: true, last_read_entry_id: eid, changed: true });
      }
      return fetchHandler(u, init);
    },
    EventSource: MockEventSource,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  vm.runInNewContext(cacheSrc, sandbox);
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), "expected boot marker");
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__T = { boot, authBackup, renderSuper, noteCalicoUserScroll, getReadState: () => ({ readCursorId, serverReadCursorId, sessionUnreadMarkerId, unreadAnchorApplied, userScrolledSinceCacheHydrate, initialAnchorMode: calicoInitialAnchor?.mode || '' }) };\n})();"
  );
  vm.runInNewContext(instrumented, sandbox);

  const triggerResize = (el, w, h) => {
    for (const ro of resizeObservers) {
      if (ro.targets.has(el)) {
        ro.cb([{ target: el, contentRect: { width: w, height: h } }]);
      }
    }
  };

  return {
    T: sandbox.__T,
    C: sandbox.__calicoCache,
    storage,
    scroller,
    box: getEl("#super-thread"),
    readCalls,
    advanceMs(ms) { nowMs += ms; },
    setClientH(h) { curClientH = h; },
    triggerResize,
    setFetch(fn) { fetchHandler = fn; },
  };
}

async function runForTarget({ label, file }) {
  const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAsset(file);

  // ── Case 1: Delayed programmatic scroll after finishSuperTopics() stall must NOT poison cache hydrate ──
  {
    const h = createHarness(appSrc);
    h.T.authBackup.set("tok-1");
    const cachedEntries = makeEntries(101, 145);
    h.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: cachedEntries, earlier: true, pending: [], pinned: [], workers: [], last_read_entry_id: "e145" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e145" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-1", storage: h.storage }
    );
    const superDef = deferred();
    h.setFetch((url) => {
      if (url === "/api/super") return superDef.promise;
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e145" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });

    const bootP = h.T.boot();
    // Simulate heavy first paint + finishSuperTopics() consuming >200ms before the browser dispatches
    // the queued scroll event from scroller.scrollTop = scroller.scrollHeight (scrollTop still at bottom).
    h.advanceMs(220);
    h.scroller.dispatch("scroll");
    assert.equal(h.T.getReadState().userScrolledSinceCacheHydrate, false, label + " [1]: delayed programmatic scroll must NOT set userScrolledSinceCacheHydrate");

    // Live /api/super lands with 20 new entries (10 substantive unread Calico replies e146..e164).
    superDef.resolve(mkRes(200, {
      router: { status: "idle" },
      entries: makeEntries(80, 165),
      earlier: true,
      pending: [], pinned: [], workers: [],
      last_read_entry_id: "e145",
    }));
    await bootP;
    await new Promise((r) => setTimeout(r, 45));

    const sep = h.box.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e146", label + " [1]: #unread-sep must anchor at e146");
    const sepTop = sep.getBoundingClientRect().top;
    assert.equal(sepTop, 14, label + " [1]: #unread-sep must sit at 14px from viewport top, got " + sepTop);
    assert.equal(h.readCalls.length, 0, label + " [1]: must NOT prematurely POST /api/chat/read");
    assert.equal(h.T.getReadState().readCursorId, "e145", label + " [1]: readCursorId must stay e145");
  }

  // ── Case 2: Truncated snapCache (>45 unreads) re-anchors to true first unread once live /api/super lands ──
  {
    const h = createHarness(appSrc);
    h.T.authBackup.set("tok-2");
    // Cache writes only tail 45 (e76..e120), while true last_read_entry_id is e50 (true first unread = e52).
    h.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: makeEntries(1, 120), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e50" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e50" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-2", storage: h.storage }
    );
    const superDef = deferred();
    h.setFetch((url) => {
      if (url === "/api/super") return superDef.promise;
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e50" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });

    const bootP = h.T.boot();
    const cachedSep = h.box.querySelector("#unread-sep");
    assert.ok(cachedSep && cachedSep.dataset.firstUnread === "e76", label + " [2]: cached truncated head temporarily anchors at e76");

    superDef.resolve(mkRes(200, {
      router: { status: "idle" },
      entries: makeEntries(1, 120),
      earlier: false,
      pending: [], pinned: [], workers: [],
      last_read_entry_id: "e50",
    }));
    await bootP;
    await new Promise((r) => setTimeout(r, 45));

    const liveSep = h.box.querySelector("#unread-sep");
    assert.ok(liveSep && liveSep.dataset.firstUnread === "e52", label + " [2]: live reconcile must move #unread-sep back to true first unread e52");
    assert.equal(liveSep.getBoundingClientRect().top, 14, label + " [2]: #unread-sep must sit at 14px");
    assert.equal(h.readCalls.length, 0, label + " [2]: must NOT prematurely POST /api/chat/read");
    assert.equal(h.T.getReadState().readCursorId, "e50", label + " [2]: readCursorId must stay e50");
  }

  // ── Case 3: Cached fitsAtBottom (1 short unread e62) + slow 2.9s live /api/super with +18 more unreads ──
  {
    const h = createHarness(appSrc);
    h.T.authBackup.set("tok-3");
    h.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: makeEntries(1, 62), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e60" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e60" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-3", storage: h.storage }
    );
    const superDef = deferred();
    h.setFetch((url) => {
      if (url === "/api/super") return superDef.promise;
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e60" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });

    const bootP = h.T.boot();
    // Advance beyond INITIAL_ANCHOR_MS (2500ms) while /api/super is still in flight.
    h.advanceMs(2900);
    superDef.resolve(mkRes(200, {
      router: { status: "idle" },
      entries: makeEntries(1, 80),
      earlier: false,
      pending: [], pinned: [], workers: [],
      last_read_entry_id: "e60",
    }));
    await bootP;
    await new Promise((r) => setTimeout(r, 45));

    const sep = h.box.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e62", label + " [3]: #unread-sep must stay at e62");
    assert.equal(sep.getBoundingClientRect().top, 14, label + " [3]: must anchor at #unread-sep (14px), not bottom");
    assert.equal(h.readCalls.length, 0, label + " [3]: must NOT mark e80 read");
    assert.equal(h.T.getReadState().readCursorId, "e60", label + " [3]: readCursorId must remain e60");
  }

  // ── Case 4: Zero unread refresh lands at bottom (and cross-device read clears stale cached divider) ──
  {
    const h = createHarness(appSrc);
    h.T.authBackup.set("tok-4");
    // 4a: all read
    h.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: makeEntries(1, 80), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e80" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e80" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-4", storage: h.storage }
    );
    h.setFetch((url) => {
      if (url === "/api/super") return Promise.resolve(mkRes(200, { router: { status: "idle" }, entries: makeEntries(1, 80), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e80" }));
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e80" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });
    await h.T.boot();
    assert.equal(h.box.querySelector("#unread-sep"), null, label + " [4a]: zero unread must not render #unread-sep");
    assert.equal(h.scroller.scrollHeight - h.scroller.scrollTop - h.scroller.clientHeight, 0, label + " [4a]: zero unread refresh must land at bottom");

    // 4b: stale cached unread already read on another device -> clears divider and lands at bottom
    const h2 = createHarness(appSrc);
    h2.T.authBackup.set("tok-4b");
    h2.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: makeEntries(1, 80), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e50" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e50" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-4b", storage: h2.storage }
    );
    h2.setFetch((url) => {
      if (url === "/api/super") return Promise.resolve(mkRes(200, { router: { status: "idle" }, entries: makeEntries(1, 80), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e80" }));
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e80" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });
    await h2.T.boot();
    assert.equal(h2.box.querySelector("#unread-sep"), null, label + " [4b]: cross-device read must clear stale #unread-sep");
    assert.equal(h2.scroller.scrollHeight - h2.scroller.scrollTop - h2.scroller.clientHeight, 0, label + " [4b]: cross-device read must land at bottom");
  }

  // ── Case 5: Zero-height initial render (clientHeight === 0) must NOT jump to bottom or mark read ──
  {
    const h = createHarness(appSrc, { clientH: 0 });
    h.setFetch((url) => {
      if (url === "/api/super") return Promise.resolve(mkRes(200, { router: { status: "idle" }, entries: makeEntries(1, 60), earlier: false, pending: [], pinned: [], workers: [], last_read_entry_id: "e40" }));
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e40" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });
    await h.T.boot();
    assert.equal(h.T.getReadState().unreadAnchorApplied, false, label + " [5]: unreadAnchorApplied stays false while clientHeight === 0");
    assert.equal(h.readCalls.length, 0, label + " [5]: zero-height first render must NOT call /api/chat/read");

    // Layout settles -> ResizeObserver reports real viewport dimensions.
    h.setClientH(600);
    h.triggerResize(h.scroller, 900, 600);
    await new Promise((r) => setTimeout(r, 45));

    const sep = h.box.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e42", label + " [5]: once sized, #unread-sep must anchor at e42");
    assert.equal(sep.getBoundingClientRect().top, 14, label + " [5]: #unread-sep anchored at 14px after layout settles");
    assert.equal(h.readCalls.length, 0, label + " [5]: still ZERO premature /api/chat/read");
  }

  // ── Case 6: Genuine user scroll-up during hydration is still preserved ──
  {
    const h = createHarness(appSrc);
    h.T.authBackup.set("tok-6");
    h.C.writeNow(
      {
        sup: { router: { status: "idle" }, entries: makeEntries(101, 145), earlier: true, pending: [], pinned: [], workers: [], last_read_entry_id: "e145" },
        state: { ok: true, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e145" },
      },
      { origin: "http://127.0.0.1:7788", token: "tok-6", storage: h.storage }
    );
    const superDef = deferred();
    h.setFetch((url) => {
      if (url === "/api/super") return superDef.promise;
      if (url === "/api/state") return Promise.resolve(mkRes(200, { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }], last_read_entry_id: "e145" }));
      return Promise.resolve(mkRes(200, { ok: true, hubs: [], sessions: [], agents: [], peers: [], tasks: [] }));
    });
    const bootP = h.T.boot();
    h.advanceMs(240);
    h.scroller.dispatch("wheel", { deltaY: -400 });
    h.scroller.scrollTop = 480;
    h.scroller.dispatch("scroll");
    assert.equal(h.T.getReadState().userScrolledSinceCacheHydrate, true, label + " [6]: real user scroll-up sets userScrolledSinceCacheHydrate");

    superDef.resolve(mkRes(200, {
      router: { status: "idle" },
      entries: makeEntries(80, 165),
      earlier: true,
      pending: [], pinned: [], workers: [],
      last_read_entry_id: "e145",
    }));
    await bootP;
    await new Promise((r) => setTimeout(r, 45));

    assert.ok(h.scroller.scrollHeight - h.scroller.scrollTop - h.scroller.clientHeight > 1200, label + " [6]: scrolled-up user stays in history");
    assert.equal(h.readCalls.length, 0, label + " [6]: scrolled-up user does not mark unreads read");
  }
}

(async () => {
  {
    const t = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runForTarget(t);
  }
  console.log("OK: refresh unread anchor regression suite passed for web/app.js");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, script, root)
	if err != nil {
		t.Fatalf("refresh unread anchor regression test failed: %v\n%s", err, string(out))
	}
}
