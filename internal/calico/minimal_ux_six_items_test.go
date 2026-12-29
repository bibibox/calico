package calico

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestSeamlessModelSwitchAutoHandover locks Item 5 backend behavior:
// changing Calico's model/engine config wakes the router loop and triggers
// silent background memory handover as soon as the router is safely idle —
// without interrupting an active turn, queued triggers, or typing user.
func TestSeamlessModelSwitchAutoHandover(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sockPath := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu           sync.Mutex
		routerStatus = "working"
		promptTexts  []string
	)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				dec := json.NewDecoder(conn)
				enc := json.NewEncoder(conn)
				for {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					switch req.Method {
					case "agent.list":
						mu.Lock()
						st := routerStatus
						mu.Unlock()
						_ = enc.Encode(map[string]any{
							"id": req.ID,
							"ok": true,
							"result": map[string]any{
								"agents": []map[string]any{{
									"pane_id":      "w1:p1",
									"name":         routerName,
									"agent":        "claude",
									"agent_status": st,
									"session_id":   "sess-old-model",
									"ready":        true,
								}},
							},
						})
					case "agent.prompt":
						text, _ := req.Params["text"].(string)
						mu.Lock()
						promptTexts = append(promptTexts, text)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "pane.get":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"pane": map[string]any{"pane_id": "w1:p1", "workspace_id": "ws-router-1"}},
						})
					default:
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					}
				}
			}(c)
		}
	}()

	srv, sp := newHandoverTestSuper(t)
	srv.herdr = newHerdr(sockPath, "test-hub", dir)
	sp.routerWakeCh = make(chan struct{}, 1)
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-sonnet-4-5"
	sp.routerLaunch = &routerLaunchConfig{Kind: "claude", Model: "claude-sonnet-4-5"}
	// Seed a stale backoff timestamp to ensure superSaveSettings clears it.
	sp.pendingHandoverRetryAfter = time.Now().Add(20 * time.Second)
	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), "sess-old-model", 500, 1000, 200)

	// Drain wake channel before saving settings.
	select {
	case <-sp.routerWakeCh:
	default:
	}

	// 1) Save new RouterModel via /api/super/settings -> clears retry backoff and wakes router loop.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings", `{"settings":{"router_kind":"claude","router_model":"claude-opus-4-6"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save settings status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	retryCleared := sp.pendingHandoverRetryAfter.IsZero()
	sp.mu.Unlock()
	if !retryCleared {
		t.Fatal("superSaveSettings must clear pendingHandoverRetryAfter on router model change")
	}
	select {
	case <-sp.routerWakeCh:
	default:
		t.Fatal("superSaveSettings must wake router loop when router launch config changes")
	}

	now := time.Now()
	liveBusy := map[string]liveAgent{
		routerName: {Pane: "w1:p1", Kind: "claude", Status: "working", Session: "sess-old-model"},
	}
	liveIdle := map[string]liveAgent{
		routerName: {Pane: "w1:p1", Kind: "claude", Status: "idle", Session: "sess-old-model"},
	}

	// 2) While router is busy (working), checkHandoverAt must NOT interrupt the turn.
	sp.checkHandoverAt(context.Background(), liveBusy, false, now)
	sp.mu.Lock()
	if sp.handover != nil {
		sp.mu.Unlock()
		t.Fatal("checkHandoverAt must not start pending model handover while router is working")
	}
	sp.mu.Unlock()

	// 3) While triggers are queued, checkHandoverAt must NOT interrupt.
	mu.Lock()
	routerStatus = "idle"
	mu.Unlock()
	sp.checkHandoverAt(context.Background(), liveIdle, true, now)
	sp.mu.Lock()
	if sp.handover != nil {
		sp.mu.Unlock()
		t.Fatal("checkHandoverAt must not start pending model handover while triggers are queued")
	}
	// 4) While user is actively typing in Web UI, checkHandoverAt must NOT interrupt.
	sp.webTypingUntil = now.Add(10 * time.Second)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), liveIdle, false, now)
	sp.mu.Lock()
	if sp.handover != nil {
		sp.mu.Unlock()
		t.Fatal("checkHandoverAt must not start pending model handover while user is typing")
	}
	sp.webTypingUntil = time.Time{}
	sp.mu.Unlock()

	// 5) Once safely idle -> automatically starts silent memory handover.
	entriesBefore := len(sp.st.Entries)
	sp.checkHandoverAt(context.Background(), liveIdle, false, now)
	sp.mu.Lock()
	h := sp.handover
	entriesAfter := len(sp.st.Entries)
	var lastText, lastTone string
	if entriesAfter > entriesBefore {
		last := sp.st.Entries[entriesAfter-1]
		lastText, lastTone = last.Text, last.Tone
	}
	sp.mu.Unlock()
	if h == nil {
		t.Fatal("checkHandoverAt must automatically initiate silent handover when pending config + router idle")
	}
	if h.session != "sess-old-model" {
		t.Fatalf("handover session = %q, want sess-old-model", h.session)
	}
	mu.Lock()
	gotPrompts := append([]string(nil), promptTexts...)
	mu.Unlock()
	if len(gotPrompts) != 1 || !strings.Contains(gotPrompts[0], "[calico] Handover.") {
		t.Fatalf("expected silent [calico] Handover. prompt, got %v", gotPrompts)
	}
	if lastTone != "info" || !strings.Contains(lastText, "Calico 新模型配置已保存") {
		t.Fatalf("expected silent internal maintenance record, got tone=%q text=%q", lastTone, lastText)
	}
}

