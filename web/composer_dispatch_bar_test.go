package web

import (
	"os"
	"strings"
	"testing"
)

// TestComposerDispatchBarAndQuotaUnification verifies the opt-in composer
// temporary dispatch override capsule, adjacent dispatch-target quota %,
// cross-device ui_prefs default-off toggle, native quota popover trigger, and
// low-quota alert unification (preventing duplicate composer quota alerts).
func TestComposerDispatchBarAndQuotaUnification(t *testing.T) {
	t.Parallel()

	indexBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	quotaCSSBytes, err := os.ReadFile("quota.css")
	if err != nil {
		t.Fatalf("read web/quota.css: %v", err)
	}
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}

	indexHTML := string(indexBytes)
	quotaCSS := string(quotaCSSBytes)
	i18nJS := string(i18nBytes)

	// 1. Static markup, CSS, and i18n guardrails.
	for _, want := range []string{
		`<div class="chips is-collapsed" id="t-bar" hidden>`,
		`id="t-toggle" aria-expanded="false" aria-controls="t-controls"`,
		`id="t-toggle-lbl" data-i18n="calico.dispatchDefault"`,
		`<div class="dispatch-controls" id="t-controls" hidden>`,
		`id="t-machine"`,
		`id="t-kind"`,
		`id="t-model"`,
		`id="t-effort"`,
		`id="t-reset"`,
		`class="dispatch-quota" id="t-quota" aria-controls="quota-popover" aria-expanded="false" hidden`,
		`class="cbar-quota-alert" id="super-quota-alert" aria-controls="quota-popover" aria-expanded="false" hidden`,
	} {
		if !strings.Contains(indexHTML, want) {
			t.Errorf("web/index.html missing expected dispatch-bar markup %q", want)
		}
	}
	for _, want := range []string{
		".dispatch-quota {",
		"border: 0;",
		"background: transparent;",
		"box-shadow: none;",
		"font-variant-numeric: tabular-nums;",
		".dispatch-quota.is-low {",
		".dispatch-quota.is-exhausted {",
		".dispatch-quota:not([hidden]) {",
		"@media (max-width: 375px) {",
	} {
		if !strings.Contains(quotaCSS, want) {
			t.Errorf("web/quota.css missing expected .dispatch-quota rule %q", want)
		}
	}
	for _, key := range []string{
		"prefs.composerDispatchBar",
		"prefs.composerDispatchBarSub",
		"calico.dispatchDefault",
		"calico.dispatchReset",
		"calico.dispatchChosen",
		"quota.composerClickHint",
	} {
		if n := strings.Count(i18nJS, `"`+key+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", key, n)
		}
	}

	// 2. End-to-end runtime VM tests against the web bundle.
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const rootDir = path.resolve("..");
const webBundle = require(path.join(rootDir, "scripts", "web-bundle.cjs"));
const webAppSrc = webBundle.readWebAppJS(rootDir);
const webPanelsSrc = webBundle.readWebAppPanelsJS(rootDir);
const webQuotaSrc = fs.readFileSync("quota.js", "utf8");
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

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
    toString: () => [...s].join(" "),
  };
}

