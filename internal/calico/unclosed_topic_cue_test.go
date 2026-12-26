package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrossTopicSmartPendingNeverFalselyDismisses(t *testing.T) {
	t.Parallel()

	t.Run("unquoted cross-topic or untagged message never recedes named-topic opt or check", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		eChkA, _ := sp.ReplyWithTopic(mainThread, "数据库巡检报告出来了，麻烦确认下阈值。", "", nil, true, nil, SourceMeta{}, false, "数据库巡检")
		eOptA, _ := sp.ReplyWithTopic(mainThread, "版本发版窗口已就绪，要现在切灰度吗？", "", []string{"切灰度", "先等等"}, false, nil, SourceMeta{}, false, "版本发版评审")

		// 1. User sends an unquoted message (arrives untagged before Router classifies it).
		rec := call(http.MethodPost, "/api/super/say", map[string]any{"text": "顺便帮我看下日志告警规则"})
		if rec.Code != http.StatusOK {
			t.Fatalf("superSay status=%d body=%s", rec.Code, rec.Body.String())
		}
		var sayResp struct {
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &sayResp); err != nil || sayResp.Entry == "" {
			t.Fatalf("decode superSay resp: err=%v body=%s", err, rec.Body.String())
		}

		sp.mu.Lock()
		pendNow := sp.pendingLocked(time.Now())
		optPickBefore := sp.findEntryLocked(eOptA.ID).Pick
		chkPickBefore := sp.findEntryLocked(eChkA.ID).Pick
		sp.mu.Unlock()
		if optPickBefore != nil {
			t.Fatalf("named-topic --opt must NOT recede on untagged unquoted message, got Pick=%+v", optPickBefore)
		}
		if chkPickBefore != nil {
			t.Fatalf("named-topic --check must NOT recede, got Pick=%+v", chkPickBefore)
		}
		if len(pendNow) != 2 {
			t.Fatalf("pending count after unquoted say = %d (%+v), want 2", len(pendNow), pendNow)
		}

		// 2. Router classifies that user message under a DIFFERENT topic ("日志告警排查").
		sp.ReplyWithTopic(mainThread, "好的，我来查日志告警规则。", sayResp.Entry, nil, false, nil, SourceMeta{}, false, "日志告警排查")

		sp.mu.Lock()
		u1 := sp.findEntryLocked(sayResp.Entry)
		optPickAfterDiff := sp.findEntryLocked(eOptA.ID).Pick
		pendAfterDiff := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if u1 == nil || u1.Topic != "日志告警排查" {
			t.Fatalf("expected u1 backbound to 日志告警排查, got %+v", u1)
		}
		if optPickAfterDiff != nil {
			t.Fatalf("cross-topic classification must NOT recede old topic --opt, got Pick=%+v", optPickAfterDiff)
		}
		if len(pendAfterDiff) != 2 {
			t.Fatalf("pending count after cross-topic reply = %d (%+v), want 2", len(pendAfterDiff), pendAfterDiff)
		}

		// 3. Another unquoted casual exchange without --topic also leaves both pending.
		rec2 := call(http.MethodPost, "/api/super/say", map[string]any{"text": "明白了谢谢"})
		if rec2.Code != http.StatusOK {
			t.Fatalf("second superSay status=%d", rec2.Code)
		}
		sp.Reply(mainThread, "不客气！", "", nil)
		sp.mu.Lock()
		pendAfterCasual := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if len(pendAfterCasual) != 2 {
			t.Fatalf("casual untagged exchange must NOT clear named-topic pending, got %d (%+v)", len(pendAfterCasual), pendAfterCasual)
		}
	})

	t.Run("same-topic unquoted reply recedes recent opt on backbind but never check", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		eOpt, _ := sp.ReplyWithTopic(mainThread, "灰度比例选 10% 还是 20%？", "", []string{"10%", "20%"}, false, nil, SourceMeta{}, false, "灰度发布")

		rec := call(http.MethodPost, "/api/super/say", map[string]any{"text": "先 10% 观察半小时"})
		if rec.Code != http.StatusOK {
			t.Fatalf("superSay status=%d", rec.Code)
		}
		var sayResp struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &sayResp)

		// Before topic classification, eOpt stays open (zero premature recede).
		sp.mu.Lock()
		if p := sp.findEntryLocked(eOpt.ID).Pick; p != nil {
			sp.mu.Unlock()
			t.Fatalf("expected nil Pick before backbind, got %+v", p)
		}
		sp.mu.Unlock()

		// Router confirms the unquoted user message belongs to the SAME topic ("灰度发布").
		sp.ReplyWithTopic(mainThread, "收到，按 10% 切灰度并观察 30 分钟。", sayResp.Entry, nil, false, nil, SourceMeta{}, false, "灰度发布")

		sp.mu.Lock()
		pAfter := sp.findEntryLocked(eOpt.ID).Pick
		pendAfterOpt := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if pAfter == nil || pAfter.State != PickStateReceded {
			t.Fatalf("same-topic backbind should recede recent --opt, got Pick=%+v", pAfter)
		}
		if len(pendAfterOpt) != 0 {
			t.Fatalf("expected 0 pending after same-topic recede, got %+v", pendAfterOpt)
		}

		// Pure --check card in same topic must NEVER auto-recede even on same-topic backbind.
		eChk, _ := sp.ReplyWithTopic(mainThread, "回滚脚本链接已贴好，空了点一下确认。", "", nil, true, nil, SourceMeta{}, false, "上线核对")
		rec2 := call(http.MethodPost, "/api/super/say", map[string]any{"text": "先记着，等会我看"})
		var sayResp2 struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(rec2.Body.Bytes(), &sayResp2)
		sp.ReplyWithTopic(mainThread, "好，提醒我留着。", sayResp2.Entry, nil, false, nil, SourceMeta{}, false, "上线核对")

		sp.mu.Lock()
		chkPick := sp.findEntryLocked(eChk.ID).Pick
		pendChk := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if chkPick != nil {
			t.Fatalf("pure --check must NEVER auto-recede on same-topic unquoted message, got Pick=%+v", chkPick)
		}
		if len(pendChk) != 1 || pendChk[0].ID != eChk.ID {
			t.Fatalf("expected --check %s still pending, got %+v", eChk.ID, pendChk)
		}
	})

	t.Run("interleaved topics: same-topic follow-up recedes only its own topic", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		eOptB, _ := sp.ReplyWithTopic(mainThread, "接口字段用驼峰还是下划线？", "", []string{"驼峰", "下划线"}, false, nil, SourceMeta{}, false, "接口联调")
		eOptA, _ := sp.ReplyWithTopic(mainThread, "今晚发版窗口确认 22:00 吗？", "", []string{"确认 22:00", "改期"}, false, nil, SourceMeta{}, false, "发版审批")

		// User replies unquoted to Topic B ("接口联调") right after Topic A's card.
		rec := call(http.MethodPost, "/api/super/say", map[string]any{"text": "统一用下划线"})
		var sayResp struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &sayResp)

		sp.ReplyWithTopic(mainThread, "明白，接口联调这边统一用下划线。", sayResp.Entry, nil, false, nil, SourceMeta{}, false, "接口联调")

		sp.mu.Lock()
		pickB := sp.findEntryLocked(eOptB.ID).Pick
		pickA := sp.findEntryLocked(eOptA.ID).Pick
		pend := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if pickB == nil || pickB.State != PickStateReceded {
			t.Fatalf("Topic B --opt should recede on same-topic follow-up, got Pick=%+v", pickB)
		}
		if pickA != nil {
			t.Fatalf("Topic A --opt must remain completely untouched, got Pick=%+v", pickA)
		}
		if len(pend) != 1 || pend[0].ID != eOptA.ID {
			t.Fatalf("pending = %+v, want only Topic A (%s)", pend, eOptA.ID)
		}
	})

	t.Run("indirect cross-topic quote never resolves pending; explicit quote or dismiss does", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		now := time.Now()
		sp.mu.Lock()
		root := sp.addEntryReLocked("user", mainThread, "综合事项汇总", "", "", nil)
		root.At = now.Add(-10 * time.Minute)

		eOptA := sp.addEntryReplyLocked("calico", mainThread, "主题甲需要拍板", "", "", &Quote{Entry: root.ID, Who: "你", Text: root.Text}, []string{"方案一", "方案二"}, false)
		eOptA.Topic = "主题甲"
		eOptA.At = now.Add(-5 * time.Minute)

		eChkA := sp.addEntryReplyLocked("calico", mainThread, "主题甲请勾选确认", "", "", &Quote{Entry: root.ID, Who: "你", Text: root.Text}, nil, true)
		eChkA.Topic = "主题甲"
		eChkA.At = now.Add(-4 * time.Minute)

		// Indirect user reply on shared root belonging to a DIFFERENT topic ("主题乙").
		uCross := sp.addEntryReLocked("user", mainThread, "主题乙这边我先处理掉", "", "", &Quote{Entry: root.ID, Who: "你", Text: root.Text})
		uCross.Topic = "主题乙"
		uCross.At = now.Add(-2 * time.Minute)

		pendCross := sp.pendingLocked(now)
		if len(pendCross) != 2 {
			sp.mu.Unlock()
			t.Fatalf("cross-topic indirect reply must NOT resolve Topic A pending, got %+v", pendCross)
		}

		// Explicit direct quote of eOptA DOES resolve eOptA even with different topic, leaving eChkA open.
		uDirect := sp.addEntryReLocked("user", mainThread, "这个选方案二", "", "", &Quote{Entry: eOptA.ID, Who: "Calico", Text: eOptA.Text})
		uDirect.Topic = "主题乙"
		uDirect.At = now.Add(-1 * time.Minute)
		pendAfterDirect := sp.pendingLocked(now)
		sp.mu.Unlock()

		if len(pendAfterDirect) != 1 || pendAfterDirect[0].ID != eChkA.ID {
			t.Fatalf("after explicit quote of eOptA, want only eChkA (%s) pending, got %+v", eChkA.ID, pendAfterDirect)
		}

		sp.Dismiss(eChkA.ID)
		sp.mu.Lock()
		pendDone := sp.pendingLocked(now)
		sp.mu.Unlock()
		if len(pendDone) != 0 {
			t.Fatalf("after explicit dismiss, want 0 pending, got %+v", pendDone)
		}
	})

	t.Run("duplicate option sets across different topics never auto-supersede", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		eA, _ := sp.ReplyWithTopic(mainThread, "灰度发布要继续吗？", "", []string{"确认继续", "先暂缓"}, false, nil, SourceMeta{}, false, "灰度发布")
		eB, _ := sp.ReplyWithTopic(mainThread, "压测扩容要继续吗？", "", []string{"确认继续", "先暂缓"}, false, nil, SourceMeta{}, false, "压测扩容")
		eUntagged, _ := sp.Reply(mainThread, "临时脚本要继续吗？", "", []string{"确认继续", "先暂缓"})

		sp.mu.Lock()
		for _, tc := range []struct {
			name string
			id   string
		}{{"Topic A", eA.ID}, {"Topic B", eB.ID}, {"Untagged", eUntagged.ID}} {
			if p := sp.findEntryLocked(tc.id).Pick; p != nil {
				sp.mu.Unlock()
				t.Fatalf("%s card must NOT be superseded across topic boundary, got Pick=%+v", tc.name, p)
			}
		}
		// Reconcile pass on reload must also respect topic boundaries.
		closedOnReconcile := sp.reconcileDuplicateOptionsLocked(time.Now())
		sp.mu.Unlock()
		if len(closedOnReconcile) != 0 {
			t.Fatalf("reconcileDuplicateOptionsLocked must NOT close cross-topic cards, closed=%v", closedOnReconcile)
		}

		// Picking eB must NOT sweep eA or eUntagged.
		rec := call(http.MethodPost, "/api/super/say", map[string]any{"text": "确认继续", "re": eB.ID, "pick": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("pick superSay status=%d body=%s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		if p := sp.findEntryLocked(eA.ID).Pick; p != nil {
			sp.mu.Unlock()
			t.Fatalf("picking Topic B must NOT sweep Topic A, got Pick=%+v", p)
		}
		if p := sp.findEntryLocked(eUntagged.ID).Pick; p != nil {
			sp.mu.Unlock()
			t.Fatalf("picking Topic B must NOT sweep untagged card, got Pick=%+v", p)
		}
		sp.mu.Unlock()

		// Writing a duplicate card in the SAME topic ("灰度发布") still supersedes eA cleanly.
		eA2, _ := sp.ReplyWithTopic(mainThread, "再确认一次：灰度发布要继续吗？", "", []string{"确认继续", "先暂缓"}, false, nil, SourceMeta{}, false, "灰度发布")
		sp.mu.Lock()
		pickA := sp.findEntryLocked(eA.ID).Pick
		pickA2 := sp.findEntryLocked(eA2.ID).Pick
		sp.mu.Unlock()
		if pickA == nil || pickA.State != PickStateSuperseded || pickA.By != eA2.ID {
			t.Fatalf("same-topic duplicate should supersede eA by %s, got %+v", eA2.ID, pickA)
		}
		if pickA2 != nil {
			t.Fatalf("newest same-topic card eA2 should remain open, got %+v", pickA2)
		}
	})

	t.Run("external channel unquoted message does not recede named-topic opt", func(t *testing.T) {
		t.Parallel()
		sp, db, _ := newPendingTestEnv(t)
		mgr := newIntegrationManager(sp, db, nil)
		sink := &managerSink{mgr: mgr, kind: "feishu"}

		eOpt, _ := sp.ReplyWithTopic(mainThread, "发版窗口需要拍板", "", []string{"今晚发", "明天发"}, false, nil, SourceMeta{}, false, "发版窗口")
		if err := sink.EmitHuman(context.Background(), HumanEvent{
			Thread: mainThread,
			From:   "tester",
			Text:   "顺便问下周报模板放哪了",
		}); err != nil {
			t.Fatalf("EmitHuman failed: %v", err)
		}

		sp.mu.Lock()
		pick := sp.findEntryLocked(eOpt.ID).Pick
		pend := sp.pendingLocked(time.Now())
		sp.mu.Unlock()
		if pick != nil {
			t.Fatalf("external unquoted message must NOT recede named-topic --opt, got Pick=%+v", pick)
		}
		if len(pend) != 1 || pend[0].ID != eOpt.ID {
			t.Fatalf("expected eOpt still pending, got %+v", pend)
		}
	})
}

func TestWebUnclosedTopicCueContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert");

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);

// ── 1) CSS contracts for restrained sidebar micro-badge & pending bar topic title ──
for (const sel of [
  ".th-pop-main.has-cue",
  ".th-pop-cue",
  ".th-pop-cue.is-opt",
  ".th-pop-cue.is-check",
  ".th-pop-item.is-pending-opt .th-pop-dot.is-attn",
  ".pending-topic-group",
  ".pending-topic",
  ".pending-kind",
  ".pending-kind.is-opt",
]) {
  assert.ok(cssSrc.includes(sel), "CSS must define " + sel);
}

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = 1;
    this.tagName = String(tag).toUpperCase();
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + ">";
    this._attrs = new Map();
    this._classes = new Set();
    this._qs = {};
    this._innerHTML = "";
    this.hidden = false;
    this.disabled = false;
    this.value = "";
    this.scrollTop = 0;
    this.scrollHeight = 300;
    this.clientWidth = 1100;
    this.clientHeight = 760;
    this.offsetWidth = 300;
    this.offsetHeight = 600;
    this.offsetParent = {};
    this.isConnected = true;
    this.style = { setProperty() {}, getPropertyValue: () => "", removeProperty() {} };
    const self = this;
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); },
      remove: (...cs) => { for (const c of cs) self._classes.delete(c); },
      toggle: (c, f) => { const on = f === undefined ? !self._classes.has(c) : !!f; if (on) self._classes.add(c); else self._classes.delete(c); return on; },
      contains: (c) => self._classes.has(c),
    };
    this.dataset = {};
    if (id) this._attrs.set("id", id);
  }
  get innerHTML() { return this._innerHTML; }
  set innerHTML(v) { this._innerHTML = String(v ?? ""); }
  get textContent() { return this._text || ""; }
  set textContent(v) { this._text = String(v ?? ""); }
  get children() { return this._children || []; }
  get firstElementChild() { return (this._children || [])[0] || null; }
  get lastElementChild() { const c = this._children || []; return c[c.length - 1] || null; }
  appendChild(n) { if (!this._children) this._children = []; this._children.push(n); return n; }
  append(...ns) { for (const n of ns) this.appendChild(n); }
  insertBefore(n) { return this.appendChild(n); }
  removeChild(n) { return n; }
  remove() {}
  replaceChildren(...ns) { this._children = [...ns]; }
  setAttribute(k, v) { this._attrs.set(k, String(v)); }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  removeAttribute(k) { this._attrs.delete(k); }
  addEventListener() {}
  removeEventListener() {}
  querySelector(sel) {
    if (sel === "dialog[open]") return null;
    if (!this._qs[sel]) this._qs[sel] = new DomNode("DIV");
    return this._qs[sel];
  }
  querySelectorAll() { return []; }
  closest() { return null; }
  contains() { return false; }
  focus() {}
  blur() {}
  getBoundingClientRect() { return { top: 0, left: 0, right: 200, bottom: 32, width: 200, height: 32 }; }
}