// TestWebMinimalUXSixItemsAndHoverActionBarFix locks all 6 minimal-UX items plus
// bug fix #t30682 across web/ and runtime VM behavior.
func TestWebMinimalUXSixItemsAndHoverActionBarFix(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebInlinedAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static HTML / CSS Contracts for Items 1–6 + #t30682 ───
{
  const name = "web/index.html", html = htmlSrc;
  // Item 2: Topbar right keeps ONLY Search + Notebook (no #calico-menu-btn / #calico-menu)
  const calicoHeadActs = html.match(/<section class="view" id="v-calico"[\s\S]*?<div class="d-head-acts">([\s\S]*?)<\/div>/);
  assert.ok(calicoHeadActs, name + ": #v-calico .d-head-acts must exist");
  assert.ok(calicoHeadActs[1].includes('id="super-search-btn"'), name + ": topbar keeps search button");
  assert.ok(calicoHeadActs[1].includes('id="open-notes-btn"'), name + ": topbar keeps notebook button");
  // #t30889: 小本本 sits to the LEFT of the search icon in the topbar right.
  assert.ok(
    calicoHeadActs[1].indexOf('id="open-notes-btn"') >= 0 && calicoHeadActs[1].indexOf('id="open-notes-btn"') < calicoHeadActs[1].indexOf('id="super-search-btn"'),
    name + ": notebook button must precede the search icon: " + calicoHeadActs[1],
  );
  assert.ok(!html.includes('id="calico-menu-btn"') && !html.includes('id="calico-menu"'), name + ": topbar overflow menu removed");

  // Item 2: Automation has strictly 4 tabs (memory/timers/inbox/integrations); unified Settings has strictly 3 tabs
  const autoTabs = html.match(/<div class="tabs" id="prefs-tabs"[^>]*>([\s\S]*?)<\/div>/);
  assert.ok(autoTabs, name + ": #prefs-tabs must exist");
  assert.deepEqual([...autoTabs[1].matchAll(/data-tab="([^"]+)"/g)].map((m) => m[1]), ["memory", "timers", "inbox", "integrations"], name + ": #prefs-tabs strictly memory/timers/inbox/integrations");
  const prefsTabs = html.match(/<div class="tabs" id="prefs-tabs"[^>]*>([\s\S]*?)<\/div>/);
  assert.ok(prefsTabs, name + ": #prefs-tabs must exist");
  assert.deepEqual([...prefsTabs[1].matchAll(/data-prefs-tab="([^"]+)"/g)].map((m) => m[1]), ["calico", "notify", "appearance"], name + ": #prefs-tabs strictly calico/notify/appearance");

  // Item 3: Notebook memory/tasks fused intact inside 话题 (#calico-threads-list); duplicate #crew removed
  assert.ok(html.includes('id="np-tab-threads"') && html.includes('id="np-panel-threads"') && html.includes('id="calico-threads-list"'), name + ": Notebook memory/tasks container (#calico-threads-list) must stay intact");
  assert.ok(!html.includes('id="crew"'), name + ": duplicate top #crew strip removed from HTML");

  // Item 4: Worker drawer header compressed to 2 lines + topbar linked topic + slimmed More & Close
  const wdHead = html.match(/<header class="wd-head sd-head">([\s\S]*?)<\/header>/);
  assert.ok(wdHead, name + ": .wd-head must exist");
  assert.ok(wdHead[1].includes('id="wd-title"') && wdHead[1].includes('id="wd-status"'), name + ": .wd-head keeps title + single status line");
  assert.ok(wdHead[1].includes('id="wd-topic-btn"') && wdHead[1].includes('id="wd-topic-menu"'), name + ": .wd-head surfaces topbar linked-topic trigger & popover");
  assert.ok(wdHead[1].includes('id="wd-more-btn"') && !wdHead[1].includes('wd-more-btn mobile-only'), name + ": #wd-more-btn visible on both desktop and mobile");
  assert.ok(wdHead[1].includes('id="wd-close"'), name + ": .wd-head keeps #wd-close");
  for (const dropped of ['id="wd-kind"', 'id="wd-role"', 'id="wd-meta-kind"', 'id="wd-model"', 'id="wd-cwd"', 'id="wd-thread-btn"', 'id="wd-interrupt"', 'id="wd-stop-session"', 'id="wd-popout"', 'id="wd-widen"', 'id="wd-summary"', 'id="wd-mp-tags"', 'id="wd-mp-meta"', 'id="wd-mp-summary"', 'id="wd-mp-interject"', 'id="wd-mp-thread"']) {
    assert.ok(!html.includes(dropped), name + ": worker drawer header/menu must drop redundant " + dropped);
  }
  for (const tucked of ['id="wd-mp-cwd"', 'id="wd-mp-screen"', 'id="wd-mp-log"', 'id="wd-mp-widen"', 'id="wd-mp-popout"', 'id="wd-mp-interrupt"', 'id="wd-mp-stop"']) {
    assert.ok(html.includes(tucked), name + ": worker drawer slimmed More popover must include " + tucked);
  }

  // Item 5: Persistent amber model-switch top banners removed
  assert.ok(!html.includes('id="calico-pending-bar"') && !html.includes('id="settings-pending-bar"'), name + ": persistent amber pending bars removed");

  // Item 6: Sidebar global + removed; subtle + beside Strays and Terminals
  assert.ok(!html.includes('id="new-btn"') && !html.includes('id="rail-new-btn"') && !html.includes('id="plus-menu"'), name + ": global + buttons and plus-menu removed");
  assert.ok(html.includes('id="recent-add-btn"') && html.includes('id="shell-add-btn"'), name + ": subtle + triggers beside Strays and Terminals");
}

{
  const name = "web/app.css", css = cssSrc;
  // #t30682: Bounded #super-thread rows never apply content-visibility: auto (nor paint containment on .say/.mine),
  // guaranteeing .msg-acts is never paint-clipped on jumped older messages and preventing collapse jitter.
  assert.ok(
    !/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(css),
    name + ": #super-thread rows must not use content-visibility: auto so .msg-acts is never paint-clipped or collapsed",
  );
  assert.ok(
    css.includes("#super-thread > .say, #super-thread > .mine, #super-thread > .event { contain: layout style; }"),
    name + ": #super-thread .say/.mine rows keep layout+style containment without paint clipping",
  );
  assert.ok(css.includes(".chp-maint-fold"), name + ": popover secondary maintenance fold styled");
  assert.ok(css.includes(".wd-topic-btn") && css.includes(".wd-status-txt"), name + ": worker drawer topbar topic entry and single-line status styled");
}
assert.ok(!cssSrc.includes("#crew"), "web/app.css: deprecated #crew rules removed");
assert.ok(appSrc.includes("e.counts_as_unread") && !appSrc.includes("INTERNAL_MAINT_EVENT"), "web/app.js trusts Hub counts_as_unread instead of filtering INTERNAL_MAINT_EVENT");

// Item 4: header second line is 状态 · [引擎图标] 模型 · 思考强度 and never repeats the footer live bar
{
  const name = "web/app.js", src = appSrc;
  const i0 = src.indexOf("function syncWdStatusLine");
  const i1 = src.indexOf("function syncWorkerDrawerMeta");
  assert.ok(i0 >= 0 && i1 > i0, name + ": syncWdStatusLine must exist");
  const fn = src.slice(i0, i1);
  assert.ok(fn.includes("renderEngineModelBadge") && fn.includes("wdHeaderModel"), name + ": header second line must compose status · engine icon + model + effort");
  for (const banned of ["wdWorkingNoteTail", "wdWorkingNoteActive", "statusStepCur", "statusStepOnly", "formatSidebarTodo", "tokens"]) {
    assert.ok(!fn.includes(banned), name + ": header second line must not repeat footer live state (" + banned + ")");
  }
}

// ─── 2. Runtime VM Contracts for Items 1–6 ───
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
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    value: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 400, clientHeight: 600, clientWidth: 1000, offsetWidth: 300, offsetHeight: 40,
    offsetLeft: 0, offsetParent: {}, isConnected: true, dataset: {}, children: [], selectedOptions: [], options: [],
    classList: makeClassList(), _qs: {}, _qsa: {},
    style: {
      transform: "", opacity: "", transition: "", top: "", left: "", right: "", width: "", height: "",
      setProperty: (k, v) => styles.set(k, String(v)),
      getPropertyValue: (k) => styles.get(k) || "",
      removeProperty: (k) => styles.delete(k),
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    querySelector(s) { if (!el._qs[s]) el._qs[s] = makeEl(id + ":" + s); return el._qs[s]; },
    querySelectorAll(s) { return el._qsa[s] || []; },
    closest() { return null; }, contains(n) { return n === el || el.children.includes(n); },
    append(...ns) { for (const n of ns) if (n) { n.parentNode = el; el.children.push(n); } },
    appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() { if (el.parentNode) el.parentNode.children = el.parentNode.children.filter((x) => x !== el); },
    after() {}, focus() {}, blur() {}, click() { el.dispatch("click", { button: 0 }); }, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect: () => ({ top: 10, bottom: 46, left: 10, right: 200, width: 190, height: 36 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};
for (const [f, inp] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
  const form = getEl(f);
  form._qs["textarea"] = getEl(inp);
  form._qs[".send"] = makeEl(f + " .send");
  form._qs[".files"] = makeEl(f + " .files");
  form._qs[".attach"] = makeEl(f + " .attach");
  form._qs['input[type="file"]'] = makeEl(f + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
for (const hid of ["#super-search", "#file-view", "#thread-drawer", "#worker-drawer", "#worker-scrim", "#calico-head-pop"]) getEl(hid).hidden = true;

const storage = new Map();
const docListeners = new Map();
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"), hidden: false, activeElement: null,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener() {},
};
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(1000); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState(_, __, u) { if (typeof u === "string" && u.startsWith("#")) ctx.location.hash = u; }, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "min-ux-uuid" },
  performance: { now: () => 1000 },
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
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, settings: {}, hooks: [], plugins: [], entries: [] }) }),
};
ctx.window = ctx; ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const marker = "  boot();\n})();";
const hook = "  globalThis.__T = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, setNotebookData: (d) => { notebookData = d; }, cacheSettingsData, renderSuper, renderSide, renderPrefs, renderCalicoHeadPop, openWorkerDrawer, closeWorkerDrawer, syncWorkerTodoUI, syncNotebookVisibility, switchNotebookTab, isHiddenSuperEntry, mountAppPanelsIfRegistered, pluginCatalogByMachine };\n})();";
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
ctx.__T.mountAppPanelsIfRegistered();
const T = ctx.__T;

