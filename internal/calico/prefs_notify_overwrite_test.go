package calico

import (
	"path/filepath"
	"testing"
)

// TestPrefsNotifySaveSurvivesSettingsAutosave locks the cross-panel notification
// contract at the frontend runtime layer:
//
//	(1) #/prefs 「通知与渠道」 saves notify_level (and 自动化 → 接入 saves
//	    notify_webhook / always_notify) while the 「Calico 与派活」
//	    panel's createSettingsAutoSaver closure still holds the render-time base
//	    snapshot;
//	(2) its later autosave includes only the edited fields, keeping the
//	    notification changes and allowing a second edit during the save.
//
// The repo has no JS toolchain, so — like notify_dedup_test.go — the contract
// runs the real web/i18n.js + bundled web/js/*.js inside a Node VM with a
// hand-rolled DOM/fetch shim and drives the real #prefs-body / #auto-body
// listeners. Node absent -> skip.
func TestPrefsNotifySaveSurvivesSettingsAutosave(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const bundle = require("./scripts/web-bundle.cjs");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();

const unhandled = [];
process.on("unhandledRejection", (err) => {
  unhandled.push(err && err.stack ? String(err.stack) : String(err));
});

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
function makeEl(id = "") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 1200, clientHeight: 600,
    scrollWidth: 400, clientWidth: 400, offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, force) { const on = force === undefined ? !attrs.has(k) : !!force; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  title: "Calico",
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

// ── A tiny settings server that merges fields and can delay a PATCH response ──
let serverSettings = {
  router_kind: "claude", router_args: [], router_model: "", router_effort: "",
  worker_kind: "claude", worker_cwd: "~", worker_model: "", worker_effort: "", worker_machine: "",
  notify_lark: false, notify_webhook: "", always_notify: false,
  notify_level: "quiet", reply_chars: 200, stall_minutes: 0, rotate_pct: 50, dream_at: "07:00",
  paused: false, ask_permissions: true,
  morning_brief: { enabled: false, at: "09:00" },
  weekly_review: { enabled: false, day: "mon", at: "09:00" },
  stale_follow: { enabled: false, at: "17:30" },
  proactive_checkin: { enabled: true, start_at: "10:00", end_at: "21:00", interval_hours: 2 },
};
const patchBodies = [];
let delayResponse = null;
const fetchStub = async (url, init) => {
  const u = String(url);
  const method = (init && init.method) || "GET";
  let obj = { ok: true };
  if (u === "/api/super/settings") {
    if (method === "PATCH") {
      const body = JSON.parse(init.body);
      patchBodies.push(body);
      serverSettings = { ...serverSettings, ...body };
      obj = { settings: serverSettings };
      if (delayResponse && body.reply_chars !== undefined) await delayResponse;
    } else if (method === "GET") {
      obj = { settings: serverSettings };
    } else {
      throw new Error("unexpected settings method " + method);
    }
  } else if (u === "/api/super") {
    obj = {
      router: { status: "idle", alive: true }, workers: [], entries: [], pending: [],
      agents: [], machines: [], peers_summary: { total: 0, active: 0, pending_incoming: 0, enabled: true },
    };
  } else if (u.indexOf("/api/models") === 0) {
    obj = { models: [], efforts: ["low", "medium", "high"] };
  } else if (u.indexOf("/api/auto") === 0 || u.indexOf("/api/super/integrations") === 0) {
    obj = { integrations: [], notify: serverSettings, hook_key: "test-hook", routines: [], inbox: {}, peers: { enabled: true, peers: [] } };
  }
  return {
    ok: true, status: 200, statusText: "OK",
    headers: { get: () => null },
    text: async () => JSON.stringify(obj),
    json: async () => obj,
  };
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout: (fn) => { try { fn(); } catch (e) { unhandled.push("timer: " + String(e && e.stack || e)); } return 1; },
  clearTimeout() {}, setInterval: () => 1, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/prefs", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/prefs", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "prefs-notify-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: fetchStub,
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__prefsNotifyTest = { settingsCalicoHTML, mountAppPanelsIfRegistered };\n})();"
);
assert.ok(instrumented !== appSrc, "app.js tail boot marker must be present and instrumented");
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__prefsNotifyTest, { createSettingsAutoSaver });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__prefsNotifyTest.mountAppPanelsIfRegistered();
const T = ctx.__prefsNotifyTest;
assert.ok(T && T.createSettingsAutoSaver && T.settingsCalicoHTML, "instrumented exports missing");

