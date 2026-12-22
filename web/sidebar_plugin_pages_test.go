package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSidebarAdaptivePagePluginsEntry(t *testing.T) {
	t.Parallel()

	indexBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	sideCSSBytes, err := os.ReadFile(filepath.Join("css", "07-header-onboarding-sidebar.css"))
	if err != nil {
		t.Fatalf("read web/css/07-header-onboarding-sidebar.css: %v", err)
	}
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}

	indexHTML := string(indexBytes)
	sideCSS := string(sideCSSBytes)
	i18nJS := string(i18nBytes)

	// 1. Static placement (bottom-left low-frequency zone above side-foot / sr-foot, zero .side-scroll CLS) and visual iron-rule guardrails
	sideNavEndIdx := strings.Index(indexHTML, "</nav>")
	sideScrollIdx := strings.Index(indexHTML, `<div class="side-scroll">`)
	sidePluginsIdx := strings.Index(indexHTML, `<div class="side-plugins" id="side-plugins" hidden></div>`)
	sideFootIdx := strings.Index(indexHTML, `<footer class="side-foot">`)
	if sideNavEndIdx < 0 || sideScrollIdx < 0 || sidePluginsIdx < 0 || sideFootIdx < 0 || sidePluginsIdx <= sideScrollIdx || sidePluginsIdx >= sideFootIdx {
		t.Fatalf("web/index.html must mount hidden #side-plugins in bottom-left zone below .side-scroll and above .side-foot (navEnd=%d, scroll=%d, plugins=%d, foot=%d)", sideNavEndIdx, sideScrollIdx, sidePluginsIdx, sideFootIdx)
	}
	srMidIdx := strings.Index(indexHTML, `<div class="sr-mid">`)
	railPluginsIdx := strings.Index(indexHTML, `<div class="sr-plugins" id="rail-plugins" hidden></div>`)
	srFootIdx := strings.Index(indexHTML, `<div class="sr-foot">`)
	if srMidIdx < 0 || railPluginsIdx < 0 || srFootIdx < 0 || railPluginsIdx <= srMidIdx || railPluginsIdx >= srFootIdx {
		t.Fatalf("web/index.html must mount hidden #rail-plugins in bottom-left rail zone below .sr-mid and above .sr-foot (mid=%d, plugins=%d, foot=%d)", srMidIdx, railPluginsIdx, srFootIdx)
	}
	if !strings.Contains(indexHTML, `<div id="side-plugins-pop" class="side-plugins-pop" popover="auto" role="dialog"`) {
		t.Fatal("web/index.html missing native popover #side-plugins-pop")
	}

	// Visual iron rules: desktop 1px border zero shadow, pure GPU opacity fade, monochrome tokens, zero transform bounce
	popIdx := strings.Index(sideCSS, "#side-plugins-pop {")
	if popIdx < 0 {
		t.Fatal("07-header-onboarding-sidebar.css missing #side-plugins-pop rule")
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
			t.Errorf("#side-plugins-pop rule missing %q:\n%s", want, popRule)
		}
	}
	if strings.Contains(popRule, "transform") {
		t.Errorf("#side-plugins-pop must use pure GPU opacity fade without transform:\n%s", popRule)
	}
	for _, want := range []string{
		".side-plugins[hidden] { display: none; }",
		".sr-plugins[hidden] { display: none; }",
		"@supports not selector(:popover-open)",
		"@media (max-width: 760px), (pointer: coarse)",
		".spp-foot {",
		".spp-manage {",
	} {
		if !strings.Contains(sideCSS, want) {
			t.Errorf("07-header-onboarding-sidebar.css missing %q", want)
		}
	}
	// Ensure zero main chat area (#v-calico) injection for plugin entries
	vCalicoStart := strings.Index(indexHTML, `<section class="view" id="v-calico"`)
	vCalicoEnd := strings.Index(indexHTML[vCalicoStart+1:], "</section>")
	if vCalicoStart >= 0 && vCalicoEnd > 0 {
		vCalicoHTML := indexHTML[vCalicoStart : vCalicoStart+1+vCalicoEnd]
		if strings.Contains(vCalicoHTML, "side-plugins") || strings.Contains(vCalicoHTML, "nav-plugin") {
			t.Fatal("#v-calico main chat view must not inject sidebar plugin entries")
		}
	}
	// Ensure helper functions use hoisted function declarations (anti-TDZ)
	appJSStr := string(AppJS())
	for _, hoisted := range []string{
		"function parseSafePluginPageUrl(",
		"function pluginSidebarEntry(",
		"function pluginIsEnabledForPage(",
		"function sidePluginsGlyphSVG(",
		"function sidePluginExtSVG(",
		"function sidePluginChevSVG(",
	} {
		if !strings.Contains(appJSStr, hoisted) {
			t.Errorf("web/app.js must declare %q as hoisted function to prevent TDZ", hoisted)
		}
	}

	// Bilingual i18n keys
	for _, k := range []string{
		"side.pluginPages",
		"side.pluginPagesTitle",
		"side.pluginOpenTip",
	} {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", k, n)
		}
	}

	// 2. Runtime Node VM behavioral contracts against assembled web/app.js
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
  };
}