// Item 1: Main chat hides the raw worker reports & internal maintenance the Hub flags,
// keeps dispatch bar, peer events, and Calico replies
const eSpawn = { id: "e1", role: "event", ref: "wk-alpha", tone: "spawn", text: "派出 wk-alpha（codex）：修单测", at: "2026-12-05T08:00:00Z" };
const eRawRepZh = { id: "e2", role: "event", ref: "wk-alpha", tone: "done", kind: "worker_report", hidden: true, text: "wk-alpha 回报：全部单测已绿。", at: "2026-12-05T08:02:00Z" };
const eRawRepEn = { id: "e3", role: "event", ref: "wk-alpha", tone: "info", kind: "worker_report", hidden: true, text: "wk-alpha reported: finished sweep.", at: "2026-12-05T08:02:10Z" };
const eDream = { id: "e4", role: "event", ref: "", tone: "info", kind: "maint", hidden: true, text: "Calico 睡一会儿，回顾最近的对话、整理记忆（做梦）", at: "2026-12-05T08:03:00Z" };
const eAutoModel = { id: "e5", role: "event", ref: "", tone: "info", kind: "maint", hidden: true, text: "Calico 新模型配置已保存，正在无感交接记忆并切换新会话", at: "2026-12-05T08:03:30Z" };
const eHandover = { id: "e6", role: "event", ref: "h1", tone: "info", kind: "maint", hidden: true, text: "Calico 换了一个新会话，记忆已交接，点此翻看之前的对话", at: "2026-12-05T08:04:00Z" };
const ePeer = { id: "e7", role: "event", ref: "peer:alice", tone: "info", text: "alice 发来一条协作更新", at: "2026-12-05T08:04:30Z" };
const eReply = { id: "e8", role: "calico", text: "单测已经全部跑绿，可以验收了。", at: "2026-12-05T08:05:00Z", re: { entry: "e2", worker: "wk-alpha", who: "wk-alpha", text: "全部单测已绿。" } };