function ctrl(value, checked) {
  return { value: value, checked: !!checked, dataset: {}, disabled: false, addEventListener() {} };
}
// The 「Calico 与派活」 panel (#prefs-settings-form) renders router/worker + other
// sections only.
function prefsForm() {
  return {
    isConnected: true,
    querySelector: () => null,
    router_kind: ctrl("claude"),
    router_args: ctrl(""),
    router_model: ctrl(""),
    router_effort: ctrl(""),
    worker_kind: ctrl("claude"),
    worker_cwd: ctrl("~"),
    worker_model: ctrl(""),
    worker_effort: ctrl(""),
    worker_machine: ctrl(""),
    reply_chars: ctrl("200"),
    stall_minutes: ctrl("0"),
    rotate_pct: ctrl("50"),
    dream_at: ctrl("07:00"),
    paused: ctrl("", false),
    bypass: ctrl("", false),
  };
}
function fakeBtn(attr) {
  const t = {
    dataset: {}, disabled: false, classList: makeClassList(),
    hasAttribute: (k) => k === attr,
    getAttribute: () => "false",
    setAttribute() {}, removeAttribute() {},
    closest: (sel) => (sel === "button" ? t : null),
    querySelector: () => null, remove() {}, focus() {},
  };
  return t;
}
async function waitFor(pred, what, timeoutMs = 3000) {
  const start = Date.now();
  while (!pred()) {
    if (Date.now() - start > timeoutMs) throw new Error("timed out waiting for " + what);
    await new Promise((r) => setTimeout(r, 10));
  }
}
(async () => {
  // ── 0) The prefs Calico panel renders without a notify control ──
  const calicoHtml = T.settingsCalicoHTML({ settings: serverSettings, router_dir: "/tmp/r" });
  assert.ok(calicoHtml.includes('id="prefs-settings-form"'), "prefs Calico panel must render #prefs-settings-form");
  assert.ok(!calicoHtml.includes('name="notify_level"'), "prefs Calico panel must not own a notify_level control");

  // ── 1) notify_level: #/prefs 「通知与渠道」 save, then a Calico-panel autosave ──
  const snapshot1 = JSON.parse(JSON.stringify(serverSettings));
  const form1 = prefsForm();
  const saver1 = T.createSettingsAutoSaver(form1, snapshot1);

  const prefsBody = doc.querySelector("#prefs-body");
  prefsBody.dispatch("change", { target: { id: "prefs-notify-level", value: "normal" } });
  await waitFor(() => serverSettings.notify_level === "normal", "prefs notify_level save");
  assert.deepEqual(patchBodies[0], { notify_level: "normal" });

  let resumeResponse;
  delayResponse = new Promise((resolve) => { resumeResponse = resolve; });
  form1.reply_chars.value = "321";
  saver1.flush();
  await waitFor(() => patchBodies.length === 2, "first Calico panel save");
  assert.deepEqual(patchBodies[1], { reply_chars: 321 });
  form1.reply_chars.value = "200";
  saver1.flush();
  assert.equal(patchBodies.length, 2, "the second edit waits for the first save");
  delayResponse = null;
  resumeResponse();
  await waitFor(() => patchBodies.length === 3, "queued Calico panel save");
  assert.deepEqual(patchBodies[2], { reply_chars: 200 });
  assert.equal(serverSettings.notify_level, "normal", "server must still hold notify_level=normal");

  // ── 2) Channels: 自动化 → 接入 saves, then a Calico-panel autosave ──
  const snapshot2 = JSON.parse(JSON.stringify(serverSettings));
  const form2 = prefsForm();
  const saver2 = T.createSettingsAutoSaver(form2, snapshot2);

  const autoBody = doc.querySelector("#auto-body");
  const WEBHOOK = "https://open.feishu.cn/open-apis/bot/v2/hook/prefs-notify-regression";
  doc.querySelector("#int-adv-webhook").value = WEBHOOK;
  autoBody.dispatch("click", { target: fakeBtn("data-int-adv-save") });
  await waitFor(() => serverSettings.notify_webhook === WEBHOOK, "integrations webhook save");

  autoBody.dispatch("click", { target: fakeBtn("data-int-adv-always") });
  await waitFor(() => serverSettings.always_notify === true, "integrations always_notify save");

  const before2 = patchBodies.length;
  form2.stall_minutes.value = "7";
  saver2.flush();
  await waitFor(() => patchBodies.length > before2, "Calico panel autosave after channel saves");
  assert.deepEqual(patchBodies.slice(before2 - 2), [{ notify_webhook: WEBHOOK }, { always_notify: true }, { stall_minutes: 7 }]);
  assert.equal(serverSettings.notify_webhook, WEBHOOK, "server must still hold the webhook");
  assert.equal(serverSettings.always_notify, true, "server must still hold always_notify=true");

  // ── 3) A saver bound AFTER the saves must not regress them either ──
  const form3 = prefsForm();
  const saver3 = T.createSettingsAutoSaver(form3, JSON.parse(JSON.stringify(serverSettings)));
  const before3 = patchBodies.length;
  form3.dream_at.value = "02:00";
  saver3.flush();
  await waitFor(() => patchBodies.length > before3, "fresh saver autosave");
  assert.deepEqual(patchBodies[before3], { dream_at: "02:00" });

  // ── 4) A detached form skips saving ──
  const form4 = prefsForm();
  const saver4 = T.createSettingsAutoSaver(form4, JSON.parse(JSON.stringify(serverSettings)));
  form4.isConnected = false;
  form4.reply_chars.value = "321";
  const before4 = patchBodies.length;
  saver4.flush();
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(patchBodies.length, before4, "a detached form must not autosave");

  // Let the fire-and-forget post-save refresh chains settle.
  await new Promise((r) => setTimeout(r, 150));
  assert.deepEqual(unhandled, [], "no unhandled VM promise rejections: " + unhandled.join("\n"));
  console.log("OK: prefs/integrations notify saves survive Calico-panel autosave");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("prefs notify overwrite contract failed: %v\n%s", err, string(out))
	}
}
