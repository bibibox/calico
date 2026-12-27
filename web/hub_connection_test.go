package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestHubConnection: what the page makes of a Hub it can't reach, of a gateway that wants its own sign-in again, and of
// either coming back.
func TestHubConnection(t *testing.T) {
	t.Parallel()

	appJSPath := filepath.Join(t.TempDir(), "app.js")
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

function mkJSON(status, body, extraHeaders = {}) {
  const hdrs = new Map([["content-type", "application/json"]]);
  for (const [k, v] of Object.entries(extraHeaders)) hdrs.set(k.toLowerCase(), v);
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 200 ? "OK" : status === 401 ? "Unauthorized" : status === 403 ? "Forbidden" : "ERR",
    headers: { get: (k) => (hdrs.has(String(k).toLowerCase()) ? hdrs.get(String(k).toLowerCase()) : null) },
    text: async () => JSON.stringify(body),
    json: async () => body,
    clone() { return mkJSON(status, body, extraHeaders); },
  };
}

function mkHTML(status, html = "<html><body>Gateway Sign In</body></html>", extraHeaders = {}) {
  const hdrs = new Map([["content-type", "text/html; charset=utf-8"]]);
  for (const [k, v] of Object.entries(extraHeaders)) hdrs.set(k.toLowerCase(), v);
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 200 ? "OK" : status === 302 ? "Found" : "ERR",
    headers: { get: (k) => (hdrs.has(String(k).toLowerCase()) ? hdrs.get(String(k).toLowerCase()) : null) },
    text: async () => html,
    json: async () => { throw new SyntaxError("Unexpected token <"); },
    clone() { return mkHTML(status, html, extraHeaders); },
  };
}

function mkRedirect(status = 302, type = "basic") {
  return {
    ok: false,
    type,
    status,
    statusText: status === 302 ? "Found" : "",
    headers: { get: () => null },
    text: async () => "",
    json: async () => { throw new SyntaxError("empty"); },
    clone() { return mkRedirect(status, type); },
  };
}