assert.equal(T.isHiddenSuperEntry(eSpawn), false, "Item 1: dispatch bar stays visible");
assert.equal(T.isHiddenSuperEntry(eRawRepZh), true, "Item 1: raw zh worker report hidden");
assert.equal(T.isHiddenSuperEntry(eRawRepEn), true, "Item 1: raw en worker report hidden");
assert.equal(T.isHiddenSuperEntry(eDream), true, "Item 1: dream routine event hidden");
assert.equal(T.isHiddenSuperEntry(eAutoModel), true, "Item 1: seamless model handover event hidden");
assert.equal(T.isHiddenSuperEntry(eHandover), true, "Item 1: auto session rotation event hidden");
assert.equal(T.isHiddenSuperEntry(ePeer), false, "Item 1: peer collaboration event stays visible");
assert.equal(T.isHiddenSuperEntry(eReply), false, "Item 1: Calico formal reply stays visible");

T.setView("calico");
T.setState({ agents: [], shells: [], machines: [{ id: "", name: "hub", local: true, online: true }] });
T.setSup({
  router: { status: "idle", alive: true, kind: "claude", model: "claude-sonnet-4-5" },
  workers: [{ name: "wk-alpha", label: "修单测", kind: "codex", status: "done", ended: false, pane_id: "w1:p1" }],
  entries: [eSpawn, eRawRepZh, eRawRepEn, eDream, eAutoModel, eHandover, ePeer, eReply],
});
T.renderSuper({ force: true });
const chatHtml = getEl("#super-thread").innerHTML;
assert.ok(chatHtml.includes("is-dispatch") && chatHtml.includes("修单测"), "Item 1: dispatch bar renders in main chat");
assert.ok(chatHtml.includes("单测已经全部跑绿"), "Item 1: Calico formal reply renders in main chat");
assert.ok(!chatHtml.includes("wk-alpha 回报：") && !chatHtml.includes("reported:") && !chatHtml.includes("整理记忆（做梦）") && !chatHtml.includes("换了一个新会话"), "Item 1: raw reports & routine maintenance suppressed from main chat");
assert.ok(!chatHtml.includes("全部单测已绿。"), "Item 1: redundant top raw-report quote bar suppressed on Calico reply");