function makeEnv(label, appSrc, panelsSrc, quotaSrc) {
  const nowMs = Date.parse("2026-12-10T10:00:00Z");
  class FixedDate extends Date {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
  }

  let narrowViewport = false;
  let focusedEl = null;
  const storage = new Map();
  const fetchCalls = [];
  const bySel = new Map();

  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map(), styles = new Map(), listeners = new Map();
    let popOpen = false;
    let rect = { left: 96, right: 140, top: 740, bottom: 764, width: 44, height: 24 };
    const defaultHidden = new Set(["#t-bar", "#t-controls", "#t-reset", "#t-quota", "#super-quota-alert"]);
    const el = {
      id: id.startsWith("#") ? id.slice(1) : id,
      tagName, localName: tagName.toLowerCase(), nodeType: 1,
      textContent: "", innerHTML: "", title: "", value: "", href: "",
      hidden: defaultHidden.has(id),
      disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      isConnected: true, offsetParent: {}, offsetWidth: 400, offsetHeight: 40,
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, scrollWidth: 400, clientWidth: 400,
      dataset: {}, children: [], options: [], selectedOptions: [],
      classList: makeClassList(),
      _qs: {}, _qsa: {},
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
        left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
      },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const l = listeners.get(type);
        if (!l) return;
        const i = l.indexOf(fn);
        if (i >= 0) l.splice(i, 1);
      },
      dispatch(type, ev = {}) {
        const e = {
          type, target: el, currentTarget: el, button: 0, isPrimary: true, pointerType: "mouse",
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          stopImmediatePropagation() {},
          composedPath: () => [el],
          ...ev,
        };
        for (const fn of (listeners.get(type) || []).slice()) fn(e);
        return e;
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      matches(sel) { return sel === ":popover-open" ? popOpen : false; },
      showPopover() {
        popOpen = true;
        el.dispatch("toggle", { newState: "open", oldState: "closed" });
      },
      hidePopover() {
        popOpen = false;
        el.dispatch("toggle", { newState: "closed", oldState: "open" });
      },
      getBoundingClientRect() { return el.hidden ? { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0 } : rect; },
      setRect(r) { rect = r; },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        if (sel.includes('data-dispatch-bar-pref="enabled"')) return el._qs[sel] || null;
        const c = makeEl(sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      closest() { return null; },
      contains(t) { return t === el; },
      append() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, remove() {}, after() {},
      focus() { focusedEl = el; }, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
    };
    return el;
  }

  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const tag = sel.includes("input") ? "INPUT" : sel.includes("textarea") ? "TEXTAREA" : "DIV";
      const el = makeEl(sel, tag);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };

  getEl("#t-bar").classList.add("is-collapsed");
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

  const metaCS = makeEl("meta-cs", "META");
  const metaLight = makeEl("meta-light", "META"); metaLight.dataset.themeColor = "light";
  const metaDark = makeEl("meta-dark", "META"); metaDark.dataset.themeColor = "dark";
  let quotaMockSnap = { updated_at: "2026-12-10T10:00:00Z", agents: [] };
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    title: "Calico",
    hasFocus: () => true,
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createDocumentFragment: () => makeEl("", "#FRAGMENT"),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === 'meta[name="color-scheme"]' ? metaCS : sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? [metaLight, metaDark] : []),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fonts: { ready: Promise.resolve() },
  };
  doc.documentElement.dataset = { lang: "zh" };
  doc.documentElement.lang = "zh-CN";

  let serverUIPrefs = {
    coat: "border-calico",
    phrase_pack: "calico",
    phrase_custom: "",
    delegate_decision_enabled: true,
    delegate_decision_label: "",
    composer_dispatch_bar_enabled: false,
    updated_at: 0,
  };

  const ctx = {
    console, Math, Date: FixedDate, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(0); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: new URL("https://example.test/#/calico"),
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1280, innerHeight: 800,
    visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: (q) => q === "position-area: block-start" },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "dbar-uuid" },
    performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({ matches: q.includes("max-width: 760px") ? narrowViewport : false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      const method = (init.method || "GET").toUpperCase();
      const body = init.body ? JSON.parse(init.body) : null;
      fetchCalls.push({ url: u, method, body });
      const mkResp = (obj) => ({
        ok: true, status: 200,
        headers: { get: () => "application/json" },
        json: async () => obj,
        text: async () => JSON.stringify(obj),
      });
      if (u.includes("/api/ui-prefs")) {
        return mkResp(serverUIPrefs);
      }
      if (u.includes("/api/super/settings")) {
        if (method === "PATCH") {
          serverUIPrefs = { ...serverUIPrefs, ...body, updated_at: serverUIPrefs.updated_at + 100 };
        }
        return mkResp({
          settings: {
            router_kind: "claude",
            router_model: "claude-sonnet-4-6",
            worker_machine: "",
            worker_kind: "codex",
            worker_model: "gpt-5.4",
            worker_effort: "medium",
          },
          ui_prefs: serverUIPrefs,
        });
      }
      if (u.includes("/api/models")) {
        if (u.includes("kind=agy")) {
          return mkResp({
            default: "gemini-4-neon",
            models: [
              { id: "gemini-4-neon", label: "Gemini 4 Neon" },
              { id: "claude-sonnet-4-6", label: "Claude Sonnet 4.6" },
            ],
            efforts: ["low", "medium", "high"],
          });
        }
        if (u.includes("kind=cursor")) {
          return mkResp({ default: "auto", models: [{ id: "auto", label: "Auto" }], efforts: [] });
        }
        return mkResp({
          default: "gpt-5.4",
          models: [
            { id: "gpt-5.4", label: "GPT-5.4" },
            { id: "gpt-5.3-mini", label: "GPT-5.3 Mini" },
          ],
          efforts: ["low", "medium", "high"],
        });
      }
      if (u.includes("/api/super/say")) {
        return mkResp({ ok: true, entry: "e1", trigger: "t1" });
      }
      if (u.includes("/api/quota")) {
        return mkResp(quotaMockSnap);
      }
      return mkResp({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(quotaSrc, ctx, { filename: label + ":quota.js" });
  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setState: (st) => { localState = st; state = mergedState(); },",
    "    renderTarget, updateDispatchBar, resetTargetOverride, sendSuper,",
    "    composerDispatchBarEnabled, applyComposerDispatchBarPref, saveComposerDispatchBarEnabled,",
    "    applyUIPrefsFromHub, renderPrefs, setPrefsTab,",
    "    resolveActiveQuotaContext, resolveDispatchQuotaContext, syncQuotaContext,",
    "    initQuota: () => window.__calicoQuota.init({ api, toast, getContext: resolveActiveQuotaContext, getDispatchContext: resolveDispatchQuotaContext }),",
    "  };",
    "})();",
  ].join("\n");
  assert.equal(appSrc.includes(marker), true, label + ": expected boot() marker");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: label });
  vm.runInContext(panelsSrc, ctx, { filename: label + ":app-panels.js" });

  return {
    ctx, T: ctx.__T, Q: ctx.window.__calicoQuota, getEl, storage, fetchCalls,
    setQuotaMockSnap: (s) => { quotaMockSnap = s; },
    setNarrow: (v) => { narrowViewport = v; ctx.window.innerWidth = v ? 375 : 1280; ctx.window.innerHeight = v ? 812 : 800; },
    getFocused: () => focusedEl,
  };
}

