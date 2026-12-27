package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuickHubSwitcherContractsAndRuntime(t *testing.T) {
	t.Parallel()

	indexBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	sideCSSBytes, err := os.ReadFile(filepath.Join("css", "07-header-onboarding-sidebar.css"))
	if err != nil {
		t.Fatalf("read web/css/07-header-onboarding-sidebar.css: %v", err)
	}
	devCSSBytes, err := os.ReadFile(filepath.Join("css", "03-responsive-views-pickers.css"))
	if err != nil {
		t.Fatalf("read web/css/03-responsive-views-pickers.css: %v", err)
	}
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}

	indexHTML := string(indexBytes)
	sideCSS := string(sideCSSBytes)
	devCSS := string(devCSSBytes)
	i18nJS := string(i18nBytes)

	// 1. Static placement (.side-head right + narrow rail + native popover), and zero chat/notebook injection.
	sideHeadStart := strings.Index(indexHTML, `<header class="side-head">`)
	sideHeadEnd := strings.Index(indexHTML[sideHeadStart:], `</header>`)
	if sideHeadStart < 0 || sideHeadEnd < 0 {
		t.Fatal("web/index.html missing .side-head")
	}
	sideHeadHTML := indexHTML[sideHeadStart : sideHeadStart+sideHeadEnd]
	if !strings.Contains(sideHeadHTML, `id="hub-switch-btn"`) || !strings.Contains(sideHeadHTML, `hidden>`) {
		t.Fatalf(".side-head must mount hidden #hub-switch-btn: %s", sideHeadHTML)
	}
	srTopStart := strings.Index(indexHTML, `<div class="sr-top">`)
	srTopEnd := strings.Index(indexHTML[srTopStart:], `</div>`)
	if srTopStart < 0 || srTopEnd < 0 || !strings.Contains(indexHTML[srTopStart:srTopStart+srTopEnd], `id="rail-hub-btn"`) {
		t.Fatal("web/index.html .side-rail .sr-top must mount hidden #rail-hub-btn")
	}
	if !strings.Contains(indexHTML, `<div id="hub-switch-pop" class="hub-switch-pop" popover="auto" role="dialog"`) {
		t.Fatal("web/index.html missing native popover #hub-switch-pop")
	}

	// Zero injection into #v-calico or #notebook.
	for _, secID := range []string{`<section class="view" id="v-calico"`, `<aside class="notebook"`} {
		if idx := strings.Index(indexHTML, secID); idx >= 0 {
			end := strings.Index(indexHTML[idx+1:], secID[:2]+"/")
			if end > 0 {
				seg := indexHTML[idx : idx+1+end]
				if strings.Contains(seg, "hub-switch") || strings.Contains(seg, "hub-trig") {
					t.Errorf("%s must not inject hub switcher markup", secID)
				}
			}
		}
	}

	// Visual iron rules: shared 1px hairline border, zero shadow, pure GPU opacity fade without transform.
	popIdx := strings.Index(sideCSS, "#hub-switch-pop,\n#side-plugins-pop {")
	if popIdx < 0 {
		t.Fatal("07-header-onboarding-sidebar.css missing shared #hub-switch-pop, #side-plugins-pop rule")
	}
	popEnd := strings.Index(sideCSS[popIdx:], "}")
	popRule := sideCSS[popIdx : popIdx+popEnd+1]
	for _, want := range []string{
		"display: none;",
		"inset: auto;",
		"border: 1px solid var(--line-2);",
		"box-shadow: none;",
		"background: var(--bg);",
		"z-index: var(--z-popover-fallback);",
		"opacity: 0;",
		"transition-property: opacity, display, overlay;",
		"transition-behavior: allow-discrete;",
	} {
		if !strings.Contains(popRule, want) {
			t.Errorf("#hub-switch-pop shared shell rule missing %q:\n%s", want, popRule)
		}
	}
	if strings.Contains(popRule, "transform") {
		t.Errorf("#hub-switch-pop must use pure opacity fade without transform:\n%s", popRule)
	}
	for _, want := range []string{
		".hub-trig[hidden], .sr-hub-btn[hidden] { display: none; }",
		".hub-trig:hover, .hub-trig[aria-expanded=\"true\"], .hub-trig:focus-visible { background: var(--st-tint); color: var(--fg); border-color: transparent; }",
		".sr-hub-btn { border: 1px solid transparent; background: transparent; color: var(--fg-2); }",
		".sr-hub-btn:hover, .sr-hub-btn[aria-expanded=\"true\"], .sr-hub-btn:focus-visible { background: var(--st-tint); color: var(--fg); border-color: transparent; }",
		"#hub-switch-pop:is(:popover-open, .\\:popover-open)",
		"#hub-switch-pop::backdrop",
	} {
		if !strings.Contains(sideCSS, want) {
			t.Errorf("07-header-onboarding-sidebar.css missing %q", want)
		}
	}
	trigIdx := strings.Index(sideCSS, "\n.hub-trig {")
	if trigIdx < 0 {
		t.Fatal("07-header-onboarding-sidebar.css missing base .hub-trig rule")
	}
	trigEnd := strings.Index(sideCSS[trigIdx:], "}")
	trigRule := sideCSS[trigIdx : trigIdx+trigEnd+1]
	for _, want := range []string{"border: 1px solid transparent;", "background: transparent;"} {
		if !strings.Contains(trigRule, want) {
			t.Errorf(".hub-trig default rule must stay borderless & transparent (missing %q):\n%s", want, trigRule)
		}
	}
	for _, want := range []string{".dev-hub-open", ".dev-hub-ext", ".hub-add-mutual"} {
		if !strings.Contains(devCSS, want) {
			t.Errorf("03-responsive-views-pickers.css missing %q", want)
		}
	}

	// Anti-TDZ & slim hygiene: hoisted functions present, removed stale cache/comment absent.
	appJSStr := string(inlinedAppJS(t))
	for _, hoisted := range []string{
		"function parseSafeHubUrl(",
		"function currentHubDisplayName(",
		"function formatHubPwaShortName(",
		"function resolveLocalHubUrlForPeer(",
		"async function registerLocalHubOnPeer(",
		"function renderHubSwitcher(",
		"function openHubSwitchPop(",
		"function closeHubSwitchPop(",
		"async function switchToHub(",
		"function handleHubSwitchClick(",
	} {
		if !strings.Contains(appJSStr, hoisted) {
			t.Errorf("web/app.js must declare %q as hoisted function to prevent TDZ", hoisted)
		}
	}
	for _, forbidden := range []string{
		"HUB_PAIRED_ORIGINS_KEY",
		"hubPairedOrigins",
		"shouldMintHubPairCode",
		"Plan A: pure frontend",
	} {
		if strings.Contains(appJSStr, forbidden) {
			t.Errorf("web/app.js must not contain removed artifact %q", forbidden)
		}
	}

	// Bilingual i18n parity check (each key once in D.zh and once in D.en).
	for _, k := range []string{
		"hub.switchAria",
		"hub.switchTitle",
		"hub.switchBtnTitle",
		"hub.count",
		"hub.open",
		"hub.openAria",
		"hub.openNewTabAria",
		"hub.manage",
		"hub.invalidUrl",
		"hub.pairFallback",
		"hub.noTokenFallback",
		"hub.popupBlocked",
		"dev.addHubMutual",
		"dev.addedHubMutualOk",
		"dev.addedHubMutualNoUrl",
		"dev.addedHubMutualMixed",
		"dev.addedHubMutualOldPeer",
		"dev.addedHubMutualFailed",
	} {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", k, n)
		}
	}

	// 2. Runtime Node VM behavioral tests against assembled web/app.js.
	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, inlinedAppJS(t), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const marker = "  boot();\n})();";