function createHarness(opts = {}) {
  const origin = opts.origin || "https://hub.example.com";
  const hostname = opts.hostname || "hub.example.com";
  const lang = opts.lang || "zh-CN";
  const storage = new Map();
  const sessStorage = new Map();
  const elements = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const timers = new Map();
  const events = [];
  const reloadCalls = [];
  const thumbs = [];
  const fields = [];
  const fetches = [];
  const esInstances = [];
  let timerSeq = 1;
  let nowMs = 1796100000000;
  let docHidden = !!opts.hidden;
  let navOnLine = opts.onLine !== false;
  let fetchHandler = async () => mkJSON(200, { ok: true });

  function makeEl(id, tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const classes = new Set();
    const el = {
      id,
      tagName: tag,
      hidden: id === "#login" || id === "#app" || id === "#login-tip",
      value: "",
      textContent: "",
      innerHTML: "",
      disabled: false,
      checked: false,
      open: false,
      className: "",
      title: "",
      type: "",
      scrollTop: 0,
      scrollHeight: 400,
      clientHeight: 400,
      offsetParent: {},
      isConnected: true,
      parentNode: null,
      parentElement: null,
      dataset: {},
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      classList: {
        add: (...cs) => cs.forEach((c) => classes.add(c)),
        remove: (...cs) => cs.forEach((c) => classes.delete(c)),
        toggle: (c, f) => (f === undefined ? (classes.has(c) ? (classes.delete(c), false) : (classes.add(c), true)) : (f ? classes.add(c) : classes.delete(c), !!f)),
        contains: (c) => classes.has(c),
      },
      children: [],
      get firstElementChild() { return el.children[0] || null; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
      addEventListener(type, fn) { (listeners.get(type) || listeners.set(type, []).get(type)).push(fn); },
      removeEventListener(type, fn) {
        const arr = listeners.get(type);
        if (!arr) return;
        const idx = arr.indexOf(fn);
        if (idx >= 0) arr.splice(idx, 1);
      },
      querySelector(sel) {
        if (sel === ".toast-act") return el.children.find((c) => c.className === "toast-act") || null;
        if (sel === ".toast-msg") return el.children.find((c) => c.className === "toast-msg") || null;
        if (sel === ".toast-x") return el.children.find((c) => c.className === "toast-x") || null;
        if (sel.startsWith("#")) return getEl(sel);
        return getEl(id + ":" + sel);
      },
      querySelectorAll: () => [],
      append(...nodes) {
        for (const n of nodes) {
          if (!n) continue;
          n.parentNode = el;
          n.parentElement = el;
          el.children.push(n);
          if (n.id) elements.set("#" + n.id, n);
        }
      },
      appendChild(n) { el.append(n); return n; },
      removeChild(n) { el.children = el.children.filter((c) => c !== n); return n; },
      replaceChildren(...nodes) { el.children = []; el.append(...nodes); },
      after() {},
      remove() {
        if (!el.parentNode) return;
        el.parentNode.children = el.parentNode.children.filter((c) => c !== el);
        el.parentNode = null;
        el.parentElement = null;
        el.isConnected = false;
      },
      focus() {},
      blur() {},
      click() { el.dispatch("click", { preventDefault() {}, stopPropagation() {} }); },
      scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }),
      closest: () => null,
      contains: (o) => o === el || el.children.some((c) => c.contains && c.contains(o)),
      dispatch(type, ev = {}) {
        const res = [];
        for (const fn of [...(listeners.get(type) || [])]) res.push(fn(ev));
        return res;
      },
    };
    return el;
  }

  function getEl(sel) {
    if (!elements.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      elements.set(sel, el);
    }
    return elements.get(sel);
  }

  const toastsEl = getEl("#toasts");
  toastsEl.id = "toasts";

  class FakeDate extends Date {
    constructor(...args) {
      if (args.length === 0) super(nowMs);
      else super(...args);
    }
    static now() { return nowMs; }
  }

  class FakeEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this._listeners = new Map();
      esInstances.push(this);
    }
    addEventListener(type, fn) {
      (this._listeners.get(type) || this._listeners.set(type, []).get(type)).push(fn);
    }
    close() { this.readyState = 2; }
  }

  const doc = {
    get hidden() { return docHidden; },
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: (sel) => (sel === ".thumb[data-img] img" ? thumbs.map((t) => t.img) : sel === ".thumb[data-img]" ? thumbs.map((t) => t.btn) : sel.startsWith("textarea, input") ? fields : []),
    getElementById: (id) => (elements.has("#" + id) ? elements.get("#" + id) : null),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    addEventListener(type, fn) { (docListeners.get(type) || docListeners.set(type, []).get(type)).push(fn); },
    removeEventListener() {},
    hasFocus: () => !docHidden,
    dispatchDoc(type, ev = {}) { for (const fn of [...(docListeners.get(type) || [])]) fn(ev); },
  };
  doc.body.append(toastsEl);

  const FakeAbortSignal = { prototype: AbortSignal.prototype };

  const ctx = {
    console, Math, JSON, Set, Map, RegExp, Error, TypeError, SyntaxError, Promise,
    Date: FakeDate,
    URL, URLSearchParams, Object, Array, Number, String, Boolean, Blob, Uint8Array,
    TextEncoder, TextDecoder, atob, btoa, AbortController, AbortSignal: FakeAbortSignal, DOMException,
    encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms = 0) => {
      const id = timerSeq++;
      timers.set(id, { id, fn, ms: Number(ms) || 0, due: nowMs + (Number(ms) || 0) });
      return id;
    },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: {
      search: "",
      hash: "#/calico", origin, host: hostname, hostname, protocol: "https:",
      href: origin + "/#/calico", pathname: "/",
      reload() {
        events.push("reload");
        reloadCalls.push({ at: nowMs, draftStored: storage.get("calico.draft.main") || null });
      },
    },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: {
      platform: "Linux x86_64",
      userAgent: "Mozilla/5.0 (X11; Linux x86_64) Chrome/140 Safari/537.36",
      maxTouchPoints: 0,
      language: lang,
      languages: [lang],
      get onLine() { return navOnLine; },
    },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: {} },
    crypto: { randomUUID: () => "gw-auth-test-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: FakeEventSource,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => {
        storage.set(k, String(v));
        if (k === "calico.draft.main") events.push("draft-write:" + String(v));
      },
      removeItem: (k) => storage.delete(k),
      get length() { return storage.size; },
      key: (i) => [...storage.keys()][i] ?? null,
    },
    sessionStorage: {
      getItem: (k) => (sessStorage.has(k) ? sessStorage.get(k) : null),
      setItem: (k, v) => sessStorage.set(k, String(v)),
      removeItem: (k) => sessStorage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(type, fn) { (winListeners.get(type) || winListeners.set(type, []).get(type)).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
    fetch: (url, init) => { fetches.push({ url: String(url), init: init || {} }); return fetchHandler(String(url), init || {}); },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.URL.createObjectURL = () => "blob:mock";
  ctx.URL.revokeObjectURL = () => {};

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const origFlush = ctx.__calicoCache.flush;
  ctx.__calicoCache.flush = function(...args) {
    events.push("snap-flush");
    return origFlush.apply(this, args);
  };

  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    api, authFetch, boot, connect, toast, authBackup, silentRevalidateOnResume, setMainComposerDraft, passGatewayAuth,",
    "    extractImagePaths, loadThumb, retryLostThumbs, deliveryOf, openPrefs, launchEarly, qPicks, qSends, lostThumbs, failedGallery: failedFileGalleryImgs,",
    "    getLiveEv: () => liveEv,",
    "    draft: (key, text) => sessionDrafts.map.set(key, { text, start: 0, end: 0, files: [] }),",
    "    showDraft: (th) => showSuperDraft(th, computeReplyThreads([])), storeSuperDraft: (text) => storeSuperDraft(superDraftKey, text), setReplyTo: (re) => { replyTo = re; },",
    "    set: (v) => { if ('booted' in v) booted = v.booted; if ('synced' in v) liveSuperSynced = v.synced; if ('view' in v) view = v.view; if ('agents' in v) state = { ...state, agents: v.agents }; if ('router' in v) { sup = normSup({ router: v.router }); renderSide(); } },",
    "    offlineBoot: () => offlineBootPending,",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "boot marker present");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  async function flushMicrotasks(rounds = 8) {
    for (let i = 0; i < rounds; i++) await new Promise((r) => setImmediate(r));
  }

  return {
    ctx,
    T: ctx.__T,
    getEl,
    toastsEl,
    storage,
    sessStorage,
    events,
    reloadCalls,
    esInstances,
    fetches,
    fields,
    setNow(ms) { nowMs = ms; },
    advanceNow(ms) { nowMs += ms; },
    setHidden(v) { docHidden = !!v; },
    setOnLine(v) { navOnLine = !!v; },
    setFetch(fn) { fetchHandler = fn; },
    flushMicrotasks,
    // Runs what is due within ms, in order, as the clock gets there.
    async pass(ms) {
      for (const end = nowMs + ms; ;) {
        const next = [...timers.values()].filter((t) => t.due <= end).sort((a, b) => a.due - b.due)[0];
        if (!next) { nowMs = end; return; }
        nowMs = next.due;
        timers.delete(next.id);
        next.fn();
        await flushMicrotasks();
      }
    },
    thumb(path, cls = "") {
      const btn = makeEl("", "BUTTON"), img = makeEl("", "IMG");
      btn.className = "thumb " + cls;
      if (cls) btn.classList.add(cls);
      btn.dataset.img = path;
      btn.append(img);
      img.parentElement = btn;
      btn.querySelector = (sel) => (sel === "img" ? img : null);
      thumbs.push({ btn, img });
      return { btn, img };
    },
    defaultAppAPI(u) {
      if (u === "/api/session") return mkJSON(200, { ok: true });
      if (u === "/api/super") return mkJSON(200, { router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [] });
      if (u === "/api/state") return mkJSON(200, { ok: true, agents: [], shells: [], machines: [] });
      if (u === "/api/hubs") return mkJSON(200, { hubs: [] });
      if (u === "/api/external" || u === "/api/history") return mkJSON(200, { sessions: [] });
      return mkJSON(200, { ok: true });
    },
  };
}

