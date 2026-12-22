package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeishuOnboardRegionFold(t *testing.T) {
	t.Parallel()

	intJSBytes, err := os.ReadFile(filepath.Join("js", "07b-integrations.js"))
	if err != nil {
		t.Fatalf("read web/js/07b-integrations.js: %v", err)
	}
	cssBytes, err := os.ReadFile(filepath.Join("css", "04-integrations.css"))
	if err != nil {
		t.Fatalf("read web/css/04-integrations.css: %v", err)
	}
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}

	intJS := string(intJSBytes)
	cssSrc := string(cssBytes)
	i18nJS := string(i18nBytes)

	// 1. Static source, CSS, i18n guardrails.
	for _, banned := range []string{"data-fs-swap-region", "swapRegion", "fs.botDescHelpCn", "fs.botDescHelpIntl"} {
		if strings.Contains(intJS, banned) {
			t.Errorf("web/js/07b-integrations.js should not retain %q", banned)
		}
	}
	if strings.Contains(cssSrc, ".int-onboard-row") {
		t.Error("web/css/04-integrations.css should not retain unused .int-onboard-row rule")
	}
	if !strings.Contains(cssSrc, ".int-manual-fold {\n  border: 1px solid var(--line); border-radius: 12px; background: var(--bg); overflow: clip;\n}") {
		t.Error("web/css/04-integrations.css must keep overflow: clip on .int-manual-fold so expanded <details> is not shrunk by CSS Grid")
	}
	for _, k := range []string{"fs.regionAutoNote", "fs.botDescHelp", "fs.regionLabel", "fs.regionCn", "fs.regionIntl", "fs.obWaitIntl", "fs.obWaitCn"} {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", k, n)
		}
	}
	for _, removed := range []string{"fs.botDescHelpCn", "fs.botDescHelpIntl"} {
		if strings.Contains(i18nJS, `"`+removed+`":`) {
			t.Errorf("web/i18n.js should not retain dead key %q", removed)
		}
	}

	// 2. Runtime Node VM behavioral checks against real web/app.js + web/app-panels.js + web/i18n.js.
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = path.resolve(process.cwd(), "..");
const bundle = require(path.join(root, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(root);
const panelsSrc = bundle.readWebAppPanelsJS(root);
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => x && s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => {
      const on = f === undefined ? !s.has(x) : !!f;
      if (on) s.add(x); else s.delete(x);
      return on;
    },
    contains: (x) => s.has(x),
  };
}

function makeEl(id = "") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", _innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", dataset: {},
    style: { setProperty() {}, removeProperty() {} },
    classList: makeClassList(),
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, offsetWidth: 400, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    get innerHTML() { return el._innerHTML; },
    set innerHTML(v) { el._innerHTML = String(v); },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const list = listeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    clearListeners() { listeners.clear(); },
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
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
    showModal() { el.open = true; },
    close() { el.open = false; el.dispatch("close"); },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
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

// Parse lightweight interactive buttons/details from #int-modal-body innerHTML so
// renderFeishuIntModal's real querySelector/querySelectorAll bindings execute end-to-end.
const modalBody = getEl("#int-modal-body");
const intModal = getEl("#int-modal");
let dynamicById = new Map();
let dynamicQsa = { "[data-fs-region]": [], "[data-fs-ob-mode]": [], 'input[name="fs_ob_avatar"]': [] };

function rebuildModalControls(html) {
  dynamicById = new Map();
  dynamicQsa = { "[data-fs-region]": [], "[data-fs-ob-mode]": [], 'input[name="fs_ob_avatar"]': [] };

  const idRe = /\bid="([^"]+)"/g;
  let m;
  while ((m = idRe.exec(html))) {
    const id = m[1];
    if (!dynamicById.has(id)) {
      const node = makeEl("#" + id);
      if (id === "fs-manual-fold") {
        node.open = /<details[^>]*\bid="fs-manual-fold"[^>]*\bopen\b/.test(html);
      }
      dynamicById.set(id, node);
    }
  }
  const regionRe = /<button\b([^>]*\bdata-fs-region="(cn|intl)"[^>]*)>/g;
  while ((m = regionRe.exec(html))) {
    const btn = makeEl("btn-region-" + m[2]);
    btn.dataset = { fsRegion: m[2] };
    btn.className = /\bclass="([^"]*)"/.exec(m[1])?.[1] || "";
    btn.setAttribute("aria-pressed", /\baria-pressed="([^"]*)"/.exec(m[1])?.[1] || "");
    dynamicQsa["[data-fs-region]"].push(btn);
  }
  const modeRe = /<button\b([^>]*\bdata-fs-ob-mode="(create|existing)"[^>]*)>/g;
  while ((m = modeRe.exec(html))) {
    const btn = makeEl("btn-mode-" + m[2]);
    btn.dataset = { fsObMode: m[2] };
    btn.className = /\bclass="([^"]*)"/.exec(m[1])?.[1] || "";
    btn.setAttribute("aria-pressed", /\baria-pressed="([^"]*)"/.exec(m[1])?.[1] || "");
    dynamicQsa["[data-fs-ob-mode]"].push(btn);
  }
}

