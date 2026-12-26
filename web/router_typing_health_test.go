package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRouterTypingHealthUIAndNicknameBinding(t *testing.T) {
	t.Parallel()

	// Static guards: zero "主 Agent" in shipped frontend copy/markup/scripts,
	// required ARIA / power-saving / motion / mobile CSS contracts present.
	appJS := string(AppJS())
	appCSS := string(AppCSS())
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read i18n.js: %v", err)
	}
	i18nSrc := string(i18nBytes)
	htmlBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	htmlSrc := string(htmlBytes)

	for name, body := range map[string]string{
		"web/i18n.js":    i18nSrc,
		"web/index.html": htmlSrc,
		"web/app.js":     appJS,
		"web/app.css":    appCSS,
	} {
		if strings.Contains(body, "主 Agent") {
			t.Fatalf("%s must not contain hardcoded label \"主 Agent\"; use dynamic Calico nickname placeholder {name}", name)
		}
	}
	for _, jsTarget := range []struct {
		name string
		body string
	}{
		{"web/app.js", appJS},
	} {
		for _, forbiddenJS := range []string{
			"data-tip-dismissed",
			".td-wk-inline[data-tip]",
			`setAttribute?.("data-tip"`,
			"calico.typing.stuckStopped",
			"calico.typing.slowMeta",
			"动效已暂停",
			"td-wk-bar",
			"td-wk-note",
		} {
			if strings.Contains(jsTarget.body, forbiddenJS) {
				t.Fatalf("%s must not retain legacy #td-working box/tooltip/paused logic %q", jsTarget.name, forbiddenJS)
			}
		}
	}
	for _, forbiddenI18n := range []string{
		`"calico.typing.stuckStopped"`,
		`"calico.typing.slowMeta"`,
		"动效已暂停",
	} {
		if strings.Contains(i18nSrc, forbiddenI18n) {
			t.Fatalf("web/i18n.js must not retain removed typing copy %q", forbiddenI18n)
		}
	}
	if !strings.Contains(htmlSrc, `id="td-working" role="status" aria-live="polite" aria-atomic="true" hidden`) {
		t.Fatal("web/index.html must mount #td-working with role=status and aria-live=polite inside #td-body")
	}
	for _, cssTarget := range []struct {
		name string
		body string
	}{
		{"web/app.css", appCSS},
	} {
		for _, cssMarker := range []string{
			"html.is-bg .td-wk-paw",
			"html.is-idle .td-wk-paw",
			"html.is-bg .td-wk-phrase",
			"html.is-idle .td-wk-phrase",
			".td-working.is-inline",
			".td-wk-paw.is-active",
			".td-wk-paw.is-slow",
			".td-wk-paw.is-stuck",
			".td-wk-paw.is-offline",
			".td-wk-inline.is-slow",
			".td-wk-inline.is-stuck",
			".td-wk-inline.is-offline",
			".wk-act-sep",
			"@keyframes td-wk-paw-step",
			"@keyframes td-wk-paw-breathe",
			"@keyframes td-wk-phrase-breathe",
			"@media (prefers-reduced-motion: reduce)",
			"@media (forced-colors: active)",
			".th-pop-cue.is-calico-slow",
			".th-pop-cue.is-calico-stuck",
		} {
			if !strings.Contains(cssTarget.body, cssMarker) {
				t.Fatalf("%s missing expected frameless paw / health rule %q", cssTarget.name, cssMarker)
			}
		}
		for _, forbidden := range []string{
			".im-bubble",
			".im-dots",
			"@keyframes im-dot-bounce",
			"border-radius: 15px 15px 15px 5px",
			"border-radius: 14px 14px 14px 5px",
			".td-working[hidden]",
			".td-wk-inline[data-tip]",
			"data-tip-dismissed",
			"container-name: td-wk-content",
			".td-wk-inline:focus-visible",
			".td-wk-bar",
			".td-wk-note",
			".td-wk-alert-ico",
			".td-wk-static-dot",
			".td-wk-meta.is-stuck",
			".wk-health-meta.is-stuck",
		} {
			if strings.Contains(cssTarget.body, forbidden) {
				t.Fatalf("%s must not retain legacy bubble/box/alert-bar rule %q", cssTarget.name, forbidden)
			}
		}
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tag = "DIV") {
  const subBySel = new Map();
  const el = {
    id, tagName: tag, hidden: false, _className: "", _html: "", textContent: "", value: "", checked: false, disabled: false, open: false,
    scrollTop: 0, scrollHeight: 400, clientHeight: 400,
    dataset: {}, style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } }, attrs: {}, children: [],
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === "class") this.classList._setFromString(v);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        this.dataset[dk] = String(v);
      }
    },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    removeAttribute(k) { delete this.attrs[k]; },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    append() {}, prepend() {},
    appendChild(c) { if (c) { c.parentNode = this; this.children.push(c); } return c; },
    removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); if (c) c.parentNode = null; return c; },
    replaceChild(n, o) { const i = this.children.indexOf(o); if (n) n.parentNode = this; if (o) o.parentNode = null; if (i >= 0) this.children[i] = n; else if (n) this.children.push(n); return o; },
    insertBefore(c) { return this.appendChild(c); }, remove() {}, replaceWith() {},
    focus() {}, blur() {}, scrollTo() {}, scrollIntoView() {},
    querySelector(sel) {
      if (sel === ":scope > .wk-health-extra" || sel === ".wk-health-extra") {
        return this.children.find((c) => c._html && c._html.includes("wk-health-extra")) || null;
      }
      if (!subBySel.has(sel)) subBySel.set(sel, makeEl("", "DIV"));
      return subBySel.get(sel);
    },
    querySelectorAll() { return []; },
    closest() { return null; }, contains() { return false; },
    matches() { return false; },
    getBoundingClientRect() { return { top: 0, bottom: 400, left: 0, right: 320, width: 320, height: 400 }; },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get innerHTML() { return this._html; },
    set innerHTML(v) {
      this._html = String(v || "");
      this._innerHTMLSets = (this._innerHTMLSets || 0) + 1;
      subBySel.clear();
      const titleMatch = this._html.match(/title="([^"]*)"/);
      const dtMatch = this._html.match(/data-tip="([^"]*)"/);
      const arMatch = this._html.match(/aria-label="([^"]*)"/);
      if (this._html.includes("td-wk-inline")) {
        const inlineEl = makeEl("", "DIV");
        if (titleMatch) inlineEl.setAttribute("title", titleMatch[1]);
        if (dtMatch) inlineEl.setAttribute("data-tip", dtMatch[1]);
        if (arMatch) inlineEl.setAttribute("aria-label", arMatch[1]);
        const pm = this._html.match(/class="td-wk-phrase">([^<]*)</);
        const phraseEl = makeEl("", "SPAN");
        if (pm) phraseEl.textContent = pm[1];
        subBySel.set(".td-wk-phrase", phraseEl);
        inlineEl.querySelector = (s) => (s === ".td-wk-phrase" ? phraseEl : makeEl("", "DIV"));
        subBySel.set(".td-wk-inline", inlineEl);
      }
      if (this._html.includes("td-wk-paw")) {
        subBySel.set(".td-wk-paw", makeEl("", "SVG"));
      }
      if (this._html.includes("td-wk-meta is-slow")) {
        const m = makeEl("", "SPAN");
        const mm = this._html.match(/td-wk-meta is-slow"[^>]*>([^<]*)</);
        if (mm) m.textContent = mm[1];
        subBySel.set(".td-wk-meta.is-slow", m);
      }
      if (this._html.includes('class="td-wk-text"')) {
        const t = makeEl("", "SPAN");
        const tm = this._html.match(/class="td-wk-text">([^<]*)</);
        if (tm) t.textContent = tm[1];
        subBySel.set(".td-wk-text", t);
      }
      if (this._html.includes("data-router-term")) {
        subBySel.set("[data-router-term]", makeEl("", "A"));
      }
      if (this._html.includes("data-router-nudge")) {
        subBySel.set("[data-router-nudge]", makeEl("", "BUTTON"));
      }
    },
  };
  el.classList = makeClassList(el);
  if (tag === "TEMPLATE") {
    el.content = {
      get firstElementChild() {
        const n = makeEl("", "SPAN");
        n.innerHTML = el._html;
        return n;
      },
    };
  }
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
};
const tdWorkingEl = getEl("td-working");
tdWorkingEl.hidden = true;
const tdBodyEl = getEl("td-body");
const thPopList = getEl("calico-threads-list");

