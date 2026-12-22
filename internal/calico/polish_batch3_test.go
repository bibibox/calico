package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatch3TopicMixedOriginGuardAndImmediateMessagesRefresh(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sp := &Super{
		s:    &Server{home: dir},
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}

	// 1) Seed a human message + its trigger AND a timer trigger on mainThread.
	sp.mu.Lock()
	humanEntry := sp.addEntryLocked("user", mainThread, "排查一下登录页白屏问题", "", "")
	tHuman := sp.ingestLocked("chat", mainThread, "human", humanEntry.Text, "", "", humanEntry.ID)
	tTimer := sp.ingestLocked("timer", mainThread, "tm1", "每小时巡检", "", "", "tm1")

	// Single human trigger batch -> unambiguous origin.
	sp.routerTurnTriggers = []string{tHuman.ID}
	got, amb := sp.captureActiveOriginLocked(mainThread)
	if got != humanEntry.ID || amb {
		sp.mu.Unlock()
		t.Fatalf("single human trigger: got=(%q,%v), want (%q,false)", got, amb, humanEntry.ID)
	}

	// Mixed human + timer trigger batch -> MUST refuse auto-binding origin.
	sp.routerTurnTriggers = []string{tHuman.ID, tTimer.ID}
	got, amb = sp.captureActiveOriginLocked(mainThread)
	if got != "" || !amb {
		sp.mu.Unlock()
		t.Fatalf("mixed human+timer batch: got=(%q,%v), want (\"\",true)", got, amb)
	}

	// Queued fallback with mixed human + system trigger -> MUST also refuse auto-binding.
	sp.routerTurnTriggers = nil
	tHuman.Status = "queued"
	tTimer.Status = "queued"
	got, amb = sp.captureActiveOriginLocked(mainThread)
	sp.mu.Unlock()
	if got != "" || !amb {
		t.Fatalf("mixed queued fallback: got=(%q,%v), want (\"\",true)", got, amb)
	}

	// 2) ReplyWithTopic with non-empty --topic immediately refreshes memory/messages.md.
	e, _ := sp.ReplyWithTopic(mainThread, "已定位到缓存键漏拼游标。", humanEntry.ID, nil, false, nil, SourceMeta{}, false, "登录白屏排查")
	if e == nil || e.Topic != "登录白屏排查" {
		t.Fatalf("ReplyWithTopic entry = %+v", e)
	}
	msgBytes, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil {
		t.Fatalf("expected messages.md refreshed immediately on --topic reply: %v", err)
	}
	if !strings.Contains(string(msgBytes), "[topic: 登录白屏排查]") {
		t.Fatalf("messages.md missing [topic: 登录白屏排查]:\n%s", string(msgBytes))
	}

	// 3) ROUTER.md carries concise topic verbatim/new-title/routine guidance within byte budget.
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	rb, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	rdoc := string(rb)
	for _, want := range []string{
		"`messages.md`",
		"`[topic: X]`",
		"no date prefix",
	} {
		if !strings.Contains(rdoc, want) {
			t.Fatalf("ROUTER.md missing %q", want)
		}
	}
	checkRouterDocBudget(t, rb)
}

func TestBatch3TodoToolCategoryAndStepsSummary(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"TodoWrite", "todo_write", "update_steps", "update_plan"} {
		if got := toolCategory(name, nil); got != "" {
			t.Fatalf("toolCategory(%q) = %q, want empty (plan/todo must not be misclassified as edit)", name, got)
		}
	}
	sum, detail := formatStepsSummary(map[string]any{
		"todos": []any{
			map[string]any{"content": "Inspect code", "status": "completed"},
			map[string]any{"content": "Patch bug", "status": "in_progress"},
			map[string]any{"content": "Run tests", "status": "pending"},
		},
	})
	if !strings.Contains(sum, "1/3") || !strings.Contains(detail, "[x] Inspect code") || !strings.Contains(detail, "[>] Patch bug") || !strings.Contains(detail, "[ ] Run tests") {
		t.Fatalf("formatStepsSummary(todos) unexpected: sum=%q detail=%q", sum, detail)
	}
}