Object.defineProperty(modalBody, "innerHTML", {
  get() { return modalBody._innerHTML; },
  set(v) {
    modalBody._innerHTML = String(v);
    rebuildModalControls(modalBody._innerHTML);
  },
});

const modalFoot = getEl("#int-modal-foot");
let footById = new Map();
Object.defineProperty(modalFoot, "innerHTML", {
  get() { return modalFoot._innerHTML; },
  set(v) {
    modalFoot._innerHTML = String(v);
    footById = new Map();
    const idRe = /\bid="([^"]+)"/g;
    let m;
    while ((m = idRe.exec(modalFoot._innerHTML))) {
      footById.set(m[1], makeEl("#" + m[1]));
    }
  },
});

intModal.querySelectorAll = (sel) => dynamicQsa[sel] || [];

for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

const storage = new Map();
const fetchLog = [];
const intervals = [];
let nextOnboardGet = { state: "idle" };
let nextOnboardPost = null;

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => dynamicById.get(id) || footById.get(id) || getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return intModal.open ? intModal : null;
    if (sel.startsWith("#")) {
      const id = sel.slice(1);
      if (dynamicById.has(id)) return dynamicById.get(id);
      if (footById.has(id)) return footById.get(id);
      if (id === "fs-manual-fold" || id === "fs-swap-panel" || id === "fs-ob-start-btn" || id === "fs-ob-repair-btn" || id === "fs-swap-toggle-btn" || id === "fs-ob-persona-toggle" || id === "fs-ob-cancel-btn" || id === "fs-save-btn") {
        return null;
      }
    }
    return getEl(sel);
  },
  querySelectorAll: () => [],
  addEventListener() {},
  removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy,
  setTimeout: () => 0, clearTimeout() {},
  setInterval: (fn, ms) => { const id = intervals.length + 1; intervals.push({ id, fn, ms, cleared: false }); return id; },
  clearInterval: (id) => { const it = intervals.find((x) => x.id === id); if (it) it.cleared = true; },
  queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/auto?tab=integrations", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/auto?tab=integrations", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "feishu-region-fold-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init) => {
    const method = init?.method || (init?.body ? "POST" : "GET");
    const body = init?.body ? JSON.parse(init.body) : null;
    fetchLog.push({ url: String(url), method, body });
    if (String(url) === "/api/super/integrations/feishu/onboard") {
      if (method === "DELETE") return { ok: true, status: 200, json: async () => ({ ok: true, state: "idle" }) };
      if (method === "POST") {
        const res = nextOnboardPost || {
          session_id: "ob-1", state: "waiting", mode: body.mode || "create", region: body.region || "cn",
          client_id: body.client_id || "", url: "https://open.feishu.cn/page/launcher?user_code=TEST-1",
          user_code: "TEST-1", qr_data_url: "data:image/png;base64,iVBORw0KGgo=", expire_in: 600, remaining_sec: 600,
        };
        return { ok: true, status: 200, json: async () => res };
      }
      return { ok: true, status: 200, json: async () => nextOnboardGet };
    }
    if (String(url) === "/api/super/integrations/feishu") {
      return { ok: true, status: 200, json: async () => ({ ok: true }) };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setIntPayload: (p) => { intPayload = p; }, getDraft: () => intModalDraft, mountAppPanelsIfRegistered, openIntModal };\n})();"
);
vm.runInContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();

function extractSection(html, startMarker, endMarker) {
  const i = html.indexOf(startMarker);
  assert.ok(i >= 0, "missing section start: " + startMarker);
  const j = html.indexOf(endMarker, i);
  assert.ok(j > i, "missing section end: " + endMarker);
  return html.slice(i, j + endMarker.length);
}

