package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"
)

func TestCleanOptionsLongChineseAndCap(t *testing.T) {
	t.Parallel()
	longCN := "先按样例表（1,020w）跑完增量核验，你顺手提 256G 升配申请后再灌全量并补齐回归单测与监控看板检查"
	if len(longCN) <= 80 {
		t.Fatalf("test fixture must exceed legacy 80-byte clip limit, got %d bytes", len(longCN))
	}
	secondCN := "先只做本地离线验证，等下周窗口再切全量回刷并同步更新文档与定时任务配置（不改线上基线）"
	multiline := "  第一段说明\n  第二段补充\t带制表符  "

	got := cleanOptions([]string{longCN, secondCN, multiline})
	want := []string{longCN, secondCN, "第一段说明 第二段补充 带制表符"}
	if !slices.Equal(got, want) {
		t.Fatalf("cleanOptions mismatch:\n got = %#v\nwant = %#v", got, want)
	}
	for _, opt := range got {
		if strings.Contains(opt, "…") || strings.HasSuffix(opt, "...") {
			t.Fatalf("unexpected ellipsis in cleaned option: %q", opt)
		}
	}

	// Abuse-length option is capped at maxReplyOptionRunes without appending "…".
	huge := strings.Repeat("中", maxReplyOptionRunes+60)
	capped := cleanOptions([]string{huge})
	if len(capped) != 1 {
		t.Fatalf("capped len = %d, want 1", len(capped))
	}
	if !utf8.ValidString(capped[0]) {
		t.Fatalf("capped option is not valid UTF-8")
	}
	if gotRunes := utf8.RuneCountInString(capped[0]); gotRunes != maxReplyOptionRunes {
		t.Fatalf("capped rune count = %d, want %d", gotRunes, maxReplyOptionRunes)
	}
	if strings.Contains(capped[0], "…") {
		t.Fatalf("capped option must not append ellipsis: %q", capped[0])
	}

	// Full API + Pending + SQLite persistence round-trip preserves long Chinese options intact.
	sp, db, call := newPendingTestEnv(t)
	rec := call("POST", "/api/super/reply", map[string]any{
		"text":    "下一步怎么推进？",
		"options": []string{longCN, secondCN},
	})
	if rec.Code != 200 {
		t.Fatalf("reply status = %d: %s", rec.Code, rec.Body.String())
	}
	var replyOut struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &replyOut); err != nil {
		t.Fatal(err)
	}

	snapRec := call("GET", "/api/super", nil)
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 1 || !slices.Equal(snap.Entries[0].Options, []string{longCN, secondCN}) {
		t.Fatalf("snapshot entries options = %#v", snap.Entries)
	}
	if len(snap.Pending) != 1 || !slices.Equal(snap.Pending[0].Options, []string{longCN, secondCN}) {
		t.Fatalf("snapshot pending options = %#v", snap.Pending)
	}

	// Clicking the long option sends the full text verbatim without ellipsis.
	sayRec := call("POST", "/api/super/say", map[string]any{
		"text":          longCN,
		"re":            replyOut.Entry,
		"client_msg_id": "opt-click-1",
	})
	if sayRec.Code != 200 {
		t.Fatalf("say status = %d: %s", sayRec.Code, sayRec.Body.String())
	}

	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Entries) != 2 {
		t.Fatalf("reloaded entries = %d, want 2", len(reloaded.Entries))
	}
	if !slices.Equal(reloaded.Entries[0].Options, []string{longCN, secondCN}) {
		t.Fatalf("reloaded options = %#v", reloaded.Entries[0].Options)
	}
	if reloaded.Entries[1].Text != longCN {
		t.Fatalf("reloaded user text = %q, want %q", reloaded.Entries[1].Text, longCN)
	}
}

func TestSuperSayClientMsgIDDedup(t *testing.T) {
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

	// 1) Concurrent duplicate requests with the same client_msg_id create only 1 entry & 1 trigger.
	const n = 8
	var wg sync.WaitGroup
	results := make([]map[string]any, n)
	codes := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			codes[idx], results[idx] = postSay(map[string]any{
				"text":          "带图消息测试\n\n附件：\n/tmp/demo/50a667-image.png",
				"client_msg_id": "msg-same-001",
			})
		}(i)
	}
	wg.Wait()

	firstEntry := ""
	firstTrig := ""
	dupCount := 0
	for i := range n {
		if codes[i] != 200 {
			t.Fatalf("req %d status = %d, body = %+v", i, codes[i], results[i])
		}
		e, _ := results[i]["entry"].(string)
		tr, _ := results[i]["trigger"].(string)
		if e == "" || tr == "" {
			t.Fatalf("req %d missing entry/trigger: %+v", i, results[i])
		}
		if firstEntry == "" {
			firstEntry, firstTrig = e, tr
		} else if e != firstEntry || tr != firstTrig {
			t.Fatalf("req %d returned (%s,%s), want (%s,%s)", i, e, tr, firstEntry, firstTrig)
		}
		if dup, _ := results[i]["duplicate"].(bool); dup {
			dupCount++
		}
	}
	if dupCount != n-1 {
		t.Fatalf("duplicate responses = %d, want %d", dupCount, n-1)
	}
	sp.mu.Lock()
	gotEntries, gotTriggers := len(sp.st.Entries), len(sp.st.Triggers)
	sp.mu.Unlock()
	if gotEntries != 1 || gotTriggers != 1 {
		t.Fatalf("after concurrent dup say: entries=%d triggers=%d, want 1/1", gotEntries, gotTriggers)
	}

	// 2) Different client_msg_id (or omitted) allows intentional repeated messages.
	code2, out2 := postSay(map[string]any{"text": "继续", "client_msg_id": "msg-diff-a"})
	code3, out3 := postSay(map[string]any{"text": "继续", "client_msg_id": "msg-diff-b"})
	code4, out4 := postSay(map[string]any{"text": "继续"})
	if code2 != 200 || code3 != 200 || code4 != 200 {
		t.Fatalf("statuses = %d/%d/%d", code2, code3, code4)
	}
	if out2["entry"] == out3["entry"] || out3["entry"] == out4["entry"] {
		t.Fatalf("distinct messages collapsed unexpectedly: %+v %+v %+v", out2, out3, out4)
	}

	// 3) Expired dedup receipt does not block forever.
	sp.mu.Lock()
	sp.sayDedup["msg-expired"] = sayReceipt{entry: "eOld", trigger: "tOld", at: time.Now().Add(-sayDedupTTL - time.Second)}
	sp.mu.Unlock()
	code5, out5 := postSay(map[string]any{"text": "过期后重发", "client_msg_id": "msg-expired"})
	if code5 != 200 || out5["entry"] == "eOld" {
		t.Fatalf("expired client_msg_id should create fresh entry, got code=%d out=%+v", code5, out5)
	}
	if dup, _ := out5["duplicate"].(bool); dup {
		t.Fatalf("expired client_msg_id should not report duplicate: %+v", out5)
	}
}