let currentNow = Date.parse("2026-12-16T14:30:00.000Z");
class FixedDate extends Date {
  constructor(...a) { super(...(a.length ? a : [currentNow])); }
  static now() { return currentNow; }
}
const store = new Map();
const docListeners = new Map();
let activeTimers = new Map();
let nextTimerId = 1;
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false,
  visibilityState: "visible",
  title: "Calico",
  hasFocus: () => !doc.hidden,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => (sel && sel.startsWith("#") ? getEl(sel.slice(1)) : null),
  querySelectorAll: () => [],
  addEventListener(t, fn) {
    if (!docListeners.has(t)) docListeners.set(t, []);
    docListeners.get(t).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    const list = docListeners.get(ev?.type) || [];
    for (const fn of list) fn(ev);
  },
  createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
  createDocumentFragment: () => makeEl("", "#FRAG"),
};
const win = {
  document: doc,
  location: { hash: "#/calico", href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  navigator: { userAgent: "node", language: "zh-CN", languages: ["zh-CN"] },
  localStorage: {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: (k) => { store.delete(k); },
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  setTimeout: (fn, ms) => { const id = nextTimerId++; activeTimers.set(id, { fn, ms }); return id; },
  clearTimeout: (id) => { activeTimers.delete(id); },
  setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: class {},
  EventSource: class { close() {} addEventListener() {} },
  CSS: { escape: (s) => String(s) },
  fetch: () => new Promise(() => {}),
  Date: FixedDate,
  URL, URLSearchParams, Map, Set, WeakMap, WeakSet, Promise, Error, RegExp, JSON, Math, Number, String, Boolean, Array, Object, Symbol, Intl,
  console,
  innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1,
  performance: { now: () => 0 },
};
win.window = win;
win.self = win;
win.globalThis = win;

const ctx = vm.createContext(win);
vm.runInContext(i18nSrc, ctx);
win.CalicoI18n.setLang("zh", { persist: false, notify: false });
vm.runInContext(cacheSrc, ctx);

const hookCode = "\n  window.__testHook = {\n" +
  "    setSup(v) { sup = v; liveSuperSynced = true; hydratedFromCache = false; },\n" +
  "    setState(v) { state = v; },\n" +
  "    setActiveRoot(id) { activeThreadRoot = id; },\n" +
  // Calico's identity path (applyIdentityToChrome) also hands the nickname to {assistant} copy.
  "    setNickname(n) { identityProfile.assistant_name = n; identityProfile.rev++; window.CalicoI18n?.setAssistantName?.(identityDisplayName()); },\n" +
  "    setOffline(off) { setSseStreamOffline(off); },\n" +
  "    renderMenu: () => renderCalicoThreadsMenu(),\n" +
  "    headState(r) { return chpHeadState(r); },\n" +
  "    resolveSuper(r, es) { return resolveSuperBusy(r, es, { immediate: true }); },\n" +
  "    currentThinkingPhrase() { return resolveCurrentThinkingPhrase(); },\n" +
  "    threads(es) { return computeReplyThreads(es); },\n" +
  "    healthTimerId() { return routerHealthTickTimer; },\n" +
  "    stuckActions(paneId) { return renderRouterStuckActionsHTML(paneId); },\n" +
  "    setView(v) { view = v; },\n" +
  "    mountThread: () => mountAppThreadIfRegistered(),\n" +
  "    scheduleHealthTick() { scheduleRouterHealthTick(); },\n" +
  "    syncMainWorking(r, es) {\n" +
  "      const wk = document.getElementById(\"super-working\"), st = document.getElementById(\"super-status\");\n" +
  "      const prevBusy = wk.hidden ? \"\" : (wk.querySelector(\".wk-t\")?.textContent || \"\");\n" +
  "      syncSuperWorkingRow(wk, st, r, es, { immediate: true }, { prevBusy, wasWorking: false, ensureLiveAnchor() {} });\n" +
  "      return wk;\n" +
  "    },\n" +
  "  };\n})();";
const patched = appSrc.replace(/\}\)\(\);\s*$/, hookCode);
assert.ok(patched.includes("__testHook"), "failed to inject test hook");
vm.runInContext(patched, ctx);
const patchedThread = threadSrc.replace(
  "  return __threadExport;\n};",
  "  Object.assign(window.__testHook, { syncDrawerWorking(th, opts) { return syncThreadWorkingRow(th, opts); } });\n  return __threadExport;\n};"
);
vm.runInContext(patchedThread, ctx, { filename: "app-thread.js" });
win.__testHook.mountThread();