func TestBatch3BypassBlockedSilenceWindowAndEscalation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := newHerdr("", "hub", dir)
	srv := &Server{herdr: h, home: dir}
	sp := &Super{
		s:    srv,
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			bypassBlockedGraceOverride: 120 * time.Millisecond,
		},
	}
	srv.sup = sp

	// Seed a managed worker in bypass mode (AskPermissions == false).
	now := time.Now()
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.st.Workers["wk-bypass"] = &Worker{
		Name:      "wk-bypass",
		PaneID:    "w2:p1",
		Thread:    mainThread,
		Status:    "blocked",
		CreatedAt: now.Add(-time.Minute),
	}
	// Mark blocked at `now` -> inside grace window.
	surfaced := sp.markWorkerBlockedLocked("wk-bypass", now, false)
	sp.mu.Unlock()
	if surfaced {
		t.Fatalf("bypass mode must not surface blocked dialog immediately on t=0")
	}

	pane := liveAgent{Pane: "w2:p1", Name: "wk-bypass", Status: workerStatusBlocked}
	withinGrace := now.Add(50 * time.Millisecond)
	if view, ok := sp.workerPaneDisplay(pane, now, withinGrace); !ok || !view.askSilenced {
		t.Fatalf("expected wk-bypass silenced within grace window, got %+v", view)
	}
	for _, name := range []string{routerName, "standalone-agent"} {
		other := liveAgent{Pane: pane.Pane, Name: name, Status: workerStatusBlocked}
		if view, ok := sp.workerPaneDisplay(other, now, withinGrace); ok || view.askSilenced {
			t.Fatalf("expected %s excluded, got %+v", name, view)
		}
	}

	// After grace, the display shows the ask and the timeline surfaces it once.
	afterGrace := now.Add(150 * time.Millisecond)
	if view, ok := sp.workerPaneDisplay(pane, now, afterGrace); !ok || view.askSilenced {
		t.Fatalf("expected wk-bypass to unsilence after grace window, got %+v", view)
	}
	sp.mu.Lock()
	surfacedAfter := sp.markWorkerBlockedLocked("wk-bypass", afterGrace, false)
	surfacedTwice := sp.markWorkerBlockedLocked("wk-bypass", afterGrace.Add(time.Second), false)
	sp.mu.Unlock()
	if !surfacedAfter || surfacedTwice {
		t.Fatalf("expected surface once after grace: first=%v second=%v", surfacedAfter, surfacedTwice)
	}

	// Non-bypass mode (AskPermissions == true): NEVER silenced, surfaces immediately.
	sp.mu.Lock()
	sp.clearWorkerBlockedLocked("wk-bypass")
	sp.st.Settings.AskPermissions = true
	surfacedAsk := sp.markWorkerBlockedLocked("wk-bypass", now, true)
	sp.mu.Unlock()
	if !surfacedAsk {
		t.Fatalf("AskPermissions=true must surface blocked dialog immediately")
	}
	if view, ok := sp.workerPaneDisplay(pane, now, now); !ok || view.askSilenced {
		t.Fatalf("AskPermissions=true must show the ask, got %+v", view)
	}

	// Answering clears blocked tracking cleanly.
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.noteAnsweredLocked(sp.st.Workers["wk-bypass"])
	_, hasAt := sp.workerBlockedAt["wk-bypass"]
	_, hasSurf := sp.workerBlockedSurfaced["wk-bypass"]
	sp.mu.Unlock()
	if hasAt || hasSurf {
		t.Fatalf("noteAnsweredLocked must clear workerBlockedAt/workerBlockedSurfaced")
	}
}

