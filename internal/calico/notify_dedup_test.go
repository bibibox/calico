package calico

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

// TestNotifySettingsDedupRuntimeContracts locks the phase-1 notification
// dedup at the frontend runtime layer:
//
//	(a) the Settings form no longer renders notify_lark / notify_webhook
//	    controls, and its autosave payload contains only edited form values;
//	(b) the Integrations advanced area is the sole home for those channels and
//	    the ultra-light "Feishu bot is managing pushes" note switches on only
//	    when a Feishu integration reports a connected long connection, in both
//	    Chinese and English;
//	(b2) the minimal "Always notify / 始终推送" switch (#t17167) renders with
//	    the exact restrained bilingual copy, the shared switch markup and the
//	    persisted always_notify aria state;
//	(c) the Settings autosave payload still carries every persisted channel
//	    value (including always_notify) through.
//
// The repo has no JS toolchain, so — like i18n_test.go / v0295_test.go — the
// contract runs the real web/i18n.js + web/app.js inside a Node VM with a
// hand-rolled DOM/fetch shim. Node absent -> skip.
func TestNotifySettingsDedupRuntimeContracts(t *testing.T) {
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
    showModal() { el.open = true; }, close() { el.open = false; },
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

const patchBodies = [];
const fetchStub = async (url, init) => {
  const u = String(url);
  const method = (init && init.method) || "GET";
  let obj = { ok: true };
  if (u === "/api/super/settings") {
    if (method === "PATCH") {
      const patch = JSON.parse(init.body);
      patchBodies.push(patch);
      baseSettings = { ...baseSettings, ...patch };
    }
    obj = { settings: baseSettings };
  } else if (u === "/api/super") {
    obj = {
      router: { status: "idle", alive: true }, workers: [], entries: [], pending: [],
      agents: [], machines: [], peers_summary: { total: 0, active: 0, pending_incoming: 0, enabled: true },
    };
  } else if (u.indexOf("/api/models") === 0) {
    obj = { models: [], efforts: ["low", "medium", "high"] };
  }
  return {
    ok: true, status: 200, statusText: "OK",
    headers: { get: () => null },
    text: async () => JSON.stringify(obj),
    json: async () => obj,
  };
};
let baseSettings = {
  router_kind: "claude", router_args: [], router_model: "", router_effort: "",
  worker_kind: "claude", worker_cwd: "~", worker_model: "", worker_effort: "", worker_machine: "",
  notify_lark: true, notify_webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/regression",
  always_notify: false,
  notify_level: "quiet", reply_chars: 200, stall_minutes: 0, rotate_pct: 50, dream_at: "07:00",
  paused: false, ask_permissions: true,
  morning_brief: { enabled: false, at: "09:00" },
  weekly_review: { enabled: false, day: "mon", at: "09:00" },
  stale_follow: { enabled: false, at: "17:30" },
  proactive_checkin: { enabled: true, start_at: "10:00", end_at: "21:00", interval_hours: 2, prompt: "Check ready goals" },
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/auto", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/auto", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "notify-dedup-uuid" },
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
  "  globalThis.__notifyTest = { settingsHTML, integrationsHTML, mountAppPanelsIfRegistered };\n})();"
);
assert.ok(instrumented !== appSrc, "app.js tail boot marker must be present and instrumented");
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__notifyTest, { createSettingsAutoSaver });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__notifyTest.mountAppPanelsIfRegistered();
const T = ctx.__notifyTest;
const I18n = ctx.CalicoI18n;
assert.ok(I18n && I18n.t, "CalicoI18n must load in the VM");

