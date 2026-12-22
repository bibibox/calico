package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSuperSayQuoteUserAndCalicoEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postSay := func(body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1) Initial user message + Calico reply.
	code, r1 := postSay(map[string]any{"text": "先看下分页测试失败原因", "client_msg_id": "m-root"})
	if code != 200 {
		t.Fatalf("say 1 status=%d body=%+v", code, r1)
	}
	eRoot := r1["entry"].(string)
	eCalico, _ := sp.Reply(mainThread, "定位到了，是同秒排序不稳定。", eRoot, nil)

	// 2) User replies to Calico's message.
	code, r2 := postSay(map[string]any{"text": "补上 id DESC 吧", "re": eCalico.ID, "client_msg_id": "m-u2"})
	if code != 200 {
		t.Fatalf("say 2 status=%d body=%+v", code, r2)
	}
	eUser2 := r2["entry"].(string)

	// 3) User immediately sends another follow-up in the thread drawer, chaining onto their own latest message eUser2.
	code, r3 := postSay(map[string]any{"text": "顺便加 200 轮回归测试", "re": eUser2, "client_msg_id": "m-u3"})
	if code != 200 {
		t.Fatalf("say 3 status=%d body=%+v", code, r3)
	}
	eUser3 := r3["entry"].(string)

	sp.mu.Lock()
	ent2 := sp.findEntryLocked(eUser2)
	ent3 := sp.findEntryLocked(eUser3)
	trig2 := sp.findTriggerLocked(r2["trigger"].(string))
	trig3 := sp.findTriggerLocked(r3["trigger"].(string))
	ev := sp.addEntryLocked("event", mainThread, "worker 回报：done", "wk", "done")
	sp.mu.Unlock()

	if ent2 == nil || ent2.Re == nil || ent2.Re.Entry != eCalico.ID || ent2.Re.Who != "Calico" {
		t.Fatalf("ent2.Re = %+v, want Calico quote of %s", ent2, eCalico.ID)
	}
	if trig2 == nil || !strings.Contains(trig2.Text, "[In reply to what you said earlier:") {
		t.Fatalf("trig2 text = %q", trig2.Text)
	}
	if ent3 == nil || ent3.Re == nil || ent3.Re.Entry != eUser2 || ent3.Re.Who != "你" {
		t.Fatalf("ent3.Re = %+v, want user quote of %s", ent3, eUser2)
	}
	if trig3 == nil || !strings.Contains(trig3.Text, "[In reply to what the human said earlier:") {
		t.Fatalf("trig3 text = %q", trig3.Text)
	}

	// 4) Quoting an event or unknown ID from /api/super/say leaves Re nil without erroring.
	code, r4 := postSay(map[string]any{"text": "普通消息", "re": ev.ID})
	if code != 200 {
		t.Fatalf("say 4 status=%d", code)
	}
	sp.mu.Lock()
	ent4 := sp.findEntryLocked(r4["entry"].(string))
	sp.mu.Unlock()
	if ent4 == nil || ent4.Re != nil {
		t.Fatalf("quoting event from say should yield nil Re, got %+v", ent4)
	}

	// 5) SQLite fallback for sayQuoteLocked when target user message was trimmed from memory.
	sp.mu.Lock()
	for i := 0; i < 620; i++ {
		sp.addEntryLocked("calico", mainThread, fmt.Sprintf("fill %d", i), "", "")
	}
	sp.mu.Unlock()
	sp.flush()

	sp.mu.Lock()
	qOld := sp.sayQuoteLocked(eRoot)
	sp.mu.Unlock()
	if qOld == nil || qOld.Entry != eRoot || qOld.Who != "你" || !strings.Contains(qOld.Text, "分页测试失败原因") {
		t.Fatalf("SQLite fallback sayQuoteLocked(%s) = %+v", eRoot, qOld)
	}

	// 6) Focus-drawer reply on a standalone Calico message with options:
	//    POST /api/super/say quotes the Calico entry, clears pending, and Calico's next reply chains onto it.
	eProactive, _ := sp.Reply(mainThread, "夜间基线已跑完，要直接合并吗？", "", []string{"直接合并", "再看看"})
	sp.mu.Lock()
	if pendBefore := sp.pendingLocked(eProactive.At); len(pendBefore) == 0 || pendBefore[len(pendBefore)-1].ID != eProactive.ID {
		sp.mu.Unlock()
		t.Fatalf("expected proactive Calico entry %s to be pending, got %+v", eProactive.ID, pendBefore)
	}
	sp.mu.Unlock()

	code, rFocus := postSay(map[string]any{"text": "先看下差异再合并", "re": eProactive.ID, "client_msg_id": "m-focus-1"})
	if code != 200 {
		t.Fatalf("focus say status=%d body=%+v", code, rFocus)
	}
	eFocusUser := rFocus["entry"].(string)
	tFocus := rFocus["trigger"].(string)
	eFocusCalico, _ := sp.Reply(mainThread, "好的，已列出改动摘要。", tFocus, nil)

	sp.mu.Lock()
	entFocusUser := sp.findEntryLocked(eFocusUser)
	entFocusCalico := sp.findEntryLocked(eFocusCalico.ID)
	pendAfter := sp.pendingLocked(eFocusCalico.At)
	sp.mu.Unlock()
	if entFocusUser == nil || entFocusUser.Re == nil || entFocusUser.Re.Entry != eProactive.ID || entFocusUser.Re.Who != "Calico" {
		t.Fatalf("entFocusUser.Re = %+v, want quote of %s", entFocusUser, eProactive.ID)
	}
	if entFocusCalico == nil || entFocusCalico.Re == nil || entFocusCalico.Re.Entry != eFocusUser {
		t.Fatalf("entFocusCalico.Re = %+v, want chained reply to %s", entFocusCalico, eFocusUser)
	}
	for _, p := range pendAfter {
		if p.ID == eProactive.ID {
			t.Fatalf("proactive entry %s should no longer be pending after focus-drawer reply", eProactive.ID)
		}
	}

	// 7) /api/super exposes Worker.Task for sidebar human-readable task summaries.
	sp.mu.Lock()
	sp.st.Workers["wk-summary"] = &Worker{
		Name:   "wk-summary",
		Kind:   "codex",
		Cwd:    dir,
		Task:   "任务目标：修复分页同秒排序抖动并补单测",
		Thread: mainThread,
		Status: "working",
	}
	sp.mu.Unlock()
	reqSup := httptest.NewRequest("GET", "/api/super", nil)
	reqSup.Header.Set("Authorization", "Bearer test-tok")
	recSup := httptest.NewRecorder()
	mux.ServeHTTP(recSup, reqSup)
	if recSup.Code != 200 {
		t.Fatalf("GET /api/super status=%d", recSup.Code)
	}
	var supResp struct {
		Workers []Worker `json:"workers"`
	}
	if err := json.Unmarshal(recSup.Body.Bytes(), &supResp); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	foundWorkerTask := false
	for _, w := range supResp.Workers {
		if w.Name == "wk-summary" && strings.Contains(w.Task, "修复分页同秒排序抖动") {
			foundWorkerTask = true
		}
	}
	if !foundWorkerTask {
		t.Fatalf("/api/super workers missing task field: %+v", supResp.Workers)
	}
}

func TestReplyThreadSettingsAndNotificationsJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const bundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(process.argv[1]);
const panelsSrc = bundle.readWebAppPanelsJS(process.argv[1]);
const threadSrc = bundle.readWebAppThreadJS(process.argv[1]);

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

