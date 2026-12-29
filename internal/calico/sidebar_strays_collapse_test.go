package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSidebarStraysCopyAndCollapseContract locks the v0.3.36 sidebar external
// sessions group ("下班喵" / "Off duty") copy, aria/title, and
// frameless heading-click whole-section collapse + localStorage persistence.
func TestSidebarStraysCopyAndCollapseContract(t *testing.T) {
	requireNode(t)
	root := filepath.Join("..", "..")
	readRepo := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	indexHTML := readRepo(filepath.Join("web", "index.html"))
	appCSS := readRepo(filepath.Join("web", "app.css"))
	i18nJS := readRepo(filepath.Join("web", "i18n.js"))

	mustContain := func(haystack, needle, what string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("sidebar strays contract: %s missing %q", what, needle)
		}
	}
	mustNotContain := func(haystack, needle, what string) {
		t.Helper()
		if strings.Contains(haystack, needle) {
			t.Errorf("sidebar strays contract: %s must not contain %q", what, needle)
		}
	}

	// ── Static HTML / CSS / i18n checks ──
	wantHeading := `<h2 id="recent-title"><button type="button" class="recent-toggle" id="recent-toggle" aria-expanded="true" aria-controls="recent-list"><span data-i18n="side.recent">下班喵</span></button></h2>`
	mustContain(indexHTML, wantHeading, "web/index.html frameless heading collapse toggle with 下班喵")
	mustContain(indexHTML, `aria-label="搜索会话" title="搜索会话"`, "web/index.html #recent-find-btn aria/title synced")
	mustContain(indexHTML, `<span class="visually-hidden" data-i18n="side.recentFindAria">搜索会话</span>`, "web/index.html inline search visually-hidden label synced")
	mustNotContain(indexHTML, `data-i18n="side.recent">最近<`, "old 最近 heading removed from web/index.html")
	mustNotContain(indexHTML, `筛选最近任务`, "old 筛选最近任务 aria/title removed from web/index.html")

	// The session search and + sit in 上班喵's header; #recent-head keeps only its collapse toggle.
	slice := func(from, to string) string {
		t.Helper()
		i, j := strings.Index(indexHTML, from), strings.Index(indexHTML, to)
		if i < 0 || j <= i {
			t.Fatalf("failed to slice %q from web/index.html", from)
		}
		return indexHTML[i:j]
	}
	liveHead := slice(`<details class="group" id="live-group" open>`, `<ul class="list" id="live-list"></ul>`)
	if got := strings.Count(liveHead, "<button "); got != 3 {
		t.Errorf("上班喵's header must have exactly 3 buttons (find trigger, add-agent trigger, inline clear), got %d:\n%s", got, liveHead)
	}
	mustContain(liveHead, `id="recent-find-btn"`, "上班喵's header includes the session search")
	mustContain(liveHead, `id="recent-add-btn"`, "上班喵's header includes subtle add-agent button")
	if got := strings.Count(slice(`<div class="recent-head" id="recent-head">`, `<ul class="list" id="recent-list"></ul>`), "<button "); got != 1 {
		t.Errorf("#recent-head must keep only its heading toggle, got %d buttons", got)
	}

	// Frameless CSS + chevron parity + reduced-motion & coarse-pointer guards.
	mustContain(appCSS, `.side.is-plan-a .recent-toggle {`, "frameless recent-toggle rule")
	mustContain(appCSS, `background: transparent; color: inherit; font: inherit;`, "frameless inherited typography")
	mustContain(appCSS, `.side.is-plan-a .recent-toggle[aria-expanded="true"]::after`, "expanded chevron rotation")
	mustContain(appCSS, `@media (prefers-reduced-motion: reduce) { .side.is-plan-a .recent-toggle::after { transition: none; } }`, "reduced-motion chevron guard")
	mustContain(appCSS, `.side.is-plan-a .recent-toggle::before { content: ""; position: absolute; inset: -10px 0; }`, "coarse pointer touch-target guard")
	mustContain(appCSS, ".side.is-plan-a #live-group > summary .recent-find-btn,\n  .side #live-group > summary .group-add-btn { opacity: 0; pointer-events: none; }", "desktop hover-reveal hides find button alongside + at rest")
	mustContain(appCSS, ".side.is-plan-a #live-group > summary:hover .recent-find-btn,\n  .side.is-plan-a #live-group > summary:focus-within .recent-find-btn,", "desktop hover/focus-within reveals find button with +")
	mustContain(appCSS, ".side.is-plan-a #live-group > summary .recent-find-btn:hover,\n  .side.is-plan-a #live-group > summary .recent-find-btn:focus-visible,", "desktop button hover/focus-visible promotes find button to full opacity")
	mustNotContain(appCSS, `summary[data-find-toggled] > .recent-find-btn:not([hidden])`, "find button must not retain forwards animation opacity:1 after toggling inline search")

	// i18n dictionary checks: external group updated; time-range keys preserved untouched.
	mustContain(i18nJS, `"side.recent": "下班喵"`, "zh side.recent copy")
	mustContain(i18nJS, `"side.recent": "Off duty"`, "en side.recent copy")
	mustContain(i18nJS, `"side.recentFindAria": "搜索会话"`, "zh side.recentFindAria copy")
	mustContain(i18nJS, `"side.recentFindAria": "Search sessions"`, "en side.recentFindAria copy")
	mustContain(i18nJS, `"plg.logsRecent": "最近"`, "time-range plg.logsRecent ZH untouched")
	mustContain(i18nJS, `"plg.logsRecent": "Last"`, "time-range plg.logsRecent EN untouched")
	mustContain(i18nJS, `"dir.recent": "常用 / 最近"`, "dir.recent ZH untouched")
	mustContain(i18nJS, `"dir.recent": "Frequent / Recent"`, "dir.recent EN untouched")
	mustContain(i18nJS, `"dev.recentSeen": "最近 {time}"`, "dev.recentSeen ZH untouched")
	mustContain(i18nJS, `"mem.msgsTitle": "最近说过的话"`, "mem.msgsTitle ZH untouched")
	mustContain(i18nJS, `"mem.msgsTitle": "Recent messages"`, "mem.msgsTitle EN untouched")

	// ── Runtime VM behavioral contract ──
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps the boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeEl(rawId) {
  const id = String(rawId || "").replace(/^#/, "");
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev) {
      ev = ev || {};
      const e = { type, target: el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath() { return [el]; } };
      for (const k of Object.keys(ev)) e[k] = ev[k];
      for (const fn of (listeners.get(type) || []).slice()) fn(e);
      return e;
    },
    requestSubmit() { el.dispatch("submit", {}); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {},
    focus() { if (el._doc) el._doc.activeElement = el; },
    blur() { if (el._doc && el._doc.activeElement === el) el._doc.activeElement = null; },
    select() {},
    click() { el.dispatch("click", { button: 0 }); },
    scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

function buildEnv(sharedStorage) {
  const storage = sharedStorage || new Map();
  const bySel = new Map();
  const doc = {
    documentElement: makeEl("html"), body: makeEl("body"), activeElement: null,
    hidden: false, hasFocus() { return true; },
    createElement(tag) { return makeEl(tag); },
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) { return sel === "dialog[open]" ? null : getEl(sel); },
    querySelectorAll() { return []; },
    addEventListener() {}, removeEventListener() {},
  };
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el._doc = doc;
      el.parentElement = makeEl(sel + ":parent");
      if (sel === "#recent-inline" || sel === "#recent-inline-cnt") el.hidden = true;
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() { console.error.apply(console, arguments); } },
    document: doc, window: null, globalThis: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
    localStorage: {
      getItem(k) { return storage.has(k) ? storage.get(k) : null; },
      setItem(k, v) { storage.set(k, String(v)); },
      removeItem(k) { storage.delete(k); },
    },
    matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    CSS: { escape(s) { return String(s); }, supports() { return true; } },
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID() { return "strays-uuid-" + storage.size; } },
    performance: { now() { return 1000; } },
    requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
    cancelAnimationFrame() {},
    setTimeout() { return 0; }, clearTimeout() {},
    setInterval() { return 0; }, clearInterval() {},
    queueMicrotask,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event, CustomEvent,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle() { return { getPropertyValue() { return ""; } }; },
    getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
    fetch: async () => ({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const expose = "  globalThis.__sc = { setState: (s) => { state = s; }, setSup: (s) => { sup = normSup(s); }, setExt: (e) => { ext = e; }, setHist: (h) => { hist = h || []; }, setView: (v) => { view = v; }, renderSide, closeWorkerDrawer };\n})();";
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  return { ctx, getEl, storage, T: ctx.__sc };
}

const base = Date.parse("2026-12-03T12:00:00Z");
const ts = (min) => new Date(base - min * 60000).toISOString();
const oneMachine = [{ id: "", name: "devbox", local: true, online: true }];
const sampleExt = [
  { id: "x1", kind: "claude", app: "iTerm", title: "外部脚本排查", status: "idle", live: true, started: ts(15), updated: ts(5) },
  { id: "x2", kind: "codex", app: "Terminal", title: "日志压缩测试", status: "idle", live: true, started: ts(30), updated: ts(10) },
];
const sampleHist = [
  { id: "h1", name: "local-1", title: "手工迁移演练", kind: "claude", cwd: "/tmp/a", ended: ts(20) },
  { id: "h2", name: "local-2", title: "配置清理脚本", kind: "codex", cwd: "/tmp/b", ended: ts(40) },
  { id: "h3", name: "local-3", title: "性能剖析记录", kind: "claude", cwd: "/tmp/c", ended: ts(60) },
];

function hydrate(env) {
  env.T.setView("calico");
  env.T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
  env.T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
  env.T.setExt(sampleExt);
  env.T.setHist(sampleHist);
  env.T.renderSide();
}

// 1. Default state: expanded, zh/en i18n verified, time-range keys preserved.
const env1 = buildEnv();
hydrate(env1);
assert.equal(env1.ctx.CalicoI18n.t("side.recent"), "下班喵", "ZH heading is 下班喵");
assert.equal(env1.ctx.CalicoI18n.t("side.recentFindAria"), "搜索会话", "ZH search aria is 搜索会话");
env1.ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
assert.equal(env1.ctx.CalicoI18n.t("side.recent"), "Off duty", "EN heading is Off duty");
assert.equal(env1.ctx.CalicoI18n.t("side.recentFindAria"), "Search sessions", "EN search aria is Search sessions");
assert.equal(env1.ctx.CalicoI18n.t("dir.recent"), "Frequent / Recent", "EN dir.recent untouched");
assert.equal(env1.ctx.CalicoI18n.t("plg.logsRecent"), "Last", "EN plg.logsRecent untouched");
env1.ctx.CalicoI18n.setLang("zh", { notify: false, persist: false });

assert.equal(env1.getEl("#recent-group").hidden, false, "group visible with stray sessions");
assert.equal(env1.getEl("#recent-toggle").getAttribute("aria-expanded"), "true", "starts expanded");
assert.equal(env1.getEl("#recent-list").hidden, false, "list visible by default");

// Expand extAll first to verify whole-group collapse keeps extAll independent.
const expandTarget = { closest: (sel) => (sel === "[data-act=recent-expand]" ? {} : null) };
env1.getEl("#recent-list").dispatch("click", { target: expandTarget, button: 0 });
assert.equal(JSON.parse(env1.storage.get("calico.extAll")), true, "extAll expanded to true");
assert.equal((env1.getEl("#recent-list").innerHTML.match(/href="#\/[xh]\//g) || []).length, 5, "all 5 stray rows rendered");

// 2. One-click collapse on heading toggle hides whole #recent-list and persists to localStorage.
const evCollapse = env1.getEl("#recent-toggle").dispatch("click", { button: 0 });
assert.equal(evCollapse.defaultPrevented, true, "toggle click prevents default");
assert.equal(env1.getEl("#recent-group").hidden, false, "heading stays visible when collapsed");
assert.equal(env1.getEl("#recent-toggle").getAttribute("aria-expanded"), "false", "aria-expanded flips to false");
assert.equal(env1.getEl("#recent-list").hidden, true, "entire list hidden on collapse");
assert.equal(JSON.parse(env1.storage.get("calico.recentGroupOpen")), false, "collapsed state persisted to calico.recentGroupOpen");
assert.equal(JSON.parse(env1.storage.get("calico.extAll")), true, "collapsing group preserves extAll preference");

// 3. Simulated page reload restores persisted collapsed state and keeps it across renderSide().
const env2 = buildEnv(env1.storage);
assert.equal(env2.getEl("#recent-toggle").getAttribute("aria-expanded"), "false", "reloaded toggle boots aria-expanded=false");
assert.equal(env2.getEl("#recent-list").hidden, true, "reloaded list boots hidden");
hydrate(env2);
assert.equal(env2.getEl("#recent-group").hidden, false, "reloaded heading visible with data");
assert.equal(env2.getEl("#recent-toggle").getAttribute("aria-expanded"), "false", "reloaded aria-expanded stays false after renderSide");
assert.equal(env2.getEl("#recent-list").hidden, true, "reloaded list stays hidden after renderSide");

// 4. Opening inline filter while collapsed reveals list temporarily; Esc restores collapsed state without overwriting localStorage.
env2.getEl("#recent-find-btn").dispatch("click", { button: 0 });
assert.equal(env2.getEl("#recent-inline").hidden, false, "inline search opens while collapsed");
assert.equal(env2.getEl("#recent-list").hidden, true, "an empty search leaves the collapsed group folded");
const inp = env2.getEl("#recent-find-input");
inp.value = "外部";
inp.dispatch("input", {});
assert.equal(env2.getEl("#recent-list").hidden, false, "a query reveals the list for its matches");
assert.ok(env2.getEl("#recent-list").innerHTML.includes("外部"), "matching stray session shown while filtering");
inp.dispatch("keydown", { key: "Escape", keyCode: 27 });
assert.equal(env2.getEl("#recent-inline").hidden, true, "Esc closes inline search");
assert.equal(env2.getEl("#recent-list").hidden, true, "Esc returns collapsed group to hidden");
assert.equal(env2.getEl("#recent-toggle").getAttribute("aria-expanded"), "false", "Esc preserves collapsed aria-expanded=false");
assert.equal(JSON.parse(env2.storage.get("calico.recentGroupOpen")), false, "inline search does not clobber persisted collapsed state");

// 5. Clicking heading toggle again expands list, persists true, and retains extAll=true rows.
env2.getEl("#recent-toggle").dispatch("click", { button: 0 });
assert.equal(env2.getEl("#recent-toggle").getAttribute("aria-expanded"), "true", "re-expand sets aria-expanded=true");
assert.equal(env2.getEl("#recent-list").hidden, false, "re-expand reveals list");
assert.equal(JSON.parse(env2.storage.get("calico.recentGroupOpen")), true, "expanded state persisted to calico.recentGroupOpen");
assert.equal((env2.getEl("#recent-list").innerHTML.match(/href="#\/[xh]\//g) || []).length, 5, "re-expanding preserves extAll expanded row count");

// 6. Second reload honors persisted expanded state.
const env3 = buildEnv(env2.storage);
hydrate(env3);
assert.equal(env3.getEl("#recent-toggle").getAttribute("aria-expanded"), "true", "reloaded expanded state honors true");
assert.equal(env3.getEl("#recent-list").hidden, false, "reloaded expanded list stays visible");

// 7. A previous collapse must not hide the next batch of tasks.
const env4 = buildEnv(new Map([["calico.workerGroupOpen", "false"]]));
hydrate(env4);
assert.equal(env4.getEl("#worker-group").hidden, true, "喵小弟 stays hidden without visible Hub workers");
const wAgents = [
  { pane_id: "c:p1", name: "calico", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp" },
  { pane_id: "w1:p1", name: "check-clusters-and-tickets", kind: "codex", status: "working", is_agent: true, cwd: "/tmp", created_at: ts(1), topic: "巡检集群", worker_group: "active" },
  { pane_id: "w2:p1", name: "wk-done", kind: "codex", status: "done", is_agent: true, cwd: "/tmp", created_at: ts(2), worker_group: "active" },
  { pane_id: "w3:p1", name: "wk-ask", label: "确认范围", topic: "旧标题", kind: "claude", status: "blocked", is_agent: true, cwd: "/tmp", created_at: ts(3), worker_group: "active" },
  { pane_id: "w4:p1", name: "wk-read", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp", created_at: ts(4), worker_group: "hidden" },
  { pane_id: "me:p1", name: "my-task", kind: "claude", status: "working", is_agent: true, cwd: "/tmp", created_at: ts(5), topic: "我的任务" },
  { pane_id: "b:p1", name: "remote-wk", hub: "b", kind: "codex", status: "working", is_agent: true, cwd: "/tmp", created_at: ts(6), worker_group: "active" },
];
const wWorkers = wAgents.filter((a) => a.worker_group && !a.hub).map((a) => ({ name: a.name, kind: a.kind, pane_id: a.pane_id, status: a.status, ended: false, created_at: a.created_at }));
const showWorkers = () => {
  env4.T.setState({ ok: true, agents: wAgents, shells: [], machines: oneMachine });
  env4.T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: wWorkers });
  env4.T.renderSide();
};
showWorkers();
const wl = () => env4.getEl("#worker-list").innerHTML;
const paneIds = (html) => [...html.matchAll(/href="#\/p\/([^"]+)"/g)].map((m) => decodeURIComponent(m[1]));
assert.equal(env4.getEl("#worker-group").hidden, false, "喵小弟 appears once a Hub worker is visible");
assert.equal(env4.getEl("#worker-group").open, true, "first tasks open even after a saved collapse");
assert.deepEqual(paneIds(wl()), ["w3:p1", "w1:p1", "w2:p1"], "blocked pins first, then newest; read-done worker stays hidden");
assert.equal(env4.getEl("#worker-count").textContent, "3", "1 running + 1 unread done + 1 blocked = 3");
assert.deepEqual([env4.getEl("#worker-need").hidden, env4.getEl("#worker-need").textContent], [false, "1 待查看"], "the blocked one waits on you");
assert.match(wl(), /data-open-worker="check-clusters-and-tickets" data-worker-status="working" title="巡检集群 \(check-clusters-and-tickets\) · 工作中".*?class="ps-glyph".*?>巡检集群<.*?class="dot working"/, "engine, task title and status, linked by handle");
assert.ok(wl().includes(">确认范围<") && !wl().includes("旧标题") && wl().includes(">wk-done<"), "label wins over topic, untitled rows keep their handle");
assert.ok(wl().includes('class="dot blocked"') && wl().includes('class="dot done"'), "blocked and unread done dots");
assert.deepEqual(paneIds(env4.getEl("#live-list").innerHTML), ["me:p1", "b:p1"], "上班喵 keeps personal tasks and linked-Hub agents as full rows");
assert.equal(env4.getEl("#live-count").textContent, "2 个在跑", "上班喵 count excludes local Hub workers");
assert.equal(env4.getEl("#nav-calico-sub").textContent, "空闲", "main chat subtext keeps only its own status");

// A click opens the drawer; the read done worker hides only once the drawer closes.
const workerRow = (pane) => {
  const m = wl().match(new RegExp('<a class="worker-link ps-kid" href="(#/p/' + encodeURIComponent(pane) + ')" data-open-worker="([^"]+)"'));
  const a = { id: "", dataset: { openWorker: m[2] }, getAttribute: (k) => (k === "href" ? m[1] : null), closest: (sel) => (sel === "a.worker-link" ? a : null) };
  return a;
};
const clickEv = env4.getEl("#worker-list").dispatch("click", { button: 0, target: workerRow("w2:p1") });
assert.equal(clickEv.defaultPrevented, true, "row click is handled in-app");
assert.ok(paneIds(wl()).includes("w2:p1"), "opened done worker stays while its drawer is open");
env4.T.closeWorkerDrawer({ immediate: true });
env4.T.renderSide();
assert.deepEqual(paneIds(wl()), ["w3:p1", "w1:p1"], "read done worker hides after its drawer closes");
assert.equal(env4.getEl("#worker-count").textContent, "2", "count follows the visible workers");

// A manual collapse lasts until the visible list empties.
env4.getEl("#worker-group").open = false;
env4.getEl("#worker-group").dispatch("toggle", {});
env4.T.renderSide();
assert.equal(env4.getEl("#worker-group").open, false, "a repaint keeps the list collapsed");
hydrate(env4);
showWorkers();
assert.equal(env4.getEl("#worker-group").open, true, "a new batch reopens the list");
const env5 = buildEnv(env4.storage);
assert.equal(env5.getEl("#live-group").open, true, "上班喵 keeps its own open state");
assert.equal(env5.ctx.CalicoI18n.t("side.workers"), "喵小弟", "ZH 喵小弟 heading");
env5.ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
assert.equal(env5.ctx.CalicoI18n.t("side.workers"), "Kittens", "EN 喵小弟 heading");

console.log("OK: sidebar Strays copy, heading collapse, persistence, and inline filter interplay passed");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("sidebar strays collapse contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
