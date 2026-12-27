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
	for _, cssTarget := range []struct {
		name string
		body string
	}{
		{"web/app.css", appCSS},
	} {
		for _, cssMarker := range []string{
			".wk-act-sep",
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
			".td-working",
			".td-wk-bar",
			".td-wk-note",
			".td-wk-alert-ico",
			".td-wk-static-dot",
			".wk-health-meta.is-stuck",
		} {
			if strings.Contains(cssTarget.body, forbidden) {
				t.Fatalf("%s must not retain legacy bubble/box/alert-bar rule %q", cssTarget.name, forbidden)
			}
		}
	}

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

// 1) Active + notebook topic menu cues + custom nickname propagation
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
H.renderMenu();
assert.ok(thPopList.innerHTML.includes("is-calico-busy"), "topic list must mark calico-busy dot class");
assert.ok(thPopList.innerHTML.includes("Calico 处理中，"), "topic list must include accessible Calico prefix, got: " + thPopList.innerHTML);
assert.ok(thPopList.innerHTML.includes("is-waiting"), "waiting timer topic must remain distinct");

// 2) Custom nickname ("小牧") propagates to topic list sr prefix
H.setNickname("小牧");
H.renderMenu();
assert.ok(thPopList.innerHTML.includes("小牧 处理中，"), "custom nickname must update topic list sr prefix: " + thPopList.innerHTML);

// 3) Stage 2 slow: main timeline omits .working shimmer class, topbar dot is warn, topic list shows 耗时较久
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
  ],
  threads: [],
});
const supSlow = H.resolveSuper(slowRouter, baseEntries);
assert.equal(supSlow.health, "slow");
assert.equal(supSlow.cls, "working-row say is-health-slow", "main timeline slow must omit .working class so amber color renders cleanly");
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

// 4) Stage 3 stuck: en copy, inline actions, visibilitychange pauses/resumes health tick timer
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
const stuckActions = H.stuckActions("w1:p9");
assert.ok(stuckActions.includes("#/p/w1%3Ap9") && stuckActions.includes("wk-act-chev") && stuckActions.includes("wk-act-sep") && stuckActions.includes('data-router-nudge="1"'), "stuck actions render inline links with chevron & dot separator");
const nudgedRouter = { ...stuckRouter, nudged: true };
const supNudged = H.resolveSuper(nudgedRouter, baseEntries);
assert.ok(supNudged.text.includes("still no output after resume"), "neutral en nudged copy expected: " + supNudged.text);
assert.equal(H.headState(stuckRouter).dot, "error", "topbar stuck dot must use error (--danger red), not gray failed");
H.renderMenu();
assert.ok(thPopList.innerHTML.includes('<span class="th-pop-cue is-calico-stuck" aria-hidden="true">Stuck</span>'), "topic list stuck cue must drop redundant nickname prefix: " + thPopList.innerHTML);

H.scheduleHealthTick();
assert.ok(H.healthTimerId() > 0, "health tick timer should be armed when superBusyShown is stuck");
doc.hidden = true;
doc.dispatchEvent({ type: "visibilitychange" });
assert.equal(H.healthTimerId(), 0, "visibilitychange(hidden) must stop routerHealthTickTimer");
doc.hidden = false;
doc.dispatchEvent({ type: "visibilitychange" });
assert.ok(H.healthTimerId() > 0, "visibilitychange(visible) must resume routerHealthTickTimer while active");

H.setOffline(true);
H.scheduleHealthTick();
assert.equal(H.healthTimerId(), 0, "offline state must stop/skip health tick timer");

console.log("router typing health UI & nickname tests passed!");
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("router typing health UI test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "router typing health UI & nickname tests passed!") {
		t.Fatalf("expected Node VM completion marker in output, got:\n%s", out)
	}
}