assert.equal(appSrc.includes(marker), true, "app.js keeps boot marker");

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

let focusedId = "";
let docActive = null;

function makeEl(id, tag = "div") {
  const attrs = new Map();
  const listeners = new Map();
  const cl = makeClassList();
  let _html = "";
  let _text = "";
  let _hidden = id === "hub-switch-btn" || id === "rail-hub-btn";
  let _popOpen = false;
  let _rect = { left: 120, right: 268, top: 14, bottom: 42, width: 148, height: 28 };
  const el = {
    id,
    tagName: tag.toUpperCase(),
    nodeType: 1,
    isConnected: true,
    dataset: {},
    style: {},
    value: "",
    checked: false,
    disabled: false,
    title: "",
    get className() { return cl.toString(); },
    set className(v) {
      for (const cur of cl.toString().split(/\s+/).filter(Boolean)) cl.remove(cur);
      for (const nxt of String(v || "").split(/\s+/).filter(Boolean)) cl.add(nxt);
    },
    classList: cl,
    get hidden() { return _hidden; },
    set hidden(v) { _hidden = !!v; },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v ?? ""); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v ?? ""); },
    setAttribute(k, v) { attrs.set(String(k), String(v)); },
    getAttribute(k) { return attrs.has(String(k)) ? attrs.get(String(k)) : null; },
    removeAttribute(k) { attrs.delete(String(k)); },
    hasAttribute(k) { return attrs.has(String(k)); },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = listeners.get(type);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      const res = [];
      for (const fn of [...(listeners.get(type) || [])]) res.push(fn(ev));
      return Promise.all(res);
    },
    showPopover() {
      _popOpen = true;
      cl.add(":popover-open");
      el.dispatch("toggle", { newState: "open", oldState: "closed" });
    },
    hidePopover() {
      _popOpen = false;
      cl.remove(":popover-open");
      el.dispatch("toggle", { newState: "closed", oldState: "open" });
    },
    matches(sel) {
      if (sel === ":popover-open") return _popOpen;
      return false;
    },
    contains(other) { return other === el; },
    closest(sel) {
      if (el._closest && el._closest[sel]) return el._closest[sel];
      if (sel === "button" && el.tagName === "BUTTON") return el;
      return null;
    },
    focus() { focusedId = el.id || el.tagName; docActive = el; },
    blur() { if (docActive === el) docActive = null; },
    getBoundingClientRect() { return _rect; },
    _setRect(r) { _rect = r; },
    querySelector(sel) {
      if (el._qs && Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      if (!el._qs) el._qs = {};
      el._qs[sel] = makeEl("", "div");
      return el._qs[sel];
    },
    querySelectorAll(sel) {
      if (el._qsa && Object.prototype.hasOwnProperty.call(el._qsa, sel)) return el._qsa[sel];
      return [];
    },
    append() {}, remove() {},
  };
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode #" + (id || tag) + ">" });
  return el;
}