const H = win.__testHook;
H.setState({ machines: [], agents: [] });
H.setView("calico");

const baseEntries = [
  { id: "e1", role: "user", thread: "chat:main", topic: "Order Pagination", text: "check pagination", at: "2026-12-16T14:25:00Z" },
  { id: "e2", role: "calico", thread: "chat:main", topic: "Order Pagination", text: "on it", at: "2026-12-16T14:26:00Z", re: { entry: "e1" } },
  { id: "e3", role: "user", thread: "chat:main", topic: "Order Pagination", text: "add release note?", at: "2026-12-16T14:29:36Z", re: { entry: "e2" } },
  { id: "e4", role: "user", thread: "chat:main", topic: "Deploy Watch", text: "remind later", at: "2026-12-16T14:20:00Z" },
  { id: "e5", role: "calico", thread: "chat:main", topic: "Deploy Watch", text: "timer set", at: "2026-12-16T14:21:00Z", re: { entry: "e4" } },
];

// 1) Stage 1 active + default nickname "Calico" (zh)
H.setSup({
  router: {
    alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat",
    health: "active", stall_minutes: 12,
    turn_started_at: "2026-12-16T14:29:36Z",
    last_progress_at: "2026-12-16T14:29:50Z",
  },
  entries: baseEntries,
  pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:29:36Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:29:36Z" },
    { root_id: "e4", latest_id: "e5", latest_role: "calico", latest_at: "2026-12-16T14:21:00Z", topic: "Deploy Watch", total_count: 2, entry_ids: ["e4", "e5"], router_busy: false, has_waiting_timer: true, waiting_timer_next_run: "2026-12-16T15:00:00Z" },
  ],
  threads: [],
});
H.setActiveRoot("e1");
const info1 = H.threads(baseEntries);
const thA = info1.allThreads.get("e1");
const thTimer = info1.allThreads.get("e4");