func TestBatch3HubOfflineMachineClearErrorAndCode(t *testing.T) {
	t.Parallel()
	srv := &Server{herdr: newHerdr("", "hub", t.TempDir())}
	req := httptest.NewRequest(http.MethodPost, "/api/uploads?machine=mac-office", bytes.NewReader([]byte("x")))
	rec := httptest.NewRecorder()
	srv.forward(rec, req, "mac-office", "/api/uploads", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["code"] != "machine_offline" || body["machine"] != "mac-office" {
		t.Fatalf("expected code=machine_offline machine=mac-office, got %+v", body)
	}
	errMsg, _ := body["error"].(string)
	if !strings.Contains(errMsg, "所选执行机器 mac-office 未连上 Hub") || !strings.Contains(errMsg, "calico node") {
		t.Fatalf("offline error message not clear enough: %q", errMsg)
	}
	_ = context.Background()
}

func TestWebBatch3AllSevenPolishContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── Static CSS / HTML Contracts ───
// Item 1: frameless dispatch bar, floating absolute todo overlay (zero close btn), collapsed live single row
assert.ok(cssSrc.includes(".wd-dp-bar") && cssSrc.includes(".wd-todo-sheet") && cssSrc.includes("bottom: 100%"), "CSS defines frameless dispatch bar and position:absolute bottom:100% todo overlay");
assert.ok(cssSrc.includes(".tl-ticker-shell") && cssSrc.includes("display: none"), "CSS collapses live capsule to single row by default");
assert.ok(!htmlSrc.includes("wd-todo-close"), "floating todo overlay has no redundant close button in header");
// Item 2: frameless day-sep
assert.ok(cssSrc.includes(".day-sep::before") && cssSrc.includes(".day-sep > span"), "CSS defines frameless hairline .day-sep");
// Item 3: Agent/Terminal launch tabs (the Agent tab hands over to the new-session picker, which lists
// only the agents a computer can start); the old agent form is gone.
assert.ok(htmlSrc.includes('id="launch-mode-seg"') && htmlSrc.includes('id="launch-tab-agent"') && htmlSrc.includes('id="launch-tab-shell"'), "HTML includes Agent/Terminal 2-segment toggle");
assert.ok(!htmlSrc.includes('id="kinds"') && !htmlSrc.includes('id="l-prompt"') && !htmlSrc.includes('id="l-model"'), "the old agent form (cards, model, first task) is gone from #launch");
// Item 4: default 话题 tab first & selected in HTML (2 slash tabs: 话题 / 书签)
assert.ok(htmlSrc.indexOf('id="np-tab-threads"') < htmlSrc.indexOf('id="np-tab-pins"'), "话题 tab appears first in #np-tabs");
assert.ok(htmlSrc.includes('id="np-tab-threads" role="tab" aria-selected="true"'), "话题 tab is aria-selected=true by default");

// ─── Minimal DOM + Template Mock for Runtime Behavior Verification ───
const els = new Map();
const storage = new Map();
const fetchCalls = [];
let nowMs = 10000;
let reflowLog = [];
let trackReflow = false;
let rafQueue = [];
let idleQueue = [];

function makeClassList(el) {
  const set = new Set();
  return {
    add(...cs) { cs.forEach((c) => { if (c) set.add(c); }); },
    remove(...cs) { cs.forEach((c) => set.delete(c)); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return [...set].join(" "); },
  };
}
function makeStyle() {
  const props = new Map();
  return new Proxy({
    setProperty(k, v) { props.set(k, String(v)); },
    getPropertyValue(k) { return props.get(k) || ""; },
    removeProperty(k) { props.delete(k); },
  }, {
    get(t, k) { return k in t ? t[k] : (props.get(k) || ""); },
    set(t, k, v) { props.set(k, String(v)); return true; },
  });
}
function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: tag.toUpperCase(), _innerHTML: "", textContent: "", value: "",
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", dataset: {}, style: makeStyle(),
    children: [], childNodes: [], files: [], options: [], selectedOptions: [],
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, clientWidth: 1000,
    _offsetWidth: 300, _offsetHeight: 60,
    get offsetWidth() { if (trackReflow) reflowLog.push(id + ".offsetWidth"); return el._offsetWidth; },
    set offsetWidth(v) { el._offsetWidth = v; },
    get offsetHeight() { if (trackReflow) reflowLog.push(id + ".offsetHeight"); return el._offsetHeight; },
    set offsetHeight(v) { el._offsetHeight = v; },
    get innerHTML() { return el._innerHTML; },
    set innerHTML(v) { el._innerHTML = String(v || ""); },
    get firstElementChild() { return el.children[0] || null; },
    get firstChild() { return el.childNodes[0] || el.children[0] || null; },
    parentNode: null,
    appendChild(c) { c.parentNode = el; el.children.push(c); el.childNodes.push(c); return c; },
    append(...cs) { cs.forEach((c) => { if (c && typeof c === "object") el.appendChild(c); }); },
    prepend(...cs) { cs.forEach((c) => { if (c && typeof c === "object") { c.parentNode = el; el.children.unshift(c); el.childNodes.unshift(c); } }); },
    removeChild(c) {
      const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1);
      const j = el.childNodes.indexOf(c); if (j >= 0) el.childNodes.splice(j, 1);
      c.parentNode = null; return c;
    },
    insertBefore(c, ref) {
      c.parentNode = el;
      const idx = ref ? el.children.indexOf(ref) : -1;
      if (idx >= 0) el.children.splice(idx, 0, c); else el.children.push(c);
      return c;
    },
    remove() { if (el.parentNode) el.parentNode.removeChild(el); },
    cloneNode() { return el; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k.startsWith("data-")) el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    hasAttribute(k) { return attrs.has(k); },
    removeAttribute(k) { attrs.delete(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const a = listeners.get(t); if (a) { const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    closest() { return null; },
    querySelector(sel) {
      if (sel === ".side-full") return getEl(".side-full");
      if (sel === ".side-rail") return getEl(".side-rail");
      if (el._sub && Object.prototype.hasOwnProperty.call(el._sub, sel)) return el._sub[sel];
      if (!el._qs) el._qs = {};
      if (!el._qs[sel]) el._qs[sel] = makeEl(id + ":" + sel);
      return el._qs[sel];
    },
    querySelectorAll(sel) { return el._qsa?.[sel] || []; },
    getBoundingClientRect: () => ({ left: 0, top: 0, right: el._offsetWidth, bottom: el._offsetHeight, width: el._offsetWidth, height: el._offsetHeight }),
    focus() {}, blur() {}, click() {}, showModal() { el.open = true; }, close() { el.open = false; },
    contains(n) { return n === el || el.children.includes(n); },
  };
  el.classList = makeClassList(el);
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
function getEl(sel) {
  if (!els.has(sel)) els.set(sel, makeEl(sel));
  return els.get(sel);
}

const ctx = {
  console,
  setTimeout: (fn, ms) => { const id = setTimeout(fn, ms); if (id && typeof id.unref === "function") id.unref(); return id; },
  clearTimeout, setInterval: () => 0, clearInterval: () => {},
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { rafQueue.push(fn); return rafQueue.length; },
  cancelAnimationFrame: () => {},
  requestIdleCallback: (fn) => { idleQueue.push(fn); return idleQueue.length; },
  innerWidth: 1440, innerHeight: 900,
  location: { hash: "#/calico", pathname: "/", search: "", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
  history: { replaceState() {}, pushState() {} },
  navigator: { clipboard: { writeText: async () => {} }, userAgent: "Chrome" },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({ matches: q.includes("min-width: 1px") || q.includes("min-width: 1001px") || q.includes("no-preference"), addEventListener() {} }),
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams,
  File: class { constructor(parts, name, opts = {}) { this.name = name; this.type = opts.type || ""; this.size = 4; } },
  FormData: class { constructor() { this.entries = []; } append(k, v) { this.entries.push([k, v]); } },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: async (url, init) => {
    const u = String(url);
    fetchCalls.push({ url: u, method: init?.method || "GET" });
    if (u.includes("/api/uploads") && u.includes("machine=mac-off")) {
      return { ok: false, status: 503, text: async () => JSON.stringify({ error: "所选执行机器 mac-off 未连上 Hub（可切换机器或检查该机 calico node）", code: "machine_offline", machine: "mac-off" }) };
    }
    if (u.includes("/api/uploads")) {
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, files: [{ path: "/tmp/hub-upload.png", name: "shot.png" }] }) };
    }
    return { ok: true, status: 200, json: async () => ({}), text: async () => "{}" };
  },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    activeElement: null, hidden: false, visibilityState: "visible",
    querySelector: (sel) => {
      if (sel === "#v-calico .calico-top") return getEl("#calico-top");
      if (sel === "#v-calico .viewer.chatbg") return getEl("#calico-scroller");
      return getEl(sel);
    },
    querySelectorAll: (sel) => {
      if (sel === ".view") return [getEl("#v-calico")];
      return [];
    },
    createElement: (tag) => makeEl("", tag),
    createDocumentFragment: () => makeEl("frag", "FRAG"),
    addEventListener() {}, removeEventListener() {},
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__b3 = {",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setView: (v) => { view = v; },",
  "    setWorkerCwd: (c) => { wdCurrentCwd = c; },",
  "    renderWorkerUserBubble, parseUserParts, tlShortenPath, extractWorkerTodos, syncWorkerTodoUI, setWdTodoOpen,",
  "    localDayKey, daySepLabel, renderSuper,",
  "    openLauncher, setLaunchMode, builtinAgentOn,",
  "    setSideCollapsed, computeCalicoShiftPx, getSideGlideGen: () => _sideGlideGen,",
  "    patchAskCardInPlace, isAgentAskVisible,",
  "    bindFiles, isMachineOnline, isOfflineMachineUploadResp, friendlyUploadError,",
  "  };",
  "})();",
].join("\n");
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__b3;

// ─── Item 1: Frameless dispatch unification, short paths, floating Todo overlay ───
const wdTh = getEl("#wd-thread");
wdTh.id = "wd-thread";
const spawnHtml = T.renderWorkerUserBubble(T.parseUserParts("执行任务 A"), wdTh, 0, true, "执行任务 A");
const followupHtml = T.renderWorkerUserBubble(T.parseUserParts("Follow-up (ref #t99):\n追发指令 B"), wdTh, 1, false, "");
const humanHtml = T.renderWorkerUserBubble(T.parseUserParts("人工插话 C"), wdTh, 2, false, "");
assert.ok(spawnHtml.includes("is-task-fold") && spawnHtml.includes("wd-dp-bar") && spawnHtml.includes("任务背景"), "spawn renders frameless 任务背景");
assert.ok(followupHtml.includes("is-task-fold") && followupHtml.includes("wd-dp-bar") && followupHtml.includes("追发指令"), "mid-session dispatch renders frameless 追发指令");
assert.ok(!humanHtml.includes("is-task-fold") && humanHtml.includes("人工插话 C"), "human interjection keeps right-aligned bubble");

assert.equal(T.tlShortenPath("/work/repo/internal/calico/hub.go", "/work/repo", "/home/u"), "internal/calico/hub.go", "strips worker cwd prefix");
assert.equal(T.tlShortenPath("/var/data/deep/nested/file.txt", "/work/repo", "/home/u"), "nested/file.txt", "trims unrelated absolute path to last two segments");

const todoMsgs = [
  { kind: "tool", name: "TodoWrite", input: "1/3 · 改前端", detail: "[x] 读代码\n[>] 改前端\n[ ] 跑单测" },
];
const todos = T.extractWorkerTodos(todoMsgs);
assert.ok(todos && todos.items.length === 3, "extracts 3 steps from TodoWrite");
assert.equal(todos.done, 1);
assert.equal(todos.displayStep, 2);
T.syncWorkerTodoUI(todos);
assert.equal(getEl("#wd-todo-trigger").hidden, false, "todo trigger shown in dock");
assert.equal(getEl("#wd-todo-count").textContent, "2/3 步", "localized step ratio");
T.setWdTodoOpen(true);
assert.equal(getEl("#wd-dock-wrap").classList.contains("is-todo-open"), true, "floating todo sheet opens");
assert.equal(getEl("#wd-todo-sheet").getAttribute("aria-hidden"), "false");
T.setWdTodoOpen(false);
assert.equal(getEl("#wd-dock-wrap").classList.contains("is-todo-open"), false, "floating todo sheet closes");
assert.equal(getEl("#wd-todo-sheet").getAttribute("aria-hidden"), "true");

// ─── Item 2: Cross-local-calendar-day hairline divider ───
const today = new Date();
const yday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1, 15, 30, 0);
const todayMsg = new Date(today.getFullYear(), today.getMonth(), today.getDate(), 9, 15, 0);
const todayMsg2 = new Date(today.getFullYear(), today.getMonth(), today.getDate(), 9, 20, 0);
assert.equal(T.daySepLabel(todayMsg.getTime()), "今天");
assert.equal(T.daySepLabel(yday.getTime()), "昨天");
getEl("#super-thread").parentElement = getEl("#calico-scroller");
T.setView("calico");
T.setState({ ok: true, machines: [{ id: "", name: "hub", local: true, online: true, agents: ["claude", "codex"] }], agents: [], shells: [] });
T.setSup({
  router: { alive: true, status: "idle" },
  workers: [],
  entries: [
    { id: "e1", role: "user", text: "昨天的消息", at: yday.toISOString() },
    { id: "e2", role: "user", text: "今天第一条", at: todayMsg.toISOString() },
    { id: "e3", role: "user", text: "今天第二条", at: todayMsg2.toISOString() },
  ],
});
T.renderSuper({ force: true });
const superHtml = getEl("#super-thread").innerHTML;
assert.equal((superHtml.match(/class="day-sep"/g) || []).length, 1, "emits exactly 1 cross-day divider between yesterday and today");
assert.ok(superHtml.includes('>今天</span>'), "cross-day divider renders centered 今天");