// webComposerFixtureJS loads the web bundle (argv[1] is the repo root) with fake
// composer forms and a gated fetch; each test appends its own scenario.
const webComposerFixtureJS = `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppJS(root);

function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  const classes = new Set();
  const el = {
    id,
    tagName: "DIV",
    value: "",
    innerHTML: "",
    textContent: "",
    hidden: false,
    disabled: false,
    scrollHeight: 40,
    scrollTop: 0,
    clientHeight: 400,
    dataset: {},
    style: { setProperty() {}, removeProperty() {} },
    className: "",
    classList: {
      add: (...cs) => cs.forEach((c) => classes.add(c)),
      remove: (...cs) => cs.forEach((c) => classes.delete(c)),
      toggle: (c, force) => { if (force === undefined) { classes.has(c) ? classes.delete(c) : classes.add(c); } else if (force) classes.add(c); else classes.delete(c); },
      contains: (c) => classes.has(c),
    },
    children: [],
    options: [],
    selectedOptions: [],
    parentElement: null,
    _qs: {},
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = listeners.get(type) || [];
      listeners.set(type, arr.filter((x) => x !== fn));
    },
    dispatch(type, ev = {}) {
      const event = {
        type,
        defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {},
        composedPath() { return [el]; },
        target: el,
        ...ev,
      };
      const results = [];
      for (const fn of listeners.get(type) || []) results.push(fn(event));
      return { event, results };
    },
    requestSubmit() {
      return el.dispatch("submit");
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) {
      return el._qsa?.[sel] || [];
    },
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

// Pre-wire forms and child controls so selectors inside bindComposer/bindFiles hit stable elements.
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"]]) {
  const f = getEl(formSel);
  const inp = getEl(inputSel);
  f._qs["textarea"] = inp;
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
const reDraft = getEl("#re-draft");
reDraft._qs[".re-t"] = makeEl("#re-draft .re-t");
reDraft._qs["button"] = makeEl("#re-draft button");

const toasts = [];
getEl("#toasts").append = (t) => toasts.push(t.dataset.msg);
const revoked = [];
const fetchCalls = [];
let uploadGate = null;
let uploadFail = false;
let sayGate = null;
let sayFail = false;
let saySeq = 0;

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

class FakeURL extends URL {
  static createObjectURL(file) { return "blob:test/" + (file.name || "img"); }
  static revokeObjectURL(u) { revoked.push(u); }
}

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => getEl(sel),
  querySelectorAll: () => [],
  addEventListener() {},
  hasFocus: () => false,
};

const ctx = {
  console: { log() {}, info() {}, warn() {}, error() {} },
  document: doc,
  window: null,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1" },
  history: { state: {}, replaceState() {}, back() {} },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  MutationObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s) },
  URL: FakeURL,
  URLSearchParams,
  AbortController,
  crypto: { randomUUID: () => "uuid-" + (++saySeq) },
  performance: { now: () => 0 },
  requestAnimationFrame: () => 0,
  cancelAnimationFrame() {},
  setTimeout: () => 0,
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
  const errJSON = (status, statusText, data) => ({ ok: false, status, statusText, headers: { get: () => "" }, json: async () => data });
  ctx.fetch = async (url, init = {}) => {
    const u = String(url);
    fetchCalls.push({ url: u, method: init.method || "GET", body: init.body });
    if (u.startsWith("/api/uploads")) {
      if (uploadGate) await uploadGate.promise;
      if (uploadFail) return errJSON(500, "Upload Failed", { error: "上传失败" });
      return okJSON({ path: "/tmp/uploads/50a667-image.png", name: "image.png", size: 1234 });
    }
    if (u.startsWith("/api/models")) {
      return okJSON({ models: [], efforts: [] });
    }
    if (u === "/api/super/say") {
      if (sayGate) await sayGate.promise;
      if (sayFail) return errJSON(500, "Server Error", { error: "发送失败" });
      const parsed = JSON.parse(init.body || "{}");
      return okJSON({ entry: "e" + (100 + fetchCalls.length), trigger: "t" + (100 + fetchCalls.length), client_msg_id: parsed.client_msg_id });
    }
    return okJSON({ ok: true });
  };
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
ctx.ctx_drop = null;
const instrumented = appSrc.replace(marker, "  askUser = async (q) => ctx_ask(q); dropAsks = () => ctx_drop?.(); globalThis.__test = { sup, state, setReply, getReplyTo: () => replyTo, sendSuper, pendingSays, renderSuper, route, paneComposer: () => paneComposer, syncPaneEcho, setEchoStatus, setEchoCan, sendQueuedNow, withdrawQueued, setHubs: (h) => { hubs = h; }, setView: (v) => { view = v; }, setCurrent: (c) => { current = c; } };\n})();");
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

const flush = () => new Promise((r) => setImmediate(r));
const settle = async (n = 8) => { for (let i = 0; i < n; i++) await flush(); };
// A shell pane's actions as session_actions.go judges it (paneActions): keys and typed text only.
const SHELL_ACTS = { terminal: true, interrupt: true };
`

