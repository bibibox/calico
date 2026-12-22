package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChatDeleteHoldReleaseAndExpiry(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	sp.routerWakeCh = make(chan struct{}, 2)

	sp.mu.Lock()
	e1 := sp.addSilentEntryLocked("user", mainThread, "unsent one", "", "")
	e2 := sp.addSilentEntryLocked("user", mainThread, "unsent two", "", "")
	otherThread := sp.addSilentEntryLocked("user", "peer:pal", "peer msg", "", "")
	tr1 := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", "", e1.ID)
	tr2 := sp.ingestLocked("chat", mainThread, "you", e2.Text, "", "", e2.ID)
	sp.mu.Unlock()

	// Preview surfaces queued unsent IDs.
	prev := chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "preview"}, 200)
	if !slices.Equal(prev.QueuedIDs, []string{e1.ID}) {
		t.Fatalf("preview queued_ids = %v, want [%s]", prev.QueuedIDs, e1.ID)
	}

	// Non-main-thread / missing IDs return 404 on hold.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: otherThread.ID, Scope: "hold"}, 404)
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: "e99999", Scope: "hold"}, 404)

	// Hold freezes e1 while keeping e2 routable.
	held := chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "hold", IDs: []string{e1.ID}}, 200)
	if !slices.Equal(held.IDs, []string{e1.ID}) || !slices.Equal(held.QueuedIDs, []string{e1.ID}) {
		t.Fatalf("unexpected hold result: %+v", held)
	}

	sp.mu.Lock()
	if !sp.isChatDeleteHeldLocked(tr1, now) {
		sp.mu.Unlock()
		t.Fatal("expected tr1 to be held")
	}
	if sp.isChatDeleteHeldLocked(tr2, now) {
		sp.mu.Unlock()
		t.Fatal("unrelated tr2 must not be held")
	}
	plan := tickPlan{deliveries: map[string][]*Trigger{}}
	sp.routeQueuedTriggersLocked(&plan)
	routed := plan.deliveries[routerName]
	if len(routed) != 1 || routed[0].ID != tr2.ID {
		sp.mu.Unlock()
		t.Fatalf("routeQueuedTriggersLocked routed %v, want only %s", routed, tr2.ID)
	}
	sp.mu.Unlock()

	// deliverWithLive also refuses a held trigger even if passed directly.
	sp.deliverWithLive(t.Context(), routerName, []*Trigger{tr1}, nil, false)
	sp.mu.Lock()
	if tr1.Status != "queued" {
		sp.mu.Unlock()
		t.Fatalf("held tr1 changed status to %q during deliverWithLive", tr1.Status)
	}
	sp.mu.Unlock()

	// Drain any existing wake signal before testing release wake.
	for len(sp.routerWakeCh) > 0 {
		<-sp.routerWakeCh
	}

	// Release clears hold and wakes router loop so e1 is routable again.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "release", IDs: []string{e1.ID}}, 200)
	select {
	case <-sp.routerWakeCh:
	default:
		t.Fatal("release of held chat entry must wake router loop")
	}
	sp.mu.Lock()
	if sp.isChatDeleteHeldLocked(tr1, now) {
		sp.mu.Unlock()
		t.Fatal("tr1 still held after release")
	}
	plan = tickPlan{deliveries: map[string][]*Trigger{}}
	sp.routeQueuedTriggersLocked(&plan)
	if len(plan.deliveries[routerName]) != 2 {
		sp.mu.Unlock()
		t.Fatalf("after release routed %d triggers, want 2", len(plan.deliveries[routerName]))
	}
	sp.mu.Unlock()

	// Hold TTL auto-expiry unblocks router even if client vanishes without release/commit.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "hold", IDs: []string{e1.ID}}, 200)
	for len(sp.routerWakeCh) > 0 {
		<-sp.routerWakeCh
	}
	now = now.Add(chatDeleteHoldTTL + time.Second)
	sp.onChatDeleteHoldTimer()
	select {
	case <-sp.routerWakeCh:
	default:
		t.Fatal("expired hold cleanup must wake router loop")
	}
	sp.mu.Lock()
	if sp.isChatDeleteHeldLocked(tr1, now) || len(sp.chatDeleteHold) != 0 {
		sp.mu.Unlock()
		t.Fatalf("expired hold not cleared: %+v", sp.chatDeleteHold)
	}
	sp.mu.Unlock()

	// Final commit clears active hold and cancels queued trigger permanently.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "hold", IDs: []string{e1.ID}}, 200)
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e1.ID, Scope: "message"}, 200)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if tr1.Status != "ignored" {
		t.Fatalf("committed delete tr1.Status = %q, want ignored", tr1.Status)
	}
	if len(sp.chatDeleteHold) != 0 {
		t.Fatalf("committed delete left stale hold: %+v", sp.chatDeleteHold)
	}
	if sp.findEntryLocked(e1.ID) != nil || sp.findEntryLocked(e2.ID) == nil {
		t.Fatal("unexpected entries remaining after commit")
	}
}

