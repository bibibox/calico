package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestIOSVPNAuthSelfHealAndStrictRevocation verifies Plan A auth resilience
// across iOS PWA VPN toggles and reverse-proxy/gateway blips:
//  1. Strict X-Calico-Auth classification: headerless JSON 401/403 never wipes
//     authBackup or kicks a signed-in session to #login.
//  2. Gateway HTML/302 non-JSON responses (200 text/html, 302, opaqueredirect)
//     are treated as transient network/gateway outages in api(), restoreSessionState(),
//     and boot().
//  3. Cold-start /api/session probe enforces a bounded timeout so launching with
//     VPN disconnected exits hanging state into #boot-offline and recovers later.
//  4. Login screen self-heal probes /api/session with HttpOnly cookies even when
//     authBackup is empty (non-loopback origin).
//  5. Transient probe failures perform 3 foreground backoff retries ([800, 1600, 3200]ms),
//     stopping after 3 retries or immediately on genuine Calico X-Calico-Auth 401.
//  6. Typing into #login-token immediately cancels pending and in-flight retries.
//  7. Switching to background (visibilitychange hidden) immediately pauses retries;
//     returning to foreground resumes probing.
//  8. Throttled window focus events trigger login self-heal (and offline boot retry),
//     covering iOS Control Center VPN toggles returning to the PWA.
//  9. Login form submission displays clear network/VPN guidance on network, timeout,
//     gateway HTML, or headerless 401 errors instead of misleading "invalid token".
func TestIOSVPNAuthSelfHealAndStrictRevocation(t *testing.T) {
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
  const storage = new Map();
  const elements = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const timers = new Map();
  let timerSeq = 1;
  let nowMs = 1796000000000;
  let docHidden = !!opts.hidden;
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
      scrollTop: 0,
      scrollHeight: 400,
      clientHeight: 400,
      offsetParent: {},
      isConnected: true,
      dataset: {},
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      classList: {
        add: (...cs) => cs.forEach((c) => classes.add(c)),
        remove: (...cs) => cs.forEach((c) => classes.delete(c)),
        toggle: (c, f) => (f === undefined ? (classes.has(c) ? (classes.delete(c), false) : (classes.add(c), true)) : (f ? classes.add(c) : classes.delete(c), !!f)),
        contains: (c) => classes.has(c),
      },
      children: [],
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
        if (sel === "button[type='submit']") return getEl("#login-submit");
        if (sel.startsWith("#")) return getEl(sel);
        return getEl(id + ":" + sel);
      },
      querySelectorAll: () => [],
      append(...nodes) {
        for (const n of nodes) {
          el.children.push(n);
          if (n && n.id) elements.set("#" + n.id, n);
        }
      },
      appendChild(n) { el.append(n); return n; },
      after() {},
      remove() {},
      focus() {},
      blur() {},
      click() {},
      scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }),
      closest: () => null,
      contains: () => false,
      dispatch(type, ev = {}) {
        const res = [];
        for (const fn of [...(listeners.get(type) || [])]) res.push(fn(ev));
        return res;
      },
    };
    return el;
  }

  function getEl(sel) {
    if (sel === "#login-form button[type='submit']") return getEl("#login-submit");
    if (!elements.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      elements.set(sel, el);
    }
    return elements.get(sel);
  }

  class FakeDate extends Date {
    constructor(...args) {
      if (args.length === 0) super(nowMs);
      else super(...args);
    }
    static now() { return nowMs; }
  }

  const doc = {
    get hidden() { return docHidden; },
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    getElementById: (id) => (elements.has("#" + id) ? elements.get("#" + id) : null),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    addEventListener(type, fn) { (docListeners.get(type) || docListeners.set(type, []).get(type)).push(fn); },
    removeEventListener() {},
    hasFocus: () => !docHidden,
    dispatchDoc(type, ev = {}) { for (const fn of [...(docListeners.get(type) || [])]) fn(ev); },
  };

  // Provide AbortController without AbortSignal.timeout so timeoutSignal() runs
  // on our deterministic fake timer clock.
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
    location: { hash: "#/calico", origin, host: hostname, hostname, protocol: "https:", href: origin + "/#/calico", pathname: "/", search: "", reload() {} },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "iPhone", userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
    isSecureContext: true, innerWidth: 390, innerHeight: 844,
    visualViewport: { height: 844, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: {} },
    crypto: { randomUUID: () => "vpn-selfheal-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
      get length() { return storage.size; },
      key: (i) => [...storage.keys()][i] ?? null,
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(type, fn) { (winListeners.get(type) || winListeners.set(type, []).get(type)).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
    fetch: (url, init) => fetchHandler(String(url), init || {}),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.URL.createObjectURL = () => "blob:mock";
  ctx.URL.revokeObjectURL = () => {};

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    api, authFetch, boot, login, pair, showLogin, restoreSessionState,",
    "    isLocalAuth401, isCalicoLoginRevoked401, isLocalAuth403, authBackup,",
    "    trySelfHealFromLogin, cancelLoginSelfHeal,",
    "    getState: () => ({ booted, offlineBootPending, bootRetryTimer, sessionRecoverTimer, loginSelfHealTimer, loginSelfHealAttempt, loginSelfHealInFlight, loginPairFailed }),",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "boot marker present");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  async function flushMicrotasks(rounds = 6) {
    for (let i = 0; i < rounds; i++) await new Promise((r) => setImmediate(r));
  }

  async function advanceMs(ms) {
    const target = nowMs + ms;
    while (true) {
      await flushMicrotasks();
      let next = null;
      for (const t of timers.values()) {
        if (t.due <= target && (!next || t.due < next.due || (t.due === next.due && t.id < next.id))) {
          next = t;
        }
      }
      if (!next) break;
      timers.delete(next.id);
      nowMs = Math.max(nowMs, next.due);
      await next.fn();
    }
    nowMs = target;
    await flushMicrotasks();
  }

  return {
    T: ctx.__T,
    C: ctx.__calicoCache,
    getEl,
    storage: ctx.localStorage,
    timers,
    setHidden(v) { docHidden = !!v; },
    dispatchDoc: (type, ev) => doc.dispatchDoc(type, ev),
    dispatchWin: (type, ev = {}) => { for (const fn of [...(winListeners.get(type) || [])]) fn({ type, ...ev }); },
    setFetch(fn) { fetchHandler = fn; },
    advanceMs,
    flushMicrotasks,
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

(async () => {
  // ── 1. Strict X-Calico-Auth: headerless JSON 401/403 must NOT clear authBackup or kick to #login ──
  {
    const h = createHarness();
    const noHdr401Unauth = mkJSON(401, { error: "unauthorized" });
    const noHdr401Inv = mkJSON(401, { error: "invalid token" });
    const noHdr403Owner = mkJSON(403, { code: "owner_required", error: "forbidden" });
    assert.equal(h.T.isLocalAuth401(noHdr401Unauth, { error: "unauthorized" }), false, "JSON 401 without X-Calico-Auth must be false");
    assert.equal(h.T.isCalicoLoginRevoked401(noHdr401Inv, { error: "invalid token" }), false, "login JSON 401 without X-Calico-Auth must be false");
    assert.equal(h.T.isCalicoLoginRevoked401(noHdr401Unauth, { error: "unauthorized" }), false, "login JSON unauthorized without X-Calico-Auth must be false");
    assert.equal(h.T.isLocalAuth403(noHdr403Owner, { code: "owner_required" }), false, "JSON 403 without X-Calico-Auth must be false");
    assert.equal(h.T.isLocalAuth401(mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" })), true);
    assert.equal(h.T.isCalicoLoginRevoked401(mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" })), true);
    assert.equal(h.T.isLocalAuth403(mkJSON(403, { code: "owner_required" }, { "X-Calico-Auth": "owner_required" })), true);

    // Signed-in state hitting headerless JSON 401 on /api/session and /api/login keeps authBackup & #app!
    h.T.authBackup.set("keep-my-token");
    h.getEl("#app").hidden = false;
    h.getEl("#login").hidden = true;
    h.setFetch(async (u) => {
      if (u === "/api/session") return mkJSON(401, { error: "unauthorized" });
      if (u === "/api/login") return mkJSON(401, { error: "invalid token" });
      return h.defaultAppAPI(u);
    });
    await assert.rejects(() => h.T.api("/api/session"));
    assert.equal(h.T.authBackup.get(), "keep-my-token", "headerless JSON 401 on /api/session preserves authBackup");
    assert.equal(h.getEl("#login").hidden, true, "headerless JSON 401 on /api/session keeps #login hidden");
    assert.equal(await h.T.restoreSessionState(), "transient", "headerless JSON 401 on /api/login is transient");
    assert.equal(h.T.authBackup.get(), "keep-my-token", "headerless JSON 401 on /api/login preserves authBackup");

    // Headerless JSON 403 on /api/session during boot must NOT kick to #login or wipe authBackup.
    h.setFetch(async (u) => (u === "/api/session" ? mkJSON(403, { code: "owner_required", error: "forbidden" }) : h.defaultAppAPI(u)));
    await assert.rejects(() => h.T.api("/api/session"));
    assert.equal(h.T.authBackup.get(), "keep-my-token", "headerless JSON 403 preserves authBackup");
    assert.equal(h.getEl("#login").hidden, true, "headerless JSON 403 keeps #login hidden");
  }

  // ── 2. Gateway HTML (200 text/html) & 302 redirects treated as transient, never ok or revoked ──
  {
    const h = createHarness();
    h.T.authBackup.set("tok-gateway");
    h.setFetch(async (u) => {
      if (u === "/api/session") return mkHTML(200, "<!doctype html><html><body>VPN Portal Login</body></html>");
      if (u === "/api/login") return mkHTML(200, "<html><body>VPN Portal Login</body></html>");
      return h.defaultAppAPI(u);
    });
    await assert.rejects(() => h.T.api("/api/session"), (err) => err && err.transient === true && err.gateway === true);
    assert.equal(h.T.authBackup.get(), "tok-gateway", "200 HTML gateway page preserves authBackup");
    assert.equal(h.getEl("#login").hidden, true, "200 HTML gateway page must NOT show #login");
    assert.equal(await h.T.restoreSessionState(), "transient", "200 HTML on /api/login must return transient (NOT ok!)");
    assert.equal(h.T.authBackup.get(), "tok-gateway", "200 HTML on /api/login preserves authBackup");

    // Cold-start boot() hitting 200 HTML gateway redirect enters offlineBootPending (#boot-offline), NOT #login or fake #app.
    await h.T.boot();
    assert.equal(h.T.getState().offlineBootPending, true, "200 HTML during boot sets offlineBootPending");
    assert.equal(h.getEl("#login").hidden, true, "200 HTML during boot keeps #login hidden");
    assert.equal(h.getEl("#app").hidden, true, "200 HTML during boot must NOT mount fake empty #app");
    assert.equal(h.getEl("#boot-offline").hidden, false, "200 HTML during boot shows #boot-offline overlay");

    // 302 redirect & opaqueredirect also treated as transient.
    h.setFetch(async (u) => (u === "/api/session" ? mkRedirect(302) : mkRedirect(0, "opaqueredirect")));
    await assert.rejects(() => h.T.api("/api/session"), (err) => err && err.transient === true && err.gateway === true);
    assert.equal(await h.T.restoreSessionState(), "transient", "opaqueredirect on /api/login returns transient");
    assert.equal(h.T.authBackup.get(), "tok-gateway", "302/opaqueredirect preserves authBackup");
  }

  // ── 3. Cold-start /api/session timeout avoids infinite hang when VPN is off ──
  {
    const h = createHarness();
    h.T.authBackup.set("tok-cold-timeout");
    let sawSignal = false;
    let vpnReady = false;
    h.setFetch((u, init) => {
      if (u === "/api/session" && !vpnReady) {
        return new Promise((_resolve, reject) => {
          assert.ok(init.signal, "cold-start /api/session must pass an AbortSignal timeout");
          sawSignal = true;
          init.signal.addEventListener("abort", () => reject(init.signal.reason || new DOMException("Timed out", "TimeoutError")), { once: true });
        });
      }
      return Promise.resolve(h.defaultAppAPI(u));
    });
    const bootP = h.T.boot();
    await h.flushMicrotasks();
    assert.equal(sawSignal, true, "cold-start /api/session armed timeout signal");
    assert.equal(h.T.getState().offlineBootPending, false, "still waiting before 8s timeout");

    // Advance 8s -> timeout aborts hanging fetch and surfaces #boot-offline with retry!
    await h.advanceMs(8000);
    await bootP;
    assert.equal(h.T.getState().offlineBootPending, true, "cold-start timeout marks offlineBootPending");
    assert.equal(h.getEl("#login").hidden, true, "cold-start timeout must NOT kick to #login");
    assert.equal(h.getEl("#boot-offline").hidden, false, "cold-start timeout renders #boot-offline recovery card");
    assert.equal(h.T.authBackup.get(), "tok-cold-timeout", "cold-start timeout preserves authBackup");
    assert.ok(h.T.getState().bootRetryTimer > 0, "cold-start timeout schedules retry");

    // VPN comes online -> scheduled retry mounts #app seamlessly.
    vpnReady = true;
    await h.advanceMs(2500);
    assert.equal(h.getEl("#app").hidden, false, "cold-start recovers into #app once VPN is up");
    assert.equal(h.getEl("#boot-offline").hidden, true, "#boot-offline hides after recovery");
  }

  // ── 4. Empty authBackup self-heals from #login using existing HttpOnly cookie ──
  {
    const h = createHarness({ origin: "https://hub.example.com", hostname: "hub.example.com" });
    h.T.authBackup.clear();
    h.T.showLogin();
    assert.equal(h.T.authBackup.get(), "");
    assert.equal(h.getEl("#login").hidden, false);

    const calls = [];
    h.setFetch(async (u, init) => {
      calls.push({ u, credentials: init.credentials });
      return h.defaultAppAPI(u);
    });

    // Returning to foreground via visibilitychange probes /api/session with credentials:same-origin (HttpOnly cookie).
    h.setHidden(false);
    h.dispatchDoc("visibilitychange");
    await h.advanceMs(100);
    assert.ok(calls.some((c) => c.u === "/api/session" && c.credentials === "same-origin"), "probes /api/session carrying HttpOnly cookie even with empty authBackup");
    assert.equal(h.getEl("#login").hidden, true, "cookie self-heal hides #login");
    assert.equal(h.getEl("#app").hidden, false, "cookie self-heal boots into #app");

    // Genuine Calico 401 (X-Calico-Auth: required) with empty authBackup stops immediately with 0 retries.
    h.T.showLogin();
    let probeCount = 0;
    h.setFetch(async (u) => {
      if (u === "/api/session") {
        probeCount++;
        return mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
      }
      return h.defaultAppAPI(u);
    });
    h.dispatchDoc("visibilitychange");
    await h.advanceMs(10000);
    assert.equal(probeCount, 1, "genuine Calico 401 with empty authBackup stops after initial probe (0 retries)");
    assert.equal(h.getEl("#login").hidden, false);
  }

  // ── 5. Transient VPN blip executes 3 foreground backoff retries (800 -> 1600 -> 3200ms) ──
  {
    const h = createHarness();
    h.T.authBackup.clear();
    h.T.showLogin();
    const probeTimes = [];
    let attempt = 0;
    h.setFetch(async (u) => {
      if (u === "/api/session") {
        attempt++;
        probeTimes.push(Date.now());
        if (attempt === 1) throw new TypeError("Failed to fetch");
        if (attempt === 2) return mkHTML(200, "<html><body>VPN connecting</body></html>");
        if (attempt === 3) return mkJSON(401, { error: "unauthorized" }); // headerless gateway 401
        return mkJSON(200, { ok: true }); // retry #3 succeeds!
      }
      return h.defaultAppAPI(u);
    });
    h.dispatchDoc("visibilitychange");
    await h.flushMicrotasks();
    assert.equal(probeTimes.length, 1, "immediate initial probe runs");
    await h.advanceMs(800);
    assert.equal(probeTimes.length, 2, "retry #1 fires at +800ms");
    await h.advanceMs(1600);
    assert.equal(probeTimes.length, 3, "retry #2 fires at +1600ms");
    await h.advanceMs(3200);
    assert.ok(probeTimes.length >= 4, "retry #3 fires at +3200ms and succeeds");
    assert.equal(h.getEl("#login").hidden, true, "recovery on retry #3 hides #login");
    assert.equal(h.getEl("#app").hidden, false, "recovery on retry #3 boots into #app");

    // Exhausting all 3 retries stops cleanly (1 initial + 3 retries = 4 total, no 4th retry).
    h.T.showLogin();
    let failCount = 0;
    h.setFetch(async (u) => {
      if (u === "/api/session") { failCount++; throw new TypeError("Failed to fetch"); }
      return h.defaultAppAPI(u);
    });
    h.dispatchDoc("visibilitychange");
    await h.advanceMs(20000);
    assert.equal(failCount, 4, "stops after 1 initial probe + 3 backoff retries");
    assert.equal(h.T.getState().loginSelfHealTimer, 0, "no lingering retry timer after budget exhausted");
  }

  // ── 6. Typing in #login-token immediately cancels pending AND in-flight self-heal retries ──
  {
    const h = createHarness();
    h.T.authBackup.clear();
    h.T.showLogin();
    let calls = 0;
    h.setFetch(async (u) => {
      if (u === "/api/session") { calls++; throw new TypeError("Failed to fetch"); }
      return h.defaultAppAPI(u);
    });
    h.dispatchDoc("visibilitychange");
    await h.flushMicrotasks();
    assert.equal(calls, 1);
    assert.ok(h.T.getState().loginSelfHealTimer > 0, "retry #1 timer scheduled");

    // User begins typing -> immediately cancels pending timer.
    h.getEl("#login-token").value = "a";
    h.getEl("#login-token").dispatch("input");
    assert.equal(h.T.getState().loginSelfHealTimer, 0, "typing immediately clears pending retry timer");
    await h.advanceMs(10000);
    assert.equal(calls, 1, "no further retries after user started typing");

    // Also test cancelling an IN-FLIGHT probe when user starts typing.
    h.getEl("#login-token").value = "";
    let resolveInFlight;
    h.setFetch((u) => {
      if (u === "/api/session") return new Promise((r) => { resolveInFlight = r; });
      return Promise.resolve(h.defaultAppAPI(u));
    });
    h.dispatchDoc("visibilitychange");
    await h.flushMicrotasks();
    assert.equal(h.T.getState().loginSelfHealInFlight, true);
    h.getEl("#login-token").value = "my-secret";
    h.getEl("#login-token").dispatch("input");
    resolveInFlight(mkJSON(200, { ok: true }));
    await h.advanceMs(200);
    assert.equal(h.getEl("#login").hidden, false, "in-flight probe resolving after typing must NOT hijack #login");
  }

  // ── 7. Switching page to background (visibilitychange hidden) immediately pauses retries ──
  {
    const h = createHarness();
    h.T.authBackup.clear();
    h.T.showLogin();
    let calls = 0;
    let vpnUp = false;
    h.setFetch(async (u) => {
      if (u === "/api/session") {
        calls++;
        if (!vpnUp) throw new TypeError("Failed to fetch");
        return mkJSON(200, { ok: true });
      }
      return h.defaultAppAPI(u);
    });
    h.dispatchDoc("visibilitychange");
    await h.flushMicrotasks();
    assert.equal(calls, 1);
    assert.ok(h.T.getState().loginSelfHealTimer > 0, "retry timer armed while foreground");

    // Page goes hidden -> retry timer immediately paused/cleared.
    h.setHidden(true);
    h.dispatchDoc("visibilitychange");
    assert.equal(h.T.getState().loginSelfHealTimer, 0, "visibilitychange hidden immediately pauses retries");
    await h.advanceMs(15000);
    assert.equal(calls, 1, "zero retries fired while page is hidden");

    // Page returns to foreground with VPN now up -> immediately probes and boots!
    vpnUp = true;
    h.setHidden(false);
    h.dispatchDoc("visibilitychange");
    await h.advanceMs(100);
    assert.equal(h.getEl("#login").hidden, true, "returning to foreground resumes self-heal and hides #login");
    assert.equal(h.getEl("#app").hidden, false, "returning to foreground boots #app");
  }

  // ── 8. Throttled focus event triggers login self-heal (iOS Control Center VPN toggle) ──
  {
    const h = createHarness();
    h.T.authBackup.clear();
    h.T.showLogin();
    let focusProbes = 0;
    let vpnReady = false;
    h.setFetch(async (u) => {
      if (u === "/api/session") {
        focusProbes++;
        if (!vpnReady) return mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
        return mkJSON(200, { ok: true });
      }
      return h.defaultAppAPI(u);
    });

    // Rapid focus bursts within 3s throttle window trigger only 1 probe.
    h.dispatchWin("focus");
    await h.flushMicrotasks();
    await h.advanceMs(500);
    h.dispatchWin("focus");
    await h.advanceMs(500);
    h.dispatchWin("focus");
    await h.flushMicrotasks();
    assert.equal(focusProbes, 1, "focus trigger is throttled within 3s window");

    // After throttle window elapses and VPN is ready, focus self-heals immediately.
    vpnReady = true;
    await h.advanceMs(2500);
    h.dispatchWin("focus");
    await h.advanceMs(100);
    assert.ok(focusProbes >= 2, "focus fires again after throttle window");
    assert.equal(h.getEl("#login").hidden, true, "focus self-heal hides #login");
    assert.equal(h.getEl("#app").hidden, false, "focus self-heal mounts #app");

    // 8b. Cold-start offlineBootPending also recovers immediately on throttled focus.
    const hOff = createHarness();
    let offVpnUp = false;
    hOff.setFetch(async (u) => {
      if (u === "/api/session" && !offVpnUp) throw new TypeError("Failed to fetch");
      return hOff.defaultAppAPI(u);
    });
    await hOff.T.boot();
    assert.equal(hOff.T.getState().offlineBootPending, true);
    assert.equal(hOff.getEl("#boot-offline").hidden, false);
    offVpnUp = true;
    hOff.dispatchWin("focus");
    await hOff.advanceMs(100);
    assert.equal(hOff.T.getState().offlineBootPending, false, "focus clears offlineBootPending once VPN is back");
    assert.equal(hOff.getEl("#app").hidden, false, "focus recovers cold-start offline boot into #app");
  }

  // ── 9. Login form submission shows clear network/VPN errors instead of misleading "令牌不对" ──
  {
    const h = createHarness();
    h.T.showLogin();
    const form = h.getEl("#login-form");
    const input = h.getEl("#login-token");
    const errEl = h.getEl("#login-error");
    const submit = async (val) => {
      input.value = val;
      const ps = form.dispatch("submit", { preventDefault() {} });
      await Promise.all(ps);
    };

    // 9a. Network down -> VPN/network error, NOT "令牌不对".
    h.setFetch(async () => { throw new TypeError("Failed to fetch"); });
    await submit("my-master-token");
    assert.match(errEl.textContent, /VPN|网络/, "network error shows VPN/network guidance");
    assert.notEqual(errEl.textContent, "令牌不对", "network error must NOT claim invalid token");

    // 9b. Gateway 200 HTML redirect page -> VPN/network error, does NOT save authBackup.
    h.setFetch(async () => mkHTML(200, "<html><body>SSO Gateway</body></html>"));
    await submit("my-master-token");
    assert.match(errEl.textContent, /VPN|网络/, "200 HTML gateway error shows VPN/network guidance");
    assert.equal(h.T.authBackup.get(), "", "200 HTML gateway page must NOT save authBackup");

    // 9c. Headerless JSON 401 -> VPN/network error, NOT "令牌不对".
    h.setFetch(async () => mkJSON(401, { error: "invalid token" }));
    await submit("my-master-token");
    assert.match(errEl.textContent, /VPN|网络/, "headerless JSON 401 shows VPN/network guidance");
    assert.notEqual(errEl.textContent, "令牌不对");

    // 9d. Request timeout -> timeout + VPN/network guidance.
    h.setFetch((_u, init) => new Promise((_r, reject) => {
      init.signal.addEventListener("abort", () => reject(init.signal.reason || new DOMException("Timed out", "TimeoutError")), { once: true });
    }));
    const pTimeout = submit("my-master-token");
    await h.advanceMs(10000);
    await pTimeout;
    assert.match(errEl.textContent, /超时.*VPN|VPN/, "login timeout shows timeout + VPN guidance");

    // 9e. Genuine Calico 401 with X-Calico-Auth: revoked -> "令牌不对".
    h.setFetch(async () => mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" }));
    await submit("wrong-token-value");
    assert.equal(errEl.textContent, "令牌不对", "genuine Calico X-Calico-Auth: revoked shows invalid token");

    // 9f. Pair code submit hitting network error shows VPN/network prompt and does NOT set loginPairFailed.
    h.setFetch(async () => { throw new TypeError("Failed to fetch"); });
    await submit("ABCD2345");
    assert.match(errEl.textContent, /VPN|网络/, "pair network error shows VPN/network guidance");
    assert.equal(h.T.getState().loginPairFailed, false, "transient pair network error must NOT flip loginPairFailed");
  }

  console.log("OK: iOS VPN auth self-heal and strict revocation tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("iOS VPN auth self-heal node tests failed: %v\n%s", err, out)
	}
}