func TestWebComposerNoDoubleSendAndLongOpts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := webComposerFixtureJS + `
(async () => {
  const form = getEl("#super-composer");
  const input = getEl("#super-input");
  const sendBtn = form._qs[".send"];

  // 1. Pasting an image and pressing Enter TWICE rapidly while upload is still in flight
  // must clear input & attachment chips synchronously and send ONLY ONE POST /api/super/say.
  uploadGate = deferred();
  sayGate = deferred();
  input.value = "带截图发一次测试";
  input.dispatch("paste", {
    clipboardData: { files: [{ name: "image.png", size: 1234, type: "image/png" }] },
  });
  assert.equal(form._files.length, 1, "pasted file queued");

  const k1 = input.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13, repeat: false });
  assert.equal(k1.event.defaultPrevented, true);
  // Immediately after first synchronous tick:
  assert.equal(sendBtn.disabled, true, "send button disabled synchronously");
  assert.equal(input.value, "", "draft cleared synchronously on first tick");
  assert.equal(form._files.length, 0, "files detached synchronously on first tick");
  assert.equal(revoked.length, 0, "blob URL not revoked before send succeeds");

  // Hammer Enter again, repeat Enter, and programmatic requestSubmit while still uploading/sending:
  input.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13, repeat: false });
  input.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13, repeat: true });
  form.requestSubmit();

  uploadGate.resolve();
  await settle();
  // Even while /api/super/say is in flight, another submit must be ignored:
  form.requestSubmit();
  sayGate.resolve();
  await settle();

  const sayReqs = fetchCalls.filter((c) => c.url === "/api/super/say");
  assert.equal(sayReqs.length, 1, "expected exactly 1 /api/super/say POST, got " + sayReqs.length + "; toasts=" + JSON.stringify(toasts) + "; fetch=" + JSON.stringify(fetchCalls));
  const payload1 = JSON.parse(sayReqs[0].body);
  assert.equal(payload1.text, "带截图发一次测试\n\n附件：\n/tmp/uploads/50a667-image.png");
  assert.ok(payload1.client_msg_id && payload1.client_msg_id.length > 0, "client_msg_id sent");
  assert.equal(sendBtn.disabled, false, "send button re-enabled after finish");
  assert.equal(revoked.length, 1, "blob URL revoked after successful send");

  // 2. Empty Enter on #super-composer does nothing (0 POSTs).
  fetchCalls.length = 0;
  input.value = "   ";
  input.dispatch("keydown", { key: "Enter", shiftKey: false, metaKey: false, ctrlKey: false, isComposing: false, keyCode: 13, repeat: false });
  await settle();
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 0, "empty super submit must not POST");

  // 3. Rollback on /api/super/say failure: draft, uploaded file (with intact blob URL), and replyTo all restore.
  uploadGate = null;
  sayGate = null;
  revoked.length = 0;
  fetchCalls.length = 0;
  ctx.__test.sup.entries.push({ id: "e1", role: "calico", text: "要继续吗？" });
  ctx.__test.setReply({ id: "e1", text: "要继续吗？" });
  input.value = "失败回滚验证";
  input.dispatch("paste", {
    clipboardData: { files: [{ name: "shot.png", size: 888, type: "image/png" }] },
  });
  await settle();
  sayFail = true;
  form.requestSubmit();
  await settle();
  assert.equal(input.value, "失败回滚验证", "draft restored after say failure");
  assert.equal(form._files.length, 1, "attachment restored after say failure");
  assert.equal(revoked.length, 0, "blob URL preserved on failure rollback");
  assert.equal(ctx.__test.getReplyTo()?.entry, "e1", "replyTo restored on failure");
  assert.equal(sendBtn.disabled, false, "send button unlocked after failure");

  // Retry succeeds without re-uploading the file:
  sayFail = false;
  fetchCalls.length = 0;
  form.requestSubmit();
  await settle();
  assert.equal(fetchCalls.filter((c) => c.url.startsWith("/api/uploads")).length, 0, "no duplicate re-upload on retry");
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 1, "retry sends exactly once");
  assert.equal(input.value, "", "draft cleared after retry success");
  assert.equal(form._files.length, 0, "files cleared after retry success");
  assert.equal(revoked.length, 1, "blob URL revoked after retry success");

  // 4. Rollback when in-flight upload fails after user pressed Enter early.
  revoked.length = 0;
  fetchCalls.length = 0;
  uploadGate = deferred();
  uploadFail = true;
  input.value = "上传失败回滚";
  input.dispatch("paste", {
    clipboardData: { files: [{ name: "bad.png", size: 999, type: "image/png" }] },
  });
  form.requestSubmit();
  assert.equal(input.value, "", "draft detached during upload");
  assert.equal(form._files.length, 0, "files detached during upload");
  uploadGate.resolve();
  await settle();
  assert.equal(input.value, "上传失败回滚", "draft restored on upload failure");
  assert.equal(form._files.length, 1, "failed file chip restored so user can remove it");
  assert.ok(form._files[0].err, "restored file keeps error state");
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/say").length, 0, "must not POST /api/super/say when upload failed");
  form._clearFiles();
  uploadFail = false;
  uploadGate = null;

  // 5. Clicking a long --opt button rapidly twice sends full text (no ellipsis) ONLY ONCE,
  // and re-enables on error.
  fetchCalls.length = 0;
  const longOpt = "先按样例表（1,020w）跑完增量核验，你顺手提 256G 升配申请后再灌全量并补齐回归单测与监控看板检查";
  ctx.__test.sup.entries.push({ id: "e99", role: "calico", text: "怎么处理？", options: [longOpt, "先不用"] });
  const optBtn = makeEl("opt-btn");
  optBtn.dataset.opt = longOpt;
  const optGrp = makeEl("opt-grp");
  optGrp.dataset.entry = "e99";
  optGrp._qsa = { button: [optBtn] };
  optBtn.closest = (sel) => (sel === ".reply-opt[data-opt]" ? optBtn : sel === ".reply-opts[data-entry]" ? optGrp : null);

  sayGate = deferred();
  const threadEl = getEl("#super-thread");
  threadEl.dispatch("click", { target: optBtn });
  // Second rapid click even if DOM dataset.busy were cleared by an SSE re-render:
  delete optGrp.dataset.busy;
  threadEl.dispatch("click", { target: optBtn });
  sayGate.resolve();
  await settle();

  const optReqs = fetchCalls.filter((c) => c.url === "/api/super/say");
  assert.equal(optReqs.length, 1, "rapid double-click on --opt must send only 1 POST");
  const optPayload = JSON.parse(optReqs[0].body);
  assert.equal(optPayload.text, longOpt, "clicked --opt must send exact full text without ellipsis");
  assert.equal(optPayload.re, "e99");
  assert.ok(!optPayload.text.includes("…"), "no ellipsis in sent option text");
  assert.ok(optPayload.client_msg_id, "option click sends client_msg_id");

  // 6. Terminal #composer still allows empty Enter to send ["enter"] key.
  fetchCalls.length = 0;
  ctx.__test.state.agents.push({ pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", is_agent: false, actions: SHELL_ACTS });
  ctx.__test.setCurrent("w1:p1");
  getEl("#input").value = "";
  getEl("#composer").requestSubmit();
  await settle();
  // A shell has no session: its terminal_id names it.
  assert.deepEqual(fetchCalls.filter((c) => c.url.startsWith("/api/session/")).map((c) => [c.url, JSON.parse(c.body)]),
    [["/api/session/keys", { target: { machine: "", pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1" }, input: { keys: ["enter"] } }]],
    "empty Enter on terminal composer sends enter key");

  // The same key cannot approve a terminal prompt from the empty chat composer.
  ctx.__test.state.agents.push({ pane_id: "w1:p2", is_agent: true, status: "blocked", actions: { read: true, terminal: true, send: "prompt" } });
  ctx.__test.setCurrent("w1:p2");
  fetchCalls.length = 0;
  getEl("#input").value = "   ";
  getEl("#composer").requestSubmit();
  await settle();
  assert.equal(fetchCalls.filter((c) => c.url.startsWith("/api/session/")).length, 0);

  console.log("OK: all composer & option JS regression checks passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node JS regression test failed: %v\n%s", err, string(out))
	}
}

// The pane composer is one #composer/#input shared by every /#/p/ session: each
// pane keeps its own draft, and async paste/upload/send stays with the pane it began in.
func TestPaneComposerKeepsDraftPerPane(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := webComposerFixtureJS + `
(async () => {
  const T = ctx.__test;
  const form = getEl("#composer"), input = getEl("#input"), sendBtn = form._qs[".send"], chips = form._qs[".files"];
  input.selectionStart = input.selectionEnd = 0;
  input.setSelectionRange = (s, e) => { input.selectionStart = s; input.selectionEnd = e; };
  const A = "w1:pA@m1", B = "w1:pB";
  // A: an agent of no known kind on machine m1 (paneActions: prompts, keys and dialogs, nothing read here).
  T.state.agents.push({ pane_id: A, workspace_id: "w1@m1", terminal_id: "tA", machine: "m1", is_agent: true, actions: { terminal: true, interrupt: true, approve: true, send: "prompt" } },
    { pane_id: B, workspace_id: "w1", terminal_id: "tB", is_agent: false, actions: SHELL_ACTS });
  const go = (h) => { ctx.location.hash = h; T.route(); };
  const toA = () => go("#/p/" + encodeURIComponent(A)), toB = () => go("#/p/" + B);
  const paste = (name) => input.dispatch("paste", { clipboardData: { files: [{ name, size: 100, type: "image/png" }] } });
  const uploads = () => fetchCalls.filter((c) => c.url.startsWith("/api/uploads")).map((c) => c.url);
  const sends = () => fetchCalls.filter((c) => c.url.startsWith("/api/session/")).map((c) => { const b = JSON.parse(c.body); return [c.url, b.target, b.input]; });
  const UP = "/tmp/uploads/50a667-image.png";
  // A message to A goes to its agent's prompt, one to B is typed into its terminal with Enter: each names its pane.
  const tgtA = { machine: "m1", pane_id: A, workspace_id: "w1@m1", terminal_id: "tA" }, tgtB = { machine: "", pane_id: B, workspace_id: "w1", terminal_id: "tB" };
  const toPromptA = (text) => ["/api/session/prompt", tgtA, { text }], typedInB = (text) => ["/api/session/text", tgtB, { text, enter: true }];
  // While replyA is set, A's prompt answers with it (after holdA, if any).
  let replyA = null, holdA = null;
  const failed = () => errJSON(500, "x", { error: "发送失败", delivery: "rejected" });
  const pending = () => errJSON(409, "Conflict", { code: "input_pending", error: "终端输入框里已经有还没发送的文字：「A 的秘密」" });
  const baseFetch = ctx.fetch;
  ctx.fetch = async (url, init) => {
    if (replyA && String(url) === "/api/session/prompt" && JSON.parse(init.body).target.pane_id === A) {
      fetchCalls.push({ url: String(url), body: init.body });
      if (holdA) await holdA.promise;
      return replyA();
    }
    return baseFetch(url, init);
  };

  // 1. A's multi-line draft, selection and file stay A's; B starts clean, and A's
  //    file still uploads to A's machine though B was opened before the upload began.
  toA();
  input.value = "A 第一行\nA 第二行";
  input.setSelectionRange(2, 6);
  uploadGate = deferred();
  paste("a.png");
  toB();
  assert.equal(input.value, "", "B must not show A's text");
  assert.equal(form._files.length, 0, "B must not hold A's file");
  assert.ok(!chips.innerHTML.includes("a.png"), "A's chip must not be drawn in B");
  uploadGate.resolve(); uploadGate = null;
  await settle();
  assert.deepEqual(uploads().map((u) => u.includes("machine=m1")), [true], "A's file uploads to A's machine: " + uploads());
  input.value = "B 草稿";
  input.setSelectionRange(1, 3);
  go("#/calico");
  assert.equal(input.value, "", "no pane draft outside a pane");
  toA();
  assert.equal(input.value, "A 第一行\nA 第二行");
  assert.deepEqual([input.selectionStart, input.selectionEnd], [2, 6], "A's selection comes back");
  assert.deepEqual([...form._files].map((f) => [f.name, f.path]), [["a.png", UP]]);
  assert.ok(chips.innerHTML.includes("blob:test/a.png"), "A's thumbnail comes back");
  assert.ok(T.paneComposer().hasParkedDraft(), "B's parked draft holds off an update reload");

  // 2. A paste that resolves late (clipboard bitmap) lands in A, not in the pane open by then.
  let clip;
  ctx.navigator.clipboard = { read: () => new Promise((r) => { clip = r; }) };
  input.dispatch("paste", { clipboardData: { files: [], getData: (t) => (t === "text/html" ? '<img src="https://x/y.png">' : "") } });
  toB();
  fetchCalls.length = 0;
  clip([{ types: ["image/png"], getType: async () => ({ type: "image/png", size: 8, arrayBuffer: async () => new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]).buffer }) }]);
  await settle();
  assert.equal(input.value, "B 草稿");
  assert.deepEqual([input.selectionStart, input.selectionEnd], [1, 3], "B's selection comes back");
  assert.equal(form._files.length, 0, "late paste must not land in B");
  assert.deepEqual(uploads().map((u) => u.includes("machine=m1")), [true], "late paste uploads to A's machine: " + uploads());
  toA();
  assert.equal(form._files.length, 2, "late paste is in A's draft");
  form._files.pop();

  // 3. Send in A while a file still uploads, keep typing, switch to B: A's send must not
  //    lock B, must still go to A, and on failure come back to A ahead of the newer text.
  uploadGate = deferred();
  paste("a2.png");
  replyA = failed;
  fetchCalls.length = 0;
  form.requestSubmit();
  assert.equal(input.value, "");
  assert.equal(sendBtn.disabled, true);
  form.requestSubmit();
  input.value = "A 新草稿";
  input.setSelectionRange(5, 5);
  toB();
  assert.equal(sendBtn.disabled, false, "A's pending send must not lock B");
  form.requestSubmit();
  await settle();
  assert.deepEqual(sends(), [typedInB("B 草稿")]);
  uploadGate.resolve(); uploadGate = null;
  await settle();
  const sentA = "A 第一行\nA 第二行\n\n附件：\n" + UP + "\n" + UP;
  assert.deepEqual(sends(), [typedInB("B 草稿"), toPromptA(sentA)], "A's message goes to A once, though B is open");
  assert.ok(uploads().every((u) => u.includes("machine=m1")), "A's files upload to A's machine");
  assert.equal(input.value, "", "A's failure must not touch B");
  assert.equal(form._files.length, 0, "A's failure must not touch B");
  assert.equal(toasts.at(-1), "发送失败", "A's failure is still reported");
  toA();
  assert.equal(input.value, "A 第一行\nA 第二行\nA 新草稿", "A's message comes back ahead of the newer text");
  assert.deepEqual([input.selectionStart, input.selectionEnd], [17, 17], "caret stays in the newer text");
  assert.deepEqual([...form._files].map((f) => f.name), ["a.png", "a2.png"]);
  assert.equal(revoked.length, 0, "restored thumbnails stay usable");
  assert.equal(sendBtn.disabled, false);

  replyA = null;
  fetchCalls.length = 0;
  form.requestSubmit();
  await settle();
  assert.deepEqual(sends(), [toPromptA("A 第一行\nA 第二行\nA 新草稿\n\n附件：\n" + UP + "\n" + UP)]);
  assert.equal(input.value, "");
  assert.equal(form._files.length, 0);
  assert.ok(!T.paneComposer().hasParkedDraft(), "nothing left parked");

  // 4. input_pending once A is left: B gets no confirm, no clear and none of A's terminal
  //    text, only a short note; the draft is back in A, where a retry still asks first.
  const confirms = [];
  ctx.ctx_ask = (q) => { confirms.push(q.text.join()); return false; };
  replyA = pending;
  holdA = deferred();
  input.value = "A 待发";
  fetchCalls.length = 0;
  toasts.length = 0;
  form.requestSubmit();
  toB();
  holdA.resolve(); holdA = null;
  await settle();
  assert.equal(confirms.length, 0, "no confirm while on B");
  assert.equal(input.value, "", "B's composer untouched");
  assert.ok(toasts.length === 1 && /草稿|draft/.test(toasts[0]) && !toasts[0].includes("A 的秘密"), "short note without A's text: " + toasts);
  toA();
  assert.equal(input.value, "A 待发", "draft back in A");
  form.requestSubmit();
  await settle();
  assert.equal(confirms.length, 1, "on A the confirm still guards the send");
  assert.ok(confirms[0].includes("A 的秘密"));
  assert.equal(input.value, "A 待发", "declined: draft stays in A");
  // Left while it was asked: the route is the no (dropAsks), and it goes as in B from the start.
  ctx.ctx_ask = () => new Promise((r) => { ctx.ctx_drop = () => r(false); });
  toasts.length = 0;
  form.requestSubmit();
  await settle();
  T.setView(undefined);
  T.route();
  await settle();
  assert.equal(toasts.length, 0, "still asked, boot's drawing the same page again (view undefined) included");
  toB();
  await settle();
  assert.equal(input.value, "", "B's composer untouched");
  assert.ok(toasts.length === 1 && /草稿|draft/.test(toasts[0]) && !toasts[0].includes("A 的秘密"), "short note without A's text: " + toasts);
  toA();
  assert.equal(input.value, "A 待发", "draft back in A");
  assert.ok(!fetchCalls.some((c) => String(c.body).includes('"clear":true')), "A's terminal input never cleared");
  replyA = null;

  // 5. A pane on a peer hub's own machine (w:p!peer) uploads to that hub, not this one.
  T.setHubs([{ key: "peer", name: "Peer", url: "http://peer.test", token: "t" }]);
  const P = "w2:p1!peer";
  T.state.agents.push({ pane_id: P, is_agent: false, hub: "peer", machine: "!peer" });
  go("#/p/" + encodeURIComponent(P));
  fetchCalls.length = 0;
  paste("p.png");
  await settle();
  assert.deepEqual(fetchCalls.filter((c) => c.url.includes("/api/uploads")).map((c) => c.url), ["http://peer.test/api/uploads?name=p.png&machine="]);

  console.log("OK: pane composer drafts");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node JS regression test failed: %v\n%s", err, string(out))
	}
}