async function runSuite(label, appSrc) {
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = new DomNode(sel.includes("input") ? "TEXTAREA" : "DIV", sel.startsWith("#") ? sel.slice(1) : "");
      el.parentElement = new DomNode("DIV");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = new DomNode("BUTTON");
    f._qs[".files"] = new DomNode("DIV");
    f._qs[".attach"] = new DomNode("BUTTON");
    f._qs['input[type="file"]'] = new DomNode("INPUT");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  const storage = new Map();
  const listeners = new Map();
  const doc = {
    documentElement: new DomNode("HTML"),
    body: new DomNode("BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("DIV"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
    cancelAnimationFrame() {},
    setTimeout: () => 1,
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of listeners.get(ev?.type) || []) fn(ev);
      return true;
    },
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder,
    TextDecoder,
    AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async (url) => (String(url || "").includes("/api/super/dismiss")
      ? { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }
      : { ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }),
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error,
    TypeError, Uint8Array, Intl,
    performance: { now: () => Date.now() },
    encodeURIComponent,
    decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1") },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: DomNode,
    Element: DomNode,
    Node: DomNode,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const hook = [
    "window.__calicoTest = {",
    "  setView: (v) => { view = v; },",
    "  setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "  setSup: (s) => {",
    "    sup = normSup(s);",
    "    dismissedLocal.clear();",
    "    pickedReplyOpts.clear();",
    "    pendingSays.length = 0;",
    "  },",
    "  setPendingOpen: (v) => { pendingOpen = !!v; },",
    "  renderSuper: (o) => renderSuper(o),",
    "  renderPendingBar: (o) => renderPendingBar(o),",
    "  dismissPending: (id) => dismissPending(id),",
    "  findAdjacentRecedeTarget: (list, idx) => findAdjacentRecedeTarget(list, idx),",
    "  userReplyResolvesEntry: (u, t, list) => userReplyResolvesEntry(u, t, list),",
    "  threadPendingKind: (th, list) => threadPendingKind(th, list),",
    "  computeReplyThreads: (list) => computeReplyThreads(list),",
    "};",
  ].join("\n");
  const needle = "})();";
  const idx = appSrc.lastIndexOf(needle);
  assert.ok(idx > 0, label + ": expected IIFE closing");
  const patched = appSrc.slice(0, idx) + hook + appSrc.slice(idx);
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(patched), ctx, { filename: label });
  const T = ctx.window.__calicoTest;

  const now = Date.now();
  const ts = (minAgo) => new Date(now - minAgo * 60000).toISOString();

  // ── 2) Sidebar 3-tier sorting + restrained badges (zh & en) ──
  const entries = [
    // Tier 0 (older activity, -8m): --opt is NOT the latest entry (followed by plain Calico note), MUST still pin at Tier 0 & show 待拍板!
    { id: "opt1", role: "user", text: "准备切版", at: ts(20), topic: "灰度切版拍板" },
    { id: "opt2", role: "calico", text: "切版方案 A 还是 B？", at: ts(10), re: { entry: "opt1", who: "你", text: "准备切版" }, topic: "灰度切版拍板", options: ["方案 A", "方案 B"] },
    { id: "opt3", role: "calico", text: "顺便附上了压测对比图。", at: ts(8), re: { entry: "opt2", who: "Calico", text: "切版方案" }, topic: "灰度切版拍板" },

    // Tier 0 (newer activity, -5m): --check only -> 待处理, sorts ahead of opt1 inside Tier 0 because -5m > -8m.
    { id: "chk1", role: "user", text: "整理发布清单", at: ts(18), topic: "发布清单核对" },
    { id: "chk2", role: "calico", text: "清单整理好了，确认一眼。", at: ts(5), re: { entry: "chk1", who: "你", text: "整理发布清单" }, topic: "发布清单核对", check: true },

    // Tier 0 (mixed --opt + --check, -9m): --opt cue (待拍板) wins over --check; dismissing opt transitions to 待处理!
    { id: "mix1", role: "user", text: "排查缓存抖动", at: ts(25), topic: "缓存抖动专项" },
    { id: "mix2", role: "calico", text: "请拍板扩容规格", at: ts(12), re: { entry: "mix1", who: "你", text: "排查缓存抖动" }, topic: "缓存抖动专项", options: ["扩 2 节点", "扩 4 节点"] },
    { id: "mix3", role: "calico", text: "监控大盘链接请过目", at: ts(9), re: { entry: "mix2", who: "Calico", text: "请拍板" }, topic: "缓存抖动专项", check: true },

    // Tier 1 (running workers, newer than ALL Tier 0 topics: -4m and -2m)
    { id: "run1", role: "user", text: "跑老回归", at: ts(15), topic: "老回归测试" },
    { id: "run2", role: "calico", text: "已派 wk-old 在跑。", at: ts(4), re: { entry: "run1", who: "你", text: "跑老回归" }, topic: "老回归测试" },
    { id: "run3", role: "user", text: "跑新压测", at: ts(14), topic: "新压测任务" },
    { id: "run4", role: "calico", text: "已派 wk-new 在跑。", at: ts(2), re: { entry: "run3", who: "你", text: "跑新压测" }, topic: "新压测任务" },

    // Tier 2 (settled history, NEWEST timestamp overall: -1m!)
    { id: "his1", role: "user", text: "看下旧工单", at: ts(12), topic: "已闭环历史话题" },
    { id: "his2", role: "calico", text: "已经全部处理完了。", at: ts(3), re: { entry: "his1", who: "你", text: "看下旧工单" }, topic: "已闭环历史话题" },
    { id: "his3", role: "user", text: "好的辛苦", at: ts(1), re: { entry: "his2", who: "Calico", text: "已经全部处理完了。" }, topic: "已闭环历史话题" },

    // Untagged pending item (for pending bar fallback check)
    { id: "ut1", role: "calico", text: "临时确认一下测试账号密码是否更新？", at: ts(6), check: true },
  ];

  const workers = [
    { name: "wk-old", kind: "codex", status: "working", pane_id: "w1:p1", topic: "老回归测试", created_at: ts(4) },
    { name: "wk-new", kind: "codex", status: "working", pane_id: "w2:p1", topic: "新压测任务", created_at: ts(2) },
  ];
  const agents = [
    { pane_id: "w1:p1", name: "wk-old", kind: "codex", status: "working", is_agent: true },
    { pane_id: "w2:p1", name: "wk-new", kind: "codex", status: "working", is_agent: true },
  ];
  const pending = [
    { id: "opt2", at: ts(10), summary: "切版方案 A 还是 B？", options: ["方案 A", "方案 B"], kind: "opt" },
    { id: "mix2", at: ts(12), summary: "请拍板扩容规格", options: ["扩 2 节点", "扩 4 节点"], kind: "opt" },
    { id: "chk2", at: ts(5), summary: "清单整理好了，确认一眼。", check: true, kind: "check" },
    { id: "ut1", at: ts(6), summary: "临时确认一下测试账号密码是否更新？", check: true, kind: "check" },
    { id: "mix3", at: ts(9), summary: "监控大盘链接请过目", check: true, kind: "check" },
  ];

  T.setView("calico");
  T.setState({ agents, workspaces: [], panes: [] });
  T.setSup({ entries, workers, pending });
  ctx.window.CalicoI18n.setLang("zh");
  T.renderSuper({ force: true });

  const listHtml = getEl("#calico-threads-list").innerHTML;
  const rows = listHtml.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  const order = rows.map((h) => (h.match(/data-th-pick="([^"]+)"/) || [])[1]);
  assert.deepEqual(
    order,
    ["chk1", "opt1", "mix1", "run3", "run1", "his1"],
    label + ": sidebar must sort Tier 0 (named pending DESC: chk1 -5m, opt1 -8m, mix1 -9m; standalone untagged --check ut1 stays in pending bar only) > Tier 1 (running DESC: run3 -2m, run1 -4m) > Tier 2 (history: his1 -1m); got " + JSON.stringify(order)
  );

  const rowOf = (id) => rows.find((h) => h.includes('data-th-pick="' + id + '"')) || "";
  assert.ok(
    rowOf("opt1").includes('class="th-pop-dot is-attn"') &&
    rowOf("opt1").includes("is-pending-opt") &&
    rowOf("opt1").includes('data-th-pending-kind="opt"') &&
    rowOf("opt1").includes('class="th-pop-cue is-opt"') &&
    rowOf("opt1").includes(">待拍板<"),
    label + ": --opt topic (even when --opt is not th.latest) must render 待拍板 badge: " + rowOf("opt1")
  );
  assert.ok(
    rowOf("chk1").includes('class="th-pop-dot is-attn"') &&
    rowOf("chk1").includes("is-pending-check") &&
    rowOf("chk1").includes('data-th-pending-kind="check"') &&
    rowOf("chk1").includes('class="th-pop-cue is-check"') &&
    rowOf("chk1").includes(">待处理<"),
    label + ": --check-only topic must render 待处理 badge: " + rowOf("chk1")
  );
  assert.ok(
    rowOf("mix1").includes('data-th-pending-kind="opt"') && rowOf("mix1").includes(">待拍板<"),
    label + ": mixed --opt + --check topic must prioritize 待拍板: " + rowOf("mix1")
  );
  assert.ok(
    !rowOf("run3").includes("th-pop-cue") && rowOf("run3").includes('data-th-active="1"'),
    label + ": running-only topic has no pending cue badge"
  );
  assert.ok(
    rowOf("his1").includes("is-inactive") && !rowOf("his1").includes("th-pop-cue"),
    label + ": settled history topic sinks with no cue badge"
  );

  // Switch language to English -> Needs decision / To do
  ctx.window.CalicoI18n.setLang("en");
  T.renderSuper({ force: true });
  const enRows = getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  const enRowOf = (id) => enRows.find((h) => h.includes('data-th-pick="' + id + '"')) || "";
  assert.ok(enRowOf("opt1").includes(">Needs decision<"), label + ": en --opt badge must be Needs decision");
  assert.ok(enRowOf("chk1").includes(">To do<"), label + ": en --check badge must be To do");

  // ── 3) Top pending bar prioritizes opt > check > later + topic title & compact action cue (zh & en) ──
  // Highest-priority newest opt item is opt2 (topic "灰度切版拍板", --opt), outranking newer --check chk2!
  assert.ok(
    getEl("#pending-bar").innerHTML.includes('data-goto-pending="opt2"') &&
    getEl("#pending-bar").innerHTML.includes('<span class="pending-topic">灰度切版拍板</span>') &&
    getEl("#pending-bar").innerHTML.includes('<span class="pending-kind is-opt">Needs decision</span>'),
    label + ": en pending bar must prioritize opt (Needs decision): " + getEl("#pending-bar").innerHTML
  );

  ctx.window.CalicoI18n.setLang("zh");
  T.setPendingOpen(true);
  T.renderSuper({ force: true });
  const zhBar = getEl("#pending-bar").innerHTML;
  assert.ok(
    zhBar.includes('data-goto-pending="opt2"') &&
    zhBar.includes('<span class="pending-topic">灰度切版拍板</span>') &&
    zhBar.includes('<span class="pending-kind is-opt">待拍板</span>'),
    label + ": zh pending bar must prioritize opt (待拍板): " + zhBar
  );
  const zhList = getEl("#pending-list").innerHTML;
  assert.ok(
    zhList.includes('data-goto-pending="chk2"') &&
    zhList.includes('<span class="pending-topic">发布清单核对</span>') &&
    zhList.includes('<span class="pending-kind is-check">待处理</span>'),
    label + ": expanded pending list shows topic + 待处理 for --check: " + zhList
  );
  assert.ok(
    zhList.indexOf('data-goto-pending="opt2"') < zhList.indexOf('data-goto-pending="chk2"'),
    label + ": expanded pending list orders opt ahead of check: " + zhList
  );
  assert.ok(
    zhList.includes('data-goto-pending="ut1"') &&
    zhList.includes('<span class="pending-sum">临时确认一下测试账号密码是否更新？</span>'),
    label + ": expanded pending list falls back to summary for untagged item: " + zhList
  );

  // Thread-inherited topic (entry itself has NO topic, its parent root has topic)
  const inheritedEntries = [
    { id: "inh1", role: "user", text: "规划一下下周评审", at: ts(10), topic: "未闭环话题强提示" },
    { id: "inh2", role: "calico", text: "确认是否直接推进方案？", at: ts(2), re: { entry: "inh1", who: "你", text: "规划一下下周评审" }, options: ["直接推进", "再议"] },
  ];
  T.setSup({
    entries: inheritedEntries,
    workers: [],
    pending: [{ id: "inh2", at: ts(2), summary: "确认是否直接推进方案？", options: ["直接推进", "再议"] }],
  });
  T.setPendingOpen(false);
  T.renderSuper({ force: true });
  const inhBar = getEl("#pending-bar").innerHTML;
  assert.ok(
    inhBar.includes('data-goto-pending="inh2"') &&
    inhBar.includes('<span class="pending-topic">未闭环话题强提示</span>') &&
    inhBar.includes('<span class="pending-kind is-opt">待拍板</span>'),
    label + ": pending bar derives topic from thread when entry itself has no topic: " + inhBar
  );

  // Untagged single pending item falls back to original summary bar
  T.setSup({
    entries: [{ id: "plain1", role: "calico", text: "请看下普通兜底文案", at: ts(1), check: true }],
    workers: [],
    pending: [{ id: "plain1", at: ts(1), summary: "请看下普通兜底文案", check: true }],
  });
  T.renderSuper({ force: true });
  const plainBar = getEl("#pending-bar").innerHTML;
  assert.ok(
    plainBar.includes('<span class="pending-label">待处理</span>') &&
    plainBar.includes('<span class="pending-sum">请看下普通兜底文案</span>') &&
    !plainBar.includes("pending-topic"),
    label + ": untagged pending bar must preserve original summary fallback: " + plainBar
  );

  // Dismissing --opt in mixed topic downgrades badge from 待拍板 -> 待处理; dismissing --check too demotes to history
  T.setSup({ entries, workers, pending });
  T.renderSuper({ force: true });
  await T.dismissPending("mix2");
  const afterMixOptDismiss = (getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || []);
  const mixAfter = afterMixOptDismiss.find((h) => h.includes('data-th-pick="mix1"')) || "";
  assert.ok(
    mixAfter.includes('data-th-pending-kind="check"') && mixAfter.includes(">待处理<"),
    label + ": dismissing --opt while --check stays open transitions cue to 待处理: " + mixAfter
  );
  await T.dismissPending("mix3");
  const afterMixAllDismiss = (getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || []);
  const mixSettled = afterMixAllDismiss.find((h) => h.includes('data-th-pick="mix1"')) || "";
  assert.ok(
    mixSettled.includes("is-inactive") && !mixSettled.includes("is-pending") && !mixSettled.includes("th-pop-cue"),
    label + ": dismissing last pending item clears cue and demotes topic to history: " + mixSettled
  );

  // ── 4) Frontend cross-topic optimistic protection ──
  // 4a) Unquoted user message (topic "") right after named-topic --opt must NOT recede
  const listNamedVsUntagged = [
    { id: "c1", role: "calico", text: "选哪个？", at: ts(1), topic: "灰度发布", options: ["A", "B"] },
    { id: "u1", role: "user", text: "顺便问个问题", at: ts(0), _localId: "loc-1" },
  ];
  assert.equal(T.findAdjacentRecedeTarget(listNamedVsUntagged, 1), null, label + ": untagged unquoted send must NOT optimistically recede named-topic --opt");

  // 4b) Different named topics must NOT recede
  const listDiffTopics = [
    { id: "c1", role: "calico", text: "选哪个？", at: ts(1), topic: "灰度发布", options: ["A", "B"] },
    { id: "u1", role: "user", text: "日志查一下", at: ts(0), topic: "日志排查" },
  ];
  assert.equal(T.findAdjacentRecedeTarget(listDiffTopics, 1), null, label + ": different-topic send must NOT recede old topic --opt");

  // 4c) Same named topic DOES recede
  const listSameTopic = [
    { id: "c1", role: "calico", text: "选哪个？", at: ts(1), topic: "灰度发布", options: ["A", "B"] },
    { id: "u1", role: "user", text: "选 A", at: ts(0), topic: "灰度发布" },
  ];
  assert.equal(T.findAdjacentRecedeTarget(listSameTopic, 1)?.id, "c1", label + ": same-topic unquoted send recedes recent --opt");

  // 4d) Legacy both-untagged <5m still recedes
  const listLegacy = [
    { id: "c1", role: "calico", text: "选哪个？", at: ts(1), options: ["A", "B"] },
    { id: "u1", role: "user", text: "选 A", at: ts(0), _localId: "loc-2" },
  ];
  assert.equal(T.findAdjacentRecedeTarget(listLegacy, 1)?.id, "c1", label + ": legacy untagged <5m --opt still recedes");

  // 4e) Indirect reply across conflicting topics must NOT resolve; explicit quote DOES
  const chainEntries = [
    { id: "r1", role: "user", text: "汇总", at: ts(10) },
    { id: "cA", role: "calico", text: "主题甲选项", at: ts(5), re: { entry: "r1" }, topic: "主题甲", options: ["A", "B"] },
    { id: "uB", role: "user", text: "主题乙补充", at: ts(2), re: { entry: "r1" }, topic: "主题乙" },
    { id: "uDirect", role: "user", text: "直接回主题甲", at: ts(1), re: { entry: "cA" }, topic: "主题乙" },
  ];
  assert.equal(T.userReplyResolvesEntry(chainEntries[2], chainEntries[1], chainEntries), false, label + ": indirect cross-topic reply must NOT resolve Topic A");
  assert.equal(T.userReplyResolvesEntry(chainEntries[3], chainEntries[1], chainEntries), true, label + ": direct quote of cA MUST resolve cA");
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAsset(tgt.file));
  }
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("node unclosed topic cue contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
}