assert.equal(H.syncDrawerWorking(thA, { allowAutoScroll: true }), true);
assert.equal(tdWorkingEl.hidden, false);
assert.ok(tdWorkingEl.className.includes("is-inline"), "active stage must use frameless inline layout");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-active"), "active stage must render frameless inline paw row");
assert.ok(tdWorkingEl.innerHTML.includes('<svg class="td-wk-paw is-active" viewBox="0 0 24 24" aria-hidden="true">'), "active stage must render monochrome SVG paw");
const expectedPhrase = H.currentThinkingPhrase();
assert.ok(expectedPhrase && tdWorkingEl.innerHTML.includes('<span class="td-wk-phrase">' + expectedPhrase + "</span>"), "active stage must render thinking phrase aligned with #super-working, got: " + tdWorkingEl.innerHTML);
assert.equal(tdWorkingEl.innerHTML.includes("im-bubble"), false, "active stage must NOT render iMessage bubble");
assert.equal(tdWorkingEl.innerHTML.includes("im-dots"), false, "active stage must NOT render iMessage 3 dots");
assert.equal(tdWorkingEl.innerHTML.includes("🐾"), false, "active stage must NOT use native color emoji");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-top"), false, "active stage must omit redundant sender name row");
assert.equal(tdWorkingEl.innerHTML.includes("data-tip"), false, "frameless row must NOT emit custom data-tip hover overlay");
assert.equal(tdWorkingEl.innerHTML.includes("tabindex"), false, "frameless non-interactive row must NOT emit tabindex");
assert.ok(tdWorkingEl.innerHTML.includes('title="Calico 正在处理…"'), "active stage native title must stay calm without per-second stopwatch, got: " + tdWorkingEl.innerHTML);
assert.ok(tdWorkingEl.innerHTML.includes('aria-label="Calico 正在处理…"'), "active stage aria-label must stay calm without per-second stopwatch, got: " + tdWorkingEl.innerHTML);
assert.equal(tdWorkingEl.innerHTML.includes("24s"), false, "active stage must NOT stamp per-second stopwatch into invisible title");
assert.equal(tdWorkingEl.innerHTML.includes("主 Agent"), false);
assert.equal(activeTimers.get(H.healthTimerId())?.ms, 3500, "active drawer must schedule calm 3500ms phrase rotation, never 1000ms empty ticks");

// 1b) Consecutive sync ticks MUST NOT rewrite innerHTML or mutate invisible title/aria-label!
const setsBeforeTicks = tdWorkingEl._innerHTMLSets;
const inlineRefBefore = tdWorkingEl.querySelector(".td-wk-inline");
const pawRefBefore = tdWorkingEl.querySelector(".td-wk-paw");
const phraseRefBefore = tdWorkingEl.querySelector(".td-wk-phrase");
assert.ok(inlineRefBefore, "frameless inline element must exist");
assert.ok(pawRefBefore, "monochrome paw element must exist");
assert.ok(phraseRefBefore, "thinking phrase element must exist");
currentNow += 1000;
H.syncDrawerWorking(thA, { allowAutoScroll: false });
assert.equal(tdWorkingEl._innerHTMLSets, setsBeforeTicks, "tick must NOT rewrite innerHTML");
assert.equal(tdWorkingEl.querySelector(".td-wk-inline"), inlineRefBefore, "tick must keep exact inline DOM node reference");
assert.equal(tdWorkingEl.querySelector(".td-wk-paw"), pawRefBefore, "tick must keep exact paw DOM node reference");
assert.equal(tdWorkingEl.querySelector(".td-wk-phrase"), phraseRefBefore, "tick must keep exact phrase DOM node reference");
assert.equal(inlineRefBefore.getAttribute("data-tip"), null, "tick must NOT set custom data-tip attribute");
assert.equal(inlineRefBefore.getAttribute("title"), "Calico 正在处理…", "native title must stay static without 1s stopwatch churn");
assert.equal(inlineRefBefore.getAttribute("aria-label"), "Calico 正在处理…");
currentNow = Date.parse("2026-12-16T14:30:00.000Z");