// A long turn's view starts past the line that began it, so a message sent before the chat was left has its receipt
// only in the list of my messages beside the chat: it takes the bubble, once, and never one that did not land.
func TestPaneEchoTakenByListedLine(t *testing.T) {
	t.Parallel()
	requireNode(t)
	jsTest := webComposerFixtureJS + `
(async () => {
  const T = ctx.__test, form = getEl("#composer"), input = getEl("#input"), box = getEl("#pane-echo");
  const C = "w1:pC", K = "w1:pK", own = { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", echo: true };
  for (const id of [C, K]) T.state.agents.push({ pane_id: id, workspace_id: "w1", terminal_id: id, is_agent: true, kind: "claude", binding: id, status: "idle", actions: own });
  const streams = [], late = [];
  let now = 1e12;
  ctx.Date = class extends Date { constructor(...a) { a.length ? super(...a) : super(now); } static now() { return now; } };
  ctx.EventSource = class { constructor(url) { this.url = String(url); this.readyState = 1; this.on = {}; streams.push(this); } addEventListener(k, f) { this.on[k] = f; } close() { this.readyState = 2; } };
  ctx.requestAnimationFrame = (fn) => { setImmediate(fn, 0); return 1; };
  ctx.queueMicrotask = queueMicrotask;
  ctx.setTimeout = (fn, ms) => { if (ms === 30000) late.push(fn); return 1; };
  let turns = [], v = 0, held = null;
  const baseFetch = ctx.fetch;
  ctx.fetch = async (url, init) => {
    if (!String(url).includes("/overview?")) return baseFetch(url, init);
    const r = okJSON({ v: String(++v), turns });
    await held?.promise;
    return r;
  };
  const emit = (type, data) => streams.findLast((s) => s.url.includes("/chat") && s.readyState === 1).on[type]({ data: JSON.stringify(data) });
  const show = async (id, msgs, status = "idle", queued = []) => {
    ctx.location.hash = "#/p/" + encodeURIComponent(id); T.route(); await settle();
    emit("meta", { kind: "claude", structured: true, status });
    emit("patch", { base: 0, from: 0, msgs, earlier: 50, queued }); await settle();
  };
  const away = async () => { await show(K, [reply(1)]); late.splice(0).forEach((fn) => fn()); };
  const send = async (text) => { now += 5000; input.value = text; form.requestSubmit(); await settle(); };
  const shown = () => (box.hidden ? 0 : (box.innerHTML.match(/class="pane-echo-st"/g) || []).length);
  const user = (at, text, started_at = now) => ({ kind: "user", turn_id: "turn-" + at, text, started_at });
  const line = (m, text = m.text) => ({ id: m.turn_id, at: +m.turn_id.slice(5), text, started_at: m.started_at });
  const reply = (at) => ({ kind: "assistant", turn_id: "turn-" + at, text: "答 " + at, phase: "final" });
  const old = user(100, "画样稿"), first = [old, reply(100)];
  // Sends texts in C, on a new list, and leaves before any of their lines is drawn; back, its view starts past them.
  const leave = async (...texts) => {
    turns = [line(old)];
    await show(C, first);
    for (const s of texts) await send(s);
    assert.equal(shown(), texts.length);
    await away();
  };
  const drop = async () => { T.syncPaneEcho(C, [reply(8000), ...box._items.map((it, i) => user(9000 + i, it.text))]); assert.equal(shown(), 0); await away(); };

  // The list comes after the view, or is there before it; its last row may be before the view's first turn (the same
  // words sent again before an answer are one row, the first one's).
  await leave("画样稿");
  turns = [line(old), line(user(200, "画样稿"))];
  held = deferred();
  await show(C, [reply(200)]);
  assert.ok(shown() === 1 && box.innerHTML.includes("未确认送达"), "no receipt yet: " + box.innerHTML);
  held.resolve(); held = null; await settle();
  assert.equal(shown(), 0, "its line in the list is its receipt");
  await leave("画样稿");
  turns = [line(old), line(user(200, "画样稿")), line(user(300, "别处发的"))];
  await show(C, [reply(200), user(300, "别处发的"), reply(300)]);
  assert.equal(shown(), 0, "with a later turn in the view too");
  await leave("画样稿");
  turns = [line(old), line(user(200, "画样稿"))];
  await show(C, [reply(250)]);
  assert.equal(shown(), 0, "a view past its row");

  // The same words twice, one landed: one bubble goes, whether that line is listed again, or drawn (earlier messages
  // loaded), or was drawn first and listed since.
  await leave("继续", "继续");
  const once = user(200, "继续");
  turns = [line(old), line(once)];
  for (let i = 0; i < 2; i++) { await show(C, [reply(200)]); assert.equal(shown(), 1, "the one that never landed stays"); await away(); }
  await show(C, [reply(200)]);
  T.syncPaneEcho(C, [...first, once, reply(200)]);
  assert.equal(shown(), 1, "one line is one receipt");
  await drop();
  turns = [line(old)];
  await show(C, first);
  await send("继续"); await send("继续");
  const seen = user(200, "继续");
  emit("patch", { base: 0, from: 2, msgs: [seen], earlier: 50 }); await settle();
  assert.equal(shown(), 1);
  turns = [line(old), line(seen)];
  await away();
  await show(C, [reply(200)]);
  assert.equal(shown(), 1, "a line that took one while drawn takes no other");
  await drop();

  // Queued ones: the first left the queue while away; its line is not the second's receipt, however late the list is.
  turns = [line(old)];
  await show(C, first, "working");
  await send("继续");
  await show(C, first, "working", [{ text: "继续", at: now }]);
  emit("patch", { base: 0, from: 0, msgs: first, earlier: 50, queued: [{ text: "继续", at: now }] }); await settle();
  await send("继续");
  await away();
  turns = [line(old), line(user(200, "继续"))];
  held = deferred();
  await show(C, [reply(200)], "working");
  assert.equal(shown(), 1);
  now += 60000;
  held.resolve(); held = null; await settle();
  assert.equal(shown(), 1, "the queued one's line");
  await away();
  await show(C, [reply(200)]);
  assert.equal(shown(), 1);
  await drop();
  // Nor where the stream comes back past that line while the list held is still the old one, or none.
  turns = [line(old)];
  await show(C, first, "working");
  await send("继续");
  const queued = [{ text: "继续", at: now }];
  emit("patch", { base: 0, from: 0, msgs: first, earlier: 50, queued }); await settle();
  await send("继续");
  emit("patch", { base: 0, from: 0, msgs: [reply(200)], earlier: 50, queued: [] }); await settle();
  now += 3000;
  emit("patch", { base: 0, from: 1, msgs: [reply(200)], earlier: 50 }); await settle();
  turns = [line(old), line(user(200, "继续"))];
  await away();
  held = deferred();
  await show(C, [reply(200)]);
  held.resolve(); held = null; await settle();
  assert.equal(shown(), 1, "the queued one's line, listed later");
  await drop();

  // Neither history saying the same, another message, nor an answer to a question is a receipt.
  await leave("可以");
  turns = [line(user(50, "可以", 5)), line(old), line(user(200, "可以改")), { ...line(user(300, "可以")), reply: true }];
  await show(C, [reply(300)]);
  assert.equal(shown(), 1);
  await drop();

  // A long one is listed cut short: told by its start, but not where two different ones start so.
  const long = "长".repeat(99), cut = (s) => s.slice(0, 99) + " …";
  await leave(long + "\n第二段", "短".repeat(120));
  turns = [line(old), line(user(200, cut(long))), line(user(300, "短 …"))];
  await show(C, [reply(300)]);
  assert.ok(shown() === 1 && box.innerHTML.includes("短短"), "a short one ending in … is not cut: " + box.innerHTML);
  await drop();
  await leave(long + "一", long + "二");
  turns = [line(old), line(user(200, cut(long)))];
  await show(C, [reply(200)]);
  assert.equal(shown(), 2, "which one landed is not known");
  T.syncPaneEcho(C, [...first, user(200, long + "二"), reply(200)]);
  assert.ok(shown() === 1 && box.innerHTML.includes("长一"), "its whole line tells");
  await drop();
  // One put away by hand leaves the other; so does one that left the queue while away, its line starting the same.
  await leave(long + "一", long + "二");
  turns = [line(old), line(user(200, cut(long)))];
  await show(C, [reply(200)]);
  const st = makeEl(), close = makeEl();
  close.parentElement = st;
  close.setAttribute("data-echo-close", "");
  box._qsa = { ".pane-echo-st": [makeEl(), st] };
  box.dispatch("click", { target: { closest: () => close } });
  assert.ok(shown() === 1 && box.innerHTML.includes("长一"), box.innerHTML);
  emit("patch", { base: 0, from: 1, msgs: [reply(200)], earlier: 50 }); await settle();
  assert.equal(shown(), 1, "the line is still not known to be its");
  await drop();
  turns = [line(old)];
  await show(C, first, "working");
  await send(long + "一"); await send(long + "二");
  emit("patch", { base: 0, from: 0, msgs: first, earlier: 50, queued: [{ text: long + "二", at: now }] }); await settle();
  await away();
  turns = [line(old), line(user(200, cut(long)))];
  await show(C, [reply(200)], "working");
  assert.ok(shown() === 1 && box.innerHTML.includes("长一"), "the queued one's line, cut: " + box.innerHTML);
  await drop();
  // A Hub's clock ahead: the line of the turn in view, before the send, is none of its, another bubble left from before or not.
  await leave("没送达");
  turns = [line(old), line(user(200, "继续", now + 60000))];
  await show(C, [reply(200)]);
  await send("继续");
  emit("patch", { base: 0, from: 1, msgs: [reply(200)], earlier: 50 }); await settle();
  assert.equal(shown(), 2);
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("node JS regression test failed: %v\n%s", err, string(out))
	}
}

// A self-built Codex pane shows a sent message at once, marked as sending, until the
// transcript's own user line takes its place; failures and silence never leave it behind.
func TestPaneComposerEchoesCodexSend(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := webComposerFixtureJS + `
(async () => {
  const T = ctx.__test;
  const form = getEl("#composer"), input = getEl("#input"), box = getEl("#pane-echo"), th = getEl("#thread");
  const C = "w1:pCodex", K = "w1:pClaude";
  // Personal local Codex / Claude Code panes as paneActions judges them (no session yet: no fork, no reminder).
  const own = { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", echo: true, suggest: true };
  T.state.agents.push({ pane_id: C, workspace_id: "w1", terminal_id: "tC", is_agent: true, kind: "codex", actions: { ...own, answer: true } },
    { pane_id: K, workspace_id: "w1", terminal_id: "tK", is_agent: true, kind: "claude", actions: own });
  const go = (id) => { ctx.location.hash = "#/p/" + encodeURIComponent(id); T.route(); };
  const tgtC = { machine: "", pane_id: C, workspace_id: "w1", terminal_id: "tC" }, tgtK = { machine: "", pane_id: K, workspace_id: "w1", terminal_id: "tK" };
  // C's prompt waits for hold (if set), then answers with reply().
  let hold = null, reply = () => okJSON({ ok: true });
  const baseFetch = ctx.fetch;
  ctx.fetch = async (url, init) => {
    if (String(url) !== "/api/session/prompt" || JSON.parse(init.body).target.pane_id !== C) return baseFetch(url, init);
    fetchCalls.push({ url: String(url), body: init.body });
    if (hold) await hold.promise;
    return reply();
  };
  const timers = [];
  ctx.setTimeout = (fn, ms) => timers.push({ fn, ms });
  ctx.clearTimeout = (id) => { if (timers[id - 1]) timers[id - 1].fn = null; };
  const ttls = () => timers.filter((x) => x.ms === 30000 && x.fn);
  const shown = () => (box.hidden ? 0 : (box.innerHTML.match(/class="pane-echo-st"/g) || []).length);
  const send = (text) => { input.value = text; form.requestSubmit(); };
  const user = (text, at) => ({ kind: "user", text, turn_id: "turn-" + at });
  const old = [user("旧问题", 100), { kind: "assistant", text: "旧回答", turn_id: "turn-100" }];
  assert.match(appSrc, /const showPane = \(msgs\) => \{[\s\S]*?syncPaneEcho\(id, msgs, th\._queued \|\| \[\]\);\s*suggest\.turn\(msgs\);\s*\};/, "each pane draw checks for receipts");

  // 1. Shown before the prompt returns, as a user bubble outside the thread's msgs; old
  //    history again is no receipt; a receipt ahead of the HTTP reply takes it for good.
  go(C);
  th._msgs = old.slice();
  T.syncPaneEcho(C, th._msgs); // the stream draws them: the echo's baseline
  hold = deferred();
  send("你好 Codex");
  assert.equal(shown(), 1, "echo at once");
  assert.ok(/<div class="msg user"[^>]*><div class="wd-prompt-clip"><div class="wd-prompt-body"[^>]*>你好 Codex<\/div>/.test(box.innerHTML) && box.innerHTML.includes("发送中"), box.innerHTML);
  assert.equal(th._msgs.length, 2, "thread msgs untouched");
  T.syncPaneEcho(C, old);
  assert.equal(shown(), 1, "old user line is no receipt");
  T.syncPaneEcho(C, [...old, user("你好 Codex", 200)]);
  assert.equal(shown(), 0, "receipt replaces the echo");
  hold.resolve(); hold = null;
  await settle();
  assert.equal(shown(), 0);
  assert.equal(ttls().length, 0, "nothing left waiting");
  // The native user line lands, then HTTP answers 504 with no delivery (unknown):
  // still one message, the draft stays empty, no echo timer left.
  hold = deferred();
  reply = () => errJSON(504, "Gateway Timeout", { error: "网关超时" });
  send("回执后超时");
  assert.equal(shown(), 1);
  T.syncPaneEcho(C, [...old, user("你好 Codex", 200), user("回执后超时", 250)]);
  assert.equal(shown(), 0, "the native line is the receipt");
  hold.resolve(); hold = null;
  await settle();
  assert.equal(shown(), 0, "no echo beside the native line");
  assert.equal(input.value, "", "an unknown result does not refill the draft");
  assert.equal(ttls().length, 0, "no echo timer left");
  assert.equal(fetchCalls.filter((c) => c.url === "/api/session/prompt" && JSON.parse(c.body).input.text === "回执后超时").length, 1, "sent once, never resent");
  reply = () => okJSON({ ok: true });

  // 2. The same text twice, the first already accepted: one echo per new user line, oldest
  //    first. The window starts mid-turn; that turn's own user line, loaded later, is old.
  th._msgs = [{ kind: "assistant", text: "长回合", turn_id: "turn-300" }];
  send("继续"); await settle();
  send("继续"); await settle();
  assert.equal(shown(), 2);
  T.syncPaneEcho(C, [user("长回合", 300), ...th._msgs]);
  assert.equal(shown(), 2, "the turn's earlier user line is no receipt");
  T.syncPaneEcho(C, [user("继续", 400)]);
  assert.equal(shown(), 1);
  T.syncPaneEcho(C, [user("继续", 400), user("继续", 500)]);
  assert.equal(shown(), 0);
  assert.equal(ttls().length, 0, "received echoes drop their timers");

  // 2b. The Hub folds the same question sent again before its answer into its one user line's repeats: each repeat
  //     it gains takes an echo, also once that line's own echo is gone; the same count drawn again, history paged in,
  //     or the baseline turn's line first seen with its repeats take none; a new line takes 1 + its repeats.
  send("再问"); await settle();
  th._msgs = [user("再问", 600)];
  T.syncPaneEcho(C, th._msgs);
  send("再问"); await settle();
  send("再问"); await settle();
  assert.equal(shown(), 2);
  th._msgs = [{ ...user("再问", 600), repeats: 1 }];
  T.syncPaneEcho(C, th._msgs);
  assert.equal(shown(), 1, "a repeat gained is the next send's receipt");
  T.syncPaneEcho(C, th._msgs);
  T.syncPaneEcho(C, [user("更早", 550), ...th._msgs]);
  assert.equal(shown(), 1, "the same repeats drawn again, or history paged in, take none");
  T.syncPaneEcho(C, [{ ...user("再问", 600), repeats: 2 }]);
  assert.equal(shown(), 0);
  th._msgs = [{ kind: "assistant", text: "答", turn_id: "turn-700" }];
  send("再问"); await settle();
  send("再问"); await settle();
  T.syncPaneEcho(C, [{ ...user("再问", 700), repeats: 1 }, ...th._msgs]);
  assert.equal(shown(), 2, "the baseline turn's line paged in, repeats and all, is no receipt");
  T.syncPaneEcho(C, [{ ...user("再问", 800), repeats: 1 }]);
  assert.equal(shown(), 0, "a new line with a repeat takes both");
  assert.equal(ttls().length, 0);

  // 3. Accepted, but the transcript does not show it: it stays, waiting while the agent works, unconfirmed (and
  //    removable) once it rests; its line landing late still takes it.
  const late = () => { ttls().forEach((x) => { const fn = x.fn; x.fn = null; fn(); }); };
  T.setEchoStatus("working");
  send("没进记录"); await settle();
  assert.ok(box.innerHTML.includes("发送中"));
  late();
  assert.equal(shown(), 1, "kept");
  assert.ok(box.innerHTML.includes("等待接收") && !box.innerHTML.includes("data-echo-close"), box.innerHTML);
  T.setEchoStatus("idle");
  assert.ok(box.innerHTML.includes("未确认送达") && box.innerHTML.includes("data-echo-close"), box.innerHTML);
  T.syncPaneEcho(C, [user("没进记录", 900)]);
  assert.equal(shown(), 0);
  // One nobody saw land goes back ahead of the draft, its files with it, and leaves the chat.
  const row = makeEl(), back = makeEl();
  back.parentElement = row;
  back.setAttribute("data-echo-draft", "");
  box._qsa = { ".pane-echo-st": [row] };
  send("说明\n附件：\n第一条写清楚"); await settle();
  late();
  box.dispatch("click", { target: { closest: () => back } });
  assert.deepEqual([input.value, form._files.length, shown()], ["说明\n附件：\n第一条写清楚", 0, 0], "words, not files");
  send("没落地\n\n附件：\n/tmp/b.png"); await settle();
  late();
  input.value = "后写的";
  assert.ok(box.innerHTML.includes("data-echo-draft"), box.innerHTML);
  box.dispatch("click", { target: { closest: () => back } });
  assert.deepEqual([input.value, Array.from(form._files, (f) => f.path), shown()], ["没落地\n后写的", ["/tmp/b.png"], 0]);
  form.requestSubmit(); await settle();
  assert.equal(JSON.parse(fetchCalls.at(-1).body).input.text, "没落地\n后写的\n\n附件：\n/tmp/b.png", "sent again, its image is an attachment as before");
  T.syncPaneEcho(C, [user("没落地\n后写的", 910)]);
  assert.equal(shown(), 0);

  // 3b. Claude Code's queue as the Hub lists it: an entry takes its echo, which no longer times out nor goes to
  //     another message's line; one sent elsewhere shows too; each goes as it leaves the queue, taken or withdrawn.
  T.setEchoStatus("working");
  const base = [user("没进记录", 900)], e1 = { text: "[Image #1] 插一句", at: Date.now() + 5 }, e2 = { text: "别处发的", at: Date.now() + 9000 };
  send("插一句\n附件：\n/tmp/a.png"); await settle();
  T.syncPaneEcho(C, base, [e1]);
  assert.equal(shown(), 1, "one message, not two");
  assert.ok(box.innerHTML.includes("步骤结束后送达") && !box.innerHTML.includes("[Image #1]"), "this page's own words: " + box.innerHTML);
  assert.equal(ttls().length, 0, "queued: no timeout");
  T.syncPaneEcho(C, base, [e1, e2]);
  assert.equal(shown(), 2);
  assert.ok(box.innerHTML.includes("别处发的"));
  send("还没入队"); await settle();
  assert.equal(shown(), 3);
  T.syncPaneEcho(C, [...base, user("插一句", 1000)], [e2]);
  assert.equal(shown(), 2, "delivered: its own echo went, the one still sending stays");
  assert.ok(box.innerHTML.includes("还没入队") && box.innerHTML.includes("发送中"));
  T.syncPaneEcho(C, [...base, user("插一句", 1000)], []);
  assert.equal(shown(), 1, "withdrawn in the terminal: gone with no line");
  T.syncPaneEcho(C, [...base, user("插一句", 1000), user("还没入队", 1100)], []);
  assert.equal(shown(), 0);
  // An ended run's leftover queue does not show once the agent rests, nor when it works again.
  T.syncPaneEcho(C, base, [e2]);
  assert.equal(shown(), 1);
  T.setEchoStatus("idle");
  assert.equal(shown(), 0);
  T.setEchoStatus("working");
  T.syncPaneEcho(C, base, [e2]);
  assert.equal(shown(), 0, "it stays gone");
  T.syncPaneEcho(C, base, []);
  // Another message's queue entry or line takes no echo: not a late one's, not one just sent.
  send("一直没到"); await settle(); late();
  send("后一条"); await settle();
  T.syncPaneEcho(C, base, [{ text: "终端里敲的", at: Date.now() + 9999 }]);
  assert.equal(shown(), 3);
  T.syncPaneEcho(C, base, []);
  T.syncPaneEcho(C, [...base, user("终端里敲的", 1200)]);
  assert.equal(shown(), 2, "its line, a patch after it left the queue, takes none of the others");
  T.syncPaneEcho(C, [...base, user("终端里敲的", 1200), user("后一条", 1300)]);
  assert.equal(shown(), 1);
  assert.ok(box.innerHTML.includes("一直没到"));
  T.syncPaneEcho(C, [...base, user("一直没到\n后来补的", 1400)]);
  assert.equal(shown(), 0, "several gone as one line");
  // The same words twice, the first queued: its line, a patch after it left, is not the second's receipt; nor is a
  // line that only has them inside a sentence.
  const drawn = [...base, user("一直没到\n后来补的", 1400)];
  send("继续"); await settle();
  T.syncPaneEcho(C, drawn, [{ text: "继续", at: 7 }]);
  send("继续"); await settle();
  T.syncPaneEcho(C, drawn, []);
  T.syncPaneEcho(C, [...drawn, user("继续", 1500)], []);
  assert.equal(shown(), 1);
  T.syncPaneEcho(C, [...drawn, user("继续", 1500), user("先不要继续", 1600)], []);
  assert.equal(shown(), 1);
  T.syncPaneEcho(C, [user("继续", 1700)], []);
  assert.equal(shown(), 0);
  // The agent rests before the patch that delivers a queued one: its line still takes the echo.
  send("压线送达"); await settle();
  T.syncPaneEcho(C, [user("继续", 1700)], [{ text: "压线送达", at: 10 }]);
  T.setEchoStatus("idle");
  assert.ok(box.innerHTML.includes("未确认送达"));
  T.syncPaneEcho(C, [user("继续", 1700), user("压线送达", 1750)], []);
  assert.equal(shown(), 0);
  T.setEchoStatus("working");
  assert.match(appSrc, /chat\.meta = \(meta\) => \{[\s\S]*?setEchoStatus\(metaStatus\)[\s\S]*?chat\.applied = /, "the stream's own status comes before its first patch");
  // Attachments: an image's path is gone from the queue, a file's stays and tells two files apart.
  send("看图说话\n\n附件：\n/tmp/b.png"); await settle();
  send("附件：\n/tmp/a.txt"); await settle();
  T.syncPaneEcho(C, [user("压线送达", 1750)], [{ text: "看图说话\n附件：", at: 8 }, { text: "附件：\n/tmp/b.txt", at: 9 }]);
  assert.equal(shown(), 3, box.innerHTML);
  assert.equal((box.innerHTML.match(/步骤结束后送达/g) || []).length, 2);
  assert.ok(box.innerHTML.includes("a.txt") && box.innerHTML.includes("发送中"));
  T.syncPaneEcho(C, [user("压线送达", 1750), user("看图说话\n[image:~/.calico/images/x.png]", 1800), user("附件：\n/tmp/a.txt", 1900)], []);
  assert.equal(shown(), 0);

  // 3c. What a waiting message takes, as the stream says: sending all now, on the last; taking one back into the draft,
  //     the others sent again by the Hub in this page's words, still shown meanwhile.
  const lines = [user("压线送达", 1750), user("看图说话", 1800), user("附件：\n/tmp/a.txt", 1900)];
  const qs = [{ text: "甲", at: 21 }, { text: "乙\n附件：", at: 22, image: true }, { text: "丙", at: 23 }];
  const count = (re) => (box.innerHTML.match(re) || []).length;
  const cmds = [], pane = T.state.agents.find((a) => a.pane_id === C);
  pane.kind = "claude"; // only it lists its queue and gives one back
  let answer = null;
  const promptFetch = ctx.fetch;
  ctx.fetch = async (url, init) => {
    if (!/^\/api\/session\/(send-now|withdraw)$/.test(String(url))) return promptFetch(url, init);
    cmds.push([String(url).split("/").pop(), JSON.parse(init.body).input]);
    return answer();
  };
  send("甲"); await settle();
  send("乙\n\n附件：\n/tmp/b.png"); await settle();
  T.syncPaneEcho(C, lines, qs);
  assert.equal(count(/data-echo-now|data-echo-back/g), 0, "nothing its stream does not offer");
  T.setEchoCan({ send_now: true, withdraw: true });
  assert.deepEqual([count(/data-echo-now/g), count(/data-echo-back/g)], [1, 3]);
  answer = () => okJSON({ ok: true });
  await T.sendQueuedNow();
  assert.deepEqual(cmds.pop(), ["send-now", {}]);
  answer = () => {
    assert.equal(count(/ disabled>/g), 4, "one at a time");
    T.syncPaneEcho(C, lines, []); // all come out of the queue
    assert.equal(shown(), 1, "one being sent again stays");
    T.syncPaneEcho(C, lines, [{ ...qs[1], at: 31 }, { ...qs[2], at: 32 }]);
    return okJSON({ ok: true, taken: false, unsent: [] });
  };
  input.value = "";
  await T.withdrawQueued(qs[0]);
  assert.deepEqual(cmds.pop(), ["withdraw", { at: 21, text: "甲", words: { 22: "乙\n\n附件：\n/tmp/b.png" } }]);
  assert.equal(input.value, "甲", "back in the draft");
  assert.equal(shown(), 2);
  assert.ok(box.innerHTML.includes("b.png"), "the image is still this page's: " + box.innerHTML);
  // The others could not go again: they come back too. A refusal changes nothing.
  input.value = "";
  answer = () => { T.syncPaneEcho(C, lines, []); return okJSON({ ok: true, taken: false, unsent: [{ text: "乙\n\n附件：\n/tmp/b.png", at: 31 }], warning: "x" }); };
  await T.withdrawQueued({ ...qs[2], at: 32 });
  assert.equal(input.value, "丙\n\n乙\n\n附件：\n/tmp/b.png");
  assert.equal(shown(), 0);
  input.value = "";
  T.syncPaneEcho(C, lines, [qs[2]]);
  answer = () => errJSON(409, "x", { code: "not_queued", error: "不在排队" });
  await T.withdrawQueued(qs[2]);
  assert.deepEqual([input.value, shown()], ["", 1]);
  // The answer ahead of the stream: nothing more is offered on the old queue, and the others keep this page's words.
  T.syncPaneEcho(C, lines, []);
  send("乙\n\n附件：\n/tmp/b.png"); await settle();
  T.syncPaneEcho(C, lines, [qs[0], qs[1]]);
  answer = () => okJSON({ ok: true, taken: false, unsent: [], unsure: [] });
  await T.withdrawQueued(qs[0]);
  assert.equal(count(/ disabled>/g), 3, "the old list takes no more");
  T.syncPaneEcho(C, lines, [{ ...qs[1], at: 41 }]);
  assert.ok(shown() === 1 && box.innerHTML.includes("b.png") && count(/ disabled>/g) === 0, box.innerHTML);
  // Words alike, one with an image: each its own.
  send("乙"); await settle();
  T.syncPaneEcho(C, lines, [{ ...qs[1], at: 41 }, { text: "乙\n附件：", at: 42, image: true }]);
  assert.ok(shown() === 3 && box.innerHTML.includes("发送中"), "the plain one is not that image's: " + box.innerHTML);
  T.syncPaneEcho(C, [...lines, user("乙", 1950)], [{ ...qs[1], at: 41 }, { text: "乙\n附件：", at: 42, image: true }]);
  assert.equal(shown(), 2, "its own line takes it");
  T.syncPaneEcho(C, [...lines, user("乙", 1950)], [{ ...qs[1], at: 41 }]);
  // Two images alike, this page having sent one: neither is taken for it.
  const twins = [{ ...qs[1], at: 41 }, { text: "同图\n附件：", at: 46, image: true }, { text: "同图\n附件：", at: 47, image: true }];
  send("同图\n\n附件：\n/tmp/c.png"); await settle();
  T.syncPaneEcho(C, lines.concat(user("乙", 1950)), twins);
  assert.equal(count(/步骤结束后送达/g), 3);
  assert.equal(shown(), 4, "its own stays apart till its line");
  T.syncPaneEcho(C, lines.concat(user("乙", 1950), user("同图\n[image:~/.calico/images/c.png]", 1955)), twins);
  assert.equal(shown(), 3);
  lines.push(user("乙", 1950), user("同图\n[image:~/.calico/images/c.png]", 1955));
  T.syncPaneEcho(C, lines, [{ ...qs[1], at: 41 }]);
  // One unsure beside one unsent: the first stays, to be checked; the second is back in the draft.
  send("丁"); await settle();
  T.syncPaneEcho(C, lines, [{ ...qs[1], at: 41 }, { text: "丁", at: 43 }, { text: "戊", at: 44 }]);
  input.value = "";
  answer = () => { T.syncPaneEcho(C, lines, []); return okJSON({ ok: true, taken: false, unsure: [{ text: "丁", at: 43 }], unsent: [{ text: "乙\n\n附件：\n/tmp/b.png", at: 41 }], warning: "断了" }); };
  await T.withdrawQueued({ text: "戊", at: 44 });
  assert.equal(input.value, "戊\n\n乙\n\n附件：\n/tmp/b.png");
  assert.ok(shown() === 1 && box.innerHTML.includes("等待接收"), box.innerHTML);
  T.syncPaneEcho(C, [...lines, user("丁", 1960)], []);
  lines.push(user("丁", 1960));
  send("乙\n\n附件：\n/tmp/b.png"); await settle();
  T.syncPaneEcho(C, lines, [qs[0], { ...qs[1], at: 41 }]);
  // A gateway's error ahead of the stream: the others still keep this page's words.
  answer = () => errJSON(502, "x", {});
  await T.withdrawQueued(qs[0]);
  T.setEchoStatus("idle");
  T.setEchoStatus("working");
  T.syncPaneEcho(C, lines, []);
  T.setEchoStatus("idle");
  assert.ok(box.innerHTML.includes("未确认送达"), "one that never landed says so: " + box.innerHTML);
  T.setEchoStatus("working");
  T.syncPaneEcho(C, lines, [{ ...qs[1], at: 45 }]);
  assert.ok(shown() === 1 && box.innerHTML.includes("b.png"), box.innerHTML);
  // A gateway's error says nothing of it: the text is kept.
  input.value = "";
  answer = () => errJSON(502, "x", {});
  await T.withdrawQueued({ ...qs[1], at: 45 });
  assert.equal(input.value, "乙\n\n附件：\n/tmp/b.png");
  input.value = "";
  T.setEchoCan({});
  T.syncPaneEcho(C, lines, []);

  // An unsent message returned to the composer after /new still belongs to its original session.
  pane.sid = "first";
  T.paneComposer().syncScope();
  answer = () => {
    pane.sid = "next";
    T.paneComposer().syncScope();
    return okJSON({ ok: true, unsent: ["先前的草稿"] });
  };
  await T.sendQueuedNow();
  assert.equal(input.value, "");
  pane.sid = "first";
  T.paneComposer().syncScope();
  assert.equal(input.value, "先前的草稿");
  input.value = "";
  delete pane.sid;
  T.paneComposer().syncScope();
  ctx.fetch = promptFetch;
  pane.kind = "codex";

  // 4. A failed send takes its echo back and the draft returns, also after leaving the pane.
  reply = () => errJSON(500, "x", { error: "发送失败", delivery: "rejected" });
  send("会失败"); await settle();
  assert.equal(shown(), 0);
  assert.equal(input.value, "会失败");
  hold = deferred();
  send("切走后失败");
  assert.equal(shown(), 1);
  input.value = "新草稿";
  go(K);
  assert.equal(shown(), 0, "another pane shows none of C's echoes");
  hold.resolve(); hold = null;
  await settle();
  go(C);
  assert.equal(shown(), 0);
  assert.equal(input.value, "切走后失败\n新草稿");
  reply = () => okJSON({ ok: true });

  // 5. None for a slash command; Claude Code echoes like Codex; both still send.
  input.value = "";
  th._msgs = old.slice();
  fetchCalls.length = 0;
  send("/compact");
  assert.equal(shown(), 0);
  await settle();
  go(K);
  th._msgs = old.slice();
  T.syncPaneEcho(K, th._msgs);
  send("给 Claude");
  assert.equal(shown(), 1, "a Claude send shows as sending too");
  await settle();
  assert.deepEqual(fetchCalls.filter((c) => c.url.startsWith("/api/session/")).map((c) => [c.url, JSON.parse(c.body)]),
    [["/api/session/prompt", { target: tgtC, input: { text: "/compact" } }], ["/api/session/prompt", { target: tgtK, input: { text: "给 Claude" } }]]);
  T.syncPaneEcho(K, [...old, user("给 Claude", 200)]);
  assert.equal(shown(), 0);

  // 6. A new session's first message, before it has any transcript, echoes too; the history a
  //    transcript found later brings along (older than the send) is no receipt.
  go(C);
  th._msgs = null;
  send("第一句");
  assert.equal(shown(), 1, "no transcript yet: still shown as sending");
  await settle();
  const history = { ...user("早先的", 10), started_at: 1 };
  T.syncPaneEcho(C, [history]);
  assert.equal(shown(), 1, "older history is no receipt");
  T.syncPaneEcho(C, [history, user("第一句", 20)]);
  assert.equal(shown(), 0);

  // 7. An image loading grows the echo, which scrolls with the thread: a chat at its bottom (less the growth) stays
  //    there, one read up stays put.
  box.offsetHeight = 100;
  send("看图"); await settle();
  box.offsetHeight = 300;
  Object.assign(th, { scrollHeight: 2000, scrollTop: 1600, clientHeight: 200 });
  box.dispatch("load");
  assert.equal(th.scrollTop, 2000, "at its bottom: stays there");
  box.offsetHeight = 400;
  Object.assign(th, { scrollTop: 1000, clientHeight: 100 });
  box.dispatch("load");
  assert.equal(th.scrollTop, 1000, "read up: stays put");

  console.log("OK: pane echo");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node JS regression test failed: %v\n%s", err, string(out))
	}
}