// ─── Item 3: Terminal sheet; its Agent tab opens the new-session picker with only installed agents ───
T.setState({
  ok: true,
  machines: [{ id: "", name: "hub", local: true, online: true, agents: ["claude", "codex"] }],
  agents: [],
  shells: [],
});
T.openLauncher({ mode: "shell" });
assert.equal(getEl("#launch").open, true, "the terminal sheet opens");
assert.equal(getEl("#launch-go").textContent, "打开", "terminal CTA reads 打开");
assert.equal(getEl("#launch-tab-shell").getAttribute("aria-selected"), "true");
assert.equal(getEl("#launch-tab-agent").getAttribute("aria-selected"), "false");
assert.equal(getEl("#l-machine-field").hidden, true, "one computer: no computer choice");
assert.equal(getEl("#l-cwd").value, "~", "the folder starts at home");
T.setLaunchMode("agent");
assert.equal(getEl("#launch").open, false, "the Agent tab closes the terminal sheet");
const picker = getEl("#proj-launch").innerHTML;
assert.equal(getEl("#proj-launch").open, true, "and opens the new-session picker");
assert.ok(picker.includes('data-pl-kind="claude"') && picker.includes('data-pl-kind="codex"'), "installed agents are offered");
assert.ok(!picker.includes('data-pl-kind="cursor"'), "uninstalled cursor is not offered");
assert.ok(T.builtinAgentOn("codex", "") && !T.builtinAgentOn("cursor", ""), "builtinAgentOn follows the computer's agents");
getEl("#proj-launch").close();
T.openLauncher({ mode: "agent" });
assert.ok(getEl("#proj-launch").open && !getEl("#launch").open, "an agent launch from anywhere goes to the picker too");
getEl("#proj-launch").close();