const elMap = new Map();
const getEl = (sel) => {
  const key = String(sel || "").replace(/^#/, "");
  if (!elMap.has(key)) elMap.set(key, makeEl(key, key.endsWith("-btn") ? "button" : "div"));
  return elMap.get(key);
};
const appleTitleMeta = makeEl("meta-apple-title", "meta");
appleTitleMeta.setAttribute("content", "Calico");

const docListeners = new Map();
const winListeners = new Map();
const session = new Map();
const storage = new Map();
const toasts = [];
const navHistory = [];
const openedTabs = [];
const fetchLog = [];
let standaloneMode = false;
let narrowMode = false;
let blockPopup = false;
let pairNewBehavior = { ok: true, status: 200, body: { code: "PAIR7788" } };
let registerBehavior = { ok: true, status: 200, body: { ok: true, existed: false, hub: { key: "ha1", name: "cloud-devbox", url: "https://devbox.example.com" } } };
let localPairRedeemBehavior = { ok: true, status: 200, body: { ok: true, id: "dev_peer_1", token: "tok-local-for-b" } };

const locObj = {
  origin: "https://devbox.example.com",
  host: "devbox.example.com",
  hostname: "devbox.example.com",
  protocol: "https:",
  pathname: "/",
  search: "",
  hash: "#/calico",
  href: "https://devbox.example.com/#/calico",
  assign(u) { navHistory.push({ kind: "assign", url: String(u) }); },
  replace(u) { navHistory.push({ kind: "replace", url: String(u) }); },
  reload() {},
};

const doc = {
  documentElement: makeEl("html", "html"),
  body: makeEl("body", "body"),
  title: "Calico",
  hidden: false,
  visibilityState: "visible",
  get activeElement() { return docActive; },
  set activeElement(v) { docActive = v; },
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (sel === 'meta[name="apple-mobile-web-app-title"]') return appleTitleMeta;
    if (sel === "dialog[open]") return null;
    return getEl(sel);
  },
  querySelectorAll: () => [],
  createElement: (tag) => makeEl("", tag),
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  removeEventListener() {},
};
doc.documentElement.lang = "zh-CN";
doc.documentElement.dataset.lang = "zh";
doc.documentElement.style.setProperty = () => {};

const i18nCtx = {
  navigator: { language: "zh-CN", languages: ["zh-CN"] },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  document: doc,
  addEventListener() {}, dispatchEvent() {},
  console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
  Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
};
i18nCtx.window = i18nCtx; i18nCtx.globalThis = i18nCtx;
vm.runInNewContext(i18nSrc, i18nCtx, { filename: "web/i18n.js" });