// Item 2: Header popover embeds secondary collapsible maintenance fold (quota, terminal, restart, pause, settings)
getEl("#calico-head-pop").hidden = false;
T.renderCalicoHeadPop();
const popHtml = getEl("#calico-head-pop").innerHTML;
assert.ok(popHtml.includes("chp-maint-fold") && popHtml.includes('id="chp-quota-sub"') && popHtml.includes('data-chp-maint="quota"') && popHtml.includes('data-chp-maint="router-open"') && popHtml.includes('data-chp-maint="router-restart"') && popHtml.includes('data-chp-maint="pause"') && popHtml.includes('data-chp-maint="open-prefs"'), "Item 2: low-frequency troubleshooting controls tucked into #calico-head-pop .chp-maint-fold");

// Item 2: Unified Settings renders all 3 panels (calico, notify, appearance)
T.cacheSettingsData({ settings: { router_kind: "claude", notify_level: "all" } }, true);
T.renderPrefs();
const prefsHtml = getEl("#prefs-body").innerHTML;
assert.ok(prefsHtml.includes('data-prefs-panel="calico"') && prefsHtml.includes('data-prefs-panel="notify"') && prefsHtml.includes('data-prefs-panel="appearance"'), "Item 2: unified Settings renders 3 tabs' panels");
assert.ok(prefsHtml.includes('id="prefs-settings-form"') && prefsHtml.includes('data-pref="devMode"'), "Item 2: unified Settings consolidates Calico/dispatch + appearance/devices");

