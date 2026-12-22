package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWindowFocusResumePerf locks the window-switch / focus P0 optimizations
// in web/app.js:
//  1. visibilitychange & focus / resumeStream probe main SSE health first and
//     reuse an OPEN stream with activity within 35s (only rebuilding on closed/
//     stale >35s streams, hidden >=60s, or forced watchdog/online/pageshow);
//  2. loadHistory() shares an in-flight request like loadExternal(), and
//     visibilitychange gates immediate external/history refreshes against the
//     last successful fetch timestamp (3s / 9s);
//  3. focus/visibilitychange /api/super/seen calls are throttled (20s window);
//  4. consecutive Calico replies within 10m (including cross-topic/quoted) hide
//     duplicate avatars with .say.cont while restoring avatars across day/time/
//     human boundaries.
func TestWindowFocusResumePerf(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const attrs = new Map(), styles = new Map();
  let _html = "";
  const cl = makeClassList();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    value: "", textContent: "", title: "", href: "",
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get className() { return cl.toString(); },
    set className(v) {
      for (const c of cl.toString().split(/\s+/).filter(Boolean)) cl.remove(c);
      for (const c of String(v || "").split(/\s+/).filter(Boolean)) cl.add(c);
    },
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: cl, children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 320, offsetHeight: 42, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener() {}, removeEventListener() {},
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains(n) { return n === el; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); } },
    appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

function makeHarness(bundlePath) {
  const src = bundle.readWebAsset(bundlePath);
  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [f, inp] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const fm = getEl(f);
    fm._qs["textarea"] = getEl(inp);
    fm._qs[".send"] = makeEl(f + " .send");
    fm._qs[".files"] = makeEl(f + " .files");
    fm._qs[".attach"] = makeEl(f + " .attach");
    fm._qs['input[type="file"]'] = makeEl(f + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#login").hidden = true;

  let fakeNow = Date.parse("2026-12-05T12:00:00Z");
  const RealDate = Date;
  class FakeDate extends RealDate {
    constructor(...args) { super(...(args.length ? args : [fakeNow])); }
    static now() { return fakeNow; }
  }

  let docHidden = false;
  const docListeners = new Map();
  const winListeners = new Map();
  const esInstances = [];
  class FakeEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = FakeEventSource.OPEN;
      this.closed = false;
      this._listeners = new Map();
      esInstances.push(this);
    }
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    }
    emit(type, ev = {}) {
      for (const fn of [...(this._listeners.get(type) || [])]) fn(ev);
    }
    close() {
      this.closed = true;
      this.readyState = FakeEventSource.CLOSED;
    }
  }

  const fetches = [];
  let fetchOverride = null;
  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    get hidden() { return docHidden; },
    hasFocus: () => !docHidden,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
  };

  const ctx = {
    console, Math, Date: FakeDate, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "focus-perf-uuid" },
    performance: { now: () => fakeNow },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: FakeEventSource,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatchEvent() {},
    fetch: async (url, init) => {
      const u = String(url);
      fetches.push({ url: u, at: fakeNow });
      if (fetchOverride) return fetchOverride(u, init);
      if (u.startsWith("/api/external")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ sessions: [] }) };
      if (u.startsWith("/api/history")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ sessions: [] }) };
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, entries: [], workers: [], agents: [], shells: [], machines: [] }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    connect, resumeStream, isMainSSEHealthy, loadExternal, loadHistory, renderSuper,",
    "    setBooted: (v) => { booted = !!v; cachePreAuth = false; liveSuperSynced = true; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setState: (s) => { state = s; },",
    "    setView: (v) => { view = v; },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(src.replace(marker, hook), ctx, { filename: bundlePath });

  const dispatchDoc = (type) => { for (const fn of [...(docListeners.get(type) || [])]) fn({ type }); };
  const dispatchWin = (type, ev = {}) => { for (const fn of [...(winListeners.get(type) || [])]) fn({ type, ...ev }); };

  return {
    T: ctx.__T,
    getEl,
    esInstances,
    fetches,
    setFetchOverride: (fn) => { fetchOverride = fn; },
    advance: (ms) => { fakeNow += ms; },
    setHidden: (v) => { docHidden = !!v; dispatchDoc("visibilitychange"); },
    dispatchFocus: () => dispatchWin("focus"),
    dispatchOnline: () => dispatchWin("online"),
    dispatchPageshow: (persisted) => dispatchWin("pageshow", { persisted }),
  };
}