function FakeHTMLElement() {}
FakeHTMLElement.prototype.popover = null;

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error, Promise, Proxy,
  URL, URLSearchParams, encodeURIComponent, decodeURIComponent, queueMicrotask, AbortController, DOMException,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  performance: { now: () => Date.now() },
  navigator: {
    userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15",
    language: "zh-CN", languages: ["zh-CN"],
    get standalone() { return standaloneMode; },
  },
  innerWidth: 1440, innerHeight: 900,
  HTMLElement: FakeHTMLElement,
  HTMLDialogElement: { prototype: {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  location: locObj,
  history: { state: null, replaceState(_s, _t, u) { locObj.search = new URL(u, "https://devbox.example.com").search; }, pushState() {}, back() {} },
  document: doc,
  CalicoI18n: i18nCtx.CalicoI18n,
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  sessionStorage: {
    getItem: (k) => (session.has(k) ? session.get(k) : null),
    setItem: (k, v) => session.set(k, String(v)),
    removeItem: (k) => session.delete(k),
  },
  matchMedia: (q) => ({
    matches: (String(q).includes("max-width: 760px") && narrowMode) || (String(q).includes("display-mode: standalone") && standaloneMode),
    addEventListener() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener(type, fn) {
    if (!winListeners.has(type)) winListeners.set(type, []);
    winListeners.get(type).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    for (const fn of winListeners.get(ev?.type) || []) fn(ev);
  },
  open(url, target, features) {
    const rec = {
      url: String(url),
      target: String(target || ""),
      features: String(features || ""),
      opener: ctx,
      closed: false,
      navs: [],
      fetchCountAtOpen: fetchLog.length,
    };
    rec.location = {
      replace(u) { rec.navs.push({ kind: "replace", url: String(u) }); },
      assign(u) { rec.navs.push({ kind: "assign", url: String(u) }); },
      set href(u) { rec.navs.push({ kind: "href", url: String(u) }); },
    };
    openedTabs.push(rec);
    if (blockPopup) return null;
    if (String(features || "").includes("noopener")) return null;
    return rec;
  },
  fetch: async (url, init = {}) => {
    const u = String(url);
    const method = String(init.method || "GET").toUpperCase();
    const headers = init.headers || {};
    const body = init.body ? JSON.parse(init.body) : null;
    fetchLog.push({ url: u, method, headers, credentials: init.credentials || "", body });

    if (u.endsWith("/api/pair/new") && u.startsWith("http")) {
      if (pairNewBehavior.throwErr) throw new Error(pairNewBehavior.throwErr);
      return {
        ok: pairNewBehavior.ok,
        status: pairNewBehavior.status,
        headers: { get: () => "application/json" },
        json: async () => pairNewBehavior.body,
        text: async () => JSON.stringify(pairNewBehavior.body),
      };
    }
    if (u === "/api/pair/new") {
      const b = { code: "LOCAL999", expires: new Date(Date.now() + 600000).toISOString(), kind: "browser" };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => b, text: async () => JSON.stringify(b) };
    }
    if (u === "/api/pair") {
      return {
        ok: localPairRedeemBehavior.ok,
        status: localPairRedeemBehavior.status,
        headers: { get: () => "application/json" },
        json: async () => localPairRedeemBehavior.body,
        text: async () => JSON.stringify(localPairRedeemBehavior.body),
      };
    }
    if (u.endsWith("/api/hubs/register")) {
      if (registerBehavior.throwErr) throw new Error(registerBehavior.throwErr);
      return {
        ok: registerBehavior.ok,
        status: registerBehavior.status,
        headers: { get: () => "application/json" },
        json: async () => registerBehavior.body,
        text: async () => JSON.stringify(registerBehavior.body),
      };
    }
    if (u.startsWith("/api/devices/") && u.endsWith("/delete")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    }
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
  },
};
ctx.window = ctx; ctx.globalThis = ctx;

const hook = [
  '  const __origToast = toast; toast = (m, k) => { globalThis.__toasts.push({ msg: String(m || ""), kind: String(k || "") }); return __origToast(m, k); };',
  '  globalThis.__hubTest = {',
  '    setHubs: (list) => { hubs = list; },',
  '    setLocalMachines: (ms) => { localState = { ...localState, ok: true, machines: ms }; },',
  '    setRemoteOnline: (k, online) => { remote.set(k, { online }); },',
  '    setDevAddr: (a) => { devAddr = a; },',
  '    parseSafeHubUrl, currentHubDisplayName, formatHubPwaShortName,',
  '    resolveLocalHubUrlForPeer, registerLocalHubOnPeer,',
  '    renderHubSwitcher, openHubSwitchPop, closeHubSwitchPop, isHubSwitchPopOpen,',
  '    switchToHub, handleHubSwitchClick, takeReturnHub, returnHub,',
    '    loadHubs, connectHub, remoteOf: (k) => remote.get(k),',
  '  };',
  '})();',
].join("\n");

ctx.__toasts = toasts;
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__hubTest;

// Where a switch in this tab goes: the address, saying which Hub it came from.
const fromHere = (url) => {
  const u = new URL(url);
  u.searchParams.set("from_hub", "https://devbox.example.com");
  u.searchParams.set("from_name", "云端开发机");
  return u.href;
};

(async () => {
  // ── 1. URL safety validation ──────────────────────────────────────────────
  assert.equal(T.parseSafeHubUrl("https://devbox.example.com/"), "https://devbox.example.com");
  assert.equal(T.parseSafeHubUrl("http://192.168.1.20:7788/sub/?pair=LEAK#frag"), "http://192.168.1.20:7788/sub");
  assert.equal(T.parseSafeHubUrl("http://[::1]:7788"), "http://[::1]:7788");
  assert.equal(T.parseSafeHubUrl("javascript:alert(1)"), "");
  assert.equal(T.parseSafeHubUrl("data:text/html,<script>1</script>"), "");
  assert.equal(T.parseSafeHubUrl("vbscript:msgbox(1)"), "");
  assert.equal(T.parseSafeHubUrl("file:///etc/passwd"), "");
  assert.equal(T.parseSafeHubUrl("https://user:pass@example.com"), "");
  assert.equal(T.parseSafeHubUrl("//evil.example.com"), "");

  // ── 2. Single Hub: 0 presence, triggers stay hidden ───────────────────────
  const btn = getEl("#hub-switch-btn");
  const railBtn = getEl("#rail-hub-btn");
  const pop = getEl("#hub-switch-pop");
  T.setLocalMachines([{ id: "", name: "raw-box", alias: "", local: true, online: true }]);
  T.setHubs([]);
  T.renderHubSwitcher();
  assert.equal(btn.hidden, true, "single hub keeps #hub-switch-btn hidden");
  assert.equal(railBtn.hidden, true, "single hub keeps #rail-hub-btn hidden");
  assert.equal(appleTitleMeta.getAttribute("content"), "Calico", "unaliased hub keeps apple-mobile-web-app-title=Calico");
  T.openHubSwitchPop(btn);
  assert.equal(T.isHubSwitchPopOpen(), false, "popover must not open with 0 other hubs");

  // ── 3. Multi Hub: pill + rail icon visible, alias preference, XSS escaping ─
  T.setLocalMachines([{ id: "", name: "raw-box", alias: "云端开发机", local: true, online: true }]);
  T.setHubs([
    { key: "h1", name: "home-mini", url: "https://home.example.com", token: "tok-home" },
    { key: "h2", name: "gpu<script>1</script>", url: "https://gpu.example.com:7788", token: "tok-gpu" },
    { key: "h3", name: "evil-hub", url: "javascript:alert(1)", token: "tok-evil" },
  ]);
  T.setRemoteOnline("h1", true);
  T.setRemoteOnline("h2", false);
  T.renderHubSwitcher();

  assert.equal(btn.hidden, false, "multi hub reveals #hub-switch-btn");
  assert.equal(railBtn.hidden, false, "multi hub reveals #rail-hub-btn");
  assert.equal(getEl("#hub-switch-lbl").textContent, "云端开发机", "pill prefers local hub alias");
  assert.equal(appleTitleMeta.getAttribute("content"), "Calico · 云端开发机", "aliased hub syncs apple-mobile-web-app-title");

  // Click #hub-switch-btn opens Popover and renders all hubs with XSS escaping & unsafe-URL blocking.
  await btn.dispatch("click", { detail: 1, stopPropagation() {} });
  assert.equal(T.isHubSwitchPopOpen(), true, "clicking #hub-switch-btn opens #hub-switch-pop");
  assert.equal(btn.getAttribute("aria-expanded"), "true", "trigger aria-expanded=true when open");
  assert.equal(pop.innerHTML.includes("云端开发机"), true, "popover lists current hub");
  assert.equal(pop.innerHTML.includes('aria-current="true"'), true, "current hub row marks aria-current=true");
  assert.equal(pop.innerHTML.includes('class="hsp-chk"'), true, "current hub row renders checkmark");
  const curRowMatch = pop.innerHTML.match(/<li class="hsp-item is-cur">[\s\S]*?<\/li>/);
  assert.equal(!!curRowMatch, true, "popover renders .hsp-item.is-cur row");
  assert.equal(curRowMatch[0].includes("hsp-tag"), false, "current hub row omits redundant bordered tag next to checkmark");
  assert.equal(pop.innerHTML.includes("home-mini"), true, "popover lists online remote hub");
  assert.equal(pop.innerHTML.includes('<span class="hsp-tag">离线</span>'), true, "offline remote hub still shows status tag");
  assert.equal(pop.innerHTML.includes('<span class="hsp-tag">链接无效</span>'), true, "invalid URL hub still shows status tag");
  assert.equal(pop.innerHTML.includes("gpu&lt;script&gt;1&lt;/script&gt;"), true, "popover strictly escapes HTML in hub names");
  assert.equal(pop.innerHTML.includes("<script>"), false, "no raw script tag in popover HTML");
  assert.equal(pop.innerHTML.includes("javascript:"), false, "unsafe javascript: URL never enters popover markup or href");
  assert.equal(pop.innerHTML.includes('data-hub-switch="h3"'), false, "unsafe hub row is never clickable");
  assert.equal(pop.innerHTML.includes('id="hsp-manage-link" href="#/devices"'), true, "popover renders Manage Hubs footer link");

  // Live SSE online status flip updates open popover in place.
  T.setRemoteOnline("h2", true);
  T.renderHubSwitcher();
  assert.equal(pop.innerHTML.includes('data-hub-switch="h2"'), true, "open popover stays rendered after online update");

  // Second click on #hub-switch-btn toggles closed via pointerdown guard.
  await btn.dispatch("pointerdown", { isPrimary: true, pointerType: "mouse", button: 0 });
  await btn.dispatch("click", { detail: 1, stopPropagation() {} });
  assert.equal(T.isHubSwitchPopOpen(), false, "second click closes #hub-switch-pop");
  assert.equal(btn.getAttribute("aria-expanded"), "false", "aria-expanded resets to false");

  // Narrow rail trigger opens Popover and Escape closes + restores focus.
  railBtn._setRect({ left: 10, right: 44, top: 52, bottom: 86, width: 34, height: 34 });
  await railBtn.dispatch("click", { detail: 0, stopPropagation() {} });
  assert.equal(T.isHubSwitchPopOpen(), true, "clicking #rail-hub-btn opens #hub-switch-pop");
  assert.equal(railBtn.getAttribute("aria-expanded"), "true");
  focusedId = "";
  await pop.dispatch("keydown", { key: "Escape", preventDefault() {}, stopPropagation() {} });
  assert.equal(T.isHubSwitchPopOpen(), false, "Escape closes popover");
  assert.equal(focusedId, "rail-hub-btn", "Escape restores focus to narrow rail trigger");

  // Keyboard navigation (ArrowDown / Home / End) moves focus across items.
  await btn.dispatch("click", { detail: 1, stopPropagation() {} });
  const k1 = makeEl("item-1", "button");
  const k2 = makeEl("item-2", "a");
  const k3 = makeEl("hsp-manage-link", "a");
  pop._qsa = { ".hsp-row:not([disabled]), .hsp-ext, #hsp-manage-link": [k1, k2, k3] };
  docActive = k1;
  await pop.dispatch("keydown", { key: "ArrowDown", preventDefault() {}, stopPropagation() {} });
  assert.equal(focusedId, "item-2", "ArrowDown moves focus to next item");
  await pop.dispatch("keydown", { key: "End", preventDefault() {}, stopPropagation() {} });
  assert.equal(focusedId, "hsp-manage-link", "End moves focus to last item");
  await pop.dispatch("keydown", { key: "Home", preventDefault() {}, stopPropagation() {} });
  assert.equal(focusedId, "item-1", "Home moves focus to first item");
  T.closeHubSwitchPop();

  // ── 4. On-demand passwordless switch: ALWAYS mints fresh ?pair= across origins ─
  navHistory.length = 0;
  fetchLog.length = 0;
  toasts.length = 0;
  const hubHome = { key: "h1", name: "home-mini", url: "https://home.example.com", token: "tok-home" };
  const rFirst = await T.switchToHub(hubHome, { newTab: false });
  assert.equal(rFirst.ok, true);
  assert.equal(rFirst.mode, "pair", "first cross-hub visit mints pair code");
  assert.equal(fetchLog.length, 1);
  assert.equal(fetchLog[0].url, "https://home.example.com/api/pair/new");
  assert.equal(fetchLog[0].headers.Authorization, "Bearer tok-home");
  assert.equal(fetchLog[0].credentials, "omit");
  assert.equal(navHistory[0].url, fromHere("https://home.example.com/?pair=PAIR7788"));
  assert.equal(storage.has("hubPairedOrigins"), false, "must never persist fake hubPairedOrigins auth cache");

  // Second visit on desktop ALSO mints fresh one-time ?pair= (never gets stuck after cleared cookies / incognito / revoked token).
  navHistory.length = 0;
  fetchLog.length = 0;
  const rSecond = await T.switchToHub(hubHome, { newTab: false });
  assert.equal(rSecond.mode, "pair", "subsequent cross-hub visits always mint fresh pair code");
  assert.equal(fetchLog.length, 1);
  assert.equal(navHistory[0].url, fromHere("https://home.example.com/?pair=PAIR7788"));

  // Same-origin switch navigates directly without calling /api/pair/new.
  navHistory.length = 0;
  fetchLog.length = 0;
  const rSame = await T.switchToHub({ key: "h0", name: "self", url: "https://devbox.example.com", token: "tok-self" }, { newTab: false });
  assert.equal(rSame.mode, "direct", "same-origin switch skips /api/pair/new");
  assert.equal(fetchLog.length, 0);
  assert.equal(navHistory[0].url, "https://devbox.example.com");

  // ── 5. New tab Safari/WebKit sync window.open("about:blank", "_blank") ───
  openedTabs.length = 0;
  fetchLog.length = 0;
  const rTab = await T.switchToHub(hubHome, { newTab: true });
  assert.equal(rTab.mode, "pair-newtab");
  assert.equal(openedTabs.length, 1);
  assert.equal(openedTabs[0].url, "about:blank", "synchronously reserves about:blank tab");
  assert.equal(openedTabs[0].fetchCountAtOpen, 0, "window.open MUST run before async fetch");
  assert.equal(openedTabs[0].opener, null, "severs win.opener = null before cross-origin navigation");
  assert.equal(openedTabs[0].navs[0].url, "https://home.example.com/?pair=PAIR7788");

  // Popup blocked fallback degrades smoothly to current tab with toast.
  blockPopup = true;
  navHistory.length = 0;
  toasts.length = 0;
  const rBlocked = await T.switchToHub(hubHome, { newTab: true });
  assert.equal(rBlocked.mode, "popup-blocked-fallback");
  assert.equal(navHistory[0].url, fromHere("https://home.example.com/?pair=PAIR7788"));
  assert.equal(toasts.some((t) => t.kind === "attn"), true, "popup-blocked fallback emits warning toast");
  blockPopup = false;

  // ── 6. Pair failure & missing token smooth fallback ──────────────────────
  pairNewBehavior = { ok: false, status: 401, body: { error: "unauthorized" } };
  navHistory.length = 0;
  toasts.length = 0;
  const rFail = await T.switchToHub(hubHome, { newTab: false });
  assert.equal(rFail.mode, "fallback", "401 pair failure degrades smoothly to direct h.url");
  assert.equal(navHistory[0].url, fromHere("https://home.example.com"));
  assert.equal(toasts.some((t) => t.msg.includes("home-mini") && t.kind === "attn"), true);
  pairNewBehavior = { ok: true, status: 200, body: { code: "PAIR7788" } };

  navHistory.length = 0;
  toasts.length = 0;
  const rNoTok = await T.switchToHub({ key: "h4", name: "plain-hub", url: "https://plain.example.com", token: "" }, { newTab: false });
  assert.equal(rNoTok.mode, "no-token-fallback");
  assert.equal(navHistory[0].url, fromHere("https://plain.example.com"));
  assert.equal(toasts.some((t) => t.msg.includes("plain-hub") && t.kind === "attn"), true);

  // HTTPS -> HTTP skips doomed mixed-content fetch (0 console errors) and smoothly falls back.
  fetchLog.length = 0;
  navHistory.length = 0;
  const rMixed = await T.switchToHub({ key: "h5", name: "lan-hub", url: "http://192.168.1.20:7788", token: "tok-lan" }, { newTab: false });
  assert.equal(rMixed.mode, "fallback");
  assert.equal(fetchLog.length, 0, "https page must not issue mixed-content fetch to http hub");
  assert.equal(navHistory[0].url, fromHere("http://192.168.1.20:7788"));

  // ── 7. Bidirectional local URL resolution & registerLocalHubOnPeer ───────
  // Loopback-only local hub cannot auto-register onto a remote HTTPS/HTTP peer.
  assert.equal(T.resolveLocalHubUrlForPeer("https://remote.example.com", ["http://127.0.0.1:7788"]).reason, "no-url");
  // HTTP-only local hub cannot auto-register onto an HTTPS peer.
  assert.equal(T.resolveLocalHubUrlForPeer("https://remote.example.com", ["http://192.168.1.10:7788"]).reason, "mixed-proto");
  // Non-loopback HTTPS local hub resolves cleanly for HTTPS peer.
  assert.equal(T.resolveLocalHubUrlForPeer("https://remote.example.com", ["http://127.0.0.1:7788", "https://devbox.example.com"]).url, "https://devbox.example.com");
  // Loopback peer allows loopback local hub (dual local hubs).
  assert.equal(T.resolveLocalHubUrlForPeer("http://127.0.0.1:18002", ["http://127.0.0.1:18001"]).url, "http://127.0.0.1:18001");

  // Happy path bidirectional register: mints local browser token named "Hub · <peerName>" + POSTs /api/hubs/register.
  fetchLog.length = 0;
  const mutOk = await T.registerLocalHubOnPeer("https://home.example.com", "tok-for-b", "home.example.com", {
    candidates: ["https://devbox.example.com"],
    localName: "云端开发机",
    peerName: "家里 Mac",
  });
  assert.equal(mutOk.ok, true);
  assert.equal(fetchLog.some((f) => f.url === "/api/pair" && f.body.name === "Hub · 家里 Mac"), true, "mints local credential named Hub · <peerName>");
  assert.equal(fetchLog.some((f) => f.url === "https://home.example.com/api/hubs/register" && f.headers.Authorization === "Bearer tok-for-b" && f.credentials === "omit" && f.body.url === "https://devbox.example.com" && f.body.token === "tok-local-for-b"), true);

  // Without peerName, credential name falls back to "Hub · <host>".
  fetchLog.length = 0;
  const mutHost = await T.registerLocalHubOnPeer("https://home.example.com", "tok-for-b", "home.example.com", {
    candidates: ["https://devbox.example.com"],
    localName: "云端开发机",
  });
  assert.equal(mutHost.ok, true);
  assert.equal(fetchLog.some((f) => f.url === "/api/pair" && f.body.name === "Hub · home.example.com"), true, "falls back to Hub · <host> when peerName omitted");

  // Old peer returning 404 degrades with "old-peer" AND cleans up minted local device credential.
  fetchLog.length = 0;
  registerBehavior = { ok: false, status: 404, body: {} };
  const mutOld = await T.registerLocalHubOnPeer("https://home.example.com", "tok-for-b", "home.example.com", {
    candidates: ["https://devbox.example.com"],
    localName: "云端开发机",
  });
  assert.equal(mutOld.ok, false);
  assert.equal(mutOld.reason, "old-peer");
  assert.equal(fetchLog.some((f) => f.url === "/api/devices/dev_peer_1/delete"), true, "failed reverse registration cleans up unused local browser credential");

  // Network error degrades with "failed" AND cleans up minted local device credential.
  fetchLog.length = 0;
  registerBehavior = { throwErr: "ECONNREFUSED" };
  const mutNet = await T.registerLocalHubOnPeer("https://home.example.com", "tok-for-b", "home.example.com", {
    candidates: ["https://devbox.example.com"],
    localName: "云端开发机",
  });
  assert.equal(mutNet.ok, false);
  assert.equal(mutNet.reason, "failed");
  assert.equal(fetchLog.some((f) => f.url === "/api/devices/dev_peer_1/delete"), true);

  // English i18n check for Popover.
  registerBehavior = { ok: true, status: 200, body: { ok: true } };
  i18nCtx.CalicoI18n.setLang("en");
  T.renderHubSwitcher();
  T.openHubSwitchPop(btn);
  assert.equal(pop.innerHTML.includes("Switch Hub"), true, "English popover title");
  assert.equal(pop.innerHTML.includes("Manage Hubs"), true, "English popover Manage Hubs link");
  assert.equal(pop.innerHTML.includes('<span class="hsp-tag">Current</span>'), false, "English popover omits redundant Current tag on active row");
  assert.equal(pop.innerHTML.includes('<span class="hsp-tag">Invalid URL</span>'), true, "English popover keeps Invalid URL status tag");
  T.closeHubSwitchPop();

  // ── 8. The Hub this tab came from: offered by its address, never trusted ───
  const arrive = (query) => {
    session.clear();
    locObj.search = query;
    T.takeReturnHub();
    return T.returnHub();
  };
  T.setHubs([]);
  assert.equal(arrive("?x=1&from_hub=" + encodeURIComponent("https://home.example.com/calico/") + "&from_name=" + encodeURIComponent("家里\u202e Mac")).url, "https://home.example.com/calico");
  assert.equal(locObj.search, "?x=1", "the hand-off leaves the address at once, the rest of it stays");
  assert.equal(T.returnHub().name, "家里 Mac", "no control or direction marks in a name anyone could write");
  T.renderHubSwitcher();
  assert.equal(btn.hidden, false, "no Hub linked here, and still a way back");
  T.openHubSwitchPop(btn);
  assert.equal(pop.innerHTML.includes("https://home.example.com/calico"), true, "its row shows where it leads");
  assert.equal(pop.innerHTML.includes('<span class="hsp-tag">Previous</span>'), true);
  T.closeHubSwitchPop();
  navHistory.length = fetchLog.length = toasts.length = 0;
  const rBack = await T.switchToHub(T.returnHub(), { newTab: false });
  assert.equal(rBack.mode, "return");
  assert.equal(navHistory[0].url, fromHere("https://home.example.com/calico"));
  assert.equal(fetchLog.length + toasts.length, 0, "nothing asked of it, nothing to warn of");
  T.setHubs([{ key: "h9", name: "Home", url: "https://home.example.com/calico/", token: "t" }]);
  assert.equal(T.returnHub(), null, "linked here, it has its own row");
  T.setHubs([]);
  for (const bad of ["javascript:alert(1)", "data:text/html,x", "//evil.example.com", "/api/logout", "https://u:p@evil.example.com", "https://evil.example.com/?next=1", "https://evil.example.com/#t=1", "ftp://evil.example.com", "https://devbox.example.com", "https://evil.example.com/" + "a".repeat(600)]) {
    assert.equal(arrive("?from_hub=" + encodeURIComponent(bad)), null, bad.slice(0, 60));
  }
  assert.equal(navHistory.length, 1, "arriving opens nothing");
  T.renderHubSwitcher();
  assert.equal(btn.hidden, true);

  // Left for another page while the code is being fetched: the answer moves nothing, and the next switch is free to go.
  navHistory.length = 0;
  const pending = T.switchToHub(hubHome, { newTab: false });
  for (const fn of winListeners.get("pagehide") || []) fn({});
  assert.equal((await pending).reason, "left");
  assert.equal(navHistory.length, 0);
  assert.equal((await T.switchToHub(hubHome, { newTab: false })).mode, "pair");

  // Two picked one after the other: the page goes to the last, and a tab opened for the first still gets there.
  navHistory.length = openedTabs.length = 0;
  const other = { key: "h2", name: "gpu", url: "https://gpu.example.com:7788", token: "tok-gpu" };
  const picks = await Promise.all([T.switchToHub(hubHome, { newTab: true }), T.switchToHub(hubHome, { newTab: false }), T.switchToHub(other, { newTab: false })]);
  assert.deepEqual(picks.map((r) => r.mode || r.reason), ["pair-newtab", "left", "pair"]);
  assert.deepEqual(navHistory.map((n) => new URL(n.url).host), ["gpu.example.com:7788"]);
  assert.equal(openedTabs[0].navs.length, 1);
  navHistory.length = 0;
  const plain = await Promise.all([T.switchToHub(hubHome, { newTab: false }), T.switchToHub({ key: "h4", name: "plain-hub", url: "https://plain.example.com", token: "" }, { newTab: false })]);
  assert.equal(plain[0].reason, "left", "the last one needs no code: it still is the last one");
  assert.equal(navHistory.length, 1);
  assert.equal((await T.switchToHub(hubHome, { newTab: false })).mode, "pair", "stopped there, the first can be picked again");

  // An https page never opens a stream to an http Hub, which a browser refuses over and over; this computer's own it may.
  T.connectHub({ key: "m1", name: "lan", url: "http://192.168.1.20:7788", token: "t" });
  assert.equal(!!T.remoteOf("m1").es, false);
  T.connectHub({ key: "m2", name: "here", url: "http://127.0.0.1:7788", token: "t" });
  assert.equal(!!T.remoteOf("m2").es, true);

  console.log("ALL_QUICK_HUB_SWITCH_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("quick hub switch runtime test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_QUICK_HUB_SWITCH_TESTS_OK") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