func TestDelegateDecisionSettingsPersistenceAndSuperSync(t *testing.T) {
	s, sp, _ := newMemoryTestServer(t)

	doGetSettings := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		s.superSettings(rec, httptest.NewRequest(http.MethodGet, "/api/super/settings", nil))
		if rec.Code != 200 {
			t.Fatalf("GET /api/super/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	doPostSettings := func(body string, want int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/super/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		s.superSaveSettings(rec, req)
		if rec.Code != want {
			t.Fatalf("POST /api/super/settings %s = %d, want %d: %s", body, rec.Code, want, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	// 1) Defaults: enabled=true, label="".
	initSettings := doGetSettings()["settings"].(map[string]any)
	if initSettings["delegate_decision_enabled"] != true || initSettings["delegate_decision_label"] != "" {
		t.Fatalf("unexpected defaults: %+v", initSettings)
	}
	snap0 := s.superStateWithLive(nil)
	if snap0.DelegateDecision == nil || !snap0.DelegateDecision.Enabled || snap0.DelegateDecision.Label != "" {
		t.Fatalf("unexpected initial /api/super delegate_decision: %+v", snap0.DelegateDecision)
	}

	// 2) Patch custom label with control/bidi chars & whitespace -> sanitized & persisted.
	doPostSettings(`{"delegate_decision_label":"  \u202e从第一性\n\t原理出发\u200b  "}`, 200)
	sp.flush()
	st, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Settings.delegateDecisionEnabled() || st.Settings.delegateDecisionLabel() != "从第一性 原理出发" {
		t.Fatalf("persisted delegate pref = enabled:%v label:%q", st.Settings.delegateDecisionEnabled(), st.Settings.delegateDecisionLabel())
	}
	snap1 := s.superStateWithLive(nil)
	if snap1.DelegateDecision == nil || !snap1.DelegateDecision.Enabled || snap1.DelegateDecision.Label != "从第一性 原理出发" {
		t.Fatalf("super snapshot missing custom delegate label: %+v", snap1.DelegateDecision)
	}

	// 3) Saving unrelated Settings without delegate fields MUST preserve both values.
	doPostSettings(`{"settings":{"router_kind":"claude","worker_kind":"claude"}}`, 200)
	snap2 := s.superStateWithLive(nil)
	if snap2.DelegateDecision == nil || !snap2.DelegateDecision.Enabled || snap2.DelegateDecision.Label != "从第一性 原理出发" {
		t.Fatalf("unrelated settings save clobbered delegate pref: %+v", snap2.DelegateDecision)
	}

	// 4) Toggle off preserves custom label and reflects in /api/super.
	doPostSettings(`{"delegate_decision_enabled":false}`, 200)
	snap3 := s.superStateWithLive(nil)
	if snap3.DelegateDecision == nil || snap3.DelegateDecision.Enabled || snap3.DelegateDecision.Label != "从第一性 原理出发" {
		t.Fatalf("toggle off broke delegate pref: %+v", snap3.DelegateDecision)
	}

	// 5) Over-length (>24 runes) returns 400 and does not overwrite stored label.
	tooLong := strings.Repeat("甲", MaxDelegateDecisionLabelRunes+1)
	rawLong, _ := json.Marshal(map[string]any{"delegate_decision_label": tooLong})
	errBody := doPostSettings(string(rawLong), 400)
	if errBody["code"] != "delegate_decision_label_invalid" {
		t.Fatalf("unexpected 400 body: %+v", errBody)
	}
	if sp.st.Settings.delegateDecisionLabel() != "从第一性 原理出发" {
		t.Fatalf("400 request mutated label to %q", sp.st.Settings.delegateDecisionLabel())
	}

	// 6) Custom delegate label must NOT activate external approval token.
	sp.mu.Lock()
	sp.st.Settings.DelegateDecisionLabel = newString("从第一性原理出发")
	apvEntry := sp.addSilentEntryLocked("calico", mainThread, "外发审批", "", "")
	apvEntry.Options = []string{"从第一性原理出发", "取消"}
	sp.approvalTokens = map[string]*approvalToken{
		"tok-custom-del": {
			Token:     "tok-custom-del",
			EntryID:   apvEntry.ID,
			Action:    "feishu_reply",
			Target:    "oc_test",
			Options:   []string{"从第一性原理出发", "取消"},
			Status:    approvalStatusPending,
			ExpiresAt: time.Now().Add(time.Hour),
		},
	}
	tok, ok := sp.activateApprovalOnPickLocked(apvEntry.ID, "从第一性原理出发", "t-1", time.Now())
	sp.mu.Unlock()
	if ok || tok != "" {
		t.Fatalf("custom delegate label must never activate approval token: ok=%v tok=%q", ok, tok)
	}

	// 7) Clearing label resets cleanly to empty string.
	doPostSettings(`{"delegate_decision_enabled":true,"delegate_decision_label":"   "}`, 200)
	snap4 := s.superStateWithLive(nil)
	if snap4.DelegateDecision == nil || !snap4.DelegateDecision.Enabled || snap4.DelegateDecision.Label != "" {
		t.Fatalf("clear label failed: %+v", snap4.DelegateDecision)
	}
}

func TestChatDeleteUndoWindowJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const root = process.cwd();
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const webAppSrc = bundle.readWebAppJS(root);
const webCssSrc = bundle.readWebAppCSS(root);
const webHtmlSrc = fs.readFileSync(path.resolve(root, "web/index.html"), "utf8");
const webI18nSrc = fs.readFileSync(path.resolve(root, "web/i18n.js"), "utf8");

// Static UI & copy contracts
assert.ok(webHtmlSrc.includes('id="chat-undo-bar"') && webHtmlSrc.includes('id="chat-undo-btn"'), "index.html must mount #chat-undo-bar and #chat-undo-btn");
assert.ok(webI18nSrc.includes("确认后有 5 秒撤销期") && !webI18nSrc.includes("同步删除，无法撤销"), "zh deleteNote must describe 5s undo window honestly");
assert.ok(webI18nSrc.includes("5 seconds to undo after confirming"), "en deleteNote must describe 5s undo window honestly");
assert.ok(webCssSrc.includes(".chat-undo-bar {") && webCssSrc.includes("box-shadow: none;") && webCssSrc.includes("transition: opacity 150ms ease"), "undo bar CSS uses opacity-only motion and desktop zero shadow");
assert.ok(webCssSrc.includes(".chat-undo-bar .cub-msg") && webCssSrc.includes("text-overflow: ellipsis;"), "undo bar message must truncate cleanly without 390px overflow");
assert.ok(webCssSrc.includes('#super-composer:has(.chat-undo-bar.is-open) .super-jump'), "undo bar suppresses overlapping jump button");

function makeClassList() {
  const s = new Set();
  return {
    add(...xs) { xs.forEach((x) => { if (x) s.add(x); }); },
    remove(...xs) { xs.forEach((x) => s.delete(x)); },
    contains(x) { return s.has(x); },
    toggle(x, f) { if (f === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; } if (f) s.add(x); else s.delete(x); return !!f; },
    get value() { return [...s].join(" "); },
    set value(v) { s.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((x) => s.add(x)); },
  };
}
function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, disabled: false, open: false, checked: false,
    tabIndex: 0, innerHTML: "", textContent: "", value: "", dataset: {},
    style: { setProperty() {}, removeProperty() {} },
    classList: makeClassList(),
    children: [],
    _listeners: new Map(),
    get className() { return this.classList.value; },
    set className(v) { this.classList.value = v; },
    addEventListener(type, fn) { if (!this._listeners.has(type)) this._listeners.set(type, []); this._listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of (this._listeners.get(ev.type) || []).slice()) fn(ev);
      if (typeof this["on" + ev.type] === "function") this["on" + ev.type](ev);
    },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "open") this.open = true; },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); if (k === "open") this.open = false; },
    hasAttribute(k) { return attrs.has(k); },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { Object.defineProperty(n, "parentNode", { value: el, configurable: true, writable: true, enumerable: false }); Object.defineProperty(n, "parentElement", { value: el, configurable: true, writable: true, enumerable: false }); el.children.push(n); } },
    appendChild(n) { el.append(n); return n; },
    replaceChildren(...ns) { el.children = []; el.append(...ns); },
    remove() {
      if (el.parentNode && Array.isArray(el.parentNode.children)) {
        const idx = el.parentNode.children.indexOf(el);
        if (idx >= 0) el.parentNode.children.splice(idx, 1);
      }
      el.open = false;
    },
    focus() {}, blur() {}, scrollTo() {},
    showModal() { el.open = true; },
    close() { el.open = false; el.dispatchEvent({ type: "close" }); },
    _qs: Object.create(null),
    querySelector(sel) {
      const found = el.querySelectorAll(sel)[0];
      if (found) return found;
      if (!sel || sel === "dialog[open]" || sel === ".chat-delete" || sel.includes("[data-id=")) return null;
      if (!el._qs[sel]) el._qs[sel] = makeEl("", sel.includes("input") ? "INPUT" : sel.includes("button") ? "BUTTON" : "DIV");
      return el._qs[sel];
    },
    querySelectorAll(sel) {
      const out = [];
      const match = (n) => {
        if (!n || n.nodeType !== 1) return false;
        if (sel === ".chat-delete") return n.classList.contains("chat-delete");
        if (sel === ".confirm") return n.classList.contains("confirm");
        if (sel === '[value="turn"]') return n.value === "turn";
        if (sel === "ul") return n.tagName === "UL";
        if (sel === "footer button") return n.tagName === "BUTTON" && !n.classList.contains("confirm");
        if (sel === "button, input") return n.tagName === "BUTTON" || n.tagName === "INPUT";
        if (sel === "details") return n.tagName === "DETAILS";
        if (sel === ".md-code[data-foldable]") return n.classList.contains("md-code") && n.hasAttribute("data-foldable");
        return false;
      };
      const walk = (node) => {
        for (const c of (node.children || [])) {
          if (match(c)) out.push(c);
          walk(c);
        }
      };
      walk(el);
      return out;
    },
    closest() { return null; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 320, width: 320, height: 40 }; },
  };
  Object.defineProperty(el, "parentNode", { value: null, configurable: true, writable: true, enumerable: false });
  Object.defineProperty(el, "parentElement", { value: null, configurable: true, writable: true, enumerable: false });
  return el;
}

