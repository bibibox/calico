package calico

import (
	"path/filepath"
	"testing"
)

// TestDevicesAutoUpdateCheckContracts pins the devices-page automatic live
// update check + clickable inline status text feature in web/ (zero
// standalone check button, non-blocking open, checking ->
// up-to-date / new-version / silent-offline states, click-to-recheck with
// 6s debounce, accessible names, and zh/en i18n).
func TestDevicesAutoUpdateCheckContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
(async () => {
  const fs = require("fs");
  const vm = require("vm");
  const assert = require("assert");

  const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
  const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
  const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

  // ─── A. Static contracts in web/ ─────────────────────
  {
    const label = "web/app.js", src = appSrc;
    for (const token of [
      "const DEV_VER_FORCE_COOLDOWN_MS = 6000;",
      "function hubVerTag(have, latest, cmd)",
      "function syncHubVersionStatus()",
      "async function triggerDeviceVersionCheck({ force = false } = {})",
      "triggerDeviceVersionCheck({ force: false });",
      "else if (b.dataset.verRecheck !== undefined)",
      "triggerDeviceVersionCheck({ force: true });",
      'api("/api/version" + qs, { timeout: 10000 })',
    ]) {
      assert.equal(src.includes(token), true, label + " missing token: " + token);
    }
    assert.equal(src.includes("btn-check-updates"), false, label + " must not introduce a standalone check-updates button");
  }

  {
    const label = "web/app.css", css = cssSrc;
    for (const token of [
      ".dev-row .meta { align-items: center; }",
      ".ver-recheck {",
      "-webkit-appearance: none;",
      ".ver-recheck:focus-visible {",
      ".ver-recheck.is-latest .ver-state {",
      "@keyframes ver-check-pulse {",
      "@media (pointer: coarse) {\n  .ver-recheck::after {",
      "@media (forced-colors: active) {\n  .ver-recheck {",
    ]) {
      assert.equal(css.includes(token), true, label + " missing CSS rule: " + token);
    }
    const kfIdx = css.indexOf("@keyframes ver-check-pulse {");
    const kfEnd = css.indexOf("\n}", kfIdx);
    const kfBlk = css.slice(kfIdx, kfEnd + 2);
    assert.equal(kfBlk.includes("transform"), false, label + " ver-check-pulse must animate opacity only (zero reflow/bounce)");
  }

  // ─── B. Bilingual i18n keys ─────────────────────────────────────────────
  function loadI18n(lang) {
    const store = new Map();
    const doc = {
      documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute() { return null; } },
      title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null,
    };
    const win = {
      navigator: { language: lang, languages: [lang] },
      localStorage: {
        getItem: (k) => (store.has(k) ? store.get(k) : null),
        setItem: (k, v) => store.set(k, String(v)),
        removeItem: (k) => store.delete(k),
      },
      document: doc, addEventListener() {}, dispatchEvent() {},
      console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
      Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: lang }) }; } },
    };
    win.window = win; win.globalThis = win;
    vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });
    return win.CalicoI18n;
  }

  const I = loadI18n("zh-CN");
  for (const k of [
    "upd.checkChecking",
    "upd.checkLatest",
    "upd.checkCheckingTip",
    "upd.checkLatestTip",
    "upd.checkRetryTip",
    "upd.checkLatestAria",
    "upd.checkCheckingAria",
    "upd.checkRetryAria",
  ]) {
    assert.equal(Object.prototype.hasOwnProperty.call(I.D.zh, k), true, "missing zh i18n key: " + k);
    assert.equal(Object.prototype.hasOwnProperty.call(I.D.en, k), true, "missing en i18n key: " + k);
  }
  assert.equal(I.D.zh["upd.checkChecking"], "检查中…");
  assert.equal(I.D.zh["upd.checkLatest"], "已是最新");
  assert.equal(I.D.en["upd.checkChecking"], "Checking…");
  assert.equal(I.D.en["upd.checkLatest"], "Up to date");

  // ─── C. Behavioral VM simulation with real app.js ───────────────────────
  function createHarness() {
    let fakeNow = 1700000000000;
    const RealDate = Date;
    class FakeDate extends RealDate {
      constructor(...args) {
        if (args.length === 0) super(fakeNow);
        else super(...args);
      }
      static now() { return fakeNow; }
    }

    const els = new Map();
    const listeners = new Map();

    // Minimal cycle-safe DOM node (parentNode non-enumerable per Node v22 redline).
    function mkEl(tag, id) {
      const attrs = new Map();
      const dataset = {};
      const classes = new Set();
      let _innerHTML = "";
      let _textContent = "";
      let _hidden = false;
      let _innerWrites = 0;
      const children = [];

      const el = {
        tagName: String(tag || "DIV").toUpperCase(),
        id: id || "",
        title: "",
        dataset,
        style: {},
        clientHeight: 600,
        scrollHeight: 600,
        scrollTop: 0,
        disabled: false,
        get hidden() { return _hidden; },
        set hidden(v) { _hidden = Boolean(v); if (_hidden) attrs.set("hidden", ""); else attrs.delete("hidden"); },
        get className() { return [...classes].join(" "); },
        set className(v) {
          classes.clear();
          for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c);
        },
        classList: {
          add: (...cs) => cs.forEach((c) => classes.add(c)),
          remove: (...cs) => cs.forEach((c) => classes.delete(c)),
          toggle: (c, f) => {
            if (f === undefined) { if (classes.has(c)) classes.delete(c); else classes.add(c); }
            else if (f) classes.add(c); else classes.delete(c);
          },
          contains: (c) => classes.has(c),
        },
        get textContent() { return _textContent; },
        set textContent(v) { _textContent = String(v ?? ""); },
        get innerHTML() { return _innerHTML; },
        set innerHTML(v) {
          _innerWrites++;
          _innerHTML = String(v ?? "");
          children.length = 0;
          parseHubButtonInto(el, _innerHTML);
        },
        get _innerWrites() { return _innerWrites; },
        setAttribute(k, v) {
          attrs.set(k, String(v));
          if (k === "class") el.className = v;
          if (k === "title") el.title = String(v);
          if (k === "hidden") _hidden = true;
          if (k.startsWith("data-")) {
            const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
            dataset[camel] = String(v);
          }
        },
        getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
        removeAttribute(k) {
          attrs.delete(k);
          if (k === "hidden") _hidden = false;
        },
        hasAttribute(k) { return attrs.has(k); },
        addEventListener(ev, fn) {
          const k = (el.id || el.tagName) + ":" + ev;
          if (!listeners.has(k)) listeners.set(k, []);
          listeners.get(k).push(fn);
        },
        removeEventListener() {},
        dispatch(ev, evt) {
          const k = (el.id || el.tagName) + ":" + ev;
          for (const fn of listeners.get(k) || []) fn(evt);
        },
        append() {}, remove() {}, after() {}, click() {}, scrollIntoView() {}, contains() { return false; },
        getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
        appendChild(ch) {
          Object.defineProperty(ch, "parentNode", { value: el, enumerable: false, configurable: true, writable: true });
          Object.defineProperty(ch, "parentElement", { value: el, enumerable: false, configurable: true, writable: true });
          children.push(ch);
          return ch;
        },
        focus() {},
        blur() {},
        closest(sel) {
          if (sel === "button" && el.tagName === "BUTTON") return el;
          return el.parentNode && typeof el.parentNode.closest === "function" ? el.parentNode.closest(sel) : null;
        },
        _allowStub: true,
        querySelector(sel) {
          for (const ch of children) {
            if (matchesSel(ch, sel)) return ch;
            const nested = ch.querySelector ? ch.querySelector(sel) : null;
            if (nested) return nested;
          }
          if (!el._allowStub) return null;
          if (!el._qs) el._qs = {};
          if (!el._qs[sel]) el._qs[sel] = mkEl("div", "");
          return el._qs[sel];
        },
        querySelectorAll(sel) {
          const out = [];
          for (const ch of children) {
            if (matchesSel(ch, sel)) out.push(ch);
            if (ch.querySelectorAll) out.push(...ch.querySelectorAll(sel));
          }
          return out;
        },
      };
      Object.defineProperty(el, "parentNode", { value: null, enumerable: false, configurable: true, writable: true });
      Object.defineProperty(el, "parentElement", { value: null, enumerable: false, configurable: true, writable: true });
      Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + el.tagName + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
      return el;
    }

    function matchesSel(node, sel) {
      if (!node) return false;
      if (sel === "[data-ver-recheck]") return node.hasAttribute("data-ver-recheck");
      if (sel === "[data-hub-ver-wrap]") return node.hasAttribute("data-hub-ver-wrap");
      if (sel === ".ver-state") return node.classList.contains("ver-state");
      if (sel === ".ver-num") return node.classList.contains("ver-num");
      return false;
    }

    function decodeHtml(s) {
      return String(s || "").replace(/&quot;/g, '"').replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">");
    }

    function parseHubButtonInto(container, html) {
      const mBtn = html.match(/<button type="button" class="([^"]*)" data-ver-recheck data-hub-ver="([^"]*)"([^>]*)><span class="ver-num">([^<]*)<\/span><span class="ver-state"([^>]*)>([^<]*)<\/span><\/button>/);
      if (mBtn) {
        const btn = mkEl("button", "");
        btn._allowStub = false;
        btn.className = mBtn[1];
        btn.setAttribute("data-ver-recheck", "");
        btn.setAttribute("data-hub-ver", decodeHtml(mBtn[2]));
        const rest = mBtn[3] || "";
        if (rest.includes('aria-disabled="true"')) btn.setAttribute("aria-disabled", "true");
        if (rest.includes('aria-busy="true"')) btn.setAttribute("aria-busy", "true");
        const mTitle = rest.match(/title="([^"]*)"/);
        if (mTitle) btn.setAttribute("title", decodeHtml(mTitle[1]));
        const mAria = rest.match(/aria-label="([^"]*)"/);
        if (mAria) btn.setAttribute("aria-label", decodeHtml(mAria[1]));

        const num = mkEl("span", "");
        num._allowStub = false;
        num.className = "ver-num";
        num.textContent = decodeHtml(mBtn[4]);
        btn.appendChild(num);

        const st = mkEl("span", "");
        st._allowStub = false;
        st.className = "ver-state";
        st.hidden = (mBtn[5] || "").includes("hidden");
        st.textContent = decodeHtml(mBtn[6]);
        btn.appendChild(st);

        container.appendChild(btn);
        return;
      }
      const mWrap = html.match(/<span class="ver-wrap is-outdated" data-hub-ver-wrap="([^"]*)">/);
      if (mWrap) {
        const wrap = mkEl("span", "");
        wrap._allowStub = false;
        wrap.className = "ver-wrap is-outdated";
        wrap.setAttribute("data-hub-ver-wrap", decodeHtml(mWrap[1]));
        container.appendChild(wrap);
      }
    }

    const getEl = (sel) => {
      const key = String(sel).replace(/^#/, "");
      if (!els.has(key)) {
        const el = mkEl(key === "update-all-btn" ? "button" : "div", key);
        if (key === "devices-body") el._allowStub = false;
        if (key === "login" || key === "update-all-btn") el.hidden = true;
        els.set(key, el);
      }
      return els.get(key);
    };

    const storage = new Map();
    const toasts = [];
    const fetchLog = [];
    let devicesPayload = {
      hub: { name: "hubbox", home: "/home/u", herdr: true, version: "v0.4.3", agents: ["claude"] },
      devices: [],
      addresses: ["http://127.0.0.1:7788"],
      latest: "v0.4.3",
    };
    let versionHandler = async () => ({
      version: "v0.4.3",
      latest: "v0.4.3",
      outdated: null,
      machines: [{ id: "", name: "hubbox", version: "v0.4.3", local: true, online: true, outdated: false }],
      check_status: "ok",
    });

    const i18nWin = {
      navigator: { language: "zh-CN", languages: ["zh-CN"] },
      localStorage: {
        getItem: (k) => (storage.has(k) ? storage.get(k) : null),
        setItem: (k, v) => storage.set(k, String(v)),
        removeItem: (k) => storage.delete(k),
      },
      document: {
        documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {}, getAttribute() { return null; } },
        title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null,
      },
      addEventListener() {}, dispatchEvent() {},
      console, Math, Date: FakeDate, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
      Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
    };
    i18nWin.window = i18nWin; i18nWin.globalThis = i18nWin;
    vm.runInNewContext(i18nSrc, i18nWin, { filename: "web/i18n.js" });

    const doc = {
      documentElement: mkEl("html", ""),
      body: mkEl("body", ""),
      title: "Calico",
      visibilityState: "visible",
      hidden: false,
      hasFocus: () => true,
      activeElement: null,
      getElementById: (id) => getEl(id),
      querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
      querySelectorAll: () => [],
      createElement: (tag) => mkEl(tag, ""),
      addEventListener() {}, removeEventListener() {},
    };
    doc.documentElement.lang = "zh-CN";
    doc.documentElement.style.setProperty = () => {};

    const ctx = {
      console, Math, Date: FakeDate, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error, Promise, Proxy,
      URL, URLSearchParams, encodeURIComponent, decodeURIComponent, queueMicrotask,
      setTimeout: (fn) => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(fakeNow); return 1; }, cancelAnimationFrame() {},
      performance: { now: () => fakeNow },
      navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
      isSecureContext: false, innerWidth: 1440, innerHeight: 900,
      visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
      CSS: { escape: (s) => String(s), supports: () => true },
      HTMLDialogElement: { prototype: {} },
      Blob, Uint8Array, TextEncoder, atob, AbortController,
      crypto: { randomUUID: () => "ver-uuid" },
      Event: class Event { constructor(t) { this.type = t; } },
      CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
      location: { origin: "http://127.0.0.1:7788", host: "127.0.0.1:7788", href: "http://127.0.0.1:7788/#/devices", search: "", protocol: "http:", hash: "#/devices", pathname: "/", reload() {} },
      history: { state: null, replaceState() {}, pushState() {}, back() {} },
      document: doc,
      CalicoI18n: i18nWin.CalicoI18n,
      ResizeObserver: class { observe() {} disconnect() {} },
      MutationObserver: class { observe() {} disconnect() {} },
      IntersectionObserver: class { observe() {} disconnect() {} },
      EventSource: class { addEventListener() {} close() {} },
      Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
      localStorage: {
        getItem: (k) => (storage.has(k) ? storage.get(k) : null),
        setItem: (k, v) => storage.set(k, String(v)),
        removeItem: (k) => storage.delete(k),
      },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      getComputedStyle: () => ({ getPropertyValue: () => "" }),
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
      fetch: async (url, opts) => {
        const u = String(url);
        fetchLog.push({ url: u, method: (opts && opts.method) || "GET" });
        let payload = {};
        if (u.startsWith("/api/version")) {
          payload = await versionHandler(u);
        } else if (u.startsWith("/api/devices")) {
          payload = JSON.parse(JSON.stringify(devicesPayload));
        } else if (u.startsWith("/api/pair/new")) {
          payload = { code: "PAIR0001", expires: new FakeDate(fakeNow + 600000).toISOString(), kind: "browser" };
        } else if (u.startsWith("/api/pair/status")) {
          payload = { code: "PAIR0001", kind: "browser", state: "active", expires: new FakeDate(fakeNow + 600000).toISOString() };
        } else if (u.startsWith("/api/session")) {
          payload = { ok: true };
        }
        return {
          ok: true, status: 200,
          headers: { get: () => null },
          text: async () => JSON.stringify(payload),
          json: async () => payload,
        };
      },
    };
    ctx.window = ctx; ctx.globalThis = ctx;

    const marker = "  boot();\n})();";
    assert.equal(appSrc.includes(marker), true, "expected boot() tail marker");
    const instrumented = appSrc
      .replace("function toast(", "function toast(msg, kind) { globalThis.__toasts.push({ msg, kind }); return _origToast(msg, kind); }\n  function _origToast(")
      .replace(marker, "  globalThis.__test = { setView: (v) => { view = v; }, openDevices, loadDevices, triggerDeviceVersionCheck, devVerCheck, getVersionInfo: () => versionInfo };\n})();");
    ctx.__toasts = toasts;
    vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

    return {
      T: ctx.__test,
      I18n: ctx.CalicoI18n,
      getEl,
      fetchLog,
      toasts,
      advanceMs: (ms) => { fakeNow += ms; },
      setDevicesPayload: (p) => { devicesPayload = p; },
      setVersionHandler: (fn) => { versionHandler = fn; },
    };
  }

  const flush = async () => {
    for (let i = 0; i < 3; i++) await new Promise((r) => setImmediate(r));
  };

  // ── 1) Open Devices: instant render + background /api/version?refresh=1 -> Checking… -> Up to date
  const h = createHarness();
  let resolveVer;
  h.setVersionHandler(() => new Promise((r) => { resolveVer = r; }));
  h.T.setView("devices");
  h.T.openDevices();

  // Wait for /api/devices + /api/pair/new to finish while /api/version?refresh=1 is STILL pending.
  await flush();

  const verCalls1 = h.fetchLog.filter((x) => x.url.startsWith("/api/version")).map((x) => x.url);
  assert.deepEqual(verCalls1, ["/api/version?refresh=1"], "openDevices must fire background /api/version?refresh=1");

  const body = h.getEl("#devices-body");
  const writesDuringCheck = body._innerWrites;
  assert.equal(writesDuringCheck >= 1, true, "devices page must render immediately without blocking on /api/version?refresh=1");

  const btnChecking = body.querySelector("[data-ver-recheck]");
  assert.equal(Boolean(btnChecking), true, "hub version renders inline clickable status button");
  assert.equal(btnChecking.classList.contains("is-checking"), true, "status enters checking state while refresh=1 is in flight");
  assert.equal(btnChecking.getAttribute("aria-disabled"), "true", "checking state sets aria-disabled=true");
  assert.equal(btnChecking.getAttribute("aria-busy"), "true", "checking state sets aria-busy=true");
  assert.equal(btnChecking.querySelector(".ver-num")?.textContent, "v0.4.3", "version number stays visible");
  assert.equal(btnChecking.querySelector(".ver-state")?.textContent, "检查中…", "checking state renders subtle 检查中…");
  assert.equal(btnChecking.querySelector(".ver-state")?.hidden, false, "checking state text is visible");

  // Resolve live check as up-to-date.
  resolveVer({
    version: "v0.4.3",
    latest: "v0.4.3",
    outdated: null,
    machines: [{ id: "", name: "hubbox", version: "v0.4.3", local: true, online: true, outdated: false }],
    check_status: "ok",
  });
  await flush();

  assert.equal(body._innerWrites, writesDuringCheck, "settling to up-to-date must patch status in place without rebuilding #devices-body.innerHTML");
  assert.equal(btnChecking.classList.contains("is-latest"), true, "settled up-to-date button gets is-latest class");
  assert.equal(btnChecking.getAttribute("aria-disabled"), null, "settled up-to-date clears aria-disabled");
  assert.equal(btnChecking.getAttribute("aria-busy"), null, "settled up-to-date clears aria-busy");
  assert.equal(btnChecking.querySelector(".ver-state")?.textContent, "已是最新", "settled up-to-date displays 已是最新");
  assert.equal(btnChecking.querySelector(".ver-state")?.hidden, false, "已是最新 text is visible");
  assert.equal((btnChecking.getAttribute("aria-label") || "").startsWith("v0.4.3 已是最新"), true, "accessible name preserves visible text prefix (WCAG 2.5.3)");
  assert.equal(h.getEl("#update-all-btn").hidden, true, "update-all pill stays hidden when up to date");

  // ── 2) Click status text -> sends refresh=1&force=1 -> discovers new version -> updates pill + Devices row immediately
  let resolveForce;
  h.setVersionHandler(() => new Promise((r) => { resolveForce = r; }));
  body.dispatch("click", { target: btnChecking.querySelector(".ver-state") });
  await Promise.resolve();

  assert.equal(btnChecking.classList.contains("is-checking"), true, "clicking 已是最新 immediately shows 检查中…");
  assert.equal(btnChecking.querySelector(".ver-state")?.textContent, "检查中…", "clicking 已是最新 updates text to 检查中…");
  const verCallsAfterClick = h.fetchLog.filter((x) => x.url.startsWith("/api/version")).map((x) => x.url);
  assert.deepEqual(verCallsAfterClick, ["/api/version?refresh=1", "/api/version?refresh=1&force=1"], "manual click sends /api/version?refresh=1&force=1");

  // Rapid click while checking must be ignored.
  body.dispatch("click", { target: btnChecking });
  await Promise.resolve();
  assert.equal(h.fetchLog.filter((x) => x.url.startsWith("/api/version")).length, 2, "click while checking must not trigger duplicate request");

  // Resolve with brand-new release v0.4.4.
  h.setDevicesPayload({
    hub: { name: "hubbox", home: "/home/u", herdr: true, version: "v0.4.3", agents: ["claude"] },
    devices: [],
    addresses: ["http://127.0.0.1:7788"],
    latest: "v0.4.4",
  });
  resolveForce({
    version: "v0.4.3",
    latest: "v0.4.4",
    outdated: ["hubbox"],
    machines: [{ id: "", name: "hubbox", version: "v0.4.3", local: true, online: true, outdated: true }],
    check_status: "ok",
  });
  await flush();

  assert.equal(h.getEl("#update-all-btn").hidden, false, "discovering new version immediately unhides #update-all-btn");
  assert.equal(h.getEl("#update-all-btn").innerHTML.includes("更新到 v0.4.4"), true, "#update-all-btn immediately displays 更新到 v0.4.4");
  assert.equal(body.innerHTML.includes("v0.4.3 → v0.4.4"), true, "Devices view immediately reflects outdated hub version tag");
  assert.equal(body.innerHTML.includes("有新版本 v0.4.4"), true, "Devices view immediately reveals inline update row");

  // ── 3) Short click debounce (6s) + offline/failed silent fallback + recovery + EN i18n
  const h2 = createHarness();
  let mode = "ok";
  h2.setVersionHandler(async () => {
    if (mode === "throw") throw new Error("offline");
    if (mode === "error") {
      return {
        version: "v0.4.3", latest: "v0.4.3", outdated: null,
        machines: [{ id: "", name: "hubbox", version: "v0.4.3", local: true, online: true, outdated: false }],
        check_status: "error",
      };
    }
    return {
      version: "v0.4.3", latest: "v0.4.3", outdated: null,
      machines: [{ id: "", name: "hubbox", version: "v0.4.3", local: true, online: true, outdated: false }],
      check_status: "ok",
    };
  });
  h2.T.setView("devices");
  h2.T.openDevices();
  await flush();

  const b2 = h2.getEl("#devices-body");
  const btn2 = b2.querySelector("[data-ver-recheck]");
  assert.equal(btn2.querySelector(".ver-state")?.textContent, "已是最新", "h2 starts settled as 已是最新");

  // First click succeeds; immediate second click (<6s) is debounced!
  b2.dispatch("click", { target: btn2 });
  await flush();
  assert.equal(h2.fetchLog.filter((x) => x.url.startsWith("/api/version")).length, 2, "first click triggers force recheck");

  h2.advanceMs(2500);
  b2.dispatch("click", { target: btn2 });
  await flush();
  assert.equal(h2.fetchLog.filter((x) => x.url.startsWith("/api/version")).length, 2, "click within 6s cooldown is debounced");

  // Past 6s cooldown + backend returns check_status=error -> silent version only, zero toast!
  h2.advanceMs(4000);
  mode = "error";
  b2.dispatch("click", { target: btn2 });
  await flush();
  assert.equal(h2.fetchLog.filter((x) => x.url.startsWith("/api/version")).length, 3, "click after 6s cooldown fires force recheck");
  assert.equal(h2.toasts.length, 0, "failed update check must never pop error toast");
  assert.equal(btn2.querySelector(".ver-num")?.textContent, "v0.4.3", "failed check preserves clean version number");
  assert.equal(btn2.querySelector(".ver-state")?.hidden, true, "failed check hides status text silently");
  assert.equal(btn2.querySelector(".ver-state")?.textContent, "", "failed check leaves empty status text");
  assert.equal(btn2.getAttribute("aria-disabled"), null, "failed check remains clickable for retry");

  // Network throw also fails silently with zero toast, then online retry recovers to Up to date (EN)!
  h2.advanceMs(6500);
  mode = "throw";
  b2.dispatch("click", { target: btn2 });
  await flush();
  assert.equal(h2.toasts.length, 0, "network throw during update check must never pop error toast");
  assert.equal(btn2.querySelector(".ver-state")?.hidden, true, "network throw keeps version number cleanly silent");

  h2.I18n.setLang("en");
  h2.advanceMs(6500);
  mode = "ok";
  b2.dispatch("click", { target: btn2 });
  await flush();
  assert.equal(btn2.querySelector(".ver-state")?.textContent, "Up to date", "EN i18n displays Up to date after recovery");
  assert.equal(btn2.querySelector(".ver-state")?.hidden, false, "recovered Up to date status is visible");
  assert.equal((btn2.getAttribute("aria-label") || "").startsWith("v0.4.3 Up to date"), true, "EN accessible name starts with visible text");

  console.log("ALL_DEVICES_AUTO_UPDATE_CHECK_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("devices auto update check contract test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
