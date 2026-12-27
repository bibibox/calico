package calico

import (
	"path/filepath"
	"testing"
)

// TestQueuedUpdateAndAutoUpdateUIContracts covers deferred and immediate
// upgrades, auto-update promotion, reconnect and composer preservation.
func TestQueuedUpdateAndAutoUpdateUIContracts(t *testing.T) {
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

  // ─── A. Static JS & CSS contracts in web/ ──────────────
  {
    const label = "web/app.js", src = appSrc;
    for (const token of [
      "function syncPendingUpdateFromServer(",
      "async function cancelQueuedUpdate()",
      "async function toggleAutoUpdate(btn)",
      "function updateQueuedLabel()",
      "function updateQueuedNoteText(pu, fallbackVer)",
      'data-update-cancel',
      'data-chp-maint="update-cancel"',
      'data-act="toggle-auto-update"',
      'if (reason === "updating") return tx("calico.msgState.updating"',
      '/api/update/cancel',
    ]) {
      assert.equal(src.includes(token), true, label + " missing token: " + token);
    }
  }
  {
    const label = "web/app.css", css = cssSrc;
    for (const token of [
      ".dev-auto-upd {",
      ".dev-auto-upd-sw {",
      ".update-note.queued {",
      ".chp-pop .chp-maint-update-queued {",
      ".chp-pop .chp-maint-cancel {",
    ]) {
      assert.equal(css.includes(token), true, label + " missing CSS token: " + token);
    }
  }

  // ─── B. Bilingual i18n keys ──────────────────────────────────────────────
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
    "calico.msgState.updating",
    "dev.autoUpdate",
    "dev.autoUpdateTip",
    "dev.autoUpdateOnToast",
    "dev.autoUpdateOffToast",
    "upd.background",
    "upd.applyNow",
    "upd.afterDream",
    "upd.afterHandover",
    "upd.canceling",
    "upd.canceledToast",
  ]) {
    assert.equal(Object.prototype.hasOwnProperty.call(I.D.zh, k), true, "missing zh i18n key: " + k);
    assert.equal(Object.prototype.hasOwnProperty.call(I.D.en, k), true, "missing en i18n key: " + k);
  }
  assert.equal(I.D.zh["calico.msgState.updating"], "更新重启后处理");
  assert.equal(I.D.en["calico.msgState.updating"], "After update");

  // ─── C. Behavioral VM simulation with cycle-safe DomNode ─────────────────
  function createHarness(lang, apiHandler) {
    const storage = new Map();
    const els = new Map();
    const toasts = [];
    let reloaded = 0;
    let eventSource;
    let dialogOpen = false;

    function mkEl(tag, id) {
      const attrs = new Map();
      const classes = new Set();
      const listeners = new Map();
      let _innerHTML = "";
      let _textContent = "";
      let _hidden = false;
      const el = {
        tagName: String(tag || "DIV").toUpperCase(),
        id: id || "",
        title: "",
        dataset: {},
        style: {},
        clientWidth: 600,
        clientHeight: 600,
        scrollHeight: 600,
        scrollTop: 0,
        disabled: false,
        get hidden() { return _hidden; },
        set hidden(v) { _hidden = Boolean(v); },
        get className() { return [...classes].join(" "); },
        set className(v) {
          classes.clear();
          for (const c of String(v || "").split(/\s+/).filter(Boolean)) classes.add(c);
        },
        classList: {
          add: (...cs) => cs.forEach((c) => classes.add(c)),
          remove: (...cs) => cs.forEach((c) => classes.delete(c)),
          toggle: (c, f) => { if (f === undefined) { if (classes.has(c)) classes.delete(c); else classes.add(c); } else if (f) classes.add(c); else classes.delete(c); },
          contains: (c) => classes.has(c),
        },
        get textContent() { return _textContent; },
        set textContent(v) { _textContent = String(v ?? ""); },
        get innerHTML() { return _innerHTML; },
        set innerHTML(v) { _innerHTML = String(v ?? ""); },
        setAttribute(k, v) {
          attrs.set(k, String(v));
          if (k === "class") el.className = v;
          if (k === "title") el.title = String(v);
        },
        getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
        removeAttribute(k) { attrs.delete(k); },
        hasAttribute(k) { return attrs.has(k); },
        addEventListener(type, fn) {
          if (!listeners.has(type)) listeners.set(type, []);
          listeners.get(type).push(fn);
        },
        removeEventListener() {},
        dispatch(type, ev) {
          for (const fn of listeners.get(type) || []) fn(ev);
        },
        append(...nodes) {
          if (id === "toasts") toasts.push(...nodes.map((n) => n.dataset.msg));
          if (el.tagName === "BODY") for (const node of nodes) if (node.id) els.set(node.id, node);
        },
        remove() {}, after() {}, click() {}, focus() {}, blur() {},
        contains() { return false; },
        closest() { return null; },
        getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
        querySelector(sel) {
          if (!el._qs) el._qs = {};
          if (!el._qs[sel]) el._qs[sel] = mkEl("div", "");
          return el._qs[sel];
        },
        querySelectorAll() { return []; },
      };
      Object.defineProperty(el, "parentNode", { value: null, enumerable: false, configurable: true, writable: true });
      Object.defineProperty(el, "parentElement", { value: null, enumerable: false, configurable: true, writable: true });
      Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + el.tagName + ">", enumerable: false, configurable: true });
      return el;
    }
    const getEl = (sel) => {
      const k = String(sel).replace(/^#/, "");
      if (!els.has(k)) {
        const e = mkEl(k === "update-all-btn" ? "button" : "div", k);
        if (k === "login" || k === "update-all-btn") e.hidden = true;
        els.set(k, e);
      }
      return els.get(k);
    };

    const i18n = loadI18n(lang);
    const doc = {
      documentElement: mkEl("html", ""), body: mkEl("body", ""), title: "Calico", visibilityState: "visible", hidden: false,
      hasFocus: () => true, activeElement: null,
      getElementById: (id) => id === "update-bar" ? (els.get(id) || null) : getEl(id),
      querySelector: (s) => s === "dialog[open]" ? (dialogOpen ? getEl("test-dialog") : null) : getEl(s),
      querySelectorAll: () => [],
      createElement: (tag) => mkEl(tag, ""),
      addEventListener() {}, removeEventListener() {},
    };
    doc.documentElement.lang = lang;
    doc.documentElement.style.setProperty = () => {};

    let nextTid = 1;
    const activeTimers = new Set();
    const ctx = {
      console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error, DOMException, Promise, Proxy,
      URL, URLSearchParams, encodeURIComponent, decodeURIComponent, queueMicrotask,
      setTimeout: (fn) => {
        const id = nextTid++;
        activeTimers.add(id);
        Promise.resolve().then(() => { if (activeTimers.delete(id)) fn(); });
        return id;
      },
      clearTimeout: (id) => { activeTimers.delete(id); },
      setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
      performance: { now: () => Date.now() },
      navigator: { platform: "Linux", language: lang, languages: [lang], clipboard: { writeText: async () => {} } },
      isSecureContext: false, innerWidth: 1280, innerHeight: 800,
      visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
      CSS: { escape: (s) => String(s), supports: () => true },
      HTMLDialogElement: { prototype: {} },
      Blob, Uint8Array, TextEncoder, atob, AbortController,
      crypto: { randomUUID: () => "upd-ui-uuid" },
      Event: class Event { constructor(t) { this.type = t; } },
      CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
      location: { origin: "http://127.0.0.1:7788", host: "127.0.0.1:7788", href: "http://127.0.0.1:7788/#/devices", search: "", protocol: "http:", hash: "#/devices", pathname: "/", reload() { reloaded++; } },
      history: { state: null, replaceState() {}, pushState() {}, back() {} },
      document: doc,
      CalicoI18n: i18n,
      ResizeObserver: class { observe() {} disconnect() {} },
      MutationObserver: class { observe() {} disconnect() {} },
      IntersectionObserver: class { observe() {} disconnect() {} },
      EventSource: class {
        constructor() { eventSource = this; this.readyState = 1; }
        addEventListener() {}
        close() {}
      },
      Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
      localStorage: {
        getItem: (k) => (storage.has(k) ? storage.get(k) : null),
        setItem: (k, v) => storage.set(k, String(v)),
        removeItem: (k) => storage.delete(k),
      },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      getComputedStyle: () => ({ getPropertyValue: () => "", columnGap: "5px" }),
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
      fetch: async (url, init) => {
        const res = await apiHandler(String(url), init || {});
        const status = res.status || 200;
        const body = res.body ?? {};
        return {
          ok: status >= 200 && status < 300,
          status,
          statusText: String(status),
          headers: { get: (name) => res.headers?.[name] ?? null },
          text: async () => JSON.stringify(body),
          json: async () => body,
        };
      },
    };
    ctx.window = ctx; ctx.globalThis = ctx;

    const marker = "  boot();\n})();";
    const instrumented = appSrc.replace(
      marker,
      "  globalThis.__test = { setView: (v) => { view = v; }, setChpOpen: (o) => { chpOpen = o; }, connect, updateFlow, loadDevices, checkUpdates, runUpdateAll, cancelQueuedUpdate, toggleAutoUpdate, syncPendingUpdateFromServer, renderCalicoHeadPop, userQueuedStateLabel };\n})();"
    );
    vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
    return {
      ctx, getEl, getReloaded: () => reloaded, getEventSource: () => eventSource, toasts,
      setDialogOpen: (open) => { dialogOpen = open; },
      getUpdateBar: () => els.get("update-bar"),
    };
  }

  // C1. Message receipt copy in zh & en for queuedReason="updating".
  const zhH = createHarness("zh-CN", async () => ({ body: {} }));
  assert.equal(zhH.ctx.__test.userQueuedStateLabel("updating"), "更新重启后处理", "zh updating receipt copy");
  const enH = createHarness("en-US", async () => ({ body: {} }));
  assert.equal(enH.ctx.__test.userQueuedStateLabel("updating"), "After update", "en updating receipt copy");

  // C2. A deferred update appears quietly in Devices and the header menu.
  let serverVersion = "v0.4.3";
  let serverPending = null;
  let serverAutoUpdate = true;
  const apiCalls = [];

  const h = createHarness("zh-CN", async (url, init) => {
    const method = (init.method || "GET").toUpperCase();
    const body = init.body ? JSON.parse(init.body) : {};
    apiCalls.push(method + " " + url);
    if (url.startsWith("/api/version")) {
      return {
        headers: { "X-Calico-Web": "web-" + serverVersion },
        body: {
          version: serverVersion,
          latest: "v0.4.4",
          outdated: serverVersion === "v0.4.3" ? ["devbox"] : [],
          machines: [{ id: "", name: "devbox", version: serverVersion, local: true, online: true, outdated: serverVersion === "v0.4.3" }],
          auto_update: serverAutoUpdate,
          ...(serverPending ? { pending_update: serverPending } : {}),
        },
      };
    }
    if (url.startsWith("/api/devices")) {
      return {
        body: {
          hub: { name: "devbox", alias: "", home: "/home/u", herdr: true, version: serverVersion, agents: ["claude"] },
          devices: [],
          addresses: ["http://127.0.0.1:7788"],
          latest: "v0.4.4",
          auto_update: serverAutoUpdate,
          ...(serverPending ? { pending_update: serverPending } : {}),
        },
      };
    }
    if (url.startsWith("/api/pair/new")) {
      return { body: { code: "PAIR0001", expires: new Date(Date.now() + 600000).toISOString(), kind: "browser" } };
    }
    if (url.startsWith("/api/pair/status")) {
      return { body: { code: "PAIR0001", kind: "browser", state: "active", expires: new Date(Date.now() + 600000).toISOString() } };
    }
    if (url === "/api/update" && method === "POST") {
      const reason = serverPending?.source === "auto" ? "handover" : "dream";
      serverPending = { from: "v0.4.3", version: "v0.4.4", source: "manual", state: "queued", reason, download_state: "downloading" };
      return { status: 202, body: { ok: true, queued: true, from: "v0.4.3", version: "v0.4.4", reason, download_state: "downloading" } };
    }
    if (url === "/api/update/cancel" && method === "POST") {
      serverPending = null;
      return { body: { ok: true, canceled: true, version: "v0.4.4" } };
    }
    if (url === "/api/super/settings" && method === "PATCH") {
      if (typeof body.auto_update === "boolean") serverAutoUpdate = body.auto_update;
      return { body: { settings: { auto_update: serverAutoUpdate }, policies: [] } };
    }
    return { body: {} };
  });

  h.ctx.__test.setView("devices");
  await h.ctx.__test.checkUpdates();
  await h.ctx.__test.loadDevices();

  // Default auto-update switch renders on Computers card header with aria-checked="true".
  const initialDevHtml = h.getEl("#devices-body").innerHTML;
  assert.equal(initialDevHtml.includes('data-act="toggle-auto-update"'), true, "Devices page renders auto_update switch");
  assert.equal(initialDevHtml.includes('role="switch" aria-checked="true"'), true, "auto_update switch defaults to aria-checked=true");

  // Toggle auto-update off and verify the settings PATCH and aria-checked="false".
  await h.ctx.__test.toggleAutoUpdate(null);
  assert.equal(serverAutoUpdate, false, "toggleAutoUpdate persists auto_update=false");
  assert.equal(h.getEl("#devices-body").innerHTML.includes('role="switch" aria-checked="false"'), true, "auto_update switch updates to aria-checked=false");

  const toastsBeforeClick = h.toasts.length;
  await h.ctx.__test.runUpdateAll();
  assert.equal(h.toasts.length, toastsBeforeClick, "a deferred update produces no toast");
  assert.equal(h.ctx.__test.updateFlow.phase, "queued", "202 response enters queued phase");
  await h.ctx.__test.loadDevices();
  const queuedDevHtml = h.getEl("#devices-body").innerHTML;
  assert.match(queuedDevHtml, /后台更新/);
  assert.match(queuedDevHtml, /记忆整理完成后自动更新/);
  assert.doesNotMatch(queuedDevHtml, /排队|等待本轮|等待确认/);
  assert.doesNotMatch(h.getEl("#update-all-btn").innerHTML, /up-spin/);
  assert.equal(queuedDevHtml.includes("data-update-cancel"), true, "Devices card shows cancel button");
  assert.equal(queuedDevHtml.includes("update-note queued"), true, "Devices card renders calm queued note");

  h.ctx.__test.setChpOpen(true);
  h.ctx.__test.renderCalicoHeadPop();
  const popHtml = h.getEl("#calico-head-pop").innerHTML;
  assert.match(popHtml, /后台更新/);
  assert.match(popHtml, /下载中/);
  assert.equal(popHtml.includes('data-chp-maint="update-cancel"'), true, "Header popover shows cancel button");

  // Cancel queued update -> POST /api/update/cancel -> restores idle state.
  await h.ctx.__test.cancelQueuedUpdate();
  assert.equal(apiCalls.includes("POST /api/update/cancel"), true, "cancelQueuedUpdate calls POST /api/update/cancel");
  assert.equal(h.ctx.__test.updateFlow.phase, "idle", "cancel resets updateFlow to idle");
  assert.equal(h.getEl("#calico-head-pop").innerHTML.includes('data-chp-maint="update-cancel"'), false, "Header popover hides cancel after canceling");

  // C3. A memory operation keeps the auto-update quiet in both places.
  for (const reason of ["dream", "handover"]) {
    serverPending = { from: "v0.4.3", version: "v0.4.4", source: "auto", state: "queued", reason, download_state: "ready" };
    await h.ctx.__test.checkUpdates();
    await h.ctx.__test.loadDevices();
    h.ctx.__test.renderCalicoHeadPop();
    assert.doesNotMatch(h.getEl("#devices-body").innerHTML, /立即更新/);
    assert.doesNotMatch(h.getEl("#calico-head-pop").innerHTML, /立即更新/);
    assert.match(h.getEl("#devices-body").innerHTML, /后台更新/);
  }

  // Older Hubs can still accept a manual request during a normal turn.
  serverPending = { from: "v0.4.3", version: "v0.4.4", source: "auto", state: "queued", reason: "router_blocked", download_state: "ready", router_blocked: true };
  await h.ctx.__test.checkUpdates();
  await h.ctx.__test.loadDevices();
  assert.match(h.getEl("#devices-body").innerHTML, /data-update=""[^>]*aria-busy="false">立即更新/);
  h.ctx.__test.renderCalicoHeadPop();
  assert.match(h.getEl("#calico-head-pop").innerHTML, /data-chp-maint="update"><span>立即更新/);
  assert.doesNotMatch(h.getEl("#devices-body").innerHTML, /等待确认|等你确认/);
  const updatesBefore = apiCalls.filter((c) => c === "POST /api/update").length;
  await h.ctx.__test.runUpdateAll();
  assert.equal(apiCalls.filter((c) => c === "POST /api/update").length, updatesBefore + 1, "manual click reaches a Hub with a staged auto-update");
  await h.ctx.__test.loadDevices();
  assert.match(h.getEl("#devices-body").innerHTML, /会话交接完成后自动更新/);

  // A reconnect can skip the "restarting" SSE snapshot entirely.
  const draft = h.getEl("#super-input");
  draft.value = "work in progress";
  h.ctx.localStorage.setItem("calico.authToken", "test-browser-session");
  h.ctx.__test.connect();
  serverVersion = "v0.4.4";
  serverPending = null;
  h.getEventSource().onopen();
  await h.ctx.__test.checkUpdates();
  assert.equal(h.ctx.__test.updateFlow.phase, "idle");
  assert.equal(h.getReloaded(), 0, "preserve the mounted composer on reconnect");
  assert.equal(draft.value, "work in progress");
  assert.equal(h.ctx.localStorage.getItem("calico.authToken"), "test-browser-session");
  assert.match(h.getUpdateBar()?.textContent || "", /刷新/, "new assets are available after a deferred restart");

  // C4. Confirm the target after a normal receipt, a lost response, or a 502.
  for (const [response, overlay] of [[200, ""], ["network", ""], [502, ""], [200, "dialog"], [200, "drawer"]]) {
    let accepted = false;
    let versionPolls = 0;
    const fast = createHarness("en-US", async (url, init) => {
      if (url === "/api/update") {
        accepted = true;
        if (response === "network") throw new TypeError("connection reset");
        if (response === 502) return { status: 502, body: { error: "Bad gateway" } };
        return { body: { ok: true, from: "v0.4.3", version: "v0.4.4" } };
      }
      if (url === "/api/version") {
        if (accepted) {
          assert.equal(init.credentials, "same-origin");
          assert.equal(fast.getReloaded(), 0, "wait until the target version answers");
          assert.equal(fast.toasts.length, 0, "a lost receipt is not a confirmed failure");
          if (++versionPolls === 1) throw new TypeError("connection reset");
        }
        const version = versionPolls < 3 ? "v0.4.3" : "v0.4.4";
        return {
          headers: { "X-Calico-Web": "web-" + version },
          body: {
            version, latest: "v0.4.4", outdated: ["hub"],
            machines: [{ id: "", name: "hub", local: true, online: true, version }],
          },
        };
      }
      return { body: {} };
    });
    if (overlay === "dialog") fast.setDialogOpen(true);
    if (overlay === "drawer") fast.getEl("#app").classList.add("has-drawer");
    await fast.ctx.__test.checkUpdates();
    await fast.ctx.__test.runUpdateAll();
    assert.equal(versionPolls, 3);
    assert.equal(fast.getReloaded(), overlay ? 0 : 1, "keep any open overlay mounted");
    assert.equal(fast.toasts.length, 0);
    if (overlay) assert.ok(fast.getUpdateBar(), "show the refresh action while an overlay is open");
  }

  // C5. Auto never reloads, even when the restarting SSE event is skipped or
  // the reconnect outlasts the version probe. A fresh build offers a reload.
  for (const signal of ["restarting", "queued", "none", "timeout"]) {
    let version = "v0.4.3";
    const automatic = createHarness("en-US", async (url) => {
      if (url === "/api/version") {
        return {
          headers: { "X-Calico-Web": "web-" + version },
          body: { version, latest: "v0.4.4", auto_update: true, machines: [] },
        };
      }
      return { body: {} };
    });
    await automatic.ctx.__test.checkUpdates();
    automatic.ctx.__test.connect();
    const es = automatic.getEventSource();
    es.onopen();
    await automatic.ctx.__test.checkUpdates();
    if (signal !== "none") {
      automatic.ctx.__test.syncPendingUpdateFromServer({
        source: "auto", version: "v0.4.4", download_state: "ready",
        state: signal === "queued" ? "queued" : "restarting",
      }, null, { fromSSE: true });
    }
    es.readyState = 0;
    const error = es.onerror();
    assert.equal(automatic.getEl("#conn").classList.contains("off"), false, "a brief drop never flashes the offline dot");
    if (signal !== "timeout") version = "v0.4.4";
    es.readyState = 1;
    es.onopen();
    await error;
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(automatic.ctx.__test.updateFlow.phase, "idle", signal);
    assert.equal(automatic.getReloaded(), 0, signal);
    assert.equal(automatic.toasts.length, 0, signal);
    if (signal !== "timeout") assert.match(automatic.getUpdateBar()?.textContent || "", /reload/i, signal);
  }

  console.log("ALL_QUEUED_UPDATE_AND_AUTO_UPDATE_UI_CONTRACTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("queued update UI contract test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