async function runSuite(label, appSrc, panelsSrc, quotaSrc) {
  const env = makeEnv(label, appSrc, panelsSrc, quotaSrc);
  const { T, Q, getEl, fetchCalls } = env;
  const tBar = getEl("#t-bar");
  const tToggle = getEl("#t-toggle");
  const tLbl = getEl("#t-toggle-lbl");
  const tControls = getEl("#t-controls");
  const tReset = getEl("#t-reset");
  const tQuota = getEl("#t-quota");
  const alertBtn = getEl("#super-quota-alert");
  const alertText = getEl("#super-quota-alert-text");
  const pop = getEl("#quota-popover");

  T.setView("calico");
  T.setState({
    ok: true,
    machines: [{ id: "", name: "本机", local: true, online: true, agents: ["claude", "codex", "agy", "cursor"] }],
    agents: [],
    shells: [],
  });
  T.setSup({
    router: { alive: true, status: "idle", kind: "claude", model: "claude-sonnet-4-6" },
    entries: [],
    pending: [],
    pinned: [],
    workers: [],
  });
  T.initQuota();
  await T.renderTarget(true);
  await new Promise((r) => setImmediate(r));

  const snapBase = {
    updated_at: "2026-12-10T10:00:00Z",
    agents: [
      { kind: "claude", name: "Claude Code", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 14 }] }] },
      { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 78 }] }] },
      {
        kind: "agy", name: "Antigravity", status: "ok",
        display: { model_scoped: true, default: [{ pool: 1, window: 0 }], models: {
          "gemini-4-neon": { scoped: true, windows: [{ pool: 0, window: 0 }] },
          "claude-sonnet-4-6": { scoped: true, windows: [{ pool: 1, window: 0 }] },
        } },
        pools: [
          { group: "Gemini", models: ["gemini-4-neon"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 64 }] },
          { group: "Claude", models: ["claude-sonnet-4-6"], windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, over: true, enforcing: true }] },
        ],
      },
      { kind: "cursor", name: "Cursor", status: "external", note: "CLI 未开放实时额度接口" },
    ],
  };
  env.setQuotaMockSnap(snapBase);
  Q.onEvent(snapBase);
  T.syncQuotaContext();

  // 1) Default OFF: #t-bar & #t-quota hidden; existing #super-quota-alert works untouched (Router claude at 14%)
  assert.equal(T.composerDispatchBarEnabled(), false, label + ": switch defaults to OFF");
  assert.equal(tBar.hidden, true, label + ": #t-bar stays hidden when switch is OFF");
  assert.equal(tQuota.hidden, true, label + ": #t-quota stays hidden when switch is OFF");
  assert.equal(alertBtn.hidden, false, label + ": #super-quota-alert lights up for 14% router when switch is OFF");
  assert.equal(alertText.textContent, "额度仅剩 14%", label + ": existing alert copy unchanged when OFF");

  // 2) Turn the switch on and check the settings PATCH, collapsed bar, and quota.
  fetchCalls.length = 0;
  await T.saveComposerDispatchBarEnabled(true);
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(fetchCalls.filter((c) => c.method === "PATCH"), [
    { url: "/api/super/settings", method: "PATCH", body: { composer_dispatch_bar_enabled: true } },
  ], label + ": saving the switch sends one settings field");
  assert.equal(tBar.hidden, false, label + ": #t-bar visible when switch ON");
  assert.equal(tControls.hidden, true, label + ": #t-controls starts collapsed");
  assert.equal(tBar.classList.contains("is-collapsed"), true, label + ": #t-bar starts is-collapsed");
  assert.equal(tLbl.textContent, "派活 · 默认", label + ": collapsed default label");
  assert.equal(tReset.hidden, true, label + ": #t-reset hidden without override");
  assert.equal(tQuota.hidden, false, label + ": #t-quota visible for codex worker default");
  assert.equal(tQuota.textContent, "78%", label + ": #t-quota shows default dispatch model remaining %");
  assert.equal(tQuota.classList.contains("is-low"), false, label + ": 78% is calm normal (not low)");
  assert.equal(tQuota.classList.contains("is-exhausted"), false, label + ": 78% is not exhausted");
  assert.equal(alertBtn.hidden, true, label + ": #super-quota-alert hidden while #t-quota is shown (no duplicate quota controls)");

  // 3) Click #t-quota -> opens native #quota-popover directly without expanding #t-bar
  tQuota.dispatch("pointerdown");
  tQuota.dispatch("click");
  assert.equal(pop.matches(":popover-open"), true, label + ": clicking #t-quota opens native #quota-popover");
  assert.equal(pop.classList.contains("pos-anchor-full"), true, label + ": native popover uses the sidebar anchor");
  assert.equal(tQuota.getAttribute("aria-expanded"), "true", label + ": #t-quota aria-expanded=true when popover open");
  assert.equal(tControls.hidden, true, label + ": clicking #t-quota must NOT expand #t-controls");
  // Re-click after native light-dismiss closes popover cleanly
  tQuota.dispatch("pointerdown");
  pop.hidePopover();
  tQuota.dispatch("click");
  assert.equal(pop.matches(":popover-open"), false, label + ": re-clicking #t-quota closes popover cleanly");
  assert.equal(tQuota.getAttribute("aria-expanded"), "false");

  // 4) Click #t-toggle -> expands 4 dropdowns without opening #quota-popover
  tToggle.dispatch("click");
  assert.equal(tControls.hidden, false, label + ": clicking #t-toggle expands #t-controls");
  assert.equal(tToggle.getAttribute("aria-expanded"), "true");
  assert.equal(pop.matches(":popover-open"), false, label + ": clicking #t-toggle must NOT open #quota-popover");

  // 5) Override dispatch agent to claude (14% low) -> #t-quota turns .is-low in-place ("14%"), NO second #super-quota-alert
  const kSel = getEl("#t-kind");
  kSel.value = "claude";
  kSel.dispatch("change", { target: kSel });
  await new Promise((r) => setImmediate(r));
  assert.equal(tReset.hidden, false, label + ": #t-reset visible when overridden");
  assert.equal(tToggle.classList.contains("is-override"), true, label + ": #t-toggle carries .is-override");
  assert.equal(tQuota.hidden, false, label + ": #t-quota visible for claude override");
  assert.equal(tQuota.textContent, "14%", label + ": #t-quota updates live to claude 14%");
  assert.equal(tQuota.classList.contains("is-low"), true, label + ": 14% lights up .is-low in-place");
  assert.equal(tQuota.classList.contains("is-exhausted"), false);
  assert.equal(alertBtn.hidden, true, label + ": low-quota unification must suppress second #super-quota-alert");

  // 6) Override to agy + claude-sonnet-4-6 (0% exhausted) -> #t-quota turns .is-exhausted in-place ("0%"), NO second #super-quota-alert
  kSel.value = "agy";
  kSel.dispatch("change", { target: kSel });
  await new Promise((r) => setImmediate(r));
  const mSel = getEl("#t-model");
  mSel.value = "claude-sonnet-4-6";
  mSel.dispatch("change", { target: mSel });
  await new Promise((r) => setImmediate(r));
  assert.equal(tQuota.hidden, false);
  assert.equal(tQuota.textContent, "0%", label + ": agy claude pool shows 0%");
  assert.equal(tQuota.classList.contains("is-exhausted"), true, label + ": 0% lights up .is-exhausted in-place");
  assert.equal(tQuota.classList.contains("is-low"), false);
  assert.equal(alertBtn.hidden, true, label + ": exhausted unification must suppress second #super-quota-alert");

  // Collapse while overridden -> summary + reset + 0% all stay crisp
  tToggle.dispatch("click");
  assert.equal(tControls.hidden, true);
  assert.ok(tLbl.textContent.includes("本次") && tLbl.textContent.toLowerCase().includes("antigravity"), label + ": collapsed override summary = " + tLbl.textContent);
  assert.equal(tReset.hidden, false);
  assert.equal(tQuota.hidden, false);

  // 7) Override to Cursor, whose numeric quota data is unavailable.
  tToggle.dispatch("click"); // expand
  kSel.value = "cursor";
  kSel.dispatch("change", { target: kSel });
  await new Promise((r) => setImmediate(r));
  assert.equal(tQuota.hidden, true, label + ": engine without quota data hides #t-quota");
  T.resetTargetOverride();
  await new Promise((r) => setImmediate(r));
  assert.equal(tLbl.textContent, "派活 · 默认", label + ": reset snaps label back to default");
  assert.equal(tReset.hidden, true, label + ": reset hides #t-reset");
  assert.equal(tToggle.classList.contains("is-override"), false);
  assert.equal(tQuota.hidden, false, label + ": reset restores default codex 78%");
  assert.equal(tQuota.textContent, "78%");

  // Now simulate dispatch target (codex) losing quota data while router (claude) is at 14% -> #t-quota hides and #super-quota-alert falls back!
  Q.onEvent({
    updated_at: "2026-12-10T10:00:00Z",
    agents: [
      { kind: "claude", name: "Claude Code", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 14 }] }] },
      { kind: "codex", name: "Codex", status: "external", note: "CLI 未开放实时额度接口" },
    ],
  });
  T.syncQuotaContext();
  assert.equal(tQuota.hidden, true, label + ": unavailable dispatch target hides #t-quota");
  assert.equal(alertBtn.hidden, false, label + ": #super-quota-alert falls back when dispatch target has no quota data and active router is low");
  assert.equal(alertText.textContent, "额度仅剩 14%");

  // Restore full snapshot and verify mobile bottom sheet on #t-quota tap
  env.setQuotaMockSnap(snapBase);
  Q.onEvent(snapBase);
  T.syncQuotaContext();
  assert.equal(tQuota.hidden, false);
  assert.equal(alertBtn.hidden, true);
  env.setNarrow(true);
  tQuota.dispatch("pointerdown");
  tQuota.dispatch("click");
  assert.equal(pop.matches(":popover-open"), true, label + ": narrow tap on #t-quota opens bottom sheet");
  assert.equal(pop.classList.contains("is-sheet"), true);
  Q.close();
  env.setNarrow(false);

  // 8) English i18n switch updates capsule & quota tooltips cleanly
  env.ctx.window.CalicoI18n.setLang("en");
  await T.renderTarget(true);
  Q.onLangChange();
  assert.equal(tLbl.textContent, "Dispatch · Auto", label + ": en collapsed default label");
  assert.ok(tQuota.title.includes("Click to view quota"), label + ": en #t-quota tooltip = " + tQuota.title);
  env.ctx.window.CalicoI18n.setLang("zh");
  await T.renderTarget(true);
  Q.onLangChange();

  // 9) Remote SSE turns switch OFF while an override is active -> hides bar & clears invisible override
  tToggle.dispatch("click");
  kSel.value = "claude";
  kSel.dispatch("change", { target: kSel });
  await new Promise((r) => setImmediate(r));
  assert.equal(tToggle.classList.contains("is-override"), true);

  T.applyUIPrefsFromHub({
    coat: "border-calico",
    phrase_pack: "calico",
    phrase_custom: "",
    delegate_decision_enabled: true,
    delegate_decision_label: "",
    composer_dispatch_bar_enabled: false,
    updated_at: 9999,
  }, { fromSSE: true });
  await new Promise((r) => setImmediate(r));
  assert.equal(T.composerDispatchBarEnabled(), false, label + ": SSE turns switch OFF");
  assert.equal(tBar.hidden, true, label + ": SSE OFF hides #t-bar");
  assert.equal(tQuota.hidden, true, label + ": SSE OFF hides #t-quota");
  assert.equal(alertBtn.hidden, false, label + ": SSE OFF restores normal #super-quota-alert for low router");

  fetchCalls.length = 0;
  await T.sendSuper("普通消息", null, false);
  const sayReq = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.ok(sayReq, label + ": sendSuper posted /api/super/say");
  assert.equal(sayReq.body.kind, "", label + ": turning off switch clears lingering override kind");
  assert.equal(sayReq.body.machine, "", label + ": turning off switch clears lingering override machine");
}

(async () => {
  await runSuite("web", webAppSrc, webPanelsSrc, webQuotaSrc);
  console.log("ALL COMPOSER DISPATCH BAR TESTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("composer dispatch bar & quota unification test failed: %v\n%s", err, string(out))
	}
}