function ctrl(value, checked) {
  return { value: value, checked: !!checked, dataset: {}, disabled: false, addEventListener() {} };
}
function fakeForm(over) {
  return Object.assign({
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
    morning_brief_enabled: ctrl("", false),
    morning_brief_at: ctrl("09:00"),
    weekly_review_enabled: ctrl("", false),
    weekly_review_day: ctrl("mon"),
    weekly_review_at: ctrl("09:00"),
    stale_follow_enabled: ctrl("", false),
    stale_follow_at: ctrl("17:30"),
    notify_level: ctrl("quiet"),
    paused: ctrl("", false),
    bypass: ctrl("", false),
  }, over || {});
}
async function waitFor(pred, timeoutMs) {
  const start = Date.now();
  while (!pred()) {
    if (Date.now() - start > timeoutMs) throw new Error("timed out waiting for condition");
    await new Promise((r) => setTimeout(r, 10));
  }
}

(async () => {
  // ── (a) Settings page: duplicate channel controls removed; one light jump hint ──
  I18n.setLang("zh");
  let html = T.settingsHTML({ settings: baseSettings, router_dir: "/tmp/r" });
  assert.ok(!html.includes('name="notify_lark"'), "settings must not render the notify_lark checkbox");
  assert.ok(!html.includes('name="notify_webhook"'), "settings must not render the notify_webhook input");
  assert.ok(html.includes('name="notify_level"'), "generic notify_level control must stay in Settings");
  assert.ok(html.includes('data-go-tab="integrations"'), "jump hint must target the Integrations tab");
  assert.ok(html.includes('data-go-adv="1"'), "jump hint must request the advanced fold");
  assert.ok(html.includes("飞书 / Webhook 推送渠道统一在"), "zh jump hint copy missing");
  assert.ok(html.includes("自定义通知与本地脚本（高级）"), "zh hint must name the advanced section");
  assert.ok(!html.includes("用 hub 上的 lark-cli 发飞书消息给你"), "old Settings lark label must be gone");
  assert.ok(!html.includes("飞书 / Lark 机器人或 Slack"), "old Settings webhook help must be gone");
  assert.ok(!html.includes('id="lark-who"'), "Settings lark status span must be gone");

  I18n.setLang("en");
  html = T.settingsHTML({ settings: baseSettings, router_dir: "/tmp/r" });
  assert.ok(!html.includes('name="notify_lark"') && !html.includes('name="notify_webhook"'), "English Settings must also drop channel controls");
  assert.ok(html.includes("Feishu / Lark and webhook push channels are managed in"), "en jump hint copy missing");
  assert.ok(html.includes("Custom notifications &amp; local scripts (advanced)"), "en hint must name the advanced section");
  assert.ok(!html.includes("Send alerts via lark-cli on hub"), "old English Settings lark label must be gone");
  I18n.setLang("zh");

  // ── (b) Advanced area hosts webhook + restored local lark-cli fallback toggle ──
  const payload = (integrations, notify) => ({ integrations: integrations, notify: notify, hook_key: "test-hook" });
  const feishuConnected = [{ kind: "feishu", name: "Feishu", enabled: true, configured: true, health: { state: "connected" } }];

  html = T.integrationsHTML(payload(feishuConnected, { notify_webhook: "https://example/hook", notify_lark: true }));
  assert.ok(html.includes('data-int-adv-lark') && html.includes('aria-checked="true"'), "restored local lark-cli fallback switch must render with persisted aria state");
  assert.ok(html.includes('adv-lark-managed'), "lark-cli managed fallback note must render when Feishu bot WS is connected");
  assert.ok(html.includes('id="int-adv-webhook"') && html.includes("https://example/hook"), "advanced webhook input must keep its value");
  const htmlNoFeishu = T.integrationsHTML(payload([], { notify_webhook: "", notify_lark: false }));
  assert.ok(htmlNoFeishu.includes('data-int-adv-lark') && !htmlNoFeishu.includes('adv-lark-managed'), "lark-cli managed note must stay hidden when Feishu bot WS is not connected");

  // ── (b2) Minimal "Always notify" switch (#t17167): exact restrained copy,
  //         shared switch markup, persisted aria state, bilingual. ──
  html = T.integrationsHTML(payload(feishuConnected, { notify_webhook: "https://example/hook", always_notify: true }));
  assert.ok(html.includes("data-int-adv-always"), "always-notify switch must render in the advanced area");
  assert.ok(html.includes('class="switch" role="switch" aria-checked="true" aria-label="始终推送" data-int-adv-always'),
    "zh always switch must reuse the shared switch markup and reflect always_notify=true");
  assert.ok(html.includes(">始终推送<"), "zh title must be the minimal 始终推送");
  assert.ok(html.includes("Web 在线时也推送"), "zh subtitle must be the one-line Web-active hint");

  html = T.integrationsHTML(payload([], { notify_webhook: "", always_notify: false }));
  assert.ok(html.includes('aria-checked="false" aria-label="始终推送" data-int-adv-always'),
    "always switch must render off (aria-checked=false) when always_notify is false/absent");

  I18n.setLang("en");
  html = T.integrationsHTML(payload(feishuConnected, { always_notify: true }));
  assert.ok(html.includes('class="switch" role="switch" aria-checked="true" aria-label="Always notify" data-int-adv-always'),
    "en always switch aria-label/state missing");
  assert.ok(html.includes(">Always notify<"), "en title must be the minimal Always notify");
  assert.ok(html.includes("Also notify when Web is active"), "en subtitle copy missing");
  I18n.setLang("zh");

  // ── (c) Settings autosave sends only the edited field ──
  const form1 = fakeForm({ notify_level: ctrl("quiet") });
  const saver1 = T.createSettingsAutoSaver(form1, baseSettings);
  form1.notify_level.value = "normal";
  saver1.flush();
  await waitFor(() => patchBodies.length === 1, 2000);
  assert.deepEqual(patchBodies[0], { notify_level: "normal" });

  // Explicit zero values still go over the wire.
  const form2 = fakeForm({ stall_minutes: ctrl("7"), paused: ctrl("", true) });
  const saver2 = T.createSettingsAutoSaver(form2, baseSettings);
  form2.stall_minutes.value = "0";
  form2.paused.checked = false;
  saver2.flush();
  await waitFor(() => patchBodies.length === 2, 2000);
  assert.deepEqual(patchBodies[1], { stall_minutes: 0, paused: false });

  // ── (d) 自动下班时间: hours and minutes from 30 minutes to 24 hours, saved as minutes ──
  const offDuty = (minutes) => {
    const at = (name) => {
      const sel = T.settingsHTML({ settings: { ...baseSettings, off_duty_minutes: minutes }, router_dir: "/tmp/r" }).split('<select name="' + name + '"')[1].split("</select>")[0];
      const opts = [...sel.matchAll(/<option value="(\d+)" (selected)?/g)];
      return { all: opts.map((o) => Number(o[1])), cur: Number(opts.find((o) => o[2])?.[1]) };
    };
    return { h: at("off_duty_h"), m: at("off_duty_m") };
  };
  let od = offDuty(undefined);
  assert.deepEqual([od.h.all.length, od.h.all[24], od.h.cur, od.m.cur, od.m.all], [25, 24, 0, 30, [30, 45]], "30 minutes by default, and at least");
  od = offDuty(135);
  assert.deepEqual([od.h.cur, od.m.cur, od.m.all], [2, 15, [0, 15, 30, 45]]);
  od = offDuty(1440);
  assert.deepEqual([od.h.cur, od.m.cur, od.m.all], [24, 0, [0]], "24 hours at most");
  // ── (e) 每天做梦: any whole hour or off, and a time set elsewhere stays picked ──
  const dream = (at) => {
    const sel = T.settingsHTML({ settings: { ...baseSettings, dream_at: at }, router_dir: "/tmp/r" }).split('<select name="dream_at"')[1].split("</select>")[0];
    const opts = [...sel.matchAll(/<option value="([^"]+)" (selected)?/g)];
    return { all: opts.map((o) => o[1]), cur: opts.filter((o) => o[2]).map((o) => o[1]) };
  };
  const wholeHours = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, "0") + ":00");
  assert.deepEqual(dream(undefined), { all: [...wholeHours, "off"], cur: ["04:00"] });
  assert.deepEqual(dream("23:00").cur, ["23:00"]);
  assert.deepEqual(dream("off"), { all: [...wholeHours, "off"], cur: ["off"] });
  assert.deepEqual([dream("03:30").cur, dream("03:30").all.length, dream("03:30").all[4]], [["03:30"], 26, "03:30"]);
  const form3 = fakeForm({ off_duty_h: ctrl("0"), off_duty_m: ctrl("30") });
  const saver3 = T.createSettingsAutoSaver(form3, baseSettings);
  form3.off_duty_h.value = "2";
  form3.off_duty_m.value = "15";
  saver3.flush();
  await waitFor(() => patchBodies.length === 3, 2000);
  assert.deepEqual(patchBodies[2], { off_duty_minutes: 135 });

  // Let the fire-and-forget post-save refresh chain (renderSide/renderTarget) settle.
  await new Promise((r) => setTimeout(r, 100));
  assert.deepEqual(unhandled, [], "no unhandled VM promise rejections: " + unhandled.join("\n"));
  console.log("OK: notify dedup runtime contracts (settings passthrough + bilingual managed note) passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("notify dedup runtime contracts failed: %v\n%s", err, string(out))
	}
}