const els = new Map();
const getEl = (sel) => {
  if (!els.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    els.set(sel, makeEl(id, id === "chat-undo-btn" ? "BUTTON" : "DIV"));
  }
  return els.get(sel);
};
getEl("#chat-undo-bar").append(getEl("#chat-undo-msg"), getEl("#chat-undo-btn"));
const superScroller = makeEl("super-scroller", "DIV");
superScroller.clientHeight = 700; superScroller.scrollHeight = 700; superScroller.scrollTop = 0;
Object.defineProperty(getEl("#super-thread"), "parentElement", { value: superScroller, configurable: true, writable: true, enumerable: false });
Object.defineProperty(getEl("#super-thread"), "parentNode", { value: superScroller, configurable: true, writable: true, enumerable: false });
const docBody = makeEl("body", "BODY");
const docRoot = makeEl("html", "HTML");
const winListeners = new Map();
const storage = new Map();

// Fake controllable timers
let nextTimerId = 1;
let nowMs = 100000;
const timers = new Map();
const fakeSetTimeout = (fn, ms = 0) => {
  const id = nextTimerId++;
  timers.set(id, { id, fn, due: nowMs + Math.max(0, Number(ms) || 0), interval: 0 });
  return id;
};
const fakeClearTimeout = (id) => { timers.delete(id); };
const fakeSetInterval = (fn, ms = 100) => {
  const id = nextTimerId++;
  timers.set(id, { id, fn, due: nowMs + Math.max(1, Number(ms) || 1), interval: Math.max(1, Number(ms) || 1) });
  return id;
};
const fakeClearInterval = (id) => { timers.delete(id); };
const advanceTime = async (ms) => {
  const target = nowMs + ms;
  while (true) {
    let earliest = null;
    for (const t of timers.values()) {
      if (t.due <= target && (!earliest || t.due < earliest.due)) earliest = t;
    }
    if (!earliest) break;
    nowMs = earliest.due;
    if (earliest.interval) earliest.due = nowMs + earliest.interval;
    else timers.delete(earliest.id);
    earliest.fn();
    await Promise.resolve();
  }
  nowMs = target;
};