(async () => {
  const T = ctx.__test;
  const flush = () => new Promise((r) => setImmediate(r));

  // ── Case 1: Unconfigured Feishu modal (ZH)
  const unconfiguredItem = {
    kind: "feishu",
    name: "飞书机器人",
    subtitle: "长连接双向对话 · 零公网门槛",
    configured: false,
    enabled: false,
    secret_set: false,
    config: { region: "cn" },
    health: { state: "unconfigured" },
    extra: { pairing: { active: false } },
  };
  T.setIntPayload({ integrations: [unconfiguredItem] });
  await T.openIntModal("feishu");
  await flush();

  const html1 = modalBody.innerHTML;
  const wizard1 = extractSection(html1, '<section class="int-onboard-card"', "</section>");
  const manual1 = extractSection(html1, '<details class="int-manual-fold"', "</details>");

  assert.ok(!wizard1.includes("data-fs-region"), "wizard must NOT show region toggle buttons");
  assert.ok(!wizard1.includes("data-fs-swap-region"), "wizard must NOT show swap region buttons");
  assert.ok(wizard1.includes("自动识别飞书 / Lark 账号域"), "wizard must show concise auto-detect domain note");
  assert.ok(wizard1.includes('data-fs-ob-mode="create"') && wizard1.includes('data-fs-ob-mode="existing"'), "wizard must keep create/existing mode selector");

  assert.ok(manual1.includes('data-fs-region="cn"') && manual1.includes('data-fs-region="intl"'), "manual fold MUST include Feishu/Lark region selector");
  assert.equal(dynamicQsa["[data-fs-region]"].length, 2, "exactly 2 region buttons live inside manual fold");
  assert.equal(dynamicQsa["[data-fs-region]"][0].getAttribute("aria-pressed"), "true");
  assert.equal(dynamicQsa["[data-fs-region]"][1].getAttribute("aria-pressed"), "false");

  // Open persona tweak -> verify unified 120-char Feishu/Lark desc help
  dynamicById.get("fs-ob-persona-toggle").click();
  assert.ok(modalBody.innerHTML.includes("上限 120 字（飞书 / Lark 通用）。"), "persona desc help must show unified 120-char Feishu/Lark copy");
  assert.ok(modalBody.innerHTML.includes('maxlength="32"') && modalBody.innerHTML.includes('maxlength="120"'), "persona limits stay at CN-safe 32/120 bounds");

  // Open manual fold and select 海外 Lark -> fold stays open & draft.region becomes intl
  const foldEl = dynamicById.get("fs-manual-fold");
  foldEl.open = true;
  foldEl.dispatch("toggle");
  dynamicQsa["[data-fs-region]"][1].click();
  assert.equal(T.getDraft().region, "intl", "clicking Lark inside manual fold updates d.region to intl");
  assert.equal(T.getDraft().manualOpen, true, "toggling manual region keeps manual fold open");
  assert.equal(dynamicQsa["[data-fs-region]"][1].getAttribute("aria-pressed"), "true");

  // Start one-click onboarding -> MUST send region="cn" (auto-detect), NOT manual fold's "intl"
  fetchLog.length = 0;
  dynamicById.get("fs-ob-start-btn").click();
  await flush();
  const onboardPost1 = fetchLog.find((x) => x.url === "/api/super/integrations/feishu/onboard" && x.method === "POST");
  assert.ok(onboardPost1, "expected POST /api/super/integrations/feishu/onboard");
  assert.equal(onboardPost1.body.region, "cn", "one-click onboard must always initiate from default cn domain for auto-detect");

  // Simulate domain_switched -> intl poll response
  nextOnboardGet = {
    session_id: "ob-1", state: "domain_switched", mode: "create", region: "intl",
    url: "https://open.feishu.cn/page/launcher?user_code=TEST-1",
    user_code: "TEST-1", qr_data_url: "data:image/png;base64,iVBORw0KGgo=", expire_in: 600, remaining_sec: 540,
  };
  const pollInterval = intervals.filter((x) => !x.cleared && x.ms === 2000).pop();
  assert.ok(pollInterval, "expected 2000ms onboard poll interval");
  await pollInterval.fn();
  await flush();
  assert.ok(modalBody.innerHTML.includes("int-onboard-status is-switched"), "domain_switched state applies is-switched class");
  assert.ok(modalBody.innerHTML.includes("检测到海外 Lark 账号，已自动切至 Lark 域等待确认"), "domain_switched displays Lark switch status");

  // Cancel onboarding -> manual d.region must NOT have been wiped
  dynamicById.get("fs-ob-cancel-btn").click();
  await flush();
  assert.equal(T.getDraft().region, "intl", "cancelling onboard preserves manual fold region selection");

  // Save manual credentials -> persists region="intl"
  T.getDraft().app_id = "cli_manual_intl";
  T.getDraft().app_secret = "sec_manual_intl";
  T.getDraft().manualOpen = true;
  dynamicById.get("fs-manual-fold").open = true;
  dynamicById.get("fs-manual-fold").dispatch("toggle");
  fetchLog.length = 0;
  footById.get("fs-save-btn").click();
  await flush();
  const saveReq = fetchLog.find((x) => x.url === "/api/super/integrations/feishu" && x.method === "POST");
  assert.ok(saveReq, "expected manual save POST");
  assert.equal(saveReq.body.config.region, "intl", "manual save persists selected intl region");

  // ── Case 2: Configured Lark bot (region="intl") + Swap wizard + Repair
  nextOnboardGet = { state: "idle" };
  const configuredLarkItem = {
    kind: "feishu",
    name: "飞书机器人",
    subtitle: "长连接双向对话 · 零公网门槛",
    configured: true,
    enabled: true,
    secret_set: true,
    config: { region: "intl", app_id: "cli_configured_lark", allow_open_id: "ou_lark_1" },
    health: { state: "connected" },
    extra: { pairing: { active: false } },
  };
  T.setIntPayload({ integrations: [configuredLarkItem] });
  await T.openIntModal("feishu");
  await flush();

  assert.equal(T.getDraft().region, "intl");
  assert.equal(dynamicQsa["[data-fs-region]"].length, 2, "configured modal retains region selector in credentials section");
  assert.equal(dynamicQsa["[data-fs-region]"][1].getAttribute("aria-pressed"), "true");

  // Expand "更换机器人" swap wizard
  dynamicById.get("fs-swap-toggle-btn").click();
  const swapHtml = modalBody.innerHTML;
  const swapPanel = extractSection(swapHtml, '<section class="int-onboard-card int-swap-card" id="fs-swap-panel"', "</section>");
  assert.ok(!swapPanel.includes("data-fs-region") && !swapPanel.includes("data-fs-swap-region"), "swap wizard must NOT show region selector");
  assert.ok(swapPanel.includes("自动识别飞书 / Lark 账号域"), "swap wizard shows auto-detect note");
  assert.equal(T.getDraft().region, "intl", "opening swap wizard preserves configured intl region");

  // Persona edit inside swap wizard still enforces CN-safe 32/120 limits even when existing bot is intl
  dynamicById.get("fs-ob-persona-toggle").click();
  assert.ok(modalBody.innerHTML.includes('maxlength="32"') && modalBody.innerHTML.includes('maxlength="120"'), "swap persona limits stay 32/120 so auto-detect works for both CN and Lark");

  // Start swap -> sends region="cn" (auto-detect) and does NOT clobber configured d.region
  fetchLog.length = 0;
  dynamicById.get("fs-ob-start-btn").click();
  await flush();
  const swapPost = fetchLog.find((x) => x.url === "/api/super/integrations/feishu/onboard" && x.method === "POST");
  assert.ok(swapPost, "expected swap POST");
  assert.equal(swapPost.body.region, "cn", "swap wizard must initiate from default cn domain");
  assert.equal(T.getDraft().region, "intl", "starting swap must not overwrite configured bot region");

  // Collapse swap -> cancels swap cleanly and keeps configured region="intl"
  dynamicById.get("fs-swap-toggle-btn").click();
  await flush();
  assert.equal(T.getDraft().swapOpen, false);
  assert.equal(T.getDraft().region, "intl", "cancelling swap must preserve configured intl region");

  // Click repair ("一键补齐权限/回调") -> targets existing configured app's region="intl"
  fetchLog.length = 0;
  dynamicById.get("fs-ob-repair-btn").click();
  await flush();
  const repairPost = fetchLog.find((x) => x.url === "/api/super/integrations/feishu/onboard" && x.method === "POST");
  assert.ok(repairPost, "expected repair POST");
  assert.equal(repairPost.body.region, "intl", "repair should preserve existing app's configured region");
  assert.equal(repairPost.body.mode, "existing");
  assert.equal(repairPost.body.client_id, "cli_configured_lark");

  // ── Case 3: English i18n parity
  ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
  nextOnboardGet = { state: "idle" };
  T.setIntPayload({ integrations: [unconfiguredItem] });
  await T.openIntModal("feishu");
  await flush();
  assert.ok(modalBody.innerHTML.includes("Auto-detects Feishu / Lark domain"), "EN wizard displays auto-detect note");
  dynamicById.get("fs-ob-persona-toggle").click();
  assert.ok(modalBody.innerHTML.includes("Up to 120 chars (Feishu &amp; Lark)."), "EN persona desc help matches unified copy");

  console.log("feishu-onboard-region-fold OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("feishu onboard region fold VM test failed: %v\n%s", err, string(out))
	}
}