// 1c) Queued state renders frameless paw + queued status phrase and arms ZERO polling timer!
H.setSup({
  router: { alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat", health: "active" },
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "queued", since: "2026-12-16T14:29:48Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: false },
  ],
  threads: [],
});
const thQueued = H.threads(baseEntries).allThreads.get("e1");
H.syncDrawerWorking(thQueued, { allowAutoScroll: false });
assert.ok(tdWorkingEl.className.includes("is-inline"), "queued stage must use frameless inline layout");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-queued"), "queued stage must render frameless queued row");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-paw is-queued"), "queued stage must render monochrome queued paw");
assert.ok(tdWorkingEl.innerHTML.includes('<span class="td-wk-phrase">排队等待 Calico 接手…</span>'), "queued stage must display queued phrase: " + tdWorkingEl.innerHTML);
assert.equal(tdWorkingEl.innerHTML.includes("data-tip"), false, "queued stage must NOT emit custom data-tip hover overlay");
assert.equal(tdWorkingEl.innerHTML.includes("tabindex"), false, "queued stage must NOT emit tabindex");
assert.ok(tdWorkingEl.innerHTML.includes('title="排队等待 Calico 接手…"'), "queued native title must stay calm without stopwatch: " + tdWorkingEl.innerHTML);
assert.equal(H.healthTimerId(), 0, "queued stage must NOT arm an empty polling timer");
assert.equal(tdWorkingEl.innerHTML.includes("im-bubble"), false, "queued stage must NOT render iMessage bubble");
assert.equal(tdWorkingEl.innerHTML.includes("im-dots"), false, "queued stage must NOT render iMessage 3 dots");
currentNow = Date.parse("2026-12-16T14:30:00.000Z");

// Restore active state for subsequent checks
H.setSup({
  router: {
    alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat",
    health: "active", stall_minutes: 12,
    turn_started_at: "2026-12-16T14:29:36Z",
    last_progress_at: "2026-12-16T14:29:50Z",
  },
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:29:36Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:29:36Z" },
    { root_id: "e4", latest_id: "e5", latest_role: "calico", latest_at: "2026-12-16T14:21:00Z", topic: "Deploy Watch", total_count: 2, entry_ids: ["e4", "e5"], router_busy: false, has_waiting_timer: true, waiting_timer_next_run: "2026-12-16T15:00:00Z" },
  ],
  threads: [],
});
H.syncDrawerWorking(thA, { allowAutoScroll: false });

// Waiting-timer topic without router_busy must NOT show #td-working
assert.equal(H.syncDrawerWorking(thTimer, { allowAutoScroll: true }), false);
assert.equal(tdWorkingEl.hidden, true);

// Notebook topic menu keeps calm breathing dot + accessible nickname prefix when active, and waiting cue on Deploy Watch
H.renderMenu();
assert.ok(thPopList.innerHTML.includes("is-calico-busy"), "topic list must mark calico-busy dot class");
assert.ok(thPopList.innerHTML.includes("Calico 处理中，"), "topic list must include accessible Calico prefix, got: " + thPopList.innerHTML);
assert.ok(thPopList.innerHTML.includes("is-waiting"), "waiting timer topic must remain distinct");

// 2) Custom nickname ("小牧") dynamically propagates across drawer title/aria-label and accessible topic prefix!
H.setNickname("小牧");
H.syncDrawerWorking(thA, { allowAutoScroll: true });
assert.ok(tdWorkingEl.innerHTML.includes('title="小牧 正在处理…"'), "custom nickname must update compact #td-working native title: " + tdWorkingEl.innerHTML);
assert.ok(tdWorkingEl.innerHTML.includes('aria-label="小牧 正在处理…"'), "custom nickname must update compact #td-working aria-label: " + tdWorkingEl.innerHTML);
assert.equal(tdWorkingEl.innerHTML.includes("Calico 正在处理"), false);
H.renderMenu();
assert.ok(thPopList.innerHTML.includes("小牧 处理中，"), "custom nickname must update topic list sr prefix: " + thPopList.innerHTML);