let fetchLog = [];
let nextDeleteStatus = 200;
let previewResponse = { ids: ["e1"], items: [{ id: "e1", role: "calico", text: "Hello" }], revision: 0 };
let serverEntries = [
  { id: "e1", role: "calico", text: "Hello", at: "2026-12-10T01:00:00Z", options: ["A", "B"] },
  { id: "e2", role: "user", text: "Reply", at: "2026-12-10T01:00:05Z", re: { entry: "e1", text: "Hello" } },
  { id: "e3", role: "calico", text: "Third", at: "2026-12-10T01:00:10Z" },
];
let serverRevision = 0;

class FakeDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}

const sandbox = {
  console, Math, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, TypeError, Uint8Array, Intl, URL, URLSearchParams,
  TextEncoder, TextDecoder, encodeURIComponent, decodeURIComponent,
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} },
  Date: FakeDate,
  CSS: { escape: (s) => String(s || ""), supports: () => true },
  setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout,
  setInterval: fakeSetInterval, clearInterval: fakeClearInterval,
  requestAnimationFrame: (fn) => fakeSetTimeout(fn, 0), cancelAnimationFrame: fakeClearTimeout,
  queueMicrotask: (fn) => Promise.resolve().then(fn),
  performance: { now: () => nowMs },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: null },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", protocol: "http:", host: "127.0.0.1:7788" },
  history: { replaceState() {}, pushState() {} },
  innerWidth: 1440, innerHeight: 900,
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  Event: class { constructor(type) { this.type = type; } },
  CustomEvent: class { constructor(type, init = {}) { this.type = type; this.detail = init.detail; } },
  AbortController: class { constructor() { this.signal = { aborted: false, addEventListener() {}, removeEventListener() {} }; } abort() { this.signal.aborted = true; } },
  EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  addEventListener: (type, fn) => { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatchEvent: (ev) => { for (const fn of (winListeners.get(ev.type) || []).slice()) fn(ev); },
  document: {
    documentElement: docRoot,
    body: docBody,
    activeElement: null,
    hidden: false,
    title: "Calico",
    querySelector: (sel) => {
      if (sel === ".chat-delete") return docBody.querySelector(".chat-delete");
      return getEl(sel);
    },
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createDocumentFragment: () => makeEl("", "#FRAGMENT"),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fonts: { ready: Promise.resolve() },
  },
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchLog.push({ url: String(url), method: init.method || "GET", body, keepalive: !!init.keepalive });
    if (String(url).includes("/api/chat/delete")) {
      if (body?.scope === "preview") {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(previewResponse) };
      }
      if (body?.scope === "hold" || body?.scope === "release") {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ ids: body.ids || [body.id], revision: serverRevision }) };
      }
      if (nextDeleteStatus !== 200) {
        const st = nextDeleteStatus;
        nextDeleteStatus = 200;
        return { ok: false, status: st, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ error: "conflict" }) };
      }
      const delSet = new Set(body.ids || [body.id]);
      serverEntries = serverEntries.filter((e) => !delSet.has(e.id));
      serverRevision++;
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ ids: [...delSet], revision: serverRevision }) };
    }
    if (String(url).includes("/api/state")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true,"agents":[],"shells":[],"machines":[]}' };
    }
    if (String(url).includes("/api/super")) {
      return {
        ok: true, status: 200, headers: { get: () => "application/json" },
        text: async () => JSON.stringify({
          chat_revision: serverRevision,
          deleted_entries: [],
          entries: serverEntries,
          pending: [],
          pinned: [],
          workers: [],
          router: { alive: true, status: "idle" },
        }),
      };
    }
    return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true}' };
  },
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;