// ─── Item 5: P0-A staging before steady-state (zero post-write layout read & zero .side.offsetWidth) & P0-B generation-guarded tail ───
getEl("#v-calico").classList.add("has-notes");
getEl("#app").classList.remove("side-collapsed", "is-side-closing", "is-side-opening");
getEl(".side")._offsetWidth = 300;
const appToggleLog = [];
let postWriteReads = [];
let seenWrite = false;
const origSideSetProp = getEl(".side").style.setProperty;
getEl(".side").style.setProperty = function(k, v) { if (k === "--side-anim-w") seenWrite = true; return origSideSetProp.call(this, k, v); };
const origToggle = getEl("#app").classList.toggle;
getEl("#app").classList.toggle = function(cls, f) {
  if (cls === "side-collapsed") {
    seenWrite = true;
    appToggleLog.push({
      want: f,
      sideClosingBefore: getEl(".side").classList.contains("is-side-closing"),
      appClosingBefore: getEl("#app").classList.contains("is-side-closing"),
      appOpeningBefore: getEl("#app").classList.contains("is-side-opening"),
    });
  }
  return origToggle.call(this, cls, f);
};
rafQueue = [];
idleQueue = [];
reflowLog = [];
postWriteReads = [];
seenWrite = false;
trackReflow = true;
const origPush = reflowLog.push.bind(reflowLog);
reflowLog.push = (...args) => { if (seenWrite) postWriteReads.push(...args); return origPush(...args); };
T.setSideCollapsed(true);
trackReflow = false;
assert.equal(appToggleLog[0].sideClosingBefore, true, "P0-A: .side.is-side-closing added BEFORE side-collapsed");
assert.equal(appToggleLog[0].appClosingBefore, true, "P0-A: #app.is-side-closing added BEFORE side-collapsed");
assert.equal(reflowLog.filter((r) => r.startsWith(".side.")).length, 0, "P0-A: never triggers .side.offsetWidth");
assert.equal(postWriteReads.length, 0, "P0-A: ZERO forced layout reads after staging/class writes on collapse: " + postWriteReads.join(","));