function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id,
    tagName: "DIV",
    value: "",
    textContent: "",
    innerHTML: "",
    hidden: false,
    disabled: false,
    checked: false,
    className: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {},
    classList: makeClassList(),
    children: [],
    scrollTop: 0,
    scrollHeight: 200,
    clientHeight: 200,
    offsetWidth: 400,
    offsetParent: {},
    isConnected: true,
    _qs: {},
    _qsa: {},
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
    dispatch(type, ev = {}) {
      const e = {
        type,
        target: el,
        currentTarget: el,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        composedPath: () => [el],
        ...ev,
      };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    requestSubmit() { this.dispatch("submit", {}); },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {},
    remove() {},
    after() {},
    focus() {},
    click() {},
    scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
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
const tabAllEl = makeEl("tab-all");
tabAllEl.dataset.thFilter = "all";
const tabActiveEl = makeEl("tab-active");
tabActiveEl.dataset.thFilter = "active";
getEl("#calico-threads-tabs")._qsa["[data-th-filter]"] = [tabAllEl, tabActiveEl];
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#file-view").hidden = true;

const storage = new Map();
const docListeners = new Map();
const toasts = [];
getEl("#toasts").append = (t) => toasts.push(t.textContent);

const notified = [];
class FakeNotification {
  constructor(title, opts) {
    this.title = title;
    this.opts = opts || {};
    this.onclick = null;
    notified.push(this);
  }
  static permission = "granted";
  static async requestPermission() { return FakeNotification.permission; }
}

const fetchCalls = [];
let sayGate = null;
let saySeq = 0;
let earlierBatch = [];
let loadedTopic = null;
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

let docHidden = false;
let docFocused = true;
let lastES = null;
class FakeES {
  constructor(url) {
    this.url = url;
    this.readyState = 1;
    this.ls = {};
    lastES = this;
  }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  emit(t, data, lastEventId = "") { for (const fn of (this.ls[t] || [])) fn({ data: JSON.stringify(data), lastEventId }); }
  close() { this.readyState = 2; }
}

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  get hidden() { return docHidden; },
  hasFocus: () => docFocused,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
  },
  dispatchDoc(type, ev = {}) {
    const e = {
      type,
      target: makeEl("doc"),
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
      composedPath: () => [],
      ...ev,
    };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

let tdUrlSeq = 0;
class FakeURL extends URL {
  static createObjectURL() { return "blob:td-test/" + (++tdUrlSeq); }
  static revokeObjectURL() {}
}

let focusedCount = 0;
const ctx = {
  console: { log() {}, info() {}, warn() {}, error() {} },
  document: doc,
  window: null,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
  history: { state: {}, replaceState() {}, back() {} },
  navigator: { userAgent: "NodeTest", platform: "Linux" },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  MutationObserver: class { observe() {} },
  EventSource: FakeES,
  Notification: FakeNotification,
  isSecureContext: true,
  focus: () => { focusedCount++; },
  CSS: { escape: (s) => String(s), supports: () => true },
  URL: FakeURL,
  URLSearchParams,
  Blob,
  Uint8Array,
  TextEncoder,
  atob,
  AbortController,
  crypto: { randomUUID: () => "td-uuid-" + (++saySeq) },
  performance: { now: () => 0 },
  requestAnimationFrame: (fn) => { fn(); return 0; },
  cancelAnimationFrame() {},
  setTimeout: (fn) => { return 0; },
  clearTimeout() {},
  setInterval: () => 0,
  clearInterval() {},
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  Event,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  innerWidth: 1440,
  innerHeight: 900,
};
const okJSON = (data) => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => data });
let uploadSeq = 0;
ctx.fetch = async (url, init = {}) => {
  const u = String(url);
  fetchCalls.push({ url: u, method: init.method || "GET", body: init.body });
  if (u.startsWith("/api/uploads")) {
    const parsedU = new URL(u, "http://127.0.0.1:7788");
    const name = parsedU.searchParams.get("name") || "file.png";
    const id = String(++uploadSeq).padStart(6, "0");
    return okJSON({ path: "/tmp/uploads/" + id + "-" + name, name, size: init.body?.size || 64 });
  }
  if (u.startsWith("/api/models")) return okJSON({ models: [], efforts: [] });
  if (u === "/api/super/say") {
    if (sayGate) await sayGate.promise;
    const parsed = JSON.parse(init.body || "{}");
    const newId = "e" + (500 + fetchCalls.length);
    return okJSON({ entry: newId, trigger: "t" + (500 + fetchCalls.length), client_msg_id: parsed.client_msg_id });
  }
  if (u === "/api/super/topics/view?entry=e20") {
    return okJSON(loadedTopic);
  }
  if (u.startsWith("/api/super/earlier")) {
    const out = earlierBatch.slice();
    earlierBatch = [];
    return okJSON({ entries: out, more: false });
  }
  return okJSON({ ok: true });
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const instrumented = appSrc.replace(marker,
  "  globalThis.__test = { getSup: () => sup, setSup: (s) => { sup = normSup(s); }, resetChat: () => { older = []; tdEntries = []; tdRootFetchTried.clear(); invalidateEntryCaches(); pendingSays.length = 0; dismissedLocal.clear(); }, setState: (st) => { localState = st; state = mergedState(); }, setHist: (h) => { hist = h || []; }, setView: (v) => { view = v; }, setBooted: (b) => { booted = !!b; }, route, connect, renderSuper, renderSide, itemHTML, computeReplyThreads, computeWorkerThreadMap, extractGoalFromTask, agentTaskSummary, threadTitleFromText, renderCalicoThreadsMenu, setThreadsExpanded, getThreadsExpanded: () => threadsExpanded, dismissPending, extractThreadWorkers, openThreadDrawer, openThreadFromAnywhere, closeThreadDrawer, getActiveThreadRoot: () => activeThreadRoot, settingsHTML, renderPrefs, notifyEnvState, syncCalicoNotifyWatermark, sendTestNotification, mountAppPanelsIfRegistered };\n})();"
);
topicFixture.install(ctx);
vm.runInNewContext(topicFixture.instrument(instrumented), ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
ctx.__test.mountAppPanelsIfRegistered();

const flush = () => new Promise((r) => setImmediate(r));
const settle = async (n = 8) => { for (let i = 0; i < n; i++) await flush(); };

(async () => {
  const T = ctx.__test;
  T.setView("calico");

  // ─── 1. Threshold >= 3 messages & zero redundant main-stream noise ───
  const now = Date.now();
  const ts = (m) => new Date(now - m * 60000).toISOString();
  const baseEntries = [
    // Standalone message
    { id: "e1", role: "user", text: "普通单条消息", at: ts(20) },
    // 2-message Q&A (MUST NOT become a thread under >= 3 rule)
    { id: "e2", role: "user", text: "两轮一问一答的提问", at: ts(18) },
    { id: "e3", role: "calico", text: "两轮一问一答的回复", at: ts(17), re: { entry: "e2", who: "你", text: "两轮一问一答的提问" } },
    // Single reply to worker event (MUST NOT become a thread)
    { id: "e4", role: "event", ref: "wk1", tone: "done", kind: "worker_report", hidden: true, text: "wk1 回报：完成", at: ts(15) },
    { id: "e5", role: "calico", text: "wk1 做完了。", at: ts(14), re: { entry: "e4", worker: "wk1", who: "wk1", text: "完成" } },
    // 5-message branched chain (>= 3 messages -> MUST form a thread with 4 replies & 1 branch)
    { id: "e10", role: "user", text: "话题抽屉精简版怎么设计？希望主聊天流零冗余噪音。", at: ts(12) },
    { id: "e11", role: "calico", text: "主聊只在形成多轮往返时轻露一行入口。", at: ts(11), re: { entry: "e10", who: "你", text: "话题抽屉精简版怎么设计？" } },
    { id: "e12", role: "user", text: "桌面端右侧 432px，手机端全屏右滑。", at: ts(8), re: { entry: "e11", who: "Calico", text: "主聊只在形成多轮往返时轻露一行入口。" } },
    { id: "e13", role: "calico", text: "收到，抽屉底部带独立输入框自动接续最新。", at: ts(7), re: { entry: "e12", who: "你", text: "桌面端右侧 432px，手机端全屏右滑。" } },
    { id: "e14", role: "user", text: "分支补充：引用条点击也要能顺手打开抽屉。", at: ts(5), re: { entry: "e11", who: "Calico", text: "主聊只在形成多轮往返时轻露一行入口。" } },
  ];

  const info = T.computeReplyThreads(baseEntries);
  assert.equal(info.threads.size, 1, "only the >=3-message chain shows inline reply capsule");
  assert.ok(!info.msgToRoot.has("e1"), "standalone message has no inline reply capsule");
  assert.ok(!info.msgToRoot.has("e2") && !info.msgToRoot.has("e3"), "2-message Q&A has no inline reply capsule");
  assert.ok(!info.msgToRoot.has("e5"), "single reply to worker event has no inline reply capsule");
  // Universal allThreads includes every user/calico message for 1-click focus drawer
  assert.equal(info.allThreads.size, 4, "allThreads includes 1-msg, 2-msg, worker-event reply, and >=3-msg chains");
  assert.equal(info.allMsgToRoot.get("e1"), "e1");
  assert.equal(info.allMsgToRoot.get("e2"), "e2");
  assert.equal(info.allMsgToRoot.get("e3"), "e2");
  assert.equal(info.allMsgToRoot.get("e5"), "e5");
  const th = info.threads.get("e10");
  assert.ok(th, "e10 is the thread root");
  assert.equal(th.totalCount, 5);
  assert.equal(th.replyCount, 4);
  assert.equal(th.branchCount, 1);
  assert.equal(th.title, "话题抽屉精简版怎么设计");
  // Plan A removes bottom ↳ N 条回复 capsules (no showEntryOn, no .thread-entry, no .msg-foot).
  assert.equal(info.showEntryOn, undefined, "Plan A drops obsolete showEntryOn set");

  T.setSup({ router: { status: "idle", alive: true }, entries: baseEntries, workers: [] });
  T.renderSuper({ force: true });
  const mainHtml = getEl("#super-thread").innerHTML;
  assert.ok(!mainHtml.includes("thread-entry") && !mainHtml.includes("msg-foot") && !mainHtml.includes("te-count"), "Plan A removes bottom ↳ N 条回复 bar completely");
  assert.ok(!mainHtml.includes("这条线") && !mainHtml.includes("te-time"), "no redundant thread-entry filler");
  // Every message keeps restrained .focus-btn in hover/tap .msg-acts (including e14).
  assert.ok(mainHtml.includes('class="focus-btn" data-open-thread="e1" data-focus-msg="e1"'), "1-msg user entry gets restrained focus-btn");
  assert.ok(mainHtml.includes('class="focus-btn" data-open-thread="e2" data-focus-msg="e2"'), "2-msg root gets restrained focus-btn");
  assert.ok(mainHtml.includes('class="focus-btn" data-open-thread="e2" data-focus-msg="e3"'), "2-msg reply gets restrained focus-btn pointing to root e2");
  assert.ok(mainHtml.includes('class="focus-btn" data-open-thread="e5" data-focus-msg="e5"'), "1-msg Calico entry gets restrained focus-btn");
  assert.ok(mainHtml.includes('class="focus-btn" data-open-thread="e10" data-focus-msg="e14"'), "thread message e14 keeps restrained focus-btn in .msg-acts");
  // Continuous same-topic run e10..e13 shows ZERO quote bars; branched e14 renders Plan A top topic-quote bar opening e10.
  assert.equal((mainHtml.match(/class="re"/g) || []).length, 1, "only branched e14 renders a top quote bar across continuous baseEntries");
  assert.ok(
    mainHtml.includes('<button type="button" class="re" data-open-thread="e10" data-focus-msg="e14" data-goto="e11" aria-expanded="false"'),
    "branched e14 renders Plan A button.re opening thread e10"
  );
  assert.ok(
    mainHtml.includes('<span class="re-topic">话题抽屉精简版怎么设计</span><span class="re-snip">主聊只在形成多轮往返时轻露一行入口。</span><span class="re-tail" aria-hidden="true"><svg'),
    "Plan A quote bar shows topic title · snippet + lightweight chevron tail"
  );
  // Plan A time-gap rule: returning to the same topic after >10min renders a top quote bar, while the immediate follow-up stays silent.
  const gapEntries = [
    ...baseEntries,
    { id: "e15", role: "calico", text: "隔了一段时间再继续这个话题。", at: new Date(now + 15 * 60000).toISOString(), re: { entry: "e14", who: "你", text: "分支补充：引用条点击也要能顺手打开抽屉。" } },
    { id: "e16", role: "user", text: "紧接着续聊不需要重复引用条。", at: new Date(now + 16 * 60000).toISOString(), re: { entry: "e15", who: "Calico", text: "隔了一段时间再继续这个话题。" } },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: gapEntries, workers: [] });
  T.renderSuper({ force: true });
  const gapHtml = getEl("#super-thread").innerHTML;
  assert.ok(
    gapHtml.includes('<div class="say has-quote" data-thread-root="e10">') &&
    gapHtml.includes('class="re" data-open-thread="e10" data-focus-msg="e15" data-goto="e14"'),
    "Plan A renders top topic-quote bar and .say.has-quote after >10m time gap"
  );
  assert.ok(!gapHtml.includes('data-focus-msg="e16" data-goto="e15"'), "immediate same-topic follow-up after time-gap return suppresses duplicate quote bar");
  // Restore baseEntries for downstream drawer assertions
  T.setSup({ router: { status: "idle", alive: true }, entries: baseEntries, workers: [] });
  T.renderSuper({ force: true });

  // ─── 2. Open drawer, verify contents, zero main-chat DOM rebuild, IME-safe + reentrancy-safe send chaining onto user message e14, and live Calico SSE sync ───
  const mainThreadEl = getEl("#super-thread");
  let innerWrites = 0;
  let storedMainHTML = mainThreadEl.innerHTML;
  Object.defineProperty(mainThreadEl, "innerHTML", {
    get() { return storedMainHTML; },
    set(v) { innerWrites++; storedMainHTML = v; },
    configurable: true,
  });
  let drawerScrollIntoViewCalls = 0;
  const origMakeNode = getEl("#td-list").querySelector.bind(getEl("#td-list"));
  getEl("#td-list").querySelector = (sel) => {
    const n = origMakeNode(sel);
    n.scrollIntoView = () => { drawerScrollIntoViewCalls++; };
    return n;
  };
  T.openThreadDrawer("e10", "e14", "e14");
  assert.equal(innerWrites, 0, "opening thread drawer must NOT rebuild #super-thread.innerHTML");
  assert.equal(drawerScrollIntoViewCalls, 0, "focusNodeInDrawer must scroll #td-body directly without calling scrollIntoView");
  assert.equal(T.getActiveThreadRoot(), "e10");
  assert.equal(getEl("#thread-drawer").hidden, false);
  assert.ok(getEl("#app").classList.contains("has-thread"));
  assert.equal(getEl("#td-title").textContent, "话题抽屉精简版怎么设计");
  assert.ok(getEl("#td-meta").textContent.includes("共 5 条消息") && getEl("#td-meta").textContent.includes("含 1 处分支"));
  const tdListHtml = getEl("#td-list").innerHTML;
  assert.ok(tdListHtml.includes("td-branch-ref"), "branch cue rendered for e14");
  assert.ok(tdListHtml.includes("起点") && tdListHtml.includes("分支"), "root and branch tags rendered");
  assert.ok(tdListHtml.includes('class="td-av user"') && tdListHtml.includes('viewBox="0 0 64 64"'), "drawer user avatar uses matching line-art SVG");

  // IME composing Enter must NOT submit
  const tdInput = getEl("#td-input");
  const tdComposer = getEl("#td-composer");
  tdInput.value = "继续补充一条";
  tdInput.dispatch("input");
  fetchCalls.length = 0;
  tdInput.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: true, keyCode: 229 });
  await settle();
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 0, "IME composing Enter must not send");

  // Rapid double Enter submits ONLY ONCE, automatically chaining onto latest message e14 (role=user!)
  sayGate = deferred();
  tdInput.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13 });
  tdInput.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13 });
  tdComposer.requestSubmit();
  // Optimistic message appears immediately in drawer before POST settles!
  assert.ok(getEl("#td-list").innerHTML.includes("继续补充一条"), "optimistic drawer reply appears immediately");
  sayGate.resolve();
  await settle();

  const drawerSayReqs = fetchCalls.filter((c) => c.url === "/api/super/say");
  assert.equal(drawerSayReqs.length, 1, "reentrancy lock prevents double-send in drawer");
  const drawerPayload = JSON.parse(drawerSayReqs[0].body);
  assert.equal(drawerPayload.text, "继续补充一条");
  assert.equal(drawerPayload.re, "e14", "drawer auto-chains reply_to onto latest message e14 (even when role=user)");
  assert.ok(drawerPayload.client_msg_id, "drawer send includes client_msg_id");

  // Real-time SSE Calico reply automatically refreshes open drawer
  T.connect();
  const confirmedUserId = "e501";
  const nextEntries = [
    ...baseEntries,
    { id: confirmedUserId, role: "user", text: "继续补充一条", at: ts(1), re: { entry: "e14", who: "你", text: "分支补充" } },
    { id: "e502", role: "calico", text: "**收到**，已同步写入抽屉和主聊。", at: ts(0), re: { entry: confirmedUserId, who: "你", text: "继续补充一条" } },
  ];
  T.syncCalicoNotifyWatermark(baseEntries, false);
  assert.equal(notified.length, 0, "cold-start watermark priming must not fire notifications");

  // Put page in background and deliver SSE super event:
  // drawer updates live, while an ordinary Calico reply stays silent (A4 quiet browser notifications).
  docHidden = true;
  docFocused = false;
  lastES.emit("super", { router: { status: "idle", alive: true }, entries: nextEntries, workers: [] });
  assert.ok(getEl("#td-list").innerHTML.includes("已同步写入抽屉和主聊"), "open drawer refreshes live on Calico SSE reply");
  assert.equal(notified.length, 0, "ordinary Calico reply in background must not pop browser notification");

  // Decision card (--opt) in background DOES fire browser notification with stripped Markdown and per-entry tag.
  const decisionEntries = [
    ...nextEntries,
    { id: "e503", role: "calico", text: "**请确认**，是否按推荐方案推进？", options: ["按推荐推进", "暂缓"], at: ts(0), re: { entry: confirmedUserId, who: "你", text: "继续补充一条" } },
  ];
  lastES.emit("super", { router: { status: "idle", alive: true }, entries: decisionEntries, workers: [] });
  assert.equal(notified.length, 1, "new Calico decision card in background fires browser notification");
  assert.equal(notified[0].title, "Calico");
  assert.equal(notified[0].opts.tag, "calico-entry-e503");
  assert.equal(notified[0].opts.body, "请确认，是否按推荐方案推进？", "Markdown stripped cleanly from notification body");
  ctx.location.hash = "#/prefs";
  notified[0].onclick();
  assert.equal(ctx.location.hash, "#/calico", "clicking Calico notification navigates to #/calico");
  assert.ok(focusedCount >= 1, "clicking notification focuses window");

  // Foreground Calico decision card does NOT fire desktop notification
  docHidden = false;
  docFocused = true;
  notified.length = 0;
  lastES.emit("super", {
    router: { status: "idle", alive: true },
    entries: [...decisionEntries, { id: "e504", role: "calico", text: "前台消息不弹窗", options: ["继续"], at: ts(0) }],
    workers: [],
  });
  assert.equal(notified.length, 0, "foreground page must not pop desktop notification");

  // Esc closes thread drawer without rebuilding main chat DOM
  const writesBeforeClose = innerWrites;
  doc.dispatchDoc("keydown", { key: "Escape", isComposing: false, keyCode: 27 });
  assert.equal(innerWrites, writesBeforeClose, "closing thread drawer must NOT rebuild #super-thread.innerHTML");
  assert.equal(T.getActiveThreadRoot(), null, "Esc closes thread drawer");
  assert.ok(!getEl("#app").classList.contains("has-thread"));

  // ─── 2b. CSS & HTML contracts: restrained header threads button + unified sans typography on UI chrome ───
  const indexHtml = fs.readFileSync(path.join(process.argv[1], "web", "index.html"), "utf8");
  const appCss = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs")).readWebAppCSS(process.argv[1]);
  assert.ok(indexHtml.includes('<div class="d-head-acts">'), "header actions grouped cleanly");
  assert.ok(!indexHtml.includes('id="calico-threads-btn" aria-haspopup='), "non-menu region trigger omits aria-haspopup");
  assert.ok(!appCss.includes(".item .sub { font-family: var(--mono); }"), "sidebar subtitles use unified sans font");
  assert.ok(!/\.kind\s*\{[^}]*--mono/.test(appCss), "header .kind badge uses unified sans font");
  assert.ok(!/\.chip \.k\s*\{[^}]*--mono/.test(appCss), "crew strip .chip .k uses unified sans font");
  const idxMax1000HasThread = appCss.lastIndexOf(".app.has-thread { grid-template-columns: var(--side-w) minmax(0, 1fr); }");
  const idxMax760HasThread = appCss.lastIndexOf(".app.has-thread { grid-template-columns: minmax(0, 1fr); }");
  assert.ok(idxMax1000HasThread > 0 && idxMax760HasThread > idxMax1000HasThread, "mobile 760px has-thread minmax(0, 1fr) rule must override tablet side-w rule");

  // ─── 3. Missing-root auto-fetch via the topic endpoint ───
  const partialEntries = [
    { id: "e90", role: "calico", text: "第一次追问回复", at: ts(4), re: { entry: "e20", who: "你", text: "更早的起点问题" } },
    { id: "e91", role: "user", text: "第二次跟进确认", at: ts(2), re: { entry: "e90", who: "Calico", text: "第一次追问回复" } },
  ];
  loadedTopic = {
    topic: { root_id: "e20", latest_id: "e91", title: "更早的起点问题", total_count: 3, entry_ids: ["e20", "e90", "e91"], parent_ids: { e90: "e20", e91: "e90" } },
    entries: [{ id: "e20", role: "user", text: "更早的起点问题。细节如下。", at: ts(60) }, ...partialEntries],
  };
  T.setSup({ router: { status: "idle", alive: true }, entries: partialEntries, workers: [], earlier: true });
  T.renderSuper({ force: true });
  assert.ok(getEl("#super-thread").innerHTML.includes('data-open-thread="e20"'), "missing root with >=2 loaded replies forms >=3 thread");
  fetchCalls.length = 0;
  T.openThreadDrawer("e20");
  await settle();
  assert.ok(fetchCalls.some((c) => c.url === "/api/super/topics/view?entry=e20"), "opening missing-root thread fetches the topic");
  assert.ok(getEl("#td-list").innerHTML.includes("更早的起点问题。细节如下。"), "loaded root renders inside drawer");
  assert.equal(getEl("#td-title").textContent, "更早的起点问题");

  const unseenReply = { id: "e92", role: "calico", text: "刷新后拉取未加载的最新回复。", at: ts(1), re: { entry: "e91" } };
  loadedTopic = {
    topic: { ...loadedTopic.topic, latest_id: unseenReply.id, latest_role: unseenReply.role, latest_at: unseenReply.at,
      total_count: 4, entry_ids: [...loadedTopic.topic.entry_ids, unseenReply.id], parent_ids: { ...loadedTopic.topic.parent_ids, e92: "e91" } },
    entries: [...loadedTopic.entries, unseenReply],
  };
  fetchCalls.length = 0;
  T.setSup({ router: { status: "idle", alive: true }, entries: partialEntries, topics: [loadedTopic.topic], workers: [], earlier: true });
  T.renderSuper({ force: true });
  await settle();
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/topics/view?entry=e20").length, 1,
    "an updated topic with an unloaded latest message fetches once");
  assert.ok(getEl("#td-list").innerHTML.includes(unseenReply.text), "drawer shows the latest reply from the new projection");
  assert.ok(!getEl("#super-thread").innerHTML.includes(unseenReply.text), "topic history remains in the drawer");
  T.closeThreadDrawer({ immediate: true });

  // ─── 4. Settings page: 「重启 Calico」 moved into 「Calico 自己」 card header, removed from bottom ───
  const sHtml = T.settingsHTML({
    router_dir: "/home/demo/.calico/router",
    settings: { router_kind: "claude", router_model: "", router_effort: "", worker_kind: "codex", worker_cwd: "~", notify_level: "normal", stall_minutes: 20, reply_chars: 200, rotate_pct: 60, dream_at: "04:00" },
  });
  const firstCardMatch = sHtml.match(/<section class="card set-sec">[\s\S]*?<\/section>/);
  assert.ok(firstCardMatch, "first settings card rendered");
  assert.ok(firstCardMatch[0].includes("Calico 自己") && firstCardMatch[0].includes('data-act="router-restart"'), "重启 Calico moved to Calico 自己 card header");
  assert.ok(!sHtml.includes("set-foot"), "bottom set-foot restart bar removed");

  // ─── 5. Browser notifications preferences states + test button ───
  // 5a) Granted & enabled -> shows 测试 button, clicking sends test notification
  ctx.isSecureContext = true;
  FakeNotification.permission = "granted";
  storage.set("calico.notify", "true");
  T.renderPrefs();
  const prefsGranted = getEl("#prefs-body").innerHTML;
  assert.ok(prefsGranted.includes('data-act="test-notify"'), "test button shown when notification enabled & granted");
  notified.length = 0;
  assert.equal(T.sendTestNotification(), true);
  assert.equal(notified.length, 1);
  assert.equal(notified[0].opts.tag, "calico-test");

  // 5b) Denied -> clear site-settings hint, no test button
  FakeNotification.permission = "denied";
  T.renderPrefs();
  const prefsDenied = getEl("#prefs-body").innerHTML;
  assert.ok(prefsDenied.includes("已被浏览器拦截，请在地址栏左侧站点设置中重新开启"), "denied hint shown");
  assert.ok(!prefsDenied.includes('data-act="test-notify"'), "no test button when denied");

  // 5c) Insecure HTTP LAN -> clear non-HTTPS explanation, switch disabled, no test button
  ctx.isSecureContext = false;
  T.renderPrefs();
  const prefsInsecure = getEl("#prefs-body").innerHTML;
  assert.ok(prefsInsecure.includes("当前为非 HTTPS 内网地址，浏览器禁止桌面通知"), "insecure HTTP hint shown");
  assert.ok(prefsInsecure.includes('data-pref="notify" disabled'), "notify switch disabled in insecure HTTP context");
  assert.ok(!prefsInsecure.includes('data-act="test-notify"'), "no test button in insecure context");

  // ─── 6. Thread drawer associated Agent pills: precision, sorting, zero-noise hide, live SSE, and history back ───
  const wTs = (m) => new Date(now - m * 60000).toISOString();
  const sampleWorkers = [
    { name: "test", kind: "codex", status: "working", pane_id: "w90:p1", created_at: wTs(20) },
    { name: "wk-working", kind: "codex", status: "working", pane_id: "w91:p1", created_at: wTs(15) },
    { name: "wk-blocked", kind: "claude", status: "blocked", pane_id: "w92:p1", origin_entry: "eb2", created_at: wTs(18) },
    { name: "wk-waiting", kind: "agy", status: "waiting", pane_id: "w93:p1", created_at: wTs(12) },
    { name: "wk-done-old", kind: "claude", status: "done", pane_id: "w94:p1", created_at: wTs(25), report_at: wTs(10) },
    { name: "wk-done-new", kind: "claude", status: "done", pane_id: "w95:p1", created_at: wTs(22), report_at: wTs(2) },
    { name: "wk-ended", kind: "codex", status: "gone", ended: true, created_at: wTs(30), report_at: wTs(14) },
  ];
  const sampleAgents = [
    { pane_id: "w90:p1", name: "test", kind: "codex", status: "working", is_agent: true },
    { pane_id: "w91:p1", name: "wk-working", kind: "codex", status: "working", is_agent: true },
    { pane_id: "w92:p1", name: "wk-blocked", kind: "claude", status: "blocked", is_agent: true },
    { pane_id: "w93:p1", name: "wk-waiting", kind: "agy", status: "waiting", is_agent: true },
    { pane_id: "w94:p1", name: "wk-done-old", kind: "claude", status: "done", is_agent: true },
    { pane_id: "w95:p1", name: "wk-done-new", kind: "claude", status: "done", is_agent: true },
  ];
  const sampleHist = [
    { id: "h-ended-1", name: "wk-ended", kind: "codex", ended: wTs(13), cwd: "/tmp/demo" },
  ];
  const workerEntries = [
    // Thread A: NO associated workers (contains substring traps for worker "test"!)
    { id: "ea1", role: "user", text: "请看 ~/code/test/main.go 和 https://example.com/test 以及 fix-flaky-test 的 testing 逻辑。", at: wTs(25) },
    { id: "ea2", role: "calico", text: "看了 test.go 和 my_test：\n\x60\x60\x60go\nfunc test() {}\n\x60\x60\x60\n不需要派 worker。", at: wTs(24), from: "feishu-user", re: { entry: "ea1", who: "你", text: "请看 ~/code/test/main.go" } },
    { id: "ea3", role: "user", text: "好的，先这样。", at: wTs(23), re: { entry: "ea2", who: "Calico", text: "看了 test.go" } },
    // Worker report event quoted by Thread B root
    { id: "eb0", role: "event", ref: "wk-done-old", tone: "done", kind: "worker_report", hidden: true, text: "wk-done-old 回报：旧报告", at: wTs(10) },
    // Thread B: multiple workers via structured fields (re.worker, re.entry, origin_entry) + exact prose boundary
    { id: "eb1", role: "calico", text: "已派出 **wk-working** 和 \x60wk-done-new\x60 并行推进。", at: wTs(9), re: { entry: "eb0", worker: "wk-done-old", who: "wk-done-old", text: "旧报告" } },
    { id: "eb2", role: "user", text: "顺便盯着点 wk-waiting，另外 wk-ended 的记录也能看吗？", at: wTs(7), re: { entry: "eb1", who: "Calico", text: "已派出 wk-working" } },
    { id: "eb3", role: "calico", text: "可以，wk-working 还在跑（重复提及去重）。", at: wTs(5), ref: "wk-working", re: { entry: "eb2", who: "你", text: "顺便盯着点 wk-waiting" } },
  ];

  T.setState({ ok: true, agents: sampleAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setHist(sampleHist);
  T.setSup({ router: { status: "idle", alive: true }, entries: workerEntries, workers: sampleWorkers });
  T.setView("calico");
  T.renderSuper({ force: true });

  // 6a) Thread A: zero false positives against worker "test" & unknown e.from -> #td-workers completely hidden
  T.openThreadDrawer("ea1");
  const tdWorkersEl = getEl("#td-workers");
  assert.equal(tdWorkersEl.hidden, true, "worker-less thread must hide #td-workers completely");
  assert.equal(tdWorkersEl.innerHTML, "", "worker-less thread must render empty #td-workers");

  // 6b) Thread B: exact deduplication, priority order (blocked > working > waiting > done-new > done-old > ended), links & dot classes
  T.openThreadDrawer("eb1");
  assert.equal(tdWorkersEl.hidden, false, "thread with associated workers must display #td-workers");
  const threadInfoB = T.computeReplyThreads(workerEntries);
  const extractedB = T.extractThreadWorkers(threadInfoB.threads.get("eb1"), threadInfoB, workerEntries);
  assert.deepEqual(
    Array.from(extractedB, (w) => w.name),
    ["wk-blocked", "wk-working", "wk-waiting", "wk-done-new", "wk-done-old", "wk-ended"],
    "workers deduplicated and sorted by blocked > working > waiting > recent done > ended",
  );
  assert.equal(extractedB.find((w) => w.name === "wk-working").href, "#/p/w91%3Ap1");
  assert.equal(extractedB.find((w) => w.name === "wk-ended").href, "#/h/h-ended-1");
  const wHtml = tdWorkersEl.innerHTML;
  assert.ok(wHtml.includes('class="dot blocked"'), "blocked dot rendered");
  assert.ok(wHtml.includes('class="dot working"'), "working dot rendered");
  assert.ok(wHtml.includes('class="dot waiting"'), "waiting dot rendered");
  assert.ok(wHtml.includes('class="dot done"'), "done dot rendered");
  assert.ok(wHtml.includes('class="dot gone"'), "ended gone dot rendered");
  assert.ok(wHtml.includes('href="#/p/w91%3Ap1"') && wHtml.includes('href="#/h/h-ended-1"'), "live and history links rendered");
  assert.ok(!wHtml.includes('data-td-worker="test"'), "substring trap worker must not appear in Thread B");

  // 6c) Real-time SSE worker status update refreshes #td-workers live WITHOUT rebuilding #td-list
  let tdListWrites = 0;
  let tdListHtmlVal = getEl("#td-list").innerHTML;
  Object.defineProperty(getEl("#td-list"), "innerHTML", {
    get() { return tdListHtmlVal; },
    set(v) { tdListWrites++; tdListHtmlVal = v; },
    configurable: true,
  });
  const updatedAgents = sampleAgents.map((a) => a.name === "wk-working" ? { ...a, status: "waiting" } : a);
  const updatedWorkers = sampleWorkers.map((w) => w.name === "wk-working" ? { ...w, status: "waiting" } : w);
  lastES.emit("state", { stream: "state-gen-1", revision: 1, ok: true, agents: updatedAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] }, '"st-r1"');
  lastES.emit("super", { router: { status: "idle", alive: true }, entries: workerEntries, workers: updatedWorkers });
  assert.equal(tdListWrites, 0, "live worker status refresh must not needlessly rebuild #td-list");
  assert.ok(tdWorkersEl.innerHTML.includes('data-td-worker="wk-working" data-td-status="waiting"'), "SSE update refreshes pill status in place");

  // 6d) Navigating from drawer to Agent terminal and returning via history.back() restores drawer context
  let histState = { calicoIdx: 0 };
  ctx.history = {
    get state() { return histState; },
    replaceState(s) { histState = s; },
    back() {},
  };
  T.setBooted(true);
  ctx.location.hash = "#/calico";
  T.route();
  T.openThreadDrawer("eb1");
  assert.equal(T.getActiveThreadRoot(), "eb1");
  // Navigate to agent terminal (new history entry without calicoIdx -> gets idx 1)
  histState = {};
  ctx.location.hash = "#/p/w91%3Ap1";
  T.route();
  assert.equal(T.getActiveThreadRoot(), null, "navigating to agent terminal closes thread drawer");
  // Simulate history.back() back to calicoIdx 0
  histState = { calicoIdx: 0 };
  ctx.location.hash = "#/calico";
  T.route();
  assert.equal(T.getActiveThreadRoot(), "eb1", "returning via history.back() restores the open thread drawer");
  assert.equal(getEl("#td-workers").hidden, false, "restored thread drawer re-renders associated worker pills");
  // Navigating fresh to #/calico (not back) does NOT spuriously reopen drawer after closing
  T.closeThreadDrawer({ immediate: true });
  histState = {};
  ctx.location.hash = "#/p/w91%3Ap1";
  T.route();
  histState = { calicoIdx: 0 };
  ctx.location.hash = "#/calico";
  T.route();
  assert.equal(T.getActiveThreadRoot(), null, "closing drawer before navigating away keeps drawer closed on back");

  // 6e) HTML & CSS contracts for .td-workers / .td-worker
  assert.ok(indexHtml.includes('<nav class="td-workers" id="td-workers"'), "index.html defines semantic nav.td-workers");
  assert.ok(appCss.includes(".td-head.has-workers"), "CSS merges header border when .td-workers visible via direct .has-workers class");
  assert.ok(appCss.includes("scrollbar-width: none;") && appCss.includes("@supports not (scrollbar-width: none)"), "CSS hides horizontal scrollbar with modern @supports fallback");
  assert.ok(!/\.td-worker\b[^}]*--mono/.test(appCss), ".td-worker pills strictly use --sans typography, never --mono");
  assert.ok(appCss.includes(".viewer > .gone {"), "pane-closed .gone banner must be scoped to .viewer > .gone");
  assert.ok(!/(?:^|\n)\s*\.gone\s*\{/.test(appCss), "unscoped .gone rule must not exist (would hijack .dot.gone to bottom-left of .threadpane)");

  // ─── 7. Thread drawer image-only send, text+file send, instant blob thumb, cross-thread cleanup & HTML/CSS contracts ───
  const PNG_BYTES = Uint8Array.from(Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64"));
  const makeFakeFile = (name, type, bytes) => ({
    name,
    type,
    size: bytes.byteLength,
    lastModified: Date.now(),
    async arrayBuffer() { return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength); },
  });
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries: workerEntries, workers: sampleWorkers });
  T.renderSuper({ force: true });
  T.openThreadDrawer("eb1");

  const tdSendEl = getEl("#td-send");
  tdInput.value = "";
  tdInput.dispatch("input");
  assert.equal(tdSendEl.disabled, true, "drawer send disabled with empty input and no files");

  // 7a) Image-only paste + send (zero text) -> uploads, enables send, sends attachments + re, renders instant blob thumb in drawer & main chat
  fetchCalls.length = 0;
  const pasteShot = makeFakeFile("drawer-shot.png", "image/png", PNG_BYTES);
  tdInput.dispatch("paste", {
    clipboardData: { items: [{ kind: "file", type: "image/png", getAsFile: () => pasteShot }], files: [pasteShot], getData: () => "" },
  });
  await settle();
  assert.equal(tdComposer._files.length, 1);
  assert.equal(tdSendEl.disabled, false, "drawer send enabled for image-only reply");
  tdComposer.requestSubmit();
  // Synchronous optimistic render with pre-seeded blob thumbnail!
  assert.ok(getEl("#td-list").innerHTML.includes('class="thumbs"') && getEl("#td-list").innerHTML.includes('src="blob:td-test/'), "drawer instantly displays pre-seeded image thumbnail");
  assert.ok(getEl("#super-thread").innerHTML.includes('class="thumbs"') && getEl("#super-thread").innerHTML.includes('src="blob:td-test/'), "main stream also displays image thumbnail");
  await settle();
  const imgOnlySay = fetchCalls.find((c) => c.url === "/api/super/say");
  assert.ok(imgOnlySay, "image-only drawer send called /api/super/say");
  const imgOnlyBody = JSON.parse(imgOnlySay.body);
  assert.ok(imgOnlyBody.text.startsWith("附件：\n/tmp/uploads/") && imgOnlyBody.text.endsWith("-drawer-shot.png"), "image-only text carries uploaded path: " + imgOnlyBody.text);
  assert.equal(imgOnlyBody.re, "eb3", "image-only drawer send carries reply_to latest entry eb3");
  assert.equal(tdComposer._files.length, 0, "drawer files cleared after send");
  assert.equal(tdSendEl.disabled, true, "drawer send disabled again after send");
  assert.ok(getEl("#td-list").innerHTML.includes("drawer-shot.png"), "acknowledged reply stays in the drawer before the next snapshot");

  // 7b) Text + non-image file drop -> carries text + attachment + re and renders .att link inside drawer
  fetchCalls.length = 0;
  const dropLog = makeFakeFile("trace.log", "text/plain", new TextEncoder().encode("hello log"));
  tdComposer.dispatch("drop", {
    dataTransfer: { items: [{ kind: "file", type: "text/plain", getAsFile: () => dropLog }], files: [dropLog], getData: () => "" },
  });
  await settle();
  tdInput.value = "请看附件日志";
  tdInput.dispatch("input");
  tdComposer.requestSubmit();
  await settle();
  const textFileSay = fetchCalls.find((c) => c.url === "/api/super/say");
  assert.ok(textFileSay);
  const textFileBody = JSON.parse(textFileSay.body);
  assert.ok(textFileBody.text.startsWith("请看附件日志\n\n附件：\n/tmp/uploads/") && textFileBody.text.endsWith("-trace.log"));
  assert.ok(textFileBody.re && textFileBody.re !== "eb3", "follow-up drawer reply chains onto just-sent image entry: " + textFileBody.re);
  assert.ok(getEl("#td-list").innerHTML.includes('class="att"') && getEl("#td-list").innerHTML.includes("trace.log"), "drawer renders non-image attachment chip");

  // 7c) Switching to a different thread clears stale pending attachments (prevents cross-thread leak)
  const pendingImg = makeFakeFile("other.png", "image/png", PNG_BYTES);
  tdInput.dispatch("paste", {
    clipboardData: { items: [{ kind: "file", type: "image/png", getAsFile: () => pendingImg }], files: [pendingImg], getData: () => "" },
  });
  await settle();
  assert.equal(tdComposer._files.length, 1);
  T.openThreadDrawer("ea1");
  assert.equal(tdComposer._files.length, 0, "switching to another thread clears stale pending files");
  T.closeThreadDrawer({ immediate: true });

  // 7d) HTML & CSS contracts for thread drawer attachments
  assert.ok(indexHtml.includes('<div class="files td-files" hidden></div>'), "index.html adds .td-files preview strip inside #td-composer");
  assert.ok(indexHtml.includes('class="icon-btn attach td-attach"') && indexHtml.includes('aria-label="添加图片或文件"'), "index.html adds accessible + attach button to #td-composer");
  assert.ok(appCss.includes(".td-foot.drop .td-cbox"), "CSS styles dragover drop highlight on .td-cbox");
  assert.ok(appCss.includes(".td-files") && appCss.includes(".td-text .thumbs") && appCss.includes(".td-text .att"), "CSS styles drawer preview strip and rendered thumbs/attachments");

  // ─── 8. Thread list popover readability: smart worker-prefix strip, latest-reply preview & pending light dot ───
  // 8a) Smart worker-prefix stripping & Markdown cleanup boundaries
  assert.equal(
    T.threadTitleFromText("feat-calico-unread-anchor（未读自动定位与分割线）已发版，已升完三端。"),
    "未读自动定位与分割线 · 已发版，已升完三端",
  );
  assert.equal(
    T.threadTitleFromText("\x60feat-calico-unread-anchor\x60（未读自动定位与分割线）已发版"),
    "未读自动定位与分割线 · 已发版",
  );
  assert.equal(
    T.threadTitleFromText("**\x60polish-thread-list\x60**（话题线列表可读性优化）：已完成四象限验收。细节如下"),
    "话题线列表可读性优化 · 已完成四象限验收",
  );
  assert.equal(
    T.threadTitleFromText("fix-login（登录回调修复）"),
    "登录回调修复",
  );
  assert.equal(
    T.threadTitleFromText("fix-login（登录回调修复）。后续再补回归测试"),
    "登录回调修复",
  );
  assert.equal(
    T.threadTitleFromText("fix-login (登录回调修复) 已合入"),
    "登录回调修复 · 已合入",
  );
  assert.equal(
    T.threadTitleFromText("feat-thread-list-ui (Thread list readability) shipped to main"),
    "Thread list readability · shipped to main",
  );
  assert.equal(
    T.threadTitleFromText("feat-nested（阶段二 (v2) 优化）已完成"),
    "阶段二 (v2) 优化 · 已完成",
  );
  assert.equal(
    T.threadTitleFromText("fix-flaky-test 跑完了，结果全绿"),
    "fix-flaky-test 跑完了，结果全绿",
    "worker name without parenthetical topic must be preserved",
  );
  assert.equal(
    T.threadTitleFromText("已开好并回查生效（权限直授）：确认无误"),
    "已开好并回查生效（权限直授）：确认无误",
    "Chinese prefix with parentheses must not be stripped",
  );
  assert.equal(
    T.threadTitleFromText("Calico（或者其他工具）支持多端"),
    "Calico（或者其他工具）支持多端",
    "normal capitalized English noun with parentheses must not be stripped",
  );
  assert.equal(
    T.threadTitleFromText("real-time (beta) mode is slow"),
    "real-time (beta) mode is slow",
    "ordinary hyphenated English word + short tag must not be stripped",
  );
  assert.equal(
    T.threadTitleFromText("**普通中文标题** 带 \x60code\x60、~~旧文案~~ 与 [发布说明](https://example.com/rel)"),
    "普通中文标题 带 code、旧文案 与 发布说明",
    "non-worker title strips redundant Markdown symbols cleanly",
  );
  assert.equal(T.threadTitleFromText("   "), "话题线");

  // 8b) Latest-reply preview & pending light dot in #calico-threads-list
  const pTs = (m) => new Date(now - m * 60000).toISOString();
  const popEntries = [
    // Thread 1: worker-prefixed root, ends with Calico options (pending -> light dot)
    { id: "p1", role: "calico", text: "\x60feat-unread-anchor\x60（未读自动定位与分割线）已准备就绪，等待确认发版。", at: pTs(30) },
    { id: "p2", role: "user", text: "手机端和桌面端都验过了吗？", at: pTs(28), re: { entry: "p1", who: "Calico", text: "未读自动定位与分割线" } },
    { id: "p3", role: "calico", text: "都验完了：**四象限全绿**，要现在切 \x60v0.2.71\x60 发版吗？", at: pTs(2), options: ["直接发版", "再看看"], re: { entry: "p2", who: "你", text: "手机端和桌面端都验过了吗？" } },

    // Thread 2: ordinary Chinese root, ends with Calico check=true (pending -> light dot)
    { id: "p10", role: "user", text: "帮我检查一下夜间定时任务日志。", at: pTs(25) },
    { id: "p11", role: "calico", text: "已查完，全部正常。", at: pTs(24), re: { entry: "p10", who: "你", text: "帮我检查一下夜间定时任务日志。" } },
    { id: "p12", role: "calico", text: "顺带发现一处重试阈值偏高，你空了确认一眼。", at: pTs(5), check: true, re: { entry: "p11", who: "Calico", text: "已查完" } },

    // Thread 3: worker-prefixed root, ends with user reply (settled -> NO dot, preview starts with 你：)
    { id: "p20", role: "calico", text: "eval-bench-suite（夜间基准评测）跑出结果了，P99 下降 22%。", at: pTs(20) },
    { id: "p21", role: "user", text: "太棒了，贴一下对比图表。", at: pTs(18), re: { entry: "p20", who: "Calico", text: "夜间基准评测" } },
    { id: "p22", role: "calico", text: "图表已附上，还要继续跑吗？", at: pTs(15), options: ["继续", "先停"], re: { entry: "p21", who: "你", text: "贴一下对比图表" } },
    { id: "p23", role: "user", text: "先停吧，**结论够清楚了**\n\n附件：\n/tmp/uploads/001-summary.png", at: pTs(10), re: { entry: "p22", who: "Calico", text: "图表已附上" } },

    // Thread 4: ends with Calico options that were ALREADY resolved/dismissed (not in sup.pending -> NO dot)
    { id: "p30", role: "user", text: "清理一下旧缓存脚本。", at: pTs(19) },
    { id: "p31", role: "calico", text: "找到 3 个废弃脚本。", at: pTs(17), re: { entry: "p30", who: "你", text: "清理一下旧缓存脚本。" } },
    { id: "p32", role: "calico", text: "要直接删除吗？", at: pTs(14), options: ["删除", "归档"], re: { entry: "p31", who: "Calico", text: "找到 3 个废弃脚本。" } },
  ];

  T.resetChat();
  T.setView("calico");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: popEntries,
    workers: [],
    pending: [
      { id: "p3", at: pTs(2), summary: "都验完了，要现在切 v0.2.71 发版吗？", options: ["直接发版", "再看看"] },
      { id: "p12", at: pTs(5), summary: "顺带发现一处重试阈值偏高", check: true },
    ],
  });
  T.renderSuper({ force: true });

  const popListHtml = getEl("#calico-threads-list").innerHTML;
  const popItems = popListHtml.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  assert.deepEqual(popItems.map((item) => item.match(/data-th-pick="([^"]*)"/)?.[1]).sort(),
    ["p1", "p10", "p20", "p30"], "each conversation has one row");

  const findPopItem = (rootId) => popItems.find((h) => h.includes('data-th-pick="' + rootId + '"')) || "";
  const item1 = findPopItem("p1");
  const item2 = findPopItem("p10");
  const item3 = findPopItem("p20");
  const item4 = findPopItem("p30");

  // Thread 1: stripped worker prefix + Calico preview + pending amber dot
  assert.ok(item1.includes('<div class="th-pop-title"'), "item1 has title");
  assert.ok(item1.includes(">未读自动定位与分割线 · 已准备就绪，等待确认发版</div>"), "item1 stripped worker prefix cleanly: " + item1);
  assert.ok(item1.includes('<div class="th-pop-preview" title="Calico：都验完了：四象限全绿，要现在切 v0.2.71 发版吗？">Calico：都验完了：四象限全绿，要现在切 v0.2.71 发版吗？</div>'), "item1 renders cleaned Calico latest-reply preview: " + item1);
  assert.ok(item1.includes("is-pending") && item1.includes('data-th-pending="1"') && item1.includes('class="th-pop-dot is-attn"'), "item1 shows pending amber dot for unresolved options");

  // Thread 2: check=true pending amber dot
  assert.ok(item2.includes("is-pending") && item2.includes('class="th-pop-dot is-attn"'), "item2 shows pending amber dot for unresolved check");
  assert.ok(item2.includes("Calico：顺带发现一处重试阈值偏高，你空了确认一眼。"), "item2 renders Calico check preview");

  // Thread 3: stripped worker prefix + settled non-urgent stays single-line (no 2nd-line preview) + idle dot (NO attn dot)
  assert.ok(item3.includes(">夜间基准评测 · 跑出结果了，P99 下降 22%</div>"), "item3 stripped worker prefix cleanly: " + item3);
  assert.ok(!item3.includes("th-pop-preview"), "settled non-urgent thread stays single-line without .th-pop-preview");
  assert.ok(!item3.includes("is-pending") && !item3.includes("is-attn") && item3.includes('class="th-pop-dot is-idle"'), "settled user-ended thread has hollow idle dot and NO pending attn dot");

  // Thread 4: dismissed/resolved options (absent from sup.pending) -> idle dot (NO attn dot)
  assert.ok(!item4.includes("is-pending") && !item4.includes("is-attn") && item4.includes('class="th-pop-dot is-idle"'), "resolved options thread absent from sup.pending has idle dot and NO pending attn dot");

  // 8c) Dismissing p12 immediately clears its pending amber dot in #calico-threads-list
  await T.dismissPending("p12");
  const afterDismissItems = (getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || []);
  const item2After = afterDismissItems.find((h) => h.includes('data-th-pick="p10"')) || "";
  assert.ok(!item2After.includes("is-pending") && !item2After.includes("is-attn"), "dismissing p12 immediately removes pending amber dot");

  // 8e) CSS contracts for symmetrical threads card dot alignment & forced-colors support
  assert.ok(appCss.includes(".th-pop-preview"), "CSS defines .th-pop-preview");
  assert.ok(appCss.includes(".th-pop-dot"), "CSS defines .th-pop-dot");
  assert.ok(appCss.includes(".th-pop-dot.is-attn") && appCss.includes(".th-pop-dot.is-idle"), "CSS defines uniform active/pending/idle dot styles");
  assert.ok(appCss.includes("@media (forced-colors: active)"), "CSS supports Forced Colors Mode for pending dot");

  // ─── 9. Universal focus drawer (1-msg & 2-msg), 0px scroll preservation, auto-quote & in-drawer quick options ───
  const fTs = (m) => new Date(now - m * 60000).toISOString();
  const focusEntries = [
    { id: "f1", role: "user", text: "单条消息：帮我看看缓存命中率为什么下降", at: fTs(20) },
    { id: "f2", role: "user", text: "两轮问答：接口超时阈值改成多少合适？", at: fTs(15) },
    { id: "f3", role: "calico", text: "建议改成 8 秒，配合指数退避。", at: fTs(14), re: { entry: "f2", who: "你", text: "两轮问答：接口超时阈值改成多少合适？" } },
    { id: "f4", role: "calico", text: "压测报告跑完了，要直接发版吗？", at: fTs(3), options: ["直接发版", "先留着"] },
  ];
  T.resetChat();
  T.setView("calico");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: focusEntries,
    workers: [],
    pending: [{ id: "f4", at: fTs(3), summary: "压测报告跑完了，要直接发版吗？", options: ["直接发版", "先留着"] }],
  });
  T.renderSuper({ force: true });

  // 9a) Open focus drawer on 1-msg standalone user entry f1 -> zero main-DOM rebuild & auto-quotes f1
  const mainEl9 = getEl("#super-thread");
  const sc9 = mainEl9.parentElement;
  sc9.scrollHeight = 1400;
  sc9.clientHeight = 500;
  sc9.scrollTop = 320; // mid-stream reading position (not at bottom)
  const writesBeforeF1 = innerWrites;
  T.openThreadDrawer("f1", "f1", "f1");
  assert.equal(innerWrites, writesBeforeF1, "opening 1-msg focus drawer must NOT rebuild #super-thread.innerHTML");
  assert.equal(T.getActiveThreadRoot(), "f1");
  assert.equal(getEl("#td-meta").textContent, "共 1 条消息");
  assert.ok(getEl("#td-target-text").innerHTML.includes("自动引用此消息"), "1-msg drawer target banner says 自动引用此消息");
  assert.ok(getEl("#td-list").innerHTML.includes("帮我看看缓存命中率为什么下降"), "1-msg content rendered inside drawer");

  // Send follow-up inside 1-msg focus drawer -> quotes f1, updates drawer to 2 msgs, does NOT yank main scrollTop to bottom!
  fetchCalls.length = 0;
  tdInput.value = "重点看热点 key 分布";
  tdInput.dispatch("input");
  tdComposer.requestSubmit();
  await settle();
  const focusSay1 = fetchCalls.find((c) => c.url === "/api/super/say");
  assert.ok(focusSay1, "1-msg focus drawer submitted /api/super/say");
  assert.equal(JSON.parse(focusSay1.body).re, "f1", "1-msg focus drawer reply automatically quotes root f1");
  assert.ok(sc9.scrollTop < 900, "sending inside focus drawer must not yank mid-scrolled main stream to bottom: scrollTop=" + sc9.scrollTop);
  assert.ok(getEl("#td-meta").textContent.includes("共 2 条消息"), "drawer seamlessly upgrades from 1 to 2 messages");

  // 9b) Open focus drawer on 2-msg Q&A via reply f3 -> resolves to root f2 and auto-chains onto latest f3
  T.openThreadDrawer("f2", "f3", "f3");
  assert.equal(T.getActiveThreadRoot(), "f2");
  assert.equal(getEl("#td-meta").textContent, "共 2 条消息");
  assert.ok(getEl("#td-target-text").innerHTML.includes("自动接续最新"), "2-msg drawer target banner says 自动接续最新");
  fetchCalls.length = 0;
  tdInput.value = "好的，就按 8 秒改";
  tdInput.dispatch("input");
  tdComposer.requestSubmit();
  await settle();
  const focusSay2 = fetchCalls.find((c) => c.url === "/api/super/say");
  assert.ok(focusSay2);
  assert.equal(JSON.parse(focusSay2.body).re, "f3", "2-msg focus drawer reply chains onto latest message f3");

  // 9c) Open focus drawer on standalone Calico pending-options entry f4 -> renders .reply-opts inside drawer
  T.openThreadDrawer("f4", "f4", "f4");
  assert.ok(getEl("#td-list").innerHTML.includes('class="reply-opts"') && getEl("#td-list").innerHTML.includes('data-opt="直接发版"'), "drawer renders quick-reply options for pending Calico message");
  T.closeThreadDrawer({ immediate: true });

  // ─── 10. Symmetrical 话题线 side card (活跃话题 collapsed 1-line + +N 历史 pill -> expanded 历史话题) ───
  const qTs = (m) => new Date(now - m * 60000).toISOString();
  const filterWorkers = [
    { name: "wk-run", kind: "codex", status: "working", pane_id: "w31:p1", task: "重构查询索引并补齐基准测试", created_at: qTs(42), origin_entry: "q1" },
    { name: "wk-blk", kind: "claude", status: "blocked", pane_id: "w32:p1", task: "任务目标（#t900）：修复登录态刷新回调", created_at: qTs(18) },
    { name: "wk-fin", kind: "claude", status: "done", pane_id: "w33:p1", task: "清理历史废弃脚本", created_at: qTs(40), report_at: qTs(12) },
  ];
  const filterAgents = [
    { pane_id: "w31:p1", name: "wk-run", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/app" },
    { pane_id: "w32:p1", name: "wk-blk", kind: "claude", status: "blocked", is_agent: true, cwd: "/tmp/app" },
    { pane_id: "w33:p1", name: "wk-fin", kind: "claude", status: "done", is_agent: true, cwd: "/tmp/app" },
    { pane_id: "w34:p1", name: "claude-1", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/web", topic: "首页暗色模式" },
  ];
  const filterEntries = [
    // T1: >=3 msgs + active working agent wk-run (NO pending buttons) -> in 活跃话题
    { id: "q1", role: "user", text: "帮我优化查询索引", at: qTs(42) },
    { id: "q2", role: "calico", text: "已派 wk-run（查询索引优化）去处理。", at: qTs(41), re: { entry: "q1", who: "你", text: "帮我优化查询索引" } },
    { id: "q3", role: "user", text: "注意兼容旧分页参数。", at: qTs(39), re: { entry: "q2", who: "Calico", text: "已派 wk-run" } },
    // T2: 2-msg Q&A + active blocked agent wk-blk (<3 msgs, active agent!) -> in 活跃话题
    { id: "q10", role: "user", text: "修一下登录态刷新问题", at: qTs(18) },
    { id: "q11", role: "calico", text: "交给 wk-blk 去排查了。", at: qTs(17), re: { entry: "q10", who: "你", text: "修一下登录态刷新问题" } },
    // T3: 1-msg standalone Calico with pending options -> in 活跃话题
    { id: "q20", role: "calico", text: "wk-fin 整理完旧脚本了，要直接删掉吗？", at: qTs(10), options: ["直接删", "先留档"] },
    // T4: >=3 msgs settled (>30m cooling window, no active worker, no pending) -> in folded 历史话题
    { id: "q30", role: "user", text: "明早提醒我看周报", at: qTs(50) },
    { id: "q31", role: "calico", text: "好的，设好了 09:00。", at: qTs(49), re: { entry: "q30", who: "你", text: "明早提醒我看周报" } },
    { id: "q32", role: "user", text: "谢谢。", at: qTs(48), re: { entry: "q31", who: "Calico", text: "好的，设好了 09:00。" } },
    // Casual 1-msg standalone (no worker, no pending) -> NOT in list
    { id: "q40", role: "user", text: "顺便记一句随手备忘", at: qTs(5) },
  ];
  T.resetChat();
  T.setState({ ok: true, agents: filterAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: filterEntries,
    workers: filterWorkers,
    pending: [{ id: "q20", at: qTs(10), summary: "wk-fin 整理完旧脚本了，要直接删掉吗？", options: ["直接删", "先留档"] }],
  });
  T.setView("calico");
  T.renderSuper({ force: true });

  assert.equal(getEl("#calico-threads-dot").hidden, false, "threads trigger shows pending dot when pending > 0");
  assert.equal(getEl("#np-threads-more").textContent, "+1 历史", "section-1 threads +N pill surfaces +1 历史 when historical threads exist");
  const thListHtml = getEl("#calico-threads-list").innerHTML;
  assert.ok(thListHtml.includes("历史话题"), "threads list includes foldable 历史话题 sub-section");
  assert.ok(thListHtml.includes('data-th-pick="q1"') && !thListHtml.includes("1 个在跑") && !thListHtml.includes("th-pop-meta"), "T1 drops redundant 3rd-line running-agent meta row");
  assert.ok(thListHtml.includes('data-th-pick="q10"') && !thListHtml.includes("Agent 等确认"), "T2 (2-msg blocked agent) included without redundant 3rd-line meta");
  const t3Row = (thListHtml.match(/<button[^>]*data-th-pick="q20"[\s\S]*?<\/button>/) || [""])[0];
  assert.ok(t3Row && !t3Row.includes("1 条消息") && !t3Row.includes("th-pop-meta"), "T3 (1-msg pending) drops filler 1 条消息 and redundant 3rd-line meta: " + t3Row);
  assert.ok(!thListHtml.includes("含分支") && !thListHtml.includes("1 条消息"), "threads list never renders 含分支 or 1 条消息 filler");
  assert.ok(thListHtml.includes('np-th-inactive-fold') && thListHtml.includes('data-th-pick="q30"'), "settled T4 lives inside foldable 历史话题 section");
  assert.ok(thListHtml.includes('data-th-inactive-toggle aria-expanded="false"') && thListHtml.includes('class="np-th-inactive-body" id="np-th-inactive-list" aria-hidden="true" inert'), "历史话题 defaults to collapsed inside expanded notebook");
  assert.ok(!thListHtml.includes('data-th-pick="q40"'), "casual 1-liner q40 stays out of threads list");

  // Clicking [data-th-inactive-toggle] toggles history section open/closed without toggling notesExpanded
  const histSec = makeEl("hist-sec");
  const histBody = makeEl("hist-body");
  histBody.inert = true;
  histSec._qs[".np-th-inactive-body"] = histBody;
  const histBtn = makeEl("hist-toggle");
  histBtn.closest = (sel) => (sel === "[data-th-inactive-toggle]" ? histBtn : (sel === ".np-th-sec-inactive" ? histSec : null));
  getEl("#calico-threads-list").dispatch("click", { target: histBtn });
  assert.equal(histSec.classList.contains("is-open"), true, "clicking 历史话题 toggle opens history list");
  assert.equal(histBtn.getAttribute("aria-expanded"), "true");
  assert.equal(histBody.inert, false);
  getEl("#calico-threads-list").dispatch("click", { target: histBtn });
  assert.equal(histSec.classList.contains("is-open"), false, "second click collapses history list again");
  assert.equal(histBtn.getAttribute("aria-expanded"), "false");
  assert.equal(histBody.inert, true);

  // Expand / collapse threads card via setThreadsExpanded without rebuilding DOM
  assert.equal(T.getThreadsExpanded(), false, "threads card starts collapsed");
  T.setThreadsExpanded(true);
  assert.equal(T.getThreadsExpanded(), true, "threads card expands cleanly");
  T.setThreadsExpanded(false);

  // When all workers finish and pending clears -> 0 active threads shows calm empty state + historical fold
  const settledWorkers = filterWorkers.map((w) => ({ ...w, status: "done" }));
  const settledAgents = filterAgents.map((a) => ({ ...a, status: "done" }));
  T.setState({ ok: true, agents: settledAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setSup({ router: { status: "idle", alive: true }, entries: filterEntries, workers: settledWorkers, pending: [] });
  T.renderSuper({ force: true });
  assert.equal(getEl("#calico-threads-dot").hidden, true, "pending dot hides when pending clears");
  assert.ok(getEl("#calico-threads-list").innerHTML.includes("暂无活跃话题"), "calm empty state rendered when 0 active threads");
  assert.equal(getEl("#np-threads-more").textContent, "+2 历史", "section-1 +N pill reflects 2 settled historical threads");

  // ─── 11. Left sidebar Agent card: 1-line human summary + direct topic drawer button ───
  // 11a) extractGoalFromTask takes the first clean readable body line (no brittle dictionary heuristics)
  assert.equal(
    T.extractGoalFromTask("找出 TestOrdersPagination 偶发失败的原因并修好").goal,
    "找出 TestOrdersPagination 偶发失败的原因并修好",
  );
  assert.equal(
    T.extractGoalFromTask("### 背景：核对上周巡检记录\n- **目标**：base/E65cbk12345\n\nLocal collaboration notes for worker foo:\n- stay local").goal,
    "背景：核对上周巡检记录",
    "WYSIWYG first readable line without promoting later raw-ID goal lines",
  );
  assert.equal(
    T.extractGoalFromTask("【登录态续签】修复移动端刷新掉登问题").goal,
    "【登录态续签】修复移动端刷新掉登问题",
  );

  // 11b) Sidebar renders 1-line summary + sibling .item-th-btn (never nested inside <a>)
  T.setState({ ok: true, agents: filterAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: filterEntries,
    workers: filterWorkers,
    pending: [{ id: "q20", at: qTs(10), summary: "wk-fin 整理完旧脚本了，要直接删掉吗？", options: ["直接删", "先留档"] }],
  });
  T.renderSide();

  const liveListHtml = getEl("#live-list").innerHTML;

  // wk-run: uniform 2-line card — line 2 prioritizes Chinese bracket topic "查询索引优化" (no 3rd meta line) + hover full description includes task goal & machine/path + linked topic q1
  assert.ok(liveListHtml.includes('class="sub item-sum"') && liveListHtml.includes(">查询索引优化</div>"), "wk-run displays Chinese bracket topic summary on unified line 2: " + liveListHtml);
  const wkRunItem = liveListHtml.match(/<li[^>]*>(?:(?!<\/li>)[\s\S])*w31%3Ap1(?:(?!<\/li>)[\s\S])*<\/li>/)?.[0] || "";
  assert.equal((wkRunItem.match(/class="sub(?:\s|")/g) || []).length, 1, "uniform 2-line card renders strictly 1 subtitle line (no 3-line cards): " + wkRunItem);
  assert.ok(liveListHtml.includes("查询索引优化 — 重构查询索引并补齐基准测试"), "wk-run hover tooltip combines topic and full task description");
  assert.ok(!liveListHtml.includes('class="item-th-btn"') && !liveListHtml.includes('class="item-close-btn"'), "sidebar rows stay minimal without hover thread or close mini-buttons");

  // wk-blk (blocked -> Plan A pinned top of #live-list): restrained amber row
  // with 等你确认 cue, extracts 任务目标 summary.
  const wkBlkItem = liveListHtml.match(/<li[^>]*>(?:(?!<\/li>)[\s\S])*w32%3Ap1(?:(?!<\/li>)[\s\S])*<\/li>/)?.[0] || "";
  assert.ok(wkBlkItem, "blocked wk-blk card rendered inside #live-list");
  assert.ok(/<a class="item[^"]*\bis-blocked\b"/.test(wkBlkItem), "blocked wk-blk row carries is-blocked class: " + wkBlkItem);
  assert.ok(wkBlkItem.includes('class="sub-attn"') && wkBlkItem.includes("等你确认"), "blocked wk-blk shows restrained 等你确认 cue: " + wkBlkItem);
  assert.ok(wkBlkItem.includes("修复登录态刷新回调"), "blocked wk-blk extracts explicit 任务目标 summary");
  // Plan A pinning: the blocked row's href precedes every stream row in #live-list.
  const blkHrefPos = liveListHtml.indexOf("w32%3Ap1");
  const runHrefPos = liveListHtml.indexOf("w31%3Ap1");
  const finHrefPos = liveListHtml.indexOf("w33%3Ap1");
  assert.ok(blkHrefPos >= 0 && runHrefPos > blkHrefPos && finHrefPos > blkHrefPos, "blocked wk-blk pinned before wk-run/wk-fin in #live-list");
  // The old standalone attention container is gone from the rendered sidebar.
  assert.equal(getEl("#attention").innerHTML, "", "removed #attention section no longer renders rows");

  // wk-fin: task summary stays visible while unread-done
  assert.ok(liveListHtml.includes("清理历史废弃脚本"), "wk-fin shows task summary");

  // claude-1 (non-worker whose label already IS its topic "首页暗色模式"): NO duplicate .item-sum and NO .item-th-btn
  const claude1Item = liveListHtml.match(/<li[^>]*>(?:(?!<\/li>)[\s\S])*w34%3Ap1(?:(?!<\/li>)[\s\S])*<\/li>/)?.[0] || "";
  assert.ok(claude1Item, "claude-1 card rendered");
  assert.ok(!claude1Item.includes('item-sum'), "non-worker agent whose title already equals topic must not duplicate .item-sum");
  assert.equal((claude1Item.match(/class="sub(?:\s|")/g) || []).length, 1, "non-worker card also renders strictly 1 subtitle line");
  assert.ok(!claude1Item.includes("data-agent-thread"), "unlinked agent must not render topic icon button");

  // 11c) openThreadFromAnywhere navigates from terminal view #/p/... to #/calico and opens target drawer
  T.setBooted(true);
  ctx.location.hash = "#/p/w31%3Ap1";
  T.route();
  assert.equal(T.getActiveThreadRoot(), null);
  T.openThreadFromAnywhere("q1", "q3");
  assert.equal(ctx.location.hash, "#/calico", "clicking agent topic button from terminal navigates to #/calico");
  T.route();
  assert.equal(T.getActiveThreadRoot(), "q1", "target topic drawer opens automatically after routing to #/calico");
  T.closeThreadDrawer({ immediate: true });

  // 11d) HTML & CSS contracts for new focus drawer, section-1 inline slash threads & uniform 2-line sidebar card
  assert.ok(!indexHtml.includes('id="calico-threads-tabs"') && indexHtml.includes('id="np-panel-threads"'), "index.html hosts threads inside section-1 #np-panel-threads with inline slash tabs");
  assert.ok(appCss.includes(".np-th-sec-inactive") && appCss.includes(".th-pop-empty"), "CSS defines symmetrical inactive threads section and empty state");
  assert.ok(appCss.includes(".item-wrap") && appCss.includes(".item-sum") && appCss.includes(".item-th-btn"), "CSS defines sidebar agent summary and corner topic icon button");
  assert.ok(appCss.includes("#v-calico .say .msg-acts:focus-within") && appCss.includes(".msg-acts button.focus-btn.active"), "CSS exposes hover actions on keyboard focus and highlights active focus-btn");

  // ─── 12. Same-Agent background reports auto-fold into origin dispatch topic thread (#t8526) ───
  const mTs = (m) => new Date(now - m * 60000).toISOString();
  const mergeWorkers = [
    { name: "ingest-batch-50m", kind: "codex", status: "working", pane_id: "w51:p1", task: "增量导入并校验 50m 数据批次", created_at: mTs(40), origin_entry: "m1" },
    { name: "nightly-audit", kind: "claude", status: "done", pane_id: "w52:p1", task: "定时巡检夜间任务并汇报异常", created_at: mTs(30) },
  ];
  const mergeAgents = [
    { pane_id: "w51:p1", name: "ingest-batch-50m", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/data" },
    { pane_id: "w52:p1", name: "nightly-audit", kind: "claude", status: "done", is_agent: true, cwd: "/tmp/data" },
  ];
  const mergeEntries = [
    // Scenario A: Human-Calico dispatch -> multiple separate worker trigger/event reports + follow-up
    { id: "m1", role: "user", text: "帮我跑一下 50m 增量导入并盯完校验。", at: mTs(42) },
    { id: "m2", role: "calico", text: "收到，已派 \x60ingest-batch-50m\x60（50m 增量导入）去执行。", at: mTs(41), re: { entry: "m1", who: "你", text: "帮我跑一下 50m 增量导入并盯完校验。" } },
    { id: "m_ev0", role: "event", ref: "ingest-batch-50m", tone: "spawn", text: "派出 ingest-batch-50m（codex）", at: mTs(40) },
    // Unrelated interleaved task
    { id: "m_other", role: "user", text: "顺手帮我查下明早日程。", at: mTs(36) },
    // Report #1 (via event entry + worker field; interleaved by another user message before Calico replies)
    { id: "m_ev1", role: "event", ref: "ingest-batch-50m", tone: "done", kind: "worker_report", hidden: true, text: "ingest-batch-50m 回报：阶段一完成 35%，无报错。", at: mTs(32) },
    { id: "m_inter1", role: "user", text: "另问一句：测试机磁盘够吗？", at: mTs(31.5) },
    { id: "m3", role: "calico", text: "进度更新：阶段一已完成 35%，目前吞吐正常。", at: mTs(31), re: { entry: "m_ev1", worker: "ingest-batch-50m", who: "ingest-batch-50m", text: "阶段一完成 35%，无报错。" } },
    // Human replies to report #1
    { id: "m4", role: "user", text: "好，继续盯到阶段二校验完。", at: mTs(29), re: { entry: "m3", who: "Calico", text: "进度更新：阶段一已完成 35%" } },
    // Report #2 (via trigger-style re with kind="trigger" & from="ingest-batch-50m", different event/trigger ID)
    { id: "m_ev2", role: "event", ref: "ingest-batch-50m", tone: "done", kind: "worker_report", hidden: true, text: "ingest-batch-50m 回报：阶段二校验全绿，等待切换。", at: mTs(15) },
    { id: "m_inter2", role: "calico", text: "磁盘还有 420G 富余。", at: mTs(14.5), re: { entry: "m_inter1", who: "你", text: "另问一句：测试机磁盘够吗？" } },
    { id: "m5", role: "calico", text: "全部跑完且校验全绿，要现在切流量吗？", at: mTs(14), options: ["立刻切换", "稍后再切"], re: { kind: "trigger", from: "ingest-batch-50m", entry: "m_ev2", who: "ingest-batch-50m", text: "阶段二校验全绿，等待切换。" } },

    // Scenario B: Timer/system-spawned worker (NO prior human-Calico dispatch) -> first report becomes root, second report folds in!
    { id: "n_ev1", role: "event", ref: "nightly-audit", tone: "done", kind: "worker_report", hidden: true, text: "nightly-audit 回报：第一波巡检发现 1 条慢查询。", at: mTs(25) },
    { id: "n1", role: "calico", text: "夜间巡检初报：发现 1 条慢查询，已继续复核。", at: mTs(24), re: { entry: "n_ev1", worker: "nightly-audit", who: "nightly-audit", text: "第一波巡检发现 1 条慢查询。" } },
    { id: "n_ev2", role: "event", ref: "nightly-audit", tone: "done", kind: "worker_report", hidden: true, text: "nightly-audit 回报：复核完毕，已确认是缓存冷启动。", at: mTs(10) },
    { id: "n2", role: "calico", text: "夜间巡检结项：确认是缓存冷启动，当前已恢复正常。", at: mTs(9), check: true, re: { entry: "n_ev2", worker: "nightly-audit", who: "nightly-audit", text: "复核完毕，已确认是缓存冷启动。" } },
    { id: "n3", role: "user", text: "收到，记进周报。", at: mTs(8), re: { entry: "n2", who: "Calico", text: "夜间巡检结项" } },
  ];

  T.resetChat();
  T.setState({ ok: true, agents: mergeAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: mergeEntries,
    workers: mergeWorkers,
    pending: [{ id: "m5", at: mTs(14), summary: "全部跑完且校验全绿，要现在切流量吗？", options: ["立刻切换", "稍后再切"] }],
  });
  T.setView("calico");
  T.renderSuper({ force: true });
  T.renderSide();

  const mergeInfo = T.computeReplyThreads(mergeEntries);
  // Scenario A: m1, m2, m3 (report #1), m4 (user reply), m5 (report #2) ALL fold into origin root m1!
  const thBatch = mergeInfo.threads.get("m1");
  assert.ok(thBatch, "dispatched worker lifecycle folds into origin root m1");
  assert.deepEqual(
    Array.from(thBatch.list, (x) => x.id),
    ["m1", "m2", "m3", "m4", "m5"],
    "m1..m5 share one chronological thread across multiple different worker report trigger IDs",
  );
  assert.equal(mergeInfo.allMsgToRoot.get("m3"), "m1");
  assert.equal(mergeInfo.allMsgToRoot.get("m4"), "m1");
  assert.equal(mergeInfo.allMsgToRoot.get("m5"), "m1");
  assert.equal(mergeInfo.allMsgToRoot.get("m_other"), "m_other", "unrelated message stays separate");

  // Scenario B: timer/system worker with no dispatch message -> first report n1 becomes root, n2 & n3 fold into n1!
  const thNightly = mergeInfo.threads.get("n1");
  assert.ok(thNightly, "timer-spawned worker reports fold into first report root n1");
  assert.deepEqual(
    Array.from(thNightly.list, (x) => x.id),
    ["n1", "n2", "n3"],
    "n1, n2 (second trigger report), and n3 (user follow-up) form one unified thread",
  );

  // Main stream suppresses raw worker-report system events and redundant top quote bars while keeping Calico's formal replies
  const mergeMainHtml = getEl("#super-thread").innerHTML;
  assert.ok(!mergeMainHtml.includes('data-goto="m_ev1"') && !mergeMainHtml.includes("阶段一完成 35%，无报错。"), "main stream hides raw report #1 event & redundant quote bar");
  assert.ok(!mergeMainHtml.includes('data-goto="m_ev2"') && !mergeMainHtml.includes("阶段二校验全绿，等待切换。"), "main stream hides raw report #2 event & redundant quote bar");
  assert.ok(mergeMainHtml.includes("进度更新：阶段一已完成 35%") && mergeMainHtml.includes("全部跑完且校验全绿"), "main stream keeps Calico formal replies");

  // Sidebar Agent card links directly to full lifecycle origin root (m1 for ingest-batch-50m, n1 for nightly-audit)
  const mergeWtMap = T.computeWorkerThreadMap(mergeInfo, mergeEntries);
  assert.equal(mergeWtMap.get("ingest-batch-50m")?.rootId, "m1", "sidebar links ingest-batch-50m to full lifecycle root m1");
  assert.equal(mergeWtMap.get("nightly-audit")?.rootId, "n1", "sidebar links nightly-audit to first report root n1");

  // Opening drawer for m1 displays full chronology WITH preserved worker-report quote bars inside drawer!
  T.openThreadDrawer("m1", "m5", "m5");
  const mergeDrawerHtml = getEl("#td-list").innerHTML;
  assert.ok(mergeDrawerHtml.includes("帮我跑一下 50m 增量导入"), "drawer starts with original human dispatch");
  assert.ok(mergeDrawerHtml.includes("阶段一完成 35%，无报错。") && mergeDrawerHtml.includes("进度更新：阶段一已完成 35%"), "drawer preserves report #1 quote bar and body");
  assert.ok(mergeDrawerHtml.includes("阶段二校验全绿，等待切换。") && mergeDrawerHtml.includes("全部跑完且校验全绿"), "drawer preserves report #2 quote bar and body");
  assert.ok(mergeDrawerHtml.includes('data-opt="立刻切换"'), "drawer exposes latest pending decision options");
  T.closeThreadDrawer({ immediate: true });

  // ─── 13. Memoization, cache invalidation & zero spurious DOM writes on unchanged refreshes ───
  const infoMemo1 = T.computeReplyThreads(mergeEntries);
  const infoMemo2 = T.computeReplyThreads(mergeEntries);
  assert.equal(infoMemo1, infoMemo2, "computeReplyThreads returns memoized result for identical entries & workers");
  const wtMemo1 = T.computeWorkerThreadMap(null, mergeEntries);
  const wtMemo2 = T.computeWorkerThreadMap(null, mergeEntries);
  assert.equal(wtMemo1, wtMemo2, "computeWorkerThreadMap returns memoized map when state is unchanged");

  // Mutating worker status invalidates computeWorkerThreadMap cleanly (never serves stale state)
  const flippedWorkers = mergeWorkers.map((w) => w.name === "ingest-batch-50m" ? { ...w, status: "done", ended: true } : w);
  T.setSup({
    router: { status: "idle", alive: true },
    entries: mergeEntries,
    workers: flippedWorkers,
    pending: [{ id: "m5", at: mTs(14), summary: "全部跑完且校验全绿，要现在切流量吗？", options: ["立刻切换", "稍后再切"] }],
  });
  const wtAfterFlip = T.computeWorkerThreadMap(null, mergeEntries);
  assert.notEqual(wtAfterFlip, wtMemo1, "worker status change invalidates computeWorkerThreadMap cache");

  // Idle renderSide() + renderSuper() after priming must produce ZERO innerHTML writes on sidebar & main containers
  T.renderSide();
  T.renderSuper();
  const trackWrites = (sel) => {
    const el = getEl(sel);
    let count = 0;
    let val = el.innerHTML;
    Object.defineProperty(el, "innerHTML", {
      get() { return val; },
      set(v) { count++; val = v; },
      configurable: true,
    });
    return () => count;
  };
  const liveWrites = trackWrites("#live-list");
  const recentWrites = trackWrites("#recent-list");
  const pendListWrites = trackWrites("#pending-list");
  const mainWritesBefore = innerWrites;
  for (let i = 0; i < 5; i++) {
    T.renderSide();
    T.renderSuper();
  }
  assert.equal(liveWrites(), 0, "idle renderSide() must not rewrite #live-list.innerHTML");
  assert.equal(recentWrites(), 0, "idle renderSide() must not rewrite #recent-list.innerHTML");
  assert.equal(pendListWrites(), 0, "idle renderSuper() must not rewrite collapsed #pending-list.innerHTML");
  assert.equal(innerWrites, mainWritesBefore, "idle renderSuper() must not rewrite #super-thread.innerHTML");

  // Running session list: collapsible <details id="live-group">, default first 8 rows + "展开其余 N 个 / 收起",
  // and deep-link auto-expand when selecting a session beyond the first 8.
  const pagedAgents = Array.from({ length: 17 }, (_, i) => ({
    ...sampleAgents[0], pane_id: "page-" + i, name: "agent-" + i,
  }));
  const updateAgents = (agents) => {
    T.setState({ ok: true, agents, shells: [] });
    T.renderSide();
  };
  const liveRows = () => [...getEl("#live-list").innerHTML.matchAll(/href="#\/p\/page-(\d+)"/g)].map((m) => Number(m[1]));
  const clickLiveMore = () => getEl("#live-list").dispatch("click", {
    target: { closest: (sel) => sel === "[data-act=live-more]" ? {} : null },
    preventDefault() {},
  });
  updateAgents(pagedAgents);
  assert.deepEqual(liveRows(), [0, 1, 2, 3, 4, 5, 6, 7]);
  assert.equal(getEl("#live-count").textContent, "17 个在跑", "all running omits redundant total prefix");
  assert.match(getEl("#live-list").innerHTML, /展开其余 9 个/);
  clickLiveMore();
  T.renderSide();
  assert.deepEqual(liveRows(), Array.from({ length: 17 }, (_, i) => i));
  assert.match(getEl("#live-list").innerHTML, />收起</);
  clickLiveMore();
  assert.deepEqual(liveRows(), [0, 1, 2, 3, 4, 5, 6, 7]);
  assert.match(getEl("#live-list").innerHTML, /展开其余 9 个/);
  // Deep link to item #12 while group is collapsed and folded: auto-opens group and expands list once.
  getEl("#live-group").open = false;
  ctx.location.hash = "#/p/page-12";
  T.route();
  updateAgents(pagedAgents);
  assert.equal(getEl("#live-group").open, true, "deep link should open collapsed #live-group");
  assert.deepEqual(liveRows(), Array.from({ length: 17 }, (_, i) => i));
  // User can still fold back; active session #12 stays visible while others collapse.
  clickLiveMore();
  assert.deepEqual(liveRows(), [0, 1, 2, 3, 4, 5, 6, 7, 12]);
  assert.match(getEl("#live-list").innerHTML, /展开其余 8 个/);
  ctx.location.hash = "#/calico";
  T.route();
  updateAgents(pagedAgents.slice(0, 8));
  assert.equal(getEl("#live-count").textContent, "8 个在跑");
  assert.doesNotMatch(getEl("#live-list").innerHTML, /live-more/);
  // #live-count concise states: partially running ("busy/total 在跑") and all idle ("total").
  updateAgents([
    { ...sampleAgents[0], pane_id: "mix-0", name: "mix-0", status: "working" },
    { ...sampleAgents[0], pane_id: "mix-1", name: "mix-1", status: "starting" },
    { ...sampleAgents[0], pane_id: "mix-2", name: "mix-2", status: "done" },
    { ...sampleAgents[0], pane_id: "mix-3", name: "mix-3", status: "idle" },
  ]);
  assert.equal(getEl("#live-count").textContent, "2/4 在跑");
  updateAgents([
    { ...sampleAgents[0], pane_id: "idle-0", name: "idle-0", status: "done" },
    { ...sampleAgents[0], pane_id: "idle-1", name: "idle-1", status: "idle" },
    { ...sampleAgents[0], pane_id: "idle-2", name: "idle-2", status: "unknown" },
  ]);
  assert.equal(getEl("#live-count").textContent, "3");
  updateAgents([]);
  assert.equal(getEl("#live-count").textContent, "");
  assert.match(getEl("#live-list").innerHTML, /empty-hint/);

  // ─── 14. Thread title short-ack skipping, short-clause continuation, & sibling branch visual break ───
  // 14a) Chinese & English short acknowledgments / greetings skipped when substantive text follows
  assert.equal(
    T.threadTitleFromText("收到！渠道侧 \x60/calico\x60 触发已实时接通，下一步准备验收。"),
    "渠道侧 /calico 触发已实时接通，下一步准备验收",
    "Chinese short ack prefix before exclamation skipped",
  );
  assert.equal(
    T.threadTitleFromText("好的，把话题抽屉的兄弟分支隔断一起优化。"),
    "把话题抽屉的兄弟分支隔断一起优化",
    "Chinese short ack prefix before comma skipped",
  );
  assert.equal(
    T.threadTitleFromText("明白。明天补齐四象限验收截图。"),
    "明天补齐四象限验收截图",
    "Chinese short ack prefix before period skipped",
  );
  assert.equal(
    T.threadTitleFromText("收到！👍 夜间定时任务日志已恢复正常。"),
    "夜间定时任务日志已恢复正常",
    "Chinese short ack with trailing emoji skipped",
  );
  assert.equal(
    T.threadTitleFromText("收到，好的！先把边界单测补齐。"),
    "先把边界单测补齐",
    "chained Chinese short ack prefixes skipped",
  );
  assert.equal(
    T.threadTitleFromText("收到！\n渠道侧 /calico 触发已实时接通，准备进入验收阶段。"),
    "渠道侧 /calico 触发已实时接通，准备进入验收阶段",
    "multi-line Chinese ack line skipped in favor of line 2",
  );
  assert.equal(
    T.threadTitleFromText("嗯嗯，收到！\n明天上午一起回归抽屉交互。"),
    "明天上午一起回归抽屉交互",
    "multi-line chained Chinese ack line skipped",
  );
  assert.equal(
    T.threadTitleFromText("收到！feat-drawer-ux（抽屉分支视觉隔断）已完成单测。"),
    "抽屉分支视觉隔断 · 已完成单测",
    "short ack stripped before worker-topic prefix extraction",
  );
  assert.equal(
    T.threadTitleFromText("OK! Fix the thread drawer branch divider."),
    "Fix the thread drawer branch divider",
    "English OK! ack prefix skipped",
  );
  assert.equal(
    T.threadTitleFromText("Got it. The build pipeline passed after clearing cache."),
    "The build pipeline passed after clearing cache",
    "English Got it. ack prefix skipped",
  );
  assert.equal(
    T.threadTitleFromText("Sure! Here is the migration plan for v0.3.27."),
    "Here is the migration plan for v0.3.27",
    "English Sure! skipped and version dots preserved",
  );
  assert.equal(
    T.threadTitleFromText("Hi, quick question about the retry backoff policy."),
    "quick question about the retry backoff policy",
    "English greeting before comma skipped",
  );
  assert.equal(
    T.threadTitleFromText("Thanks! The memory leak patch is ready for review."),
    "The memory leak patch is ready for review",
    "English Thanks! skipped",
  );
  assert.equal(
    T.threadTitleFromText("Got it!\nNext step is verifying dark mode contrast."),
    "Next step is verifying dark mode contrast",
    "multi-line English ack line skipped",
  );

  // 14b) Contrast conjunctions & real words NOT falsely stripped
  assert.equal(
    T.threadTitleFromText("可以，但需要先测移动端兼容性。"),
    "可以，但需要先测移动端兼容性",
    "soft-comma ack before contrast conjunction preserved",
  );
  assert.equal(
    T.threadTitleFromText("Sure, but we should keep backward compatibility."),
    "Sure, but we should keep backward compatibility",
    "English soft-comma ack before contrast conjunction preserved",
  );
  assert.equal(
    T.threadTitleFromText("好的设计应该保持极简"),
    "好的设计应该保持极简",
    "non-delimited Chinese adjective phrase preserved",
  );
  assert.equal(
    T.threadTitleFromText("收到通知后立刻触发告警"),
    "收到通知后立刻触发告警",
    "non-delimited Chinese verb-object phrase preserved",
  );
  assert.equal(
    T.threadTitleFromText("Hi-DPI scaling looks blurry on external monitors."),
    "Hi-DPI scaling looks blurry on external monitors",
    "hyphenated English compound word preserved",
  );
  assert.equal(
    T.threadTitleFromText("ok.js has a syntax error on line 12"),
    "ok.js has a syntax error on line 12",
    "filename starting with ok. preserved",
  );

  // 14c) Non-ack short clauses continue past first punctuation; standalone acks stay preserved
  assert.equal(
    T.threadTitleFromText("P0！线上服务延迟突增排查。详情看日志"),
    "P0！线上服务延迟突增排查",
    "short non-ack prefix continues into next sentence",
  );
  assert.equal(
    T.threadTitleFromText("注意！升级前请先备份配置。否则可能覆盖"),
    "注意！升级前请先备份配置",
    "short Chinese warning prefix continues into next sentence",
  );
  assert.equal(
    T.threadTitleFromText("Done! The build passed and artifacts are ready. Ready to ship."),
    "Done! The build passed and artifacts are ready",
    "short English status prefix continues into next sentence",
  );
  assert.equal(
    T.threadTitleFromText("P0！\n线上接口延迟突增排查。"),
    "P0！线上接口延迟突增排查",
    "multi-line short non-ack prefix joins line 2",
  );
  assert.equal(T.threadTitleFromText("收到！"), "收到", "standalone Chinese ack preserved");
  assert.equal(T.threadTitleFromText("好的"), "好的", "standalone Chinese ack without punctuation preserved");
  assert.equal(T.threadTitleFromText("OK!"), "OK", "standalone English ack preserved");
  assert.equal(T.threadTitleFromText("收到，好的！"), "好的", "chained standalone acks stay non-empty");

  // 14d) Visual-width clipping (~28 CJK / ~48 ASCII) with clean word boundaries
  const longZhTitle = T.threadTitleFromText("收到！今天上午把话题抽屉的标题截断与兄弟分支隔断一起优化并完成全部回归验证。");
  assert.ok(longZhTitle.startsWith("今天上午把话题抽屉的标题截断"), "long Chinese title skips ack: " + longZhTitle);
  assert.ok(longZhTitle.endsWith("…"), "long Chinese title clips with ellipsis: " + longZhTitle);
  assert.ok(longZhTitle.length >= 22 && longZhTitle.length <= 29, "long Chinese title clipped to ~20-28 chars: " + longZhTitle);

  const longEnTitle = T.threadTitleFromText("OK! The new thread drawer branch divider needs thorough visual verification across desktop and mobile.");
  assert.ok(longEnTitle.startsWith("The new thread drawer branch divider"), "long English title skips ack: " + longEnTitle);
  assert.ok(longEnTitle.endsWith("…") && !longEnTitle.endsWith("th…") && !longEnTitle.endsWith("tho…"), "long English title avoids ugly mid-word slice: " + longEnTitle);
  assert.ok(longEnTitle.length <= 50, "long English title capped cleanly: " + longEnTitle);

  // 14e) 9-message sibling-branch thread: title, fullTitle, branch breaks, and CSS contracts
  const bTs = (m) => new Date(now - m * 60000).toISOString();
  const siblingEntries = [
    { id: "sb0", role: "user", text: "收到！渠道侧 \x60/calico\x60 触发已实时接通，准备推进下一步验收。", at: bTs(20) },
    { id: "sb1", role: "calico", text: "太好了，目前有两个方向可以并行看：A. 标题截取优化；B. 分支隔断样式。", at: bTs(19), re: { entry: "sb0", who: "你", text: "收到！" } },
    { id: "sb2", role: "user", text: "先看分支 A：标题截取逻辑怎么处理短词？", at: bTs(18), re: { entry: "sb1", who: "Calico", text: "太好了" } },
    { id: "sb3", role: "calico", text: "遇到短确认前缀直接跳过，继续保留后续正文到合理长度。", at: bTs(17), re: { entry: "sb2", who: "你", text: "先看分支 A" } },
    { id: "sb4", role: "user", text: "可以", at: bTs(16), re: { entry: "sb3", who: "Calico", text: "遇到短确认前缀" } },
    { id: "sb5", role: "user", text: "再看分支 B：同一父消息分出两条兄弟分支时，左侧竖线怎么断开？", at: bTs(15), re: { entry: "sb1", who: "Calico", text: "太好了" } },
    { id: "sb6", role: "calico", text: "紧邻两条消息发生分支切换时断开左侧竖线，并加上轻量隔断与分支起点标记。", at: bTs(14), re: { entry: "sb5", who: "你", text: "再看分支 B" } },
    { id: "sb7", role: "user", text: "回到分支 A 补充一句：英文的 Got it 和 Sure 也一并覆盖。", at: bTs(13), re: { entry: "sb4", who: "你", text: "可以" } },
    { id: "sb8", role: "calico", text: "没问题，中英文短词前缀和边界单测会一起补齐。", at: bTs(12), re: { entry: "sb7", who: "你", text: "回到分支 A" } },
  ];
  T.resetChat();
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries: siblingEntries, workers: [] });
  T.renderSuper({ force: true });
  T.openThreadDrawer("sb0", "sb8", "sb8");
  assert.equal(
    getEl("#td-title").textContent,
    "渠道侧 /calico 触发已实时接通，准备推进下一步验收",
    "drawer title skips leading 收到！ and expresses real topic",
  );
  assert.ok(
    getEl("#td-meta").textContent.includes("共 9 条消息") && getEl("#td-meta").textContent.includes("含 2 处分支"),
    "drawer meta reports 9 messages and 2 branch switches",
  );
  const sbHtml = getEl("#td-list").innerHTML;
  const branchArticles = [...sbHtml.matchAll(/<article class="td-node is-branch" data-td-id="([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(branchArticles, ["sb5", "sb7"], "ONLY branch-switch nodes sb5 and sb7 receive .is-branch");
  const breakCount = (sbHtml.match(/class="td-branch-break"/g) || []).length;
  const nodeMarkCount = (sbHtml.match(/class="td-branch-node"/g) || []).length;
  const ruleCount = (sbHtml.match(/class="td-branch-rule"/g) || []).length;
  assert.equal(breakCount, 2, "exactly 2 .td-branch-break separators rendered");
  assert.equal(nodeMarkCount, 2, "exactly 2 .td-branch-node origin rings rendered");
  assert.equal(ruleCount, 2, "exactly 2 .td-branch-rule dashed hairlines rendered");
  assert.ok(sbHtml.includes('data-jump-drawer="sb1"') && sbHtml.includes('data-jump-drawer="sb4"'), "both sibling branch switches render parent jump links");
  T.closeThreadDrawer({ immediate: true });

  // Multi-line ack root thread computes meaningful title AND complete fullTitle tooltip
  const mlEntries = [
    { id: "ml0", role: "user", text: "收到！\n抽屉兄弟分支视觉隔断已确认上线方案。", at: bTs(6) },
    { id: "ml1", role: "calico", text: "好的，这就开始实现并补齐单测。", at: bTs(5), re: { entry: "ml0", who: "你", text: "收到！" } },
    { id: "ml2", role: "user", text: "做完一起做四象限实机验收。", at: bTs(4), re: { entry: "ml1", who: "Calico", text: "好的" } },
  ];
  const mlInfo = T.computeReplyThreads(mlEntries);
  const mlTh = mlInfo.threads.get("ml0");
  assert.equal(mlTh.title, "抽屉兄弟分支视觉隔断已确认上线方案", "multi-line ack root thread derives title from line 2");
  assert.ok(mlTh.fullTitle.includes("抽屉兄弟分支视觉隔断已确认上线方案"), "multi-line ack root thread fullTitle keeps substantive line 2");

  // 14f) CSS contracts for branch-switch rail break & paint-containment safety
  assert.ok(
    appCss.includes(".td-node:not(:last-child):not(:has(+ .td-node.is-branch)) .td-rail::after"),
    "CSS breaks vertical rail strictly before any .td-node.is-branch via :has() without mutating prior DOM nodes",
  );
  assert.ok(
    appCss.includes(".td-branch-break {") && appCss.includes(".td-branch-node {") && appCss.includes(".td-branch-rule {"),
    "CSS defines .td-branch-break, .td-branch-node, and .td-branch-rule",
  );
  assert.ok(
    !appCss.includes(".td-node.is-branch .td-content { padding-left: 10px; border-left: 1.5px solid var(--line-2); }"),
    "removed legacy double-line border-left on .td-node.is-branch .td-content so branch blocks align cleanly",
  );

  // ─── 15. Topic list summary preview sanitization, redundancy suppression & slim meta ───
  // 15c) Rendered topic rows: zero 含分支 / 1 条消息, preview suppressed when empty or redundant, slim meta aligned
  const sTs = (m) => new Date(now - m * 60000).toISOString();
  const sumWorkers = [
    { name: "wk-solo", kind: "codex", status: "working", pane_id: "w81:p1", task: "验证单条运行话题", created_at: sTs(8), topic: "缓存预热" },
  ];
  const sumAgents = [
    { pane_id: "w81:p1", name: "wk-solo", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/app", topic: "缓存预热" },
  ];
  const sumEntries = [
    // S1: multi-branch thread (branchCount > 0) with useful latest summary -> NO 含分支, shows preview + 3 条回复
    { id: "sm1", role: "user", text: "帮我排查首页慢查询。", at: sTs(30) },
    { id: "sm2", role: "calico", text: "初步定位到缺索引。", at: sTs(29), re: { entry: "sm1", who: "你", text: "帮我排查首页慢查询。" } },
    { id: "sm3", role: "user", text: "顺便看下缓存命中率。", at: sTs(28), re: { entry: "sm1", who: "你", text: "帮我排查首页慢查询。" } },
    { id: "sm4", role: "calico", text: "命中率 94%，已在 \x60~/code/api/internal/cache/index.go:45\x60 补上复合索引。", at: sTs(2), options: ["合入", "再等等"], re: { entry: "sm3", who: "你", text: "顺便看下缓存命中率。" } },

    // S2: multi-turn thread whose latest reply only repeats title -> NO .th-pop-preview element rendered
    { id: "sd1", role: "user", text: "修复登录态刷新回调", at: sTs(25) },
    { id: "sd2", role: "calico", text: "正在定位竞态原因。", at: sTs(24), re: { entry: "sd1", who: "你", text: "修复登录态刷新回调" } },
    { id: "sd3", role: "calico", text: "好的，修复登录态刷新回调。", at: sTs(4), check: true, re: { entry: "sd2", who: "Calico", text: "正在定位竞态原因。" } },

    // S3: multi-turn thread whose latest reply is pure punctuation/code -> NO .th-pop-preview element rendered
    { id: "sp1", role: "user", text: "给导出接口补个基准脚本", at: sTs(22) },
    { id: "sp2", role: "calico", text: "好的，马上写。", at: sTs(21), re: { entry: "sp1", who: "你", text: "给导出接口补个基准脚本" } },
    { id: "sp3", role: "calico", text: "\x60\x60\x60sh\ngo test -bench=.\n\x60\x60\x60", at: sTs(6), check: true, re: { entry: "sp2", who: "Calico", text: "好的，马上写。" } },

    // S4: 1-msg topic WITH explicit topic + running worker (replyCount === 0) -> shows non-redundant root preview + 1 个在跑 (NO 1 条消息)
    { id: "ss1", role: "calico", topic: "缓存预热", text: "已派 wk-solo 跑预热脚本，预计 3 分钟出结果。", at: sTs(3) },

    // S5: 1-msg topic WITH explicit topic whose body === topic -> NO .th-pop-preview + time-only meta (NO 1 条消息)
    { id: "st1", role: "calico", topic: "清理旧快照", text: "清理旧快照？", at: sTs(1), options: ["清理", "保留"] },
  ];
  T.resetChat();
  T.setState({ ok: true, agents: sumAgents, shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: sumEntries,
    workers: sumWorkers,
    pending: [
      { id: "sm4", at: sTs(2), summary: "补上复合索引", options: ["合入", "再等等"] },
      { id: "sd3", at: sTs(4), summary: "修复登录态刷新回调", check: true },
      { id: "sp3", at: sTs(6), summary: "基准脚本", check: true },
      { id: "st1", at: sTs(1), summary: "清理旧快照？", options: ["清理", "保留"] },
    ],
  });
  T.setView("calico");
  T.renderSuper({ force: true });

  const sumHtml = getEl("#calico-threads-list").innerHTML;
  assert.ok(!sumHtml.includes("含分支"), "branched thread list must never contain 含分支");
  assert.ok(!sumHtml.includes("1 条消息"), "single-message threads must never contain 1 条消息");

  const getSumRow = (id) => (sumHtml.match(new RegExp('<button[^>]*data-th-pick="' + id + '"[\\s\\S]*?<\\/button>')) || [""])[0];
  const rowS1 = getSumRow("sm1");
  const rowS2 = getSumRow("sd1");
  const rowS3 = getSumRow("sp1");
  const rowS4 = getSumRow("ss1");
  const rowS5 = getSumRow("st1");

  assert.ok(rowS1.includes('<div class="np-fold" style="--stagger: 35ms"><div class="np-fold-inner"><div class="th-pop-preview"') && rowS1.includes("Calico：命中率 94%，已在 index.go 补上复合索引。"), "S1 wraps latest preview in .np-fold (hidden in compact, shown when expanded): " + rowS1);
  assert.ok(!rowS1.includes("th-pop-meta") && !rowS1.includes("含分支"), "S1 omits redundant 3rd-line meta and 含分支: " + rowS1);
  assert.ok(!rowS2.includes("th-pop-preview"), "S2 suppresses redundant preview matching title (no empty placeholder): " + rowS2);
  assert.ok(!rowS3.includes("th-pop-preview"), "S3 suppresses code-only preview (no empty placeholder): " + rowS3);
  assert.ok(!rowS4.includes("th-pop-preview"), "S4 calm non-pending running thread stays single-line without .th-pop-preview: " + rowS4);
  assert.ok(!rowS4.includes("1 个在跑") && !rowS4.includes("1 条消息") && !rowS4.includes("th-pop-meta"), "S4 omits redundant 1 个在跑 third line: " + rowS4);
  assert.ok(!rowS5.includes("th-pop-preview") && !rowS5.includes("th-pop-meta"), "S5 suppresses redundant root preview and renders clean single-line title without meta row: " + rowS5);

  // 15d) Dynamic language switch invalidates thread preview speaker prefix (You： <-> 你：)
  const langEntries = [
    { id: "lg1", role: "calico", text: "准备好了，可以切版吗？", at: sTs(5) },
    { id: "lg2", role: "user", text: "可以，先发灰度环境。", at: sTs(4), re: { entry: "lg1", who: "Calico", text: "准备好了" } },
    { id: "lg3", role: "user", text: "顺便盯一下错误率。", at: sTs(3), re: { entry: "lg2", who: "你", text: "可以，先发灰度环境。" } },
  ];
  let mockLang = "en";
  ctx.CalicoI18n = {
    getLang: () => mockLang,
    locale: () => (mockLang === "en" ? "en-US" : "zh-CN"),
    t: (k, vars, zh) => {
      if (mockLang === "en") {
        if (k === "common.you") return "You";
        if (k === "calico.repliesCount") return (vars?.n ?? "") + " replies";
        if (k === "side.liveAllRunning") return (vars?.n ?? "") + " running";
      }
      return zh || k;
    },
  };
  try {
    assert.equal(T.computeReplyThreads(langEntries).threads.get("lg1").preview, "You：顺便盯一下错误率。", "en computeReplyThreads uses You： prefix");
    T.renderSuper({ force: true });
    const enSumHtml = getEl("#calico-threads-list").innerHTML;
    assert.ok(!enSumHtml.includes("branched") && !enSumHtml.includes("1 message"), "en threads list omits branched and 1 message filler: " + enSumHtml);
    mockLang = "zh";
    assert.equal(T.computeReplyThreads(langEntries).threads.get("lg1").preview, "你：顺便盯一下错误率。", "switching to zh invalidates thread cache and updates prefix to 你：");
  } finally {
    delete ctx.CalicoI18n;
  }

  // 15e) CSS contracts for visible single-line .th-pop-preview & default-collapsed .np-th-inactive-body disclosure
  const previewBlock = (appCss.match(/\.th-pop-preview\s*\{[^}]*\}/) || [""])[0];
  assert.ok(previewBlock.includes("display: block;") && !previewBlock.includes("display: none"), ".th-pop-preview is visible (display: block)");
  assert.ok(previewBlock.includes("padding-left: 17px;") && previewBlock.includes("white-space: nowrap;") && previewBlock.includes("overflow: hidden;") && previewBlock.includes("text-overflow: ellipsis;"), ".th-pop-preview aligns with title left edge and truncates cleanly on one line");
  assert.ok(appCss.includes(".np-th-inactive-toggle") && appCss.includes(".np-th-inactive-body") && appCss.includes(".np-th-sec-inactive.is-open .np-th-inactive-body"), "CSS defines default-collapsed history threads disclosure");

  console.log("OK: all reply-thread, focus-drawer, filter, agent-card, worker-fold, memoization, settings, and notification JS tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, "", jsTest, root)
	if err != nil {
		t.Fatalf("node JS test failed: %v\n%s", err, string(out))
	}
}