// 3) Stage 2 slow stays 100% frameless (paw + amber text + single calm duration, ZERO .td-wk-bar / .td-wk-note / dual stopwatch)
const slowRouter = {
  alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat",
  health: "slow", stall_minutes: 12,
  turn_started_at: "2026-12-16T14:26:00Z",
  last_progress_at: "2026-12-16T14:26:20Z",
};
H.setSup({
  router: slowRouter,
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:26:00Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:26:00Z" },
    { root_id: "e4", latest_id: "e5", latest_role: "calico", latest_at: "2026-12-16T14:21:00Z", topic: "Deploy Watch", total_count: 2, entry_ids: ["e4", "e5"], router_busy: true, router_busy_since: "2026-12-16T14:26:00Z" },
  ],
  threads: [],
});
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: true });
assert.ok(tdWorkingEl.className.includes("is-inline"), "slow stage must stay frameless inline aligned with #super-working");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-slow"), "slow stage must render frameless is-slow row");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-bar"), false, "slow stage must NOT render boxed .td-wk-bar");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-note"), false, "slow stage must NOT render redundant .td-wk-note");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-paw is-slow"), "slow stage must render monochrome slow paw");
assert.equal(tdWorkingEl.innerHTML.includes("im-dots"), false, "slow stage must NOT render iMessage 3 dots");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-top"), false, "slow stage must omit redundant sender name row");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-text"), "slow stage must reveal visible text");
assert.ok(tdWorkingEl.innerHTML.includes("小牧 处理较久 · 暂无新输出"), "slow silent copy must use custom nickname: " + tdWorkingEl.innerHTML);
assert.equal(activeTimers.get(H.healthTimerId())?.ms, 5000, "slow stage must use calm 5000ms timer");
// Main timeline slow state must NOT carry .working class (which would trigger shimmer color:transparent override)
const supSlow = H.resolveSuper(slowRouter, baseEntries);
assert.equal(supSlow.health, "slow");
assert.equal(supSlow.cls, "working-row say is-health-slow", "main timeline slow must omit .working class so amber color renders cleanly");
// Slow live tick updates .td-wk-meta in place with single calm minute duration (NO dual stopwatch)
const slowSets = tdWorkingEl._innerHTMLSets;
const slowPawRef = tdWorkingEl.querySelector(".td-wk-paw");
const slowMetaRef = tdWorkingEl.querySelector(".td-wk-meta.is-slow");
currentNow += 65000;
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: false });
assert.equal(tdWorkingEl._innerHTMLSets, slowSets, "slow tick must NOT rewrite innerHTML");
assert.equal(tdWorkingEl.querySelector(".td-wk-paw"), slowPawRef, "slow tick must preserve .td-wk-paw DOM node");
assert.equal(slowMetaRef.textContent, "已 5m", "slow tick must show single calm duration without dual stopwatch: " + slowMetaRef.textContent);
currentNow = Date.parse("2026-12-16T14:30:00.000Z");

const wkSlow = H.syncMainWorking(slowRouter, baseEntries);
const wkSlowExtra = wkSlow.querySelector(".wk-wrap").querySelector(":scope > .wk-health-extra");
assert.ok(wkSlowExtra && wkSlowExtra.innerHTML.includes('data-router-term="w1:p1"') && wkSlowExtra.innerHTML.includes('data-router-nudge="1"'), "main timeline slow >=2m silent must expose view terminal + interrupt & resume actions: " + wkSlowExtra?.innerHTML);
assert.equal(activeTimers.get(H.healthTimerId())?.ms, 5000, "slow stage must use calm 5000ms timer");

// 3b) Slow < 2m silent omits actions initially, then mounts actions once silence crosses 2m
const slowEarlyRouter = {
  alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat",
  health: "slow", stall_minutes: 4,
  turn_started_at: "2026-12-16T14:28:30Z",
  last_progress_at: "2026-12-16T14:28:30Z",
};
H.setSup({
  router: slowEarlyRouter,
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:28:30Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:28:30Z" },
  ],
  threads: [],
});
const wkEarly = H.syncMainWorking(slowEarlyRouter, baseEntries);
const wkEarlyExtra = wkEarly.querySelector(".wk-wrap").querySelector(":scope > .wk-health-extra");
assert.equal(!!(wkEarlyExtra && wkEarlyExtra.innerHTML.includes("data-router-nudge")), false, "slow <2m silent must not mount actions yet: " + wkEarlyExtra?.innerHTML);
currentNow += 35000; // 1m30s -> 2m05s silent
const wkCrossed = H.syncMainWorking(slowEarlyRouter, baseEntries);
const wkCrossedExtra = wkCrossed.querySelector(".wk-wrap").querySelector(":scope > .wk-health-extra");
assert.ok(wkCrossedExtra && wkCrossedExtra.innerHTML.includes('data-router-term="w1:p1"') && wkCrossedExtra.innerHTML.includes('data-router-nudge="1"'), "slow crossing 2m silent must mount actions: " + wkCrossedExtra?.innerHTML);
currentNow = Date.parse("2026-12-16T14:30:00.000Z");