// Finish glide -> schedules deferred tail; rapid toggle bumps generation
for (let k = 0; k < 6 && rafQueue.length; k++) {
  nowMs += 300;
  const q = rafQueue.splice(0);
  for (const fn of q) fn(nowMs);
}
const gen1 = T.getSideGlideGen();
reflowLog.length = 0;
postWriteReads.length = 0;
seenWrite = false;
trackReflow = true;
T.setSideCollapsed(false);
trackReflow = false;
assert.equal(appToggleLog[1].appOpeningBefore, true, "P0-A: #app.is-side-opening added BEFORE removing side-collapsed");
assert.equal(reflowLog.filter((r) => r.startsWith(".side.")).length, 0, "P0-A: never triggers .side.offsetWidth on expand");
assert.equal(postWriteReads.length, 0, "P0-A: ZERO forced layout reads after staging/class writes on expand: " + postWriteReads.join(","));
assert.ok(T.getSideGlideGen() > gen1, "P0-B: rapid toggle increments _sideGlideGen to cancel stale deferred cleanup");

// ─── Item 6: Ask card in-place text patch & ask_silenced filter ───
assert.equal(T.isAgentAskVisible({ status: "blocked", ask_silenced: true }), false, "silenced blocked worker hidden from main chat");
assert.equal(T.isAgentAskVisible({ status: "blocked", ask_silenced: false }), true, "unsilenced blocked worker visible");
const curAsk = makeEl("ask-node");
const curQ = makeEl("q"); curQ.textContent = "Run bash? (29s)";
const curQBox = makeEl("ask-q"); curQBox._sub = { ".q": curQ };
curAsk._sub = { ".ask-q": curQBox };
const nextAsk = makeEl("ask-next");
const nextQ = makeEl("nq"); nextQ.textContent = "Run bash? (28s)";
const nextQBox = makeEl("nask-q"); nextQBox._sub = { ".q": nextQ };
nextAsk._sub = { ".ask-q": nextQBox };
assert.equal(T.patchAskCardInPlace(curAsk, nextAsk), true);
assert.equal(curQ.textContent, "Run bash? (28s)", "countdown patched in place on the exact same node");