const bySel = new Map();
const docListeners = new Map();
const winListeners = new Map();
let focusedEl = null;
let fakeInnerW = 1280;
let fakeInnerH = 800;

function makeEl(id = "", tagName = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  let popOpen = false;
  let hiddenVal = id === "#side-plugins" || id === "#rail-plugins";
  let innerHTMLVal = "";
  let rect = { left: 10, right: 260, top: 112, bottom: 142, width: 250, height: 30 };
  const el = {
    id: id.replace(/^#/, ""), tagName, value: "", disabled: false, checked: false, open: false,
    className: "", title: "", tabIndex: 0, isConnected: true, offsetParent: {},
    dataset: {}, children: [], classList: makeClassList(),
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 260, offsetWidth: 260, offsetHeight: 30,
    style: {
      top: "", bottom: "", left: "", right: "", width: "", maxHeight: "", opacity: "", transform: "",
      setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; },
    },
    get hidden() { return hiddenVal; },
    set hidden(v) { hiddenVal = !!v; },
    get innerHTML() { return innerHTMLVal; },
    set innerHTML(v) { innerHTMLVal = String(v ?? ""); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const l = listeners.get(type); if (!l) return;
      const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      let prevented = false;
      const e = {
        type, target: el, currentTarget: el, button: 0, detail: 1, isPrimary: true, pointerType: "mouse",
        preventDefault() { prevented = true; },
        stopPropagation() {},
        ...ev,
      };
      for (const fn of (listeners.get(type) || []).slice()) fn(e);
      return { prevented };
    },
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
    focus() { focusedEl = el; },
    closest(sel) {
      const parts = sel.split(",").map((x) => x.trim());
      for (const p of parts) {
        if (p.startsWith("#") && el.id === p.slice(1)) return el;
        if (p.startsWith(".") && el.classList.contains(p.slice(1))) return el;
        if (p === "a.spp-item" && el.classList.contains("spp-item")) return el;
      }
      return null;
    },
    contains(t) { return t === el; },
    _qs: {}, _qsa: {},
    querySelector(s) {
      if (el._qs[s] !== undefined) return el._qs[s];
      el._qs[s] = makeEl(id + " " + s);
      return el._qs[s];
    },
    querySelectorAll(s) {
      return el._qsa[s] || [];
    },
    append() {},
    appendChild(c) { el.children.push(c); return c; },
  };
  return el;
}

const getEl = (sel) => {
  if (!bySel.has(sel)) bySel.set(sel, makeEl(sel));
  return bySel.get(sel);
};

// Pre-create key sidebar & popover elements
const sidePlugins = getEl("#side-plugins");
const railPlugins = getEl("#rail-plugins");
const pop = getEl("#side-plugins-pop");
getEl("#super-thread").parentElement = makeEl("super-viewer");
const navPluginsBtn = getEl("#nav-plugins-btn");
navPluginsBtn.classList.add("nav-plugin-trigger");
navPluginsBtn.setRect({ left: 10, right: 260, top: 112, bottom: 142, width: 250, height: 30 });
const railPluginsBtn = getEl("#rail-plugins-btn");
railPluginsBtn.classList.add("sr-plugin-trigger");
railPluginsBtn.setRect({ left: 10, right: 44, top: 112, bottom: 146, width: 34, height: 34 });