const hook = [
  ";window.__undoT = {",
  "  schedulePendingChatDelete,",
  "  undoPendingChatDelete,",
  "  flushPendingChatDelete,",
  "  confirmChatDelete,",
  "  isPendingChatDelete,",
  "  isHiddenSuperEntry,",
  "  chatEntries,",
  "  activePending,",
  "  activePinned,",
  "  applyLiveSuper,",
  "  captureChatDeleteFoldStates,",
  "  restoreChatDeleteFoldStates,",
  "  getPending: () => pendingChatDelete,",
  "  getCommittingSize: () => committingChatDeleteIds.size,",
  "  setSup(s) { sup = normSup(s); liveSuperSynced = true; },",
  "  getSup: () => sup,",
  "};",
].join("\n");

const idx = webAppSrc.lastIndexOf("})();");
assert.ok(idx > 0);
const ctx = vm.createContext(sandbox);
vm.runInContext(webI18nSrc, ctx);
vm.runInContext(webAppSrc.slice(0, idx) + hook + webAppSrc.slice(idx), ctx, { filename: "web/app.js" });
const T = sandbox.__undoT;
sandbox.CalicoI18n.setLang("zh");

(async () => {
  T.setSup({
    chat_revision: 0,
    entries: serverEntries.slice(),
    pending: [{ id: "e1", at: serverEntries[0].at, summary: "Hello", options: ["A", "B"], kind: "opt" }],
    pinned: [{ id: "e1", at: serverEntries[0].at, summary: "Hello", role: "calico" }],
    workers: [],
    router: { alive: true, status: "idle" },
  });

  // 1) Schedule pending delete of e1 -> hides immediately, zero commit POST, undo bar opens.
  fetchLog = [];
  T.schedulePendingChatDelete({ id: "e1", scope: "message", ids: ["e1"], held: false });
  assert.equal(T.isPendingChatDelete("e1"), true, "e1 marked pending delete");
  assert.equal(T.isHiddenSuperEntry(serverEntries[0]), true, "e1 hidden via isHiddenSuperEntry");
  assert.equal(T.chatEntries().some((e) => e.id === "e1"), false, "e1 omitted from chatEntries");
  assert.equal(T.activePending().some((p) => p.id === "e1"), false, "e1 omitted from activePending");
  assert.equal(T.activePinned().some((p) => p.id === "e1"), false, "e1 omitted from activePinned");
  assert.equal(getEl("#chat-undo-bar").classList.contains("is-open"), true, "undo bar opened");
  assert.equal(fetchLog.some((c) => c.url.includes("/api/chat/delete")), false, "no immediate commit POST");

  // 2) SSE / /api/super refresh during 5s window does NOT flicker e1 back!
  T.applyLiveSuper({
    chat_revision: 0,
    entries: serverEntries.slice(),
    pending: [{ id: "e1", at: serverEntries[0].at, summary: "Hello", options: ["A", "B"], kind: "opt" }],
    pinned: [{ id: "e1", at: serverEntries[0].at, summary: "Hello", role: "calico" }],
    workers: [],
    router: { alive: true, status: "idle" },
  });
  assert.equal(T.chatEntries().some((e) => e.id === "e1"), false, "SSE refresh must keep e1 hidden");

  // 3) Undo within 5s restores exact order, quote, pending, pinned, and closes undo bar.
  await advanceTime(2000);
  assert.equal(T.undoPendingChatDelete(), true, "undo succeeds before 5s");
  assert.equal(getEl("#chat-undo-bar").classList.contains("is-open"), false, "undo bar closes");
  assert.equal(T.chatEntries().map((e) => e.id).join(","), "e1,e2,e3", "original order intact");
  assert.equal(T.chatEntries()[1].re?.entry, "e1", "quote link intact after undo");
  assert.equal(T.activePending().length, 1, "pending restored");
  assert.equal(T.activePinned().length, 1, "pinned restored");
  await advanceTime(6000);
  assert.equal(fetchLog.some((c) => c.url.includes("/api/chat/delete")), false, "canceled timer must never commit");

  // 4) Consecutive deletes: deleting e2 while e1 is pending immediately commits e1, keeps single bar for e2.
  fetchLog = [];
  T.schedulePendingChatDelete({ id: "e1", scope: "message", ids: ["e1"], held: false });
  await advanceTime(1000);
  T.schedulePendingChatDelete({ id: "e2", scope: "message", ids: ["e2"], held: false });
  await Promise.resolve();
  const commitE1 = fetchLog.find((c) => c.url.includes("/api/chat/delete") && c.body?.id === "e1" && c.body?.scope === "message");
  assert.ok(commitE1, "second delete must immediately commit first pending delete");
  assert.equal(T.getPending()?.id, "e2", "only e2 remains pending in single undo bar");
  assert.equal(T.undoPendingChatDelete(), true, "undo e2 restores e2");
  assert.equal(T.chatEntries().some((e) => e.id === "e2"), true, "e2 restored");
  assert.equal(T.chatEntries().some((e) => e.id === "e1"), false, "e1 remains permanently deleted");

  // 5) Timeout > 5s auto-commits permanently.
  fetchLog = [];
  T.schedulePendingChatDelete({ id: "e3", scope: "message", ids: ["e3"], held: false });
  await advanceTime(5100);
  await Promise.resolve();
  const commitE3 = fetchLog.find((c) => c.url.includes("/api/chat/delete") && c.body?.id === "e3");
  assert.ok(commitE3, "timeout >5s commits deletion");
  assert.equal(T.getPending(), null, "pending cleared after timeout");
  assert.equal(getEl("#chat-undo-bar").classList.contains("is-open"), false, "undo bar closed after timeout");

  // 6) Commit 409 error restores entry cleanly.
  serverEntries = [{ id: "e9", role: "user", text: "Stay", at: "2026-12-10T01:02:00Z" }];
  T.setSup({ chat_revision: serverRevision, entries: serverEntries.slice(), pending: [], pinned: [], workers: [], router: { alive: true, status: "idle" } });
  nextDeleteStatus = 409;
  T.schedulePendingChatDelete({ id: "e9", scope: "turn", ids: ["e9"], held: false });
  await advanceTime(5100);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  assert.equal(T.chatEntries().some((e) => e.id === "e9"), true, "409 rollback restores hidden entry");
  assert.equal(T.getCommittingSize(), 0, "committing set cleaned on rollback");

  // 7) Queued unsent message boundary: hold before hiding, release on undo.
  fetchLog = [];
  T.schedulePendingChatDelete({ id: "e9", scope: "message", ids: ["e9"], held: true });
  T.undoPendingChatDelete();
  assert.ok(fetchLog.some((c) => c.url.includes("/api/chat/delete") && c.body?.scope === "release" && c.body?.id === "e9"), "undo of held queued entry sends release");

  // 8) pagehide flushes pending delete with keepalive: true.
  fetchLog = [];
  T.schedulePendingChatDelete({ id: "e9", scope: "message", ids: ["e9"], held: false });
  sandbox.dispatchEvent({ type: "pagehide" });
  const kaCall = fetchLog.find((c) => c.url.includes("/api/chat/delete") && c.keepalive === true && c.body?.id === "e9");
  assert.ok(kaCall, "pagehide must flush pending delete with keepalive: true");
  assert.equal(T.getPending(), null, "pending cleared on pagehide");

  // 9) Fold state capture & restore round-trip on a message row.
  const threadBox = getEl("#super-thread");
  const row = makeEl("row-e9", "DIV");
  row.className = "say";
  const msgNode = makeEl("msg-e9", "DIV");
  msgNode.className = "msg assistant";
  msgNode.dataset.id = "e9";
  msgNode.closest = (s) => (s.includes(".say") ? row : null);
  const det = makeEl("det-e9", "DETAILS");
  det.open = true;
  const codeBlock = makeEl("code-e9", "DIV");
  codeBlock.className = "md-code";
  codeBlock.setAttribute("data-foldable", "1"); // expanded (not is-collapsed)
  row.append(msgNode, det, codeBlock);
  threadBox.querySelector = (s) => (s.includes("e9") ? msgNode : null);
  const foldSnap = T.captureChatDeleteFoldStates(["e9"]);
  det.open = false;
  codeBlock.classList.add("is-collapsed");
  T.restoreChatDeleteFoldStates(foldSnap);
  assert.equal(det.open, true, "details open state restored on undo");
  assert.equal(codeBlock.classList.contains("is-collapsed"), false, "code block expanded state restored on undo");

  console.log("ALL CHAT DELETE UNDO JS TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("chat delete undo JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL CHAT DELETE UNDO JS TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}

func TestDelegateDecisionCustomPrefJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const root = process.cwd();
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const webAppSrc = bundle.readWebAppJS(root);
const webPanelsSrc = bundle.readWebAppPanelsJS(root);
const webI18nSrc = fs.readFileSync(path.resolve(root, "web/i18n.js"), "utf8");
const webCacheSrc = fs.readFileSync(path.resolve(root, "web/cache.js"), "utf8");

// 1) cache.js compactPayload preserves sanitized delegate_decision
{
  const cCtx = vm.createContext({ window: {}, localStorage: { getItem: () => null, setItem() {}, removeItem() {} }, console, Date, JSON, Math, Object, Array, String, Number, Boolean });
  cCtx.window = cCtx;
  vm.runInContext(webCacheSrc, cCtx, { filename: "web/cache.js" });
  const c1 = cCtx.__calicoCache.compactPayload({ delegate_decision: { enabled: true, label: "  从第一性原理出发\n" } }, {});
  assert.equal(c1.sup.delegate_decision.enabled, true);
  assert.equal(c1.sup.delegate_decision.label, "从第一性原理出发");
  const c2 = cCtx.__calicoCache.compactPayload({ delegate_decision: { enabled: false, label: "a".repeat(40) } }, {});
  assert.equal(c2.sup.delegate_decision.enabled, false);
  assert.equal(c2.sup.delegate_decision.label.length, 24);
}

// 2) Full app VM checks
function makeClassList() {
  const s = new Set();
  return {
    add(...xs) { xs.forEach((x) => { if (x) s.add(x); }); },
    remove(...xs) { xs.forEach((x) => s.delete(x)); },
    contains(x) { return s.has(x); },
    toggle(x, f) { if (f === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; } if (f) s.add(x); else s.delete(x); return !!f; },
    get value() { return [...s].join(" "); },
    set value(v) { s.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((x) => s.add(x)); },
  };
}
function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, disabled: false, open: false,
    innerHTML: "", textContent: "", value: "", dataset: {},
    style: { setProperty() {}, removeProperty() {} },
    classList: makeClassList(), children: [],
    get className() { return this.classList.value; },
    set className(v) { this.classList.value = v; },
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { Object.defineProperty(n, "parentNode", { value: el, configurable: true, writable: true, enumerable: false }); el.children.push(n); } },
    appendChild(n) { el.append(n); return n; },
    remove() {}, focus() {}, blur() {},
    _qs: Object.create(null),
    querySelector(sel) {
      if (!sel || sel === "dialog[open]") return null;
      if (!el._qs[sel]) el._qs[sel] = makeEl("", sel.includes("input") ? "INPUT" : sel.includes("button") ? "BUTTON" : "DIV");
      return el._qs[sel];
    },
    querySelectorAll: () => [], closest: () => null, matches: () => false, contains: (x) => x === el, setSelectionRange() {},
    getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 320, width: 320, height: 40 }),
  };
  Object.defineProperty(el, "parentNode", { value: null, configurable: true, writable: true, enumerable: false });
  return el;
}