const caught = (p) => p.then(() => null, (err) => err);
const shown = (h) => h.toastsEl.children.map((el) => el.dataset.msg);
const hubSays = (status, body) => mkJSON(status, body, { "X-Calico-Web": "b1" });
const GW = "访问网关登录态已过期，请刷新页面恢复连接", LOST = "暂时连不上 Hub，重连中…";
const running = (opts) => {
  const h = createHarness(opts);
  h.T.authBackup.set("tok");
  h.getEl("#app").hidden = false;
  h.getEl("#login").hidden = true;
  h.T.set({ booted: true, synced: true });
  return h;
};

(async () => {
  // ── A gateway's sign-in wall, however it answers: one notice that offers the reload, and nobody signed out.
  {
    const h = running();
    for (const [name, res] of Object.entries({
      "401 JSON": mkJSON(401, { error: "auth_required" }), "302": mkRedirect(302), "redirect not followed": mkRedirect(0, "opaqueredirect"),
      "a page in an answer's place": mkHTML(200), "403": mkJSON(403, { code: "login_required" }),
    })) {
      h.setFetch(async () => res);
      for (const err of [await caught(h.T.api("/api/super/say", { body: { text: "hi" } })), name.startsWith("a page") ? null : await caught(h.T.authFetch("/api/super/search?q=x"))]) {
        if (err === null) continue; // authFetch: a file may well be a page
        assert.ok(err.gatewayAuth, name);
        assert.equal(err.message, GW, name);
        assert.equal(h.T.deliveryOf(err), "rejected", name + ": a message never got past it");
        h.T.toast(err.message, "attn");
      }
    }
    assert.ok(h.fetches.every((f) => f.init.redirect === "manual"), "a redirect elsewhere would fail as the network does");
    assert.deepEqual(shown(h), [GW]);
    assert.equal(h.T.authBackup.get(), "tok");
    assert.equal(h.getEl("#login").hidden, true);
    h.toastsEl.children[0].querySelector(".toast-act").click();
    assert.equal(h.reloadCalls.length, 1);

    h.T.toast(GW, "attn");
    h.setFetch(async () => hubSays(403, { error: "no" }));
    assert.equal((await caught(h.T.api("/api/x"))).message, "no", "this Hub's own refusal keeps its words");
    assert.deepEqual(shown(h), [], "and shows the way is open again");

    h.setFetch(async (u) => mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": u === "/api/login" ? "revoked" : "required" }));
    const own = await caught(h.T.api("/api/x"));
    assert.ok(own.authRevoked && !own.gatewayAuth);
    assert.equal(h.getEl("#login").hidden, false, "this Hub's own 401 signs out as ever");
  }

  // ── The page in front of the user gets past it by itself: once a minute, and never over something unsent.
  {
    const h = running();
    const wall = async () => mkJSON(401, { error: "auth_required" });
    h.setFetch(wall);
    h.T.setMainComposerDraft("写到一半");
    h.getEl("#super-input").value = "写到一半";
    h.events.length = 0;
    await h.T.silentRevalidateOnResume("online");
    assert.equal(h.reloadCalls.length, 1);
    assert.equal(h.reloadCalls[0].draftStored, JSON.stringify("写到一半"), "the main chat's text is stored as it is typed");
    assert.ok(h.events.indexOf("snap-flush") >= 0 && h.events.indexOf("snap-flush") < h.events.indexOf("reload"));

    h.setFetch(async () => hubSays(200, { ok: true }));
    await h.T.api("/api/session");
    h.setFetch(wall);
    h.advanceNow(15000);
    h.T.connect();
    await h.T.getLiveEv().onerror();
    assert.equal(h.reloadCalls.length, 1, "no reload again and again");
    assert.deepEqual(shown(h), [GW]);
    h.advanceNow(45000);
    await h.T.getLiveEv().onerror();
    assert.equal(h.reloadCalls.length, 2);

    const blocked = (what) => { h.advanceNow(60000); assert.equal(h.T.passGatewayAuth(), false, what); };
    h.setHidden(true); blocked("hidden"); h.setHidden(false);
    h.setOnLine(false); blocked("offline"); h.setOnLine(true);
    h.T.set({ synced: false }); blocked("never had the Hub's state"); h.T.set({ synced: true });
    h.getEl("#input").form = h.getEl("#composer");
    h.T.draft("s1", "另一个会话的草稿"); blocked("a session's draft is only in the page"); h.T.draft("s1", "");
    h.getEl("#x-input").value = "写到一半"; blocked("the open session's draft"); h.getEl("#x-input").value = "";
    h.getEl("#super-input").form = { _files: [{ path: "/tmp/a" }] }; blocked("an attached file"); h.getEl("#super-input").form = null;
    h.getEl("#x-input").form = { _hasParkedDraft: () => true }; blocked("a message on its way"); h.getEl("#x-input").form = null;
    h.getEl("#super-input").value = "长".repeat(32769); blocked("more than is stored of it"); h.getEl("#super-input").value = "写到一半";
    const picked = (opt) => h.T.qPicks.set("p1|c1|b:", { 0: { opt, text: "用第二种" } });
    h.T.set({ agents: [{ pane_id: "p1", questions: [{ call: "c1", index: 0 }] }] });
    picked(-1); blocked("an answer to an agent's question");
    const done = (what) => { h.advanceNow(60000); assert.equal(h.T.passGatewayAuth(), true, what); };
    h.T.qSends.set("p1|c1|b:", { st: "sent" }); done("sent"); h.T.qSends.clear();
    picked(1); done("an option picked after all"); picked(-1);
    h.T.set({ agents: [{ pane_id: "p1", questions: [{ call: "c2", index: 0 }] }] }); done("answered elsewhere");
    h.T.set({ agents: [] }); done("its pane closed"); h.T.qPicks.clear();
    const field = (value, more = {}) => h.fields.splice(0, 9, { value, defaultValue: "旧", dataset: {}, getClientRects: () => [{}], ...more });
    field("改到一半"); blocked("a memory file being edited");
    h.getEl("#side-chat iframe").contentWindow = { get calicoSideDraft() { throw new Error("SecurityError"); } };
    field("旧"); h.advanceNow(60000);
    assert.equal(h.T.passGatewayAuth(), true, "as the page filled it, and a side chat's frame gone to the sign-in page");
    field("改了", { getClientRects: () => [] }); h.advanceNow(60000);
    assert.equal(h.T.passGatewayAuth(), true, "a field out of sight");
    field("补一句", { dataset: { inlineInput: "e1" } }); h.advanceNow(60000);
    assert.equal(h.T.passGatewayAuth(), true, "stored as it is typed");
    h.fields.length = 0; h.advanceNow(60000);
    assert.equal(h.T.passGatewayAuth(), true);
    // What is unsent in a topic holds the reload back, the topic shown or not.
    const box = h.getEl("#super-input"), form = box.form = h.getEl("#super-composer"), alpha = { rootId: "e1", topic: "Alpha" }, beta = { rootId: "e9", topic: "Beta" };
    const write = (text) => { box.value = text; h.T.storeSuperDraft(text); };
    h.T.showDraft(alpha); h.advanceNow(60000);
    write("话题里的半句"); blocked("a topic's draft");
    h.T.showDraft(null); blocked("a topic's draft, the main chat shown");
    h.T.showDraft(beta); blocked("a topic's draft, another topic shown");
    h.T.showDraft(alpha); write(""); form._files = [{ path: "/tmp/a" }]; blocked("a file attached in a topic");
    h.T.showDraft(beta); assert.equal(form._files.length, 0); blocked("a file attached in a topic not shown");
    h.T.showDraft(alpha); form._files = []; h.T.setReplyTo({ entry: "e1" }); blocked("a message picked to reply to in a topic");
    h.T.showDraft(beta); blocked("one picked in a topic not shown");
    h.T.showDraft(alpha); h.T.setReplyTo(null); done("nothing left unsent in any topic");
    assert.equal(form._hasParkedDraft(), true, "the main chat's text waits meanwhile, in storage as well");
    h.T.showDraft(null); box.form = null; h.advanceNow(60000);

    const { sessionStorage } = h.ctx;
    h.ctx.sessionStorage = undefined; blocked("can't tell when it last did"); h.ctx.sessionStorage = sessionStorage;
  }

  // ── Starting behind it: no reload by itself, but its card offers one, and the cached page says so.
  {
    const h = createHarness();
    h.T.authBackup.set("tok");
    h.setFetch(async (u) => (u === "/api/session" ? mkHTML(200) : h.defaultAppAPI(u)));
    await h.T.boot();
    assert.ok(h.T.offlineBoot());
    assert.equal(h.getEl("#boot-offline-desc").textContent, GW);
    assert.equal(h.getEl("#boot-offline-retry").textContent, "立即刷新");
    assert.equal(h.reloadCalls.length, 0);
  }

  // ── The main assistant out of reach: the sidebar says why, one held at its CLI's sign-in page too.
  {
    const h = running();
    const says = (router) => { h.T.set({ router }); return h.getEl("#nav-calico-sub").textContent; };
    assert.equal(says({ status: "idle", alive: true, error: { code: "network" } }), "网络异常");
    assert.equal(says({ status: "blocked", alive: true, error: { code: "auth", held: true } }), "底层引擎待登录");
    assert.notEqual(says({ status: "blocked", alive: true, error: { code: "network" } }), "网络异常", "it waits for the user first");
  }

  // ── A Hub out of reach: one calm notice whatever failed and however often, gone once it answers.
  {
    const h = running();
    h.T.connect();
    h.T.getLiveEv().onopen();
    h.T.getLiveEv().readyState = 0;
    const proxied = { error: "暂时连不上 Hub（http://192.0.2.10:7788），正在等待恢复…", code: "hub_unreachable" };
    const old = "连不上 hub（http://192.0.2.10:7788）：dial tcp 192.0.2.10:7788: connect: connection refused";
    for (const [name, answer, delivery] of [
      ["no answer", () => { throw new TypeError("Failed to fetch"); }],
      ["the app proxy, dropped under way", () => mkJSON(502, proxied), "unknown"],
      ["the app proxy, refused", () => mkJSON(502, { ...proxied, delivery: "rejected" }), "rejected"],
      ["an older app proxy", () => mkJSON(502, { error: old }), "unknown"],
      ["a gateway's page", () => mkHTML(502, "<html>502 Bad Gateway</html>"), "unknown"],
      ["a gateway's JSON", () => mkJSON(503, { error: "Service Unavailable" }), "unknown"],
    ]) {
      h.setFetch(async () => answer());
      for (const err of [await caught(h.T.api("/api/super")), await caught(h.T.authFetch("/api/file?path=/a"))]) {
        assert.ok(err.hubLost, name);
        assert.equal(err.message, LOST, name);
        if (delivery) assert.equal(h.T.deliveryOf(err), delivery, name);
        h.T.toast(err.message, "attn");
      }
    }
    h.T.toast("已保存");
    assert.deepEqual(shown(h), [LOST, "已保存"]);
    // A part of the page loaded on first use, and a session started, say the same.
    h.T.set({ view: "prefs" });
    h.T.openPrefs();
    h.ctx.document.body.children.at(-1).dispatch("error");
    await h.flushMicrotasks();
    assert.deepEqual(shown(h), [LOST, "已保存"]);
    h.setFetch(async () => mkJSON(502, { ...proxied, delivery: "rejected" }));
    const early = await caught(h.T.launchEarly({ prompt: "hi" }, "/api/session/launch", { op: "1.a" }));
    assert.deepEqual([early.message, h.T.deliveryOf(early)], [LOST, "rejected"]);
    h.setFetch(async () => mkRedirect(0, "opaqueredirect"));
    assert.ok((await caught(h.T.launchEarly({ prompt: "hi" }, "/api/session/launch", { op: "1.a" }))).gatewayAuth);
    h.setFetch(async () => ({ ...hubSays(200, {}), text: async () => { throw new TypeError("network error"); } }));
    const cut = await caught(h.T.api("/api/x", { body: {} }));
    assert.equal(cut.message, LOST);
    assert.equal(h.T.deliveryOf(cut), "unknown", "cut off halfway: it had run");
    assert.deepEqual(shown(h), [LOST, "已保存"]);
    h.setFetch(async () => hubSays(502, { error: "更新失败：checksum mismatch" }));
    assert.equal((await caught(h.T.api("/api/update", { body: {} }))).message, "更新失败：checksum mismatch", "the Hub's own 502 keeps its words");
    assert.deepEqual(shown(h), ["已保存"]);
    h.T.toast(LOST, "attn");
    h.T.connect();
    h.T.getLiveEv().onopen();
    assert.deepEqual(shown(h), ["已保存"]);
  }

  // ── A linked Hub away is not this one: its notice stays while this one answers.
  {
    const h = running();
    h.setFetch(async (u) => { if (u.startsWith("https://b")) throw new TypeError("Failed to fetch"); return hubSays(200, {}); });
    const err = await caught(h.T.api("/api/external", { hub: { key: "b", url: "https://b.example.com", token: "t" } }));
    assert.ok(!err.hubLost);
    h.T.toast(err.message, "attn");
    await h.T.api("/api/x");
    assert.equal(shown(h).length, 1);
    assert.equal(h.fetches[0].init.redirect, undefined);
  }

  // ── The same words again replace themselves; others, another kind or a key of their own stay.
  {
    const h = running();
    h.T.toast("失败", "attn"); h.T.toast("失败", "attn"); h.T.toast("失败"); h.T.toast("失败", "attn", { key: "k" });
    assert.equal(h.toastsEl.children.length, 3);
    // Two messages nobody can vouch for: each keeps its own way back.
    const kept = [], lost = [];
    for (const m of ["甲", "乙"]) h.T.toast("没法确定是否已经送到", "attn", { action: { label: "放回草稿", run: () => kept.push(m), unused: () => lost.push(m) } });
    h.T.toast("没法确定是否已经送到", "attn");
    for (const el of h.toastsEl.children.filter((x) => x.querySelector(".toast-act"))) el.querySelector(".toast-act").click();
    assert.deepEqual([kept, lost], [["甲", "乙"], []]);
  }

  // ── A link to a picture elsewhere is no file here.
  {
    const { extractImagePaths } = createHarness().T;
    const paths = (t) => [...extractImagePaths(t)];
    assert.deepEqual(paths("见 https://x.example.com/a/b.png 和 [图](https://x.example.com/c/d.jpg) //cdn.example.com/e/f.png"), []);
    assert.deepEqual(paths("存到了 /tmp/shots/a.png，对照 https://x.example.com/a/b.png"), ["/tmp/shots/a.png"]);
  }

  // ── Pictures the Hub was away for come back by themselves; one that isn't there is not asked for again.
  {
    const h = running();
    let up = false;
    const file = () => ({ ...hubSays(200, {}), headers: { get: (k) => ({ "X-File-Kind": "image", "X-Calico-Web": "b1" })[k] || null }, blob: async () => new Blob(["x"]) });
    h.setFetch(async (u) => { if (!up) throw new TypeError("Failed to fetch"); return u.includes("gone") ? hubSays(404, {}) : file(); });
    const asks = (p) => h.fetches.filter((f) => f.url.includes(encodeURIComponent(p))).length;
    const a = h.thumb("/tmp/a.png"), g = h.thumb("/tmp/g.png", "file-gal-tile");
    await h.T.loadThumb(a.img);
    await h.T.loadThumb(g.img);
    assert.equal(a.btn.classList.contains("broken"), false, "still trying");
    await h.pass(10000);
    assert.equal(asks("/tmp/a.png"), 3);
    assert.equal(h.T.failedGallery.size, 0, "a gallery keeps its tile");
    assert.ok(a.btn.classList.contains("broken") && g.btn.classList.contains("broken"));
    up = true;
    h.T.connect();
    h.T.getLiveEv().onopen();
    await h.flushMicrotasks();
    for (const t of [a, g]) {
      assert.equal(t.btn.classList.contains("broken"), false);
      assert.equal(t.img.src, "blob:mock");
    }
    assert.equal(h.T.lostThumbs.size, 0);
    const w = h.thumb("/tmp/w.png");
    h.setFetch(async () => mkRedirect(0, "opaqueredirect"));
    await h.T.loadThumb(w.img);
    assert.ok(h.T.lostThumbs.has("/tmp/w.png"), "behind a sign-in wall is not gone either");
    h.setFetch(async (u) => (u.includes("gone") ? hubSays(404, {}) : file()));
    h.T.retryLostThumbs();
    await h.flushMicrotasks();
    assert.equal(w.img.src, "blob:mock");

    const gone = h.thumb("/tmp/gone.png");
    await h.T.loadThumb(gone.img);
    assert.ok(gone.btn.classList.contains("broken"));
    const before = asks("/tmp/gone.png");
    h.T.retryLostThumbs();
    await h.pass(10000);
    assert.equal(asks("/tmp/gone.png"), before);
  }

  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	if out, err := runNodeScript(t, ".", script, appJSPath); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