// Item 3: Sidebar 工作中 omits hover close/thread buttons, retires read-done workers, AND Notebook 进行中 stays intact!
const tNow = "2026-12-05T08:10:00Z";
T.setState({
  agents: [
    { pane_id: "w1:p1", name: "wk-run", label: "正在跑的", kind: "codex", status: "working", is_agent: true, created_at: tNow, worker_group: "active" },
    { pane_id: "w2:p1", name: "wk-unread", label: "刚做完未读", kind: "codex", status: "done", is_agent: true, created_at: tNow, updated_at: tNow, worker_group: "active" },
    { pane_id: "w3:p1", name: "wk-read", label: "已完成已读", kind: "codex", status: "done", is_agent: true, created_at: tNow, updated_at: "2026-12-05T08:05:00Z", worker_group: "active" },
  ],
  shells: [],
  machines: [{ id: "", name: "hub", local: true, online: true }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [
    { name: "wk-run", label: "正在跑的", pane_id: "w1:p1", status: "working", ended: false, created_at: tNow },
    { name: "wk-unread", label: "刚做完未读", pane_id: "w2:p1", status: "done", ended: false, created_at: tNow, reported_at: tNow },
    { name: "wk-read", label: "已完成已读", pane_id: "w3:p1", status: "done", ended: false, created_at: tNow, reported_at: "2026-12-05T08:05:00Z" },
  ],
  entries: [],
  topics: [
    { root_id: "e-mem1", latest_id: "e-mem1", latest_at: tNow, latest_role: "user", topic: "长期语料清洗主线", title: "长期语料清洗主线", total_count: 1, progress: { task_id: "mem-t1", done: 1, total: 3 } },
  ],
});
// Opening and closing wk-read marks it seen -> markPaneSeen flips active done to hidden, so it retires on close without a server round trip
T.renderSide();
assert.match(getEl("#worker-list").innerHTML, /data-open-worker="wk-read".*?>已完成已读<\/span>/, "Item 3: unread done worker is visible before being viewed");
T.openWorkerDrawer({ worker: "wk-read", immediate: true });
T.closeWorkerDrawer({ immediate: true });
T.renderSide();
const workerHtml = getEl("#worker-list").innerHTML;
assert.match(workerHtml, /data-open-worker="wk-run".*?>正在跑的<\/span>/, "Item 3: running worker stays in sidebar");
assert.match(workerHtml, /data-open-worker="wk-unread".*?>刚做完未读<\/span>/, "Item 3: unread done worker stays in sidebar");
assert.ok(!workerHtml.includes("wk-read") && !getEl("#live-list").innerHTML.includes("wk-read") && !getEl("#recent-list").innerHTML.includes("wk-read"), "Item 3: finished-and-read Calico worker retires cleanly from sidebar (hidden, not 下班喵)");
assert.ok(!(workerHtml + getEl("#live-list").innerHTML).match(/item-close-btn|item-th-btn/), "Item 3: sidebar rows omit hover close and thread buttons");
assert.equal(getEl("#recent-group").hidden, false, "Item 6: empty Strays group keeps heading visible for manual +");
assert.equal(getEl("#shell-group").hidden, false, "Item 6: empty Terminals group keeps heading visible for manual +");

// Item 3 critical human override: linked memory/tasks attach cleanly onto their owning topic inside 话题 (while unlinked orphan files stay out)
T.setNotebookData({
  date: "2026-12-05",
  tasks: [
    { id: "mem-t1", title: "长期语料清洗主线", topic: "长期语料清洗主线", progress_done: 1, progress_total: 3, note: "等待阶段三校验", tone: "live" },
    { id: "mem-orphan", title: "无话题离线草稿", note: "不应塞进话题列表", tone: "idle" },
  ],
  artifacts: [],
  timers: [],
});
T.syncNotebookVisibility({ immediate: true });
assert.ok(getEl("#calico-threads-list").innerHTML.includes("长期语料清洗主线") && getEl("#calico-threads-list").innerHTML.includes(">1/3<"), "Item 3: linked memory/tasks card attaches cleanly onto its owning topic inside 话题");
assert.equal(getEl("#calico-threads-list").innerHTML.includes("无话题离线草稿"), false, "Item 3: unlinked standalone task file stays out of conversation Topics list");

// Item 4: Worker drawer renders 2-line minimal header; second line = 状态 · 引擎 · 模型
T.openWorkerDrawer({ worker: "wk-run", immediate: true });
T.syncWorkerTodoUI({
  items: [{ title: "写测试", status: "done" }, { title: "跑全量验绿", status: "active" }],
  total: 2,
  displayStep: 2,
  activeTitle: "跑全量验绿",
});
assert.equal(getEl("#wd-title").textContent, "正在跑的", "Item 4: drawer title shows Chinese label");
const wdStatusTxt = () => getEl("#wd-status").innerHTML.replace(/<[^>]*>/g, "");
assert.ok(getEl("#wd-status").innerHTML.includes('class="eng-ico"') && getEl("#wd-status").innerHTML.includes('title="Codex"'), "Item 4: second header line renders Codex monochrome SVG icon with hover title: " + getEl("#wd-status").innerHTML);
assert.equal(getEl("#wd-status").title, "工作中 · Codex", "Item 4: header tooltip preserves full status & engine name");
for (const banned of ["第 2/2 步", "跑全量验绿", "tokens"]) {
  assert.ok(!getEl("#wd-status").innerHTML.includes(banned), "Item 4: header must not repeat footer live state (" + banned + "): " + getEl("#wd-status").innerHTML);
}
T.closeWorkerDrawer({ immediate: true });

// Item 4: a worker with its own model name shows status · [engine icon] friendly model (tooltip keeps raw model id)
T.setState({
  agents: [{ pane_id: "w1:p1", name: "wk-run", label: "正在跑的", kind: "claude", status: "working", is_agent: true, created_at: tNow, run: ["gemini-4-neon", ""] }],
  shells: [],
  machines: [{ id: "", name: "hub", local: true, online: true }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{ name: "wk-run", label: "正在跑的", pane_id: "w1:p1", status: "working", ended: false, created_at: tNow }],
  entries: [],
});
T.openWorkerDrawer({ worker: "wk-run", immediate: true });
assert.ok(getEl("#wd-status").innerHTML.includes('title="Claude"') && wdStatusTxt().includes("工作中") && wdStatusTxt().includes("Gemini 4 Neon"), "Item 4: second header line shows status · engine icon + friendly model: " + getEl("#wd-status").innerHTML);
assert.equal(getEl("#wd-status").title, "工作中 · Claude · Gemini 4 Neon · gemini-4-neon", "Item 4: header tooltip keeps full engine name, model name, and raw model ID");
T.closeWorkerDrawer({ immediate: true });

// Item 4: error status keeps a short error hint on the second line
T.setState({
  agents: [{ pane_id: "w1:p1", name: "wk-run", label: "正在跑的", kind: "codex", status: "error", is_agent: true, created_at: tNow, last_error: "API Error: 400 bad request\nsecond line detail" }],
  shells: [],
  machines: [{ id: "", name: "hub", local: true, online: true }],
});
T.openWorkerDrawer({ worker: "wk-run", immediate: true });
assert.ok(wdStatusTxt().includes("出错") && wdStatusTxt().includes("API Error: 400 bad request") && getEl("#wd-status").innerHTML.includes('title="Codex"'), "Item 4: error keeps a short error hint + engine icon: " + getEl("#wd-status").innerHTML);
assert.ok(getEl("#wd-status").title.includes("second line detail") && getEl("#wd-status").title.includes("Codex"), "Item 4: full error & engine stay in the tooltip: " + getEl("#wd-status").title);
T.closeWorkerDrawer({ immediate: true });

// Item 7: compatible CLI plugin workers (pane reports kind=claude, Calico worker
// kind=minimax-claude, empty run) must keep their own engine label and query
// their own model catalog — never borrow the plain Claude kind/default model.
const modelCalls = [];
const origFetch = ctx.fetch;
ctx.fetch = async (url, opts) => {
  modelCalls.push(String(url));
  if (String(url).includes("/api/models")) {
    return { ok: true, status: 200, json: async () => ({ kind: "minimax-claude", models: [{ id: "minimax-m1", label: "MiniMax M1" }], default: "minimax-m1" }) };
  }
  return origFetch(url, opts);
};
// This machine's plugin, declared to run the native claude CLI (as /api/agent-plugins lists it): its pane reports claude.
T.pluginCatalogByMachine.set("", { plugins: [{ id: "minimax-claude", protocol: "tui", detect_as: "claude" }], errors: [], at: Date.now() });
T.setState({
  agents: [{ pane_id: "w9:p1", name: "wk-plugin", label: "插件引擎", kind: "claude", status: "working", is_agent: true, created_at: tNow, run: [] }],
  shells: [],
  machines: [{ id: "", name: "hub", local: true, online: true }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{ name: "wk-plugin", label: "插件引擎", pane_id: "w9:p1", kind: "minimax-claude", status: "working", ended: false, created_at: tNow, run: [] }],
  entries: [],
});
T.openWorkerDrawer({ worker: "wk-plugin", immediate: true });
assert.ok(getEl("#wd-status").innerHTML.includes('title="Minimax-claude"') && getEl("#wd-status").title === "工作中 · Minimax-claude", "Item 7: header engine keeps the plugin worker kind, not the pane's claude kind: " + getEl("#wd-status").innerHTML);
assert.ok(!getEl("#wd-status").title.includes("Claude"), "Item 7: header must not relabel the plugin worker as Claude: " + getEl("#wd-status").title);

let item7Guard = null;
const item7Done = (async () => {
  // renderWdModel resolves the catalog asynchronously via microtasks only.
  for (let i = 0; i < 200 && !getEl("#wd-model").textContent; i++) await Promise.resolve();
  const modelUrl = modelCalls.find((u) => u.includes("/api/models")) || "";
  assert.ok(modelUrl.includes("kind=minimax-claude"), "Item 7: model catalog lookup must use the worker kind: " + modelUrl);
  assert.ok(!/[?&]kind=claude(&|$)/.test(modelUrl), "Item 7: model catalog lookup must not fall back to kind=claude: " + modelUrl);
  const modelTxt = getEl("#wd-model").textContent;
  assert.ok(modelTxt.includes("MiniMax M1"), "Item 7: plugin default model comes from its own catalog: " + modelTxt);
  assert.ok(!modelTxt.includes("默认模型") && !/sonnet|opus/i.test(modelTxt), "Item 7: must not surface a borrowed Claude default model: " + modelTxt);
  assert.ok(getEl("#wd-status").innerHTML.includes('title="Minimax-claude"') && wdStatusTxt().includes("MiniMax M1"), "Item 7: header second line uses plugin engine icon + plugin default model: " + getEl("#wd-status").innerHTML);
  T.closeWorkerDrawer({ immediate: true });
  console.log("ALL_MINIMAL_UX_SIX_ITEMS_AND_HOVER_FIX_CONTRACTS_OK");
})()
  .then(() => {
    if (item7Guard) clearTimeout(item7Guard);
  })
  .catch((e) => {
    if (item7Guard) clearTimeout(item7Guard);
    console.error(e && e.stack ? e.stack : String(e));
    process.exitCode = 1;
  });
item7Guard = setTimeout(() => {
  console.error("Item 7 assertions never settled (item7Done did not resolve)");
  process.exitCode = 1;
}, 5000);
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("minimal UX 6 items + #t30682 contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