const els = new Map();
const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel.replace(/^#/, ""))); return els.get(sel); };
const delScroller = makeEl("super-scroller", "DIV");
delScroller.clientHeight = 700; delScroller.scrollHeight = 700; delScroller.scrollTop = 0;
Object.defineProperty(getEl("#super-thread"), "parentElement", { value: delScroller, configurable: true, writable: true, enumerable: false });
Object.defineProperty(getEl("#super-thread"), "parentNode", { value: delScroller, configurable: true, writable: true, enumerable: false });
const storage = new Map();
let fetchCalls = [];
let srvEnabled = true;
let srvLabel = "";

const sandbox = {
  console, Math, Date, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, TypeError, Uint8Array, Intl, URL, URLSearchParams,
  TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} },
  CSS: { escape: (s) => String(s || ""), supports: () => true },
  setTimeout: (fn, ms = 0) => (ms <= 500 ? setTimeout(fn, 1) : 1), clearTimeout, setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
  queueMicrotask: (fn) => Promise.resolve().then(fn),
  performance: { now: () => 0 },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel" },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", protocol: "http:", host: "127.0.0.1:7788" },
  history: { replaceState() {}, pushState() {} },
  innerWidth: 1440, innerHeight: 900,
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  Event: class { constructor(type) { this.type = type; } },
  CustomEvent: class { constructor(type, init = {}) { this.type = type; this.detail = init.detail; } },
  EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  document: {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    activeElement: null, hidden: false, title: "Calico",
    querySelector: (sel) => getEl(sel), querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createDocumentFragment: () => makeEl("", "#FRAGMENT"),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fonts: { ready: Promise.resolve() },
  },
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url: String(url), method: init.method || "GET", body });
    if (String(url) === "/api/super/settings") {
      if (typeof body?.delegate_decision_enabled === "boolean") srvEnabled = body.delegate_decision_enabled;
      if (typeof body?.delegate_decision_label === "string") srvLabel = body.delegate_decision_label;
      const settings = { delegate_decision_enabled: srvEnabled, delegate_decision_label: srvLabel };
      return {
        ok: true, status: 200, headers: { get: () => "application/json" },
        text: async () => JSON.stringify({
          settings,
          ui_prefs: { ...settings, updated_at: 1000 },
        }),
      };
    }
    if (String(url).includes("/api/state")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true,"agents":[],"shells":[],"machines":[]}' };
    }
    if (String(url).includes("/api/super/say")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ entry: body?.re || "e1", trigger: "t1", picked: !!body?.pick }) };
    }
    return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true}' };
  },
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;