// TestSettingsSavePreservesNotifyChannels is the HTTP-layer counterpart of the
// frontend passthrough contract. superSaveSettings replaces the whole Settings
// struct (ns := *body.Settings), so the fixed Settings page must send the
// persisted notify_lark / notify_webhook values back instead of omitting
// them. This test drives the real mux with the same harness as the pending API
// tests: configure channels through the advanced-section shape (full-struct
// spread), then emulate the Settings page's GET -> mutate notify_level ->
// POST round trip and assert the channels survive.
func TestSettingsSavePreservesNotifyChannels(t *testing.T) {
	t.Parallel()
	_, _, call := newPendingTestEnv(t)

	getSettings := func() Settings {
		t.Helper()
		rec := call(http.MethodGet, "/api/super/settings", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Settings Settings `json:"settings"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode settings: %v", err)
		}
		return env.Settings
	}
	saveSettings := func(s Settings) {
		t.Helper()
		rec := call(http.MethodPost, "/api/super/settings", map[string]any{"settings": s})
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
		}
	}

	const webhook = "https://open.feishu.cn/open-apis/bot/v2/hook/notify-dedup-regression"

	// 1) Advanced section is the sole home: save webhook + always_notify
	//    each as a full-struct spread (mirrors the app.js handlers).
	cur := getSettings()
	cur.NotifyWebhook = webhook
	cur.AlwaysNotify = true
	saveSettings(cur)

	got := getSettings()
	if !got.AlwaysNotify {
		t.Fatal("advanced always_notify switch did not persist always_notify=true")
	}
	if got.NotifyWebhook != webhook {
		t.Fatalf("notify_webhook = %q, want %q", got.NotifyWebhook, webhook)
	}

	// 2) Settings page autosave: the form only changes notify_level; the fixed
	//    collect() passes the channel values through from the GET base.
	base := getSettings()
	base.NotifyLevel = "normal"
	saveSettings(base)

	after := getSettings()
	if after.NotifyLevel != "normal" {
		t.Fatalf("notify_level = %q, want normal", after.NotifyLevel)
	}
	if !after.AlwaysNotify {
		t.Fatal("Settings save cleared always_notify — frontend must passthrough the persisted value")
	}
	if after.NotifyWebhook != webhook {
		t.Fatalf("Settings save changed/cleared notify_webhook = %q, want %q", after.NotifyWebhook, webhook)
	}

	// 3) Lock the whole-struct replacement semantics that make the passthrough
	//    mandatory: a client POSTing zero channel values does replace them.
	zero := getSettings()
	zero.AlwaysNotify = false
	zero.NotifyWebhook = ""
	saveSettings(zero)
	cleared := getSettings()
	if cleared.AlwaysNotify || cleared.NotifyWebhook != "" {
		t.Fatalf("zero-value full struct should replace channels: always_notify=%v notify_webhook=%q", cleared.AlwaysNotify, cleared.NotifyWebhook)
	}
}