const storage = new Map();
const fetchLog = [];
let mockPluginsResp = { plugins: [], errors: [], summary: { total: 0, running: 0, stopped: 0, error: 0 } };
let sseListeners = {};
class FakeEventSource {
  constructor(url) { this.url = url; this.readyState = 1; sseListeners = {}; }
  addEventListener(k, fn) { sseListeners[k] = fn; }
  close() { this.readyState = 2; }
}
function HTMLElement() {}
HTMLElement.prototype.popover = null;
class NoopObserver { observe() {} unobserve() {} disconnect() {} }

const ctx = {
  console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, URLSearchParams, Promise, RegExp, Error,
  HTMLElement, Element: HTMLElement, HTMLDialogElement: HTMLElement, Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  dispatchEvent(ev) {
    const type = ev?.type;
    for (const fn of (winListeners.get(type) || []).slice()) fn(ev);
  },
  MutationObserver: NoopObserver, ResizeObserver: NoopObserver, IntersectionObserver: NoopObserver,
  EventSource: FakeEventSource,
  performance: { now: () => 1000 },
  CSS: { escape: (s) => String(s), supports: () => false },
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { fn(1016); return 1; }, cancelAnimationFrame() {},
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") ? fakeInnerW <= 760 : false, addEventListener() {} }),
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  navigator: { language: "zh-CN", platform: "MacIntel", userAgent: "Safari", maxTouchPoints: 0 },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
  get innerWidth() { return fakeInnerW; },
  get innerHeight() { return fakeInnerH; },
  document: {
    hidden: false, title: "Calico",
    get activeElement() { return focusedEl; },
    documentElement: { lang: "zh-CN", dataset: { lang: "zh" }, classList: makeClassList(), style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } }, setAttribute() {} },
    body: { classList: makeClassList(), style: { setProperty() {} }, append() {}, appendChild() {}, contains: () => true },
    head: { appendChild() {} },
    querySelector: getEl,
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag),
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
  },
  addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  fetch: async (url) => {
    fetchLog.push(String(url));
    if (String(url).startsWith("/api/super/plugins")) {
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => mockPluginsResp, text: async () => JSON.stringify(mockPluginsResp) };
    }
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, integrations: [], peers: [], entries: [], workers: [] }), text: async () => "{}" };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx);

const hook = "  globalThis.__T = { messageActions, parseSafePluginPageUrl, pluginSidebarEntry, pluginCanOpenWeb, pluginOpenWebHref, sidebarWebPlugins, writeSidePluginsCache, clearSidePluginsCache, renderSidePluginPages, openSidePluginsPop, closeSidePluginsPop, isSidePluginsPopOpen, setPluginsPayload: (p) => { pluginsPayload = p; }, getAutoTab: () => autoTab, setAutoTab: (t) => { autoTab = t; }, setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, setSideCollapsed, connect };\n})();";
vm.runInContext(appSrc.replace(marker, hook), ctx);

const T = ctx.__T;
const tick = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };

(async () => {
  // 1) 0 enabled page plugins (including disabled, stopped, error, no-web_url, javascript: URL) -> hidden & 0 space
  T.setPluginsPayload({
    plugins: [
      { id: "p-stop", name: "Stopped UI", kind: "service", state: "stopped", enabled: false, capabilities: { start: true, toggle: true }, web_url: "https://stopped.example.com" },
      { id: "p-dis", name: "Disabled UI", kind: "provider", state: "disabled", enabled: false, capabilities: { toggle: true }, web_url: "https://disabled.example.com" },
      { id: "p-err", name: "Broken UI", kind: "service", state: "error", enabled: true, capabilities: { start: true }, web_url: "https://broken.example.com" },
      { id: "p-cli", name: "No Web CLI", kind: "service", state: "connected", enabled: true, capabilities: { start: true } },
      { id: "p-xss", name: "Bad URL", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "javascript:alert(1)" },
    ],
  });
  T.renderSidePluginPages();
  assert.equal(T.sidebarWebPlugins().length, 0, "non-enabled / non-web / unsafe plugins must be excluded");
  assert.equal(sidePlugins.hidden, true, "0 enabled page plugins: #side-plugins stays hidden");
  assert.equal(sidePlugins.innerHTML, "", "0 enabled page plugins: #side-plugins stays empty");
  assert.equal(railPlugins.hidden, true, "0 enabled page plugins: #rail-plugins stays hidden");
  assert.equal(railPlugins.innerHTML, "", "0 enabled page plugins: #rail-plugins stays empty");

  // 2) 1 enabled page plugin -> 1 faint direct external link (preferring web_proxy_url), no disabled section/pin/star/count
  T.setPluginsPayload({
    plugins: [
      { id: "dash", name: "看板", kind: "service", icon: "cpu", state: "connected", enabled: true, capabilities: { start: true }, web_url: "http://127.0.0.1:9000", web_proxy_url: "/plugins/dash/" },
      { id: "p-dis", name: "停用插件", kind: "service", state: "disabled", enabled: false, capabilities: { start: true }, web_url: "https://disabled.example.com" },
    ],
  });
  T.renderSidePluginPages();
  assert.equal(sidePlugins.hidden, false);
  assert.equal(sidePlugins.dataset.mode, "inline");
  assert.equal((sidePlugins.innerHTML.match(/class="nav-item nav-plugin-link"/g) || []).length, 1, "1 inline link in sidebar");
  assert.ok(sidePlugins.innerHTML.includes('href="/plugins/dash/"') && sidePlugins.innerHTML.includes('target="_blank"') && sidePlugins.innerHTML.includes('rel="noopener noreferrer"'), "inline link uses safe proxy href in new tab");
  assert.ok(!sidePlugins.innerHTML.includes("停用插件"), "disabled plugins never appear in sidebar");
  assert.equal(railPlugins.hidden, false);
  assert.equal(railPlugins.dataset.mode, "inline");
  assert.equal((railPlugins.innerHTML.match(/class="sr-btn sr-plugin-link"/g) || []).length, 1, "1 inline icon link in narrow rail");

  // 3) 2 enabled page plugins -> 2 faint direct external links in both expanded sidebar and narrow rail
  T.setPluginsPayload({
    plugins: [
      { id: "dash", name: "看板", kind: "service", icon: "cpu", state: "connected", enabled: true, capabilities: { start: true }, web_proxy_url: "/plugins/dash/" },
      { id: "docs", name: "文档库", kind: "provider", icon: "gitforge", state: "connected", enabled: true, capabilities: { toggle: true }, web_url: "https://docs.example.com" },
    ],
  });
  T.renderSidePluginPages();
  assert.equal(sidePlugins.dataset.mode, "inline");
  assert.equal((sidePlugins.innerHTML.match(/class="nav-item nav-plugin-link"/g) || []).length, 2, "2 inline links in sidebar");
  assert.equal((railPlugins.innerHTML.match(/class="sr-btn sr-plugin-link"/g) || []).length, 2, "2 inline icon links in narrow rail");

  // 4) >=3 enabled page plugins -> collapses into 1 single row 「插件页面」 (zero count pill, zero pin/star) + light popover
  T.setPluginsPayload({
    plugins: [
      { id: "dash", name: "看板", kind: "service", icon: "cpu", state: "connected", enabled: true, capabilities: { start: true }, web_proxy_url: "/plugins/dash/" },
      { id: "docs", name: "文档库", kind: "provider", icon: "gitforge", state: "connected", enabled: true, capabilities: { toggle: true }, web_url: "https://docs.example.com" },
      { id: "metrics", name: "监控台", kind: "service", icon: "terminal", state: "connected", enabled: true, capabilities: { start: true }, web_url: "https://metrics.example.com" },
    ],
  });
  T.renderSidePluginPages();
  assert.equal(sidePlugins.hidden, false);
  assert.equal(sidePlugins.dataset.mode, "popover");
  assert.ok(sidePlugins.innerHTML.includes('id="nav-plugins-btn"') && sidePlugins.innerHTML.includes(">插件页面<"), "collapses to 1-line 插件页面 trigger");
  assert.ok(!sidePlugins.innerHTML.includes("count-pill") && !sidePlugins.innerHTML.includes(">3<"), "no duplicate count pill on trigger");
  assert.equal(railPlugins.hidden, false);
  assert.equal(railPlugins.dataset.mode, "popover");
  assert.ok(railPlugins.innerHTML.includes('id="rail-plugins-btn"'), "narrow rail collapses to 1 icon trigger");

  // Open popover from expanded sidebar trigger at bottom-left on desktop (anchors upward from bottom)
  navPluginsBtn.setRect({ left: 10, right: 260, top: 716, bottom: 746, width: 250, height: 30 });
  sidePlugins.dispatch("pointerdown", { target: navPluginsBtn });
  sidePlugins.dispatch("click", { target: navPluginsBtn, detail: 1 });
  assert.equal(T.isSidePluginsPopOpen(), true, "clicking #nav-plugins-btn opens #side-plugins-pop");
  assert.equal(navPluginsBtn.getAttribute("aria-expanded"), "true");
  assert.equal(pop.style.left, "268px", "desktop popover opens cleanly to the right of sidebar (260 + 8)");
  assert.equal(pop.style.bottom, "54px", "bottom-left desktop popover anchors upward from viewport bottom (800 - 746)");
  assert.equal(pop.style.top, "", "bottom-anchored desktop popover leaves top unset");
  assert.equal((pop.innerHTML.match(/class="spp-item"/g) || []).length, 3, "popover lists all 3 enabled page plugins");
  assert.ok(pop.innerHTML.includes('<ul class="spp-list" role="list">'), "popover list declares role=list for Safari/VoiceOver");
  assert.ok(pop.innerHTML.includes('id="spp-manage-link"') && pop.innerHTML.includes('href="#/auto?tab=integrations"') && pop.innerHTML.includes("管理 ›"), "popover footer includes 管理 › jumping to integrations");
  // Ensure zero OS color emoji or iframe shell
  assert.ok(!/[\u{1F300}-\u{1FAFF}]/u.test(sidePlugins.innerHTML + railPlugins.innerHTML + pop.innerHTML), "no OS color emoji in plugin UI");
  assert.ok(!pop.innerHTML.includes("<iframe"), "no in-page iframe fake shell");

  // Re-click with pointerdown light-dismiss toggles closed cleanly (no bounce reopen)
  sidePlugins.dispatch("pointerdown", { target: navPluginsBtn });
  pop.hidePopover();
  sidePlugins.dispatch("click", { target: navPluginsBtn, detail: 1 });
  assert.equal(T.isSidePluginsPopOpen(), false, "re-clicking trigger stays closed after native light-dismiss");
  assert.equal(navPluginsBtn.getAttribute("aria-expanded"), "false");

  // Open from narrow rail button at bottom-left (tablet/collapsed desktop)
  railPluginsBtn.setRect({ left: 10, right: 44, top: 610, bottom: 644, width: 34, height: 34 });
  railPlugins.dispatch("pointerdown", { target: railPluginsBtn });
  railPlugins.dispatch("click", { target: railPluginsBtn, detail: 1 });
  assert.equal(T.isSidePluginsPopOpen(), true, "narrow rail trigger opens #side-plugins-pop");
  assert.equal(railPluginsBtn.getAttribute("aria-expanded"), "true");
  assert.equal(pop.style.left, "52px", "narrow rail popover opens to the right of rail (44 + 8)");
  assert.equal(pop.style.bottom, "156px", "bottom-left narrow rail popover anchors upward from bottom (800 - 644)");

  // Clicking a plugin link inside popover closes popover without preventDefault (lets native new tab open)
  const fakeItem = makeEl("", "A");
  fakeItem.classList.add("spp-item");
  const itemClickRes = pop.dispatch("click", { target: fakeItem });
  assert.equal(itemClickRes.prevented, false, "clicking plugin link must not preventDefault so browser opens new tab");
  assert.equal(T.isSidePluginsPopOpen(), false, "clicking plugin link closes popover");

  // Mobile (390px): bottom-left trigger opens directly above trigger spanning sidebar width with 12px margin
  fakeInnerW = 390;
  fakeInnerH = 844;
  navPluginsBtn.setRect({ left: 8, right: 382, top: 740, bottom: 778, width: 374, height: 38 });
  sidePlugins.dispatch("pointerdown", { target: navPluginsBtn });
  sidePlugins.dispatch("click", { target: navPluginsBtn, detail: 0 });
  assert.equal(T.isSidePluginsPopOpen(), true);
  assert.equal(pop.style.left, "12px", "mobile popover aligns with 12px horizontal gutter");
  assert.equal(pop.style.width, "366px", "mobile popover fits cleanly within 390px viewport");
  assert.equal(pop.style.bottom, "110px", "bottom-left mobile popover opens upward above trigger (844 - 740 + 6)");
  assert.equal(pop.style.top, "", "upward mobile popover leaves top unset");

  // Clicking 管理 › closes popover and switches autoTab -> integrations
  T.setAutoTab("memory");
  T.setView("calico");
  const fakeManage = makeEl("#spp-manage-link", "A");
  pop.dispatch("click", { target: fakeManage });
  assert.equal(T.isSidePluginsPopOpen(), false, "clicking 管理 › closes popover");
  assert.equal(T.getAutoTab(), "integrations", "clicking 管理 › targets integrations tab");

  // Keyboard navigation + Escape focus restore
  fakeInnerW = 1280;
  fakeInnerH = 800;
  const k1 = makeEl("", "A"); k1.classList.add("spp-item");
  const k2 = makeEl("", "A"); k2.classList.add("spp-manage");
  pop._qs = { "a.spp-item": k1 };
  pop._qsa = { "a.spp-item, a.spp-manage": [k1, k2] };
  T.openSidePluginsPop(navPluginsBtn, { fromPointer: false });
  assert.equal(focusedEl, k1, "keyboard open focuses first plugin link");
  pop.dispatch("keydown", { key: "ArrowDown" });
  assert.equal(focusedEl, k2, "ArrowDown moves to next link");
  pop.dispatch("keydown", { key: "Escape" });
  assert.equal(T.isSidePluginsPopOpen(), false, "Escape closes popover");
  assert.equal(focusedEl, navPluginsBtn, "Escape restores focus to trigger");

  // Collapsing sidebar while popover is open closes popover
  T.openSidePluginsPop(navPluginsBtn, { fromPointer: true });
  assert.equal(T.isSidePluginsPopOpen(), true);
  T.setSideCollapsed(true, { immediate: true });
  assert.equal(T.isSidePluginsPopOpen(), false, "collapsing sidebar closes open plugin popover");

  // Dropping 3 -> 2 while popover open closes popover and returns to inline 2 links
  T.openSidePluginsPop(navPluginsBtn, { fromPointer: true });
  assert.equal(T.isSidePluginsPopOpen(), true);
  T.setPluginsPayload({
    plugins: [
      { id: "dash", name: "看板", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_proxy_url: "/plugins/dash/" },
      { id: "docs", name: "文档库", kind: "provider", state: "connected", enabled: true, capabilities: { toggle: true }, web_url: "https://docs.example.com" },
    ],
  });
  T.renderSidePluginPages();
  assert.equal(T.isSidePluginsPopOpen(), false, "dropping below 3 closes open popover");
  assert.equal(sidePlugins.dataset.mode, "inline", "2 plugins switch back to inline mode");

  // English i18n parity
  ctx.window.CalicoI18n.setLang("en");
  T.setPluginsPayload({
    plugins: [
      { id: "a", name: "Alpha", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "https://a.example.com" },
      { id: "b", name: "Beta", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "https://b.example.com" },
      { id: "c", name: "Gamma", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "https://c.example.com" },
    ],
  });
  T.renderSidePluginPages();
  assert.ok(sidePlugins.innerHTML.includes(">Plugin pages<"), "English trigger label");
  T.openSidePluginsPop(navPluginsBtn, { fromPointer: true });
  assert.ok(pop.innerHTML.includes("Manage ›"), "English manage footer label");
  T.closeSidePluginsPop();

  // SSE plugins_summary change while on #/calico refreshes plugins and updates sidebar automatically
  T.setView("calico");
  T.setSup({ plugins_summary: { total: 0, running: 0, stopped: 0, error: 0 } });
  T.setPluginsPayload({ plugins: [] });
  T.renderSidePluginPages();
  assert.equal(sidePlugins.hidden, true);
  T.connect();
  fetchLog.length = 0;
  let actionPayload;
  const configureActions = T.messageActions.configure;
  T.messageActions.configure = payload => { actionPayload = payload; };
  mockPluginsResp = {
    plugins: [
      { id: "live1", name: "Live Dash", kind: "service", state: "connected", enabled: true, capabilities: { start: true },
        web_url: "https://live.example.com", web_proxy_url: "/plugins/live1/",
        message_actions: [{ id: "inspect", title: "Inspect", scope: "message", path: "/inspect" }] },
    ],
    errors: [],
    summary: { total: 1, running: 1, stopped: 0, error: 0 },
  };
  sseListeners.super({ data: JSON.stringify({ entries: [], workers: [], queued: 0, plugins_summary: { total: 1, running: 1, stopped: 0, error: 0 } }) });
  await tick();
  assert.ok(fetchLog.some((u) => u.startsWith("/api/super/plugins")), "SSE plugins_summary change fetches /api/super/plugins outside Integrations view");
  T.messageActions.configure = configureActions;
  assert.equal(actionPayload.plugins[0].message_actions[0].path, "/inspect", "SSE refresh forwards actions to chat");
  assert.equal(sidePlugins.hidden, false, "SSE refresh populates sidebar plugin entry");
  assert.ok(sidePlugins.innerHTML.includes("Live Dash"), "sidebar displays newly started page plugin");

  // 5) URL safety validator matrix (safe root-relative & http/https vs unsafe schemes/traversal)
  assert.equal(T.parseSafePluginPageUrl("/plugins/dash/"), "/plugins/dash/");
  assert.equal(T.parseSafePluginPageUrl("/plugins/dash/board?tab=1#top"), "/plugins/dash/board?tab=1#top");
  assert.equal(T.parseSafePluginPageUrl("/custom-page"), "/custom-page");
  assert.equal(T.parseSafePluginPageUrl("https://docs.example.com/guide"), "https://docs.example.com/guide");
  assert.equal(T.parseSafePluginPageUrl("http://127.0.0.1:9000/ui"), "http://127.0.0.1:9000/ui");
  for (const bad of [
    "", "javascript:alert(1)", "  JavaScript:alert(1)", "java\tscript:alert(1)",
    "data:text/html,<script>alert(1)</script>", "vbscript:msgbox(1)", "file:///etc/passwd",
    "blob:https://example.com/1", "//evil.example.com/x", "/\\evil.example.com/x",
    "/%5cevil.example.com/x", "/../etc/passwd", "/plugins/dash/%2e%2e/other",
    "https://user:pass@example.com/", "relative/no-slash", "/has space", "/line\nbreak",
  ]) {
    assert.equal(T.parseSafePluginPageUrl(bad), "", "unsafe URL must be rejected: " + JSON.stringify(bad));
  }

  // 6) Backend sidebar metadata: custom short title, safe relative path, custom git icon, opt-out, fail-closed unsafe sidebar URL
  ctx.window.CalicoI18n.setLang("zh");
  const optOutPlugin = { id: "hidden-ui", name: "Hidden UI", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "http://127.0.0.1:9009", web_proxy_url: "/plugins/hidden-ui/", sidebar: { enabled: false } };
  const unsafeSbPlugin = { id: "bad-sb", name: "Bad SB", kind: "service", state: "connected", enabled: true, capabilities: { start: true }, web_url: "https://safe.example.com", sidebar: { enabled: true, title: "Bad", url: "javascript:alert(1)" } };
  const customSbPlugin = { id: "custom-sb", name: "Very Long Plugin Name", kind: "service", icon: "plug", state: "connected", enabled: true, capabilities: { start: true }, sidebar: { enabled: true, title: "概览", url: "/plugins/custom-sb/overview?tab=1", icon: "git" } };
  const errProvider = { id: "err-prov", name: "Broken Provider", kind: "provider", state: "error", enabled: true, capabilities: { toggle: true }, web_url: "https://broken.example.com" };
  assert.equal(T.pluginCanOpenWeb(optOutPlugin), true, "opt-out plugin remains openable from Integrations card");
  assert.equal(T.pluginSidebarEntry(optOutPlugin), null, "sidebar.enabled=false hides plugin from sidebar");
  assert.equal(T.pluginSidebarEntry(unsafeSbPlugin), null, "unsafe sidebar.url fails closed instead of falling back");
  assert.equal(T.pluginSidebarEntry(errProvider), null, "error-state provider excluded from sidebar");
  T.setPluginsPayload({ plugins: [optOutPlugin, unsafeSbPlugin, customSbPlugin, errProvider] });
  T.renderSidePluginPages();
  assert.equal(T.sidebarWebPlugins().length, 1, "only valid non-opted-out sidebar plugin rendered");
  assert.equal(sidePlugins.dataset.mode, "inline");
  assert.ok(sidePlugins.innerHTML.includes('href="/plugins/custom-sb/overview?tab=1"') && sidePlugins.innerHTML.includes(">概览<"), "sidebar uses custom short title and safe relative URL");
  assert.ok(sidePlugins.innerHTML.includes('cx="6.5" cy="6.5"'), "sidebar.icon=git renders monochrome gitforge SVG");
  assert.ok(!sidePlugins.innerHTML.includes("Hidden UI") && !sidePlugins.innerHTML.includes("Bad SB") && !sidePlugins.innerHTML.includes("Broken Provider"), "excluded plugins never render in sidebar");

  // 7) Cache round-trip preserves custom short title, relative path, and sidebar icon across cold start
  T.writeSidePluginsCache({ plugins: [customSbPlugin] });
  T.setSup({ plugins_summary: { total: 1, running: 1, stopped: 0, error: 0 } });
  T.setPluginsPayload(null);
  const cachedItems = T.sidebarWebPlugins();
  assert.equal(cachedItems.length, 1);
  assert.equal(cachedItems[0].name, "概览");
  assert.equal(cachedItems[0].href, "/plugins/custom-sb/overview?tab=1");
  assert.equal(cachedItems[0].icon, "git");
  T.clearSidePluginsCache();

  // 8) Live language switch event re-renders sidebar plugin trigger labels automatically
  T.setPluginsPayload({
    plugins: [
      { id: "p1", name: "One", kind: "service", state: "connected", enabled: true, sidebar: { enabled: true, title: "One", url: "/p1" } },
      { id: "p2", name: "Two", kind: "service", state: "connected", enabled: true, sidebar: { enabled: true, title: "Two", url: "/p2" } },
      { id: "p3", name: "Three", kind: "service", state: "connected", enabled: true, sidebar: { enabled: true, title: "Three", url: "/p3" } },
    ],
  });
  T.renderSidePluginPages();
  assert.ok(sidePlugins.innerHTML.includes(">插件页面<"), "starts in zh");
  ctx.window.CalicoI18n.setLang("en");
  assert.ok(sidePlugins.innerHTML.includes(">Plugin pages<"), "calico:lang event updates sidebar plugin label to en automatically");

  // 9) Tablet breakpoint (761-1000px) overlay .side-full alignment anchors popover outside drawer border
  fakeInnerW = 820;
  fakeInnerH = 900;
  const fakeSideFull = makeEl("#side-full");
  fakeSideFull.setRect({ left: 0, right: 286, top: 0, bottom: 900, width: 286, height: 900 });
  const tabletBtn = makeEl("#nav-plugins-btn", "BUTTON");
  tabletBtn.classList.add("nav-plugin-trigger");
  tabletBtn.setRect({ left: 10, right: 276, top: 800, bottom: 834, width: 266, height: 34 });
  tabletBtn.closest = (sel) => (sel === ".side-full" ? fakeSideFull : null);
  T.openSidePluginsPop(tabletBtn, { fromPointer: true });
  assert.equal(pop.style.left, "294px", "tablet overlay popover aligns right of .side-full (286 + 8)");
  assert.equal(pop.style.bottom, "66px", "tablet overlay popover anchors upward cleanly (900 - 834)");
  T.closeSidePluginsPop();
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, ".", script, appJSPath); err != nil {
		t.Fatalf("sidebar adaptive page plugins contract failed: %v\n%s", err, string(out))
	}
}