// ─── Item 7: Main chat offline remote machine upload auto-fallback to Hub ───
assert.equal(T.isMachineOnline(""), true);
T.setState({
  ok: true,
  machines: [
    { id: "", name: "hub", local: true, online: true },
    { id: "mac-off", name: "mac-off", local: false, online: false },
  ],
  agents: [],
  shells: [],
});
assert.equal(T.isMachineOnline("mac-off"), false, "detects offline remote machine from state.machines");
assert.equal(T.isMachineOnline("ghost-box"), false, "detects missing remote machine as offline");
assert.equal(T.isOfflineMachineUploadResp({ status: 503, data: { code: "machine_offline", machine: "mac-off" } }), true, "recognizes 503 machine_offline code");
assert.equal(T.isOfflineMachineUploadResp({ status: 503, data: { error: "所选执行机器 mac-off 未连上 Hub" } }), true, "recognizes 503 offline wording");
assert.ok(T.friendlyUploadError(null, 503, "这台电脑现在不在线（mac-off）", false, { code: "machine_offline", machine: "mac-off" }).msg.includes("未连上 Hub"), "friendlyUploadError uses clear remote machine copy");
assert.ok(appSrc.includes("fallbackToHubOnOffline: true"), "main composer & inline reply enable offline Hub fallback");
// Live bindFiles pre-check fallback (offline remote machine -> posts directly to Hub without machine=)
(async () => {
  const xhrOpens = [];
  ctx.XMLHttpRequest = class {
    constructor() { this.upload = {}; this.headers = {}; }
    open(m, u) { xhrOpens.push({ m, u }); }
    setRequestHeader(k, v) { this.headers[k] = v; }
    send() {
      this.status = 200;
      this.responseText = JSON.stringify({ path: "/tmp/hub-upload.png", name: "shot.png" });
      if (this.onload) this.onload();
    }
  };
  const testForm = makeEl("up-form", "FORM");
  T.bindFiles(testForm, () => "mac-off", { fallbackToHubOnOffline: true });
  const picker = testForm.querySelector('input[type="file"]');
  const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const f = new ctx.File([pngBytes], "shot.png", { type: "image/png" });
  f.size = pngBytes.length;
  f.arrayBuffer = async () => pngBytes.buffer;
  picker.files = [f];
  picker.dispatch("change");
  await new Promise((r) => setTimeout(r, 50));
  assert.ok(xhrOpens.length >= 1, "bindFiles uploaded file via XHR");
  assert.ok(!xhrOpens[0].u.includes("machine=mac-off"), "pre-check fell back directly to Hub (no machine=mac-off): " + xhrOpens[0].u);
  assert.equal(testForm._files[0].path, "/tmp/hub-upload.png", "uploaded file stored Hub path cleanly");
  process.exit(0);
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("Batch 3 JS contracts failed: %v\n%s", err, out)
	}
}