const hook = [
  ";window.__delPrefT = {",
  "  delegateDecisionLabel,",
  "  delegateDecisionEnabled,",
  "  delegateDecisionCustomLabel,",
  "  isDelegateDecisionOption,",
  "  shouldShowDelegateDecisionBtn,",
  "  replyOptsMarkup,",
  "  replyOptsSig,",
  "  handleQuickOptionClick,",
  "  saveDelegateDecisionLabel,",
  "  saveDelegateDecisionEnabled,",
  "  applyDelegateDecisionPref,",
  "  normSup,",
  "  setSup(s) { sup = { ...sup, ...s, hasPending: true }; },",
  "};",
].join("\n");

const idx = webAppSrc.lastIndexOf("})();");
const ctx = vm.createContext(sandbox);
vm.runInContext(webI18nSrc, ctx);
vm.runInContext(webAppSrc.slice(0, idx) + hook + webAppSrc.slice(idx), ctx, { filename: "web/app.js" });
vm.runInContext(webPanelsSrc, ctx, { filename: "web/app-panels.js" });
const T = sandbox.__delPrefT;
sandbox.CalicoI18n.setLang("zh");

(async () => {
  const nowIso = new Date().toISOString();
  const card = { id: "e1", role: "calico", text: "选哪个方案？", at: nowIso, options: ["方案 A", "方案 B"] };

  // 1) Default zh/en copy
  assert.equal(T.delegateDecisionEnabled(), true);
  assert.equal(T.delegateDecisionLabel(), "就决定交给你了");
  sandbox.CalicoI18n.setLang("en");
  assert.equal(T.delegateDecisionLabel(), "Your call");
  sandbox.CalicoI18n.setLang("zh");

  // 2) Save custom label -> persists to server + localStorage, updates markup & sig immediately
  const sigBefore = T.replyOptsSig(card, 0, [card], new Set(["e1"]));
  fetchCalls = [];
  const okSave = await T.saveDelegateDecisionLabel("  从第一性原理出发  ", { explicit: true });
  assert.equal(okSave, true);
  assert.deepEqual(fetchCalls.filter((c) => c.method === "PATCH"), [
    { url: "/api/super/settings", method: "PATCH", body: { delegate_decision_label: "从第一性原理出发" } },
  ]);
  assert.equal(T.delegateDecisionLabel(), "从第一性原理出发");
  assert.equal(storage.get("calico.delegateDecisionLabel"), JSON.stringify("从第一性原理出发"));
  const sigAfter = T.replyOptsSig(card, 0, [card], new Set(["e1"]));
  assert.notEqual(sigAfter, sigBefore, "replyOptsSig must change when custom label changes");
  const htmlCustom = T.replyOptsMarkup(card, 0, [card], new Set(["e1"]));
  assert.ok(htmlCustom.includes('data-opt="从第一性原理出发" data-delegate-opt="1"'), "custom delegate button rendered");
  assert.equal((htmlCustom.match(/reply-opt-delegate/g) || []).length, 1, "strictly 1 delegate button max");

  // 3) Dynamic dedup prevents collision when Calico offers the same custom label
  const dupCard = { id: "e2", role: "calico", text: "怎么决策？", at: nowIso, options: ["从第一性原理出发", "保守方案"] };
  assert.equal(T.isDelegateDecisionOption("从第一性原理出发"), true);
  assert.equal(T.isDelegateDecisionOption("**从第一性原理出发！**"), true);
  assert.equal(T.shouldShowDelegateDecisionBtn(dupCard, dupCard.options, [dupCard]), false, "dedup hides delegate button when colliding with custom label");
  assert.equal(T.shouldShowDelegateDecisionBtn(card, card.options, [card]), true, "non-colliding card still shows custom delegate button");

  // 4) Clicking custom delegate button sends the exact custom label through original pick path
  T.setSup({ entries: [card], pending: [{ id: "e1", at: nowIso, summary: "选哪个方案？", options: card.options, kind: "opt" }], pinned: [], workers: [], router: { alive: true, status: "idle" } });
  const grp = makeEl("grp-e1"); grp.dataset.entry = "e1";
  const btn = makeEl("btn-e1", "BUTTON");
  btn.dataset.opt = T.delegateDecisionLabel();
  btn.dataset.delegateOpt = "1";
  btn.closest = (s) => (s === ".reply-opt[data-opt]" ? btn : s === ".reply-opts[data-entry]" ? grp : null);
  fetchCalls = [];
  await T.handleQuickOptionClick({ target: btn, preventDefault() {} });
  const sayCall = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.ok(sayCall && sayCall.body.pick === true && sayCall.body.text === "从第一性原理出发", "click sends custom delegate label with pick=true");

  // 5) Over-length (>24 runes) rejected locally without PATCH/POST
  fetchCalls = [];
  const okLong = await T.saveDelegateDecisionLabel("甲".repeat(25), { explicit: true });
  assert.equal(okLong, false);
  assert.equal(
    fetchCalls.filter((c) => c.url.includes("/api/ui-prefs") || c.url.includes("/api/super/settings")).length,
    0,
    "over-length label must not PATCH/POST",
  );
  assert.ok(getEl("#prefs-delegate-err").textContent.includes("24"), "inline error displayed");

  // 6) Blank label falls back to locale default
  await T.saveDelegateDecisionLabel("   ", { explicit: true });
  assert.equal(T.delegateDecisionCustomLabel(), "");
  assert.equal(T.delegateDecisionLabel(), "就决定交给你了");
  sandbox.CalicoI18n.setLang("en");
  assert.equal(T.delegateDecisionLabel(), "Your call");
  sandbox.CalicoI18n.setLang("zh");

  // 7) Disabling switch hides delegate button completely
  await T.saveDelegateDecisionEnabled(false);
  assert.equal(T.delegateDecisionEnabled(), false);
  assert.equal(T.shouldShowDelegateDecisionBtn(card, card.options, [card]), false);
  assert.equal(T.replyOptsMarkup(card, 0, [card], new Set(["e1"])).includes("reply-opt-delegate"), false);

  // 8) Cross-device SSE /api/super sync updates state immediately
  T.normSup({ delegate_decision: { enabled: true, label: "按最优解推进" }, entries: [], pending: [], pinned: [], workers: [], router: { alive: true, status: "idle" } });
  assert.equal(T.delegateDecisionEnabled(), true);
  assert.equal(T.delegateDecisionLabel(), "按最优解推进");

  console.log("ALL DELEGATE PREF JS TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("delegate pref JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL DELEGATE PREF JS TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