// 3c) Retrying state keeps is-health-slow (never degrades back to active) and immediately exposes actions
const retryRouter = {
  alive: true, status: "working", pane_id: "w1:p1", turn_kind: "chat",
  activity: "retrying", health: "active", stall_minutes: 12,
  turn_started_at: "2026-12-16T14:29:30Z",
  last_progress_at: "2026-12-16T14:29:30Z",
};
const supRetry = H.resolveSuper(retryRouter, baseEntries);
assert.equal(supRetry.health, "slow", "main timeline retrying must stay slow (never degrade to active)");
assert.equal(supRetry.cls, "working-row say is-health-slow", "main timeline retrying must use is-health-slow class");
assert.equal(supRetry.healthInfo?.isRetrying, true, "main timeline retrying must preserve healthInfo.isRetrying");
H.setSup({
  router: retryRouter,
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:29:30Z", reason: "retrying" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:29:30Z" },
  ],
  threads: [],
});
const wkRetry = H.syncMainWorking(retryRouter, baseEntries);
const wkRetryExtra = wkRetry.querySelector(".wk-wrap").querySelector(":scope > .wk-health-extra");
assert.ok(wkRetryExtra && wkRetryExtra.innerHTML.includes('data-router-term="w1:p1"') && wkRetryExtra.innerHTML.includes('data-router-nudge="1"'), "main timeline retrying must immediately expose actions even <2m silent: " + wkRetryExtra?.innerHTML);

// Restore slowRouter before checking topic list slow cue
H.setSup({
  router: slowRouter,
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:26:00Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:26:00Z" },
    { root_id: "e4", latest_id: "e5", latest_role: "calico", latest_at: "2026-12-16T14:21:00Z", topic: "Deploy Watch", total_count: 2, entry_ids: ["e4", "e5"], router_busy: true, router_busy_since: "2026-12-16T14:26:00Z" },
  ],
  threads: [],
});
assert.equal(H.headState({ status: "working", health: "slow" }).dot, "warn");
H.renderMenu();
assert.ok(thPopList.innerHTML.includes('<span class="th-pop-cue is-calico-slow" aria-hidden="true">耗时较久</span>'), "topic list slow cue must drop redundant nickname prefix: " + thPopList.innerHTML);

// 4) Stage 3 stuck -> frameless paw + danger text + inline text links (ZERO .td-wk-bar, ZERO 动效已暂停/Paused, ZERO solid red button)
win.CalicoI18n.setLang("en", { persist: false, notify: false });
H.setNickname("Nova");
const stuckRouter = {
  alive: true, status: "working", pane_id: "w1:p9", turn_kind: "chat",
  health: "stuck", stall_minutes: 12,
  turn_started_at: "2026-12-16T14:22:00Z",
  last_progress_at: "2026-12-16T14:22:30Z",
};
H.setSup({
  router: stuckRouter,
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: { e3: { state: "processing", since: "2026-12-16T14:22:00Z" } },
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:22:00Z" },
  ],
  threads: [],
});
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: true });
assert.ok(tdWorkingEl.className.includes("is-inline"), "stuck stage must stay frameless inline aligned with #super-working");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-stuck"), "stuck stage must render frameless is-stuck row");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-bar"), false, "stuck stage must NOT render boxed .td-wk-bar");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-paw is-stuck"), "stuck stage must render static monochrome danger paw");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-alert-ico"), false, "stuck stage must NOT render alert circle box icon");
assert.equal(tdWorkingEl.innerHTML.includes("Paused"), false, "stuck stage must NOT render Paused/动效已暂停 label");
assert.ok(tdWorkingEl.innerHTML.includes("Nova may be stuck"), "en stuck copy must use custom nickname: " + tdWorkingEl.innerHTML);
assert.ok(tdWorkingEl.innerHTML.includes("#/p/w1%3Ap9") && tdWorkingEl.innerHTML.includes("wk-act-chev") && tdWorkingEl.innerHTML.includes("wk-act-sep"), "stuck stage must render inline frameless text links with chevron & dot separator");
assert.ok(tdWorkingEl.innerHTML.includes('data-router-nudge="1"'), "stuck stage must include interrupt & resume link");
// Stuck live ticks MUST NOT rebuild innerHTML or replace View terminal / Interrupt & resume DOM nodes
const stuckSets = tdWorkingEl._innerHTMLSets;
const termBtnRef = tdWorkingEl.querySelector("[data-router-term]");
const nudgeBtnRef = tdWorkingEl.querySelector("[data-router-nudge]");
const stuckTxtRef = tdWorkingEl.querySelector(".td-wk-text");
currentNow += 60000;
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: false });
assert.equal(tdWorkingEl._innerHTMLSets, stuckSets, "stuck tick must NOT rewrite innerHTML");
assert.equal(tdWorkingEl.querySelector("[data-router-term]"), termBtnRef, "stuck tick must preserve View terminal link DOM ref");
assert.equal(tdWorkingEl.querySelector("[data-router-nudge]"), nudgeBtnRef, "stuck tick must preserve Interrupt & resume link DOM ref");
assert.ok(stuckTxtRef.textContent.includes("8m without output"), "stuck tick must update silent minutes in place: " + stuckTxtRef.textContent);
currentNow = Date.parse("2026-12-16T14:30:00.000Z");