(async () => {
  {
    const bundlePath = "web/app.js";
    const H = makeHarness(bundlePath);
    H.T.setBooted(true);
    H.T.connect();
    assert.equal(H.esInstances.length, 1, bundlePath + ": initial SSE opened");
    const es0 = H.esInstances[0];

    // 1) Healthy OPEN SSE with recent ping (<35s): hiding 12s (<60s) and returning reuses SSE without rebuild
    H.setHidden(true);
    H.advance(12000);
    es0.emit("ping");
    H.setHidden(false);
    assert.equal(H.esInstances.length, 1, bundlePath + ": healthy OPEN SSE reused on 12s visibilitychange");
    assert.equal(es0.closed, false, bundlePath + ": healthy SSE not closed");

    // 2) Focus and direct resumeStream("focus") while healthy also reuse SSE without rebuild
    H.advance(5000);
    H.dispatchFocus();
    H.T.resumeStream("focus");
    assert.equal(H.esInstances.length, 1, bundlePath + ": healthy SSE reused on focus & resumeStream(focus)");

    // 3) True zombie (no SSE event/ping for >35s): focus rebuilds SSE
    H.advance(36000);
    H.dispatchFocus();
    assert.equal(H.esInstances.length, 2, bundlePath + ": >35s quiet SSE rebuilt on focus");
    assert.equal(es0.closed, true, bundlePath + ": stale SSE closed on rebuild");

    // 4) Hidden >= 60s: visibilitychange rebuilds SSE even if ping happened recently
    const es1 = H.esInstances[1];
    H.setHidden(true);
    H.advance(61000);
    es1.emit("ping");
    H.setHidden(false);
    assert.equal(H.esInstances.length, 3, bundlePath + ": >=60s hidden visibilitychange rebuilds SSE");
    assert.equal(es1.closed, true, bundlePath + ": previous SSE closed after >=60s hide");

    // 5) Watchdog & online force rebuild even if stream appears open
    H.T.resumeStream("watchdog");
    assert.equal(H.esInstances.length, 4, bundlePath + ": watchdog forces rebuild");
    H.dispatchOnline();
    assert.equal(H.esInstances.length, 5, bundlePath + ": online forces rebuild");

    // Let background fetches triggered by step 4 settle before overriding fetch for step 6.
    await new Promise((r) => setImmediate(r));
    await new Promise((r) => setImmediate(r));
    H.advance(10000);

    // 6) loadHistory in-flight dedup + min-interval gating on visibilitychange (3s ext / 9s hist)
    let extCalls = 0, histCalls = 0;
    let resolveHist;
    H.setFetchOverride((u) => {
      if (u.startsWith("/api/history")) {
        histCalls++;
        return new Promise((r) => { resolveHist = () => r({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({ sessions: [] }) }); });
      }
      if (u.startsWith("/api/external")) {
        extCalls++;
        return Promise.resolve({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({ sessions: [] }) });
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true }) });
    });
    const hp1 = H.T.loadHistory();
    const hp2 = H.T.loadHistory();
    assert.equal(histCalls, 1, bundlePath + ": concurrent loadHistory shares one in-flight request");
    resolveHist();
    await Promise.all([hp1, hp2]);
    await H.T.loadExternal();
    assert.equal(extCalls, 1, bundlePath + ": baseline loadExternal ran once");

    // Immediately hide/show where last successful fetch was <3s / <9s ago -> gated!
    H.setHidden(true);
    H.advance(2000);
    H.setHidden(false); // hiddenMs=2s (<3s), neither runs
    assert.equal(extCalls, 1);
    assert.equal(histCalls, 1);

    // Explicitly test minIntervalMs gating (simulating poll just succeeded 1s before a 10s hide return)
    await H.T.loadExternal({ minIntervalMs: 3000 });
    await H.T.loadHistory({ minIntervalMs: 9000 });
    assert.equal(extCalls, 1, bundlePath + ": external minIntervalMs=3000 gates recent fetch");
    assert.equal(histCalls, 1, bundlePath + ": history minIntervalMs=9000 gates recent fetch");

    H.advance(4000);
    await H.T.loadExternal({ minIntervalMs: 3000 });
    await H.T.loadHistory({ minIntervalMs: 9000 });
    assert.equal(extCalls, 2, bundlePath + ": external allowed after >=3s");
    assert.equal(histCalls, 1, bundlePath + ": history still gated at 6s (<9s)");

    H.advance(5000);
    const hp3 = H.T.loadHistory({ minIntervalMs: 9000 });
    assert.equal(histCalls, 2, bundlePath + ": history allowed after >=9s");
    resolveHist();
    await hp3;
    H.setFetchOverride(null);

    // 7) /api/super/seen throttled across rapid visibilitychange + focus bursts (20s window)
    const countSeen = () => H.fetches.filter((f) => f.url === "/api/super/seen").length;
    H.advance(25000);
    const beforeSeen = countSeen();
    H.dispatchFocus();
    H.dispatchFocus();
    H.setHidden(false);
    H.advance(5000);
    H.dispatchFocus();
    assert.equal(countSeen() - beforeSeen, 1, bundlePath + ": rapid focus/visibility bursts throttle /api/super/seen to 1 call within 20s");
    H.advance(16000); // 21s elapsed since last seen
    H.dispatchFocus();
    assert.equal(countSeen() - beforeSeen, 2, bundlePath + ": /api/super/seen fires again after >=20s");

    // 8) Consecutive Calico avatar grouping across cross-topic & quoted replies + splits on day/time/human
    const t0 = Date.parse("2026-12-05T10:00:00Z");
    const iso = (min) => new Date(t0 + min * 60000).toISOString();
    const entries = [
      { id: "u1", role: "user", text: "Topic A", at: iso(0) },
      { id: "u2", role: "user", text: "Topic B", at: iso(1) },
      { id: "c1", role: "calico", text: "Reply to A", at: iso(2), re: { entry: "u1", who: "你", text: "Topic A" } },
      { id: "c2", role: "calico", text: "Reply to B right after", at: iso(3), re: { entry: "u2", who: "你", text: "Topic B" } },
      { id: "c3", role: "calico", text: "Follow-up after 15m gap", at: iso(18) },
      { id: "c4", role: "calico", text: "Next day reply", at: "2026-12-06T09:00:00Z" },
    ];
    H.T.setView("calico");
    H.T.setState({ ok: true, agents: [], shells: [], machines: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [] });
    H.T.renderSuper({ force: true });
    const html = H.getEl("#super-thread").innerHTML;
    assert.ok(/<div class="say has-quote"[^>]*><span class="avatar"><img[^>]+><\/span><div class="msg assistant" data-id="c1"/.test(html), bundlePath + ": first Calico reply c1 shows avatar");
    assert.ok(/<div class="say cont has-quote"[^>]*><span class="avatar"><\/span><div class="msg assistant" data-id="c2"/.test(html), bundlePath + ": consecutive cross-topic quoted c2 hides duplicate avatar with .say.cont");
    assert.ok(/<div class="say"[^>]*><span class="avatar"><img[^>]+><\/span><div class="msg assistant" data-id="c3"/.test(html), bundlePath + ": c3 after >10m gap restores Calico avatar");
    assert.ok(/<div class="say"[^>]*><span class="avatar"><img[^>]+><\/span><div class="msg assistant" data-id="c4"/.test(html), bundlePath + ": c4 after day separator restores Calico avatar");
  }
  console.log("window focus resume perf + consecutive Calico avatar grouping ok");
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("window focus resume perf test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