// Neutral nudged wording (does not say "auto-resumed" after a manual nudge)
const nudgedRouter = { ...stuckRouter, nudged: true };
const supNudged = H.resolveSuper(nudgedRouter, baseEntries);
assert.ok(supNudged.text.includes("still no output after resume"), "neutral en nudged copy expected: " + supNudged.text);
assert.equal(H.headState(stuckRouter).dot, "error", "topbar stuck dot must use error (--danger red), not gray failed");
H.renderMenu();
assert.ok(thPopList.innerHTML.includes('<span class="th-pop-cue is-calico-stuck" aria-hidden="true">Stuck</span>'), "topic list stuck cue must drop redundant nickname prefix: " + thPopList.innerHTML);

// 4b) visibilitychange pauses routerHealthTickTimer when hidden and resumes on foreground return
assert.ok(H.healthTimerId() > 0, "health tick timer should be armed while drawer is open and visible");
doc.hidden = true;
doc.dispatchEvent({ type: "visibilitychange" });
assert.equal(H.healthTimerId(), 0, "visibilitychange(hidden) must stop routerHealthTickTimer");
doc.hidden = false;
doc.dispatchEvent({ type: "visibilitychange" });
assert.ok(H.healthTimerId() > 0, "visibilitychange(visible) must resume routerHealthTickTimer while active");

// 5) Background worker turn on topic keeps frameless paw + thinking phrase with static dynamic nickname in native title
win.CalicoI18n.setLang("zh", { persist: false, notify: false });
H.setSup({
  router: {
    alive: true, status: "working", pane_id: "w1:p9", turn_kind: "background",
    health: "active", stall_minutes: 12,
    turn_started_at: "2026-12-16T14:29:45Z",
    last_progress_at: "2026-12-16T14:29:55Z",
  },
  entries: baseEntries, pending: [], pinned: [], workers: [],
  msg_states: {},
  topics: [
    { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: "2026-12-16T14:29:36Z", topic: "Order Pagination", total_count: 3, entry_ids: ["e1", "e2", "e3"], router_busy: true, router_busy_since: "2026-12-16T14:29:45Z" },
  ],
  threads: [],
});
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: true });
assert.equal(tdWorkingEl.innerHTML.includes("data-tip"), false, "background active stage must NOT emit custom data-tip hover overlay");
assert.equal(tdWorkingEl.innerHTML.includes("tabindex"), false, "background active stage must NOT emit tabindex");
assert.ok(tdWorkingEl.innerHTML.includes('title="Nova 正在处理…"'), "background topic turn frameless row keeps clean static nickname in native title: " + tdWorkingEl.innerHTML);
assert.ok(tdWorkingEl.innerHTML.includes('aria-label="Nova 正在处理…"'), "background topic turn frameless row keeps clean static nickname in aria-label: " + tdWorkingEl.innerHTML);
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-active"), "background active stage must use frameless paw row");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-bar"), false, "background active stage must stay frameless (no alert bar)");

// 6) atBottom scroll guard: when user scrolled up reading history, mounting #td-working must NOT hijack scrollTop
tdWorkingEl.hidden = true;
tdWorkingEl._tdWkSig = "";
tdBodyEl.scrollHeight = 1200;
tdBodyEl.clientHeight = 400;
tdBodyEl.scrollTop = 100; // far above bottom!
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: true });
assert.equal(tdBodyEl.scrollTop, 100, "mounting #td-working while scrolled up must NOT hijack scrollTop");

// 7) SSE disconnect freezes into calm frameless static gray paw + offline text (ZERO .td-wk-bar, ZERO timer)
H.setOffline(true);
H.syncDrawerWorking(H.threads(baseEntries).allThreads.get("e1"), { allowAutoScroll: false });
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-inline is-offline"), "SSE disconnect must render frameless offline row");
assert.equal(tdWorkingEl.innerHTML.includes("td-wk-bar"), false, "offline state must NOT render boxed .td-wk-bar");
assert.ok(tdWorkingEl.innerHTML.includes("连接已断开，重连后同步 Nova 状态"), "offline copy must use custom nickname");
assert.ok(tdWorkingEl.innerHTML.includes("td-wk-paw is-offline"), "offline state must render static muted paw");
assert.equal(tdWorkingEl.innerHTML.includes("im-dots"), false, "offline state must have zero IM dots");
assert.equal(H.healthTimerId(), 0, "offline state must NOT arm polling timer");

console.log("router typing health UI & nickname tests passed!");
`

	out, err := runNodeScript(t, ".", script, appJSPath, threadJSPath)
	if err != nil {
		t.Fatalf("router typing health UI test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "router typing health UI & nickname tests passed!") {
		t.Fatalf("expected Node VM completion marker in output, got:\n%s", out)
	}
}
