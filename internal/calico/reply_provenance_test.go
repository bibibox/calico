package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestReplyProvenancePriorityAndWorkerAttribution(t *testing.T) {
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

	now := time.Now()
	sp.mu.Lock()
	uA := sp.addEntryLocked("user", mainThread, "帮我修复分页边界问题", "", "")
	uA.At = now.Add(-20 * time.Minute)
	uA.Topic = "性能优化"

	uB := sp.addEntryLocked("user", mainThread, "顺便跑一轮并发压测", "", "")
	uB.At = now.Add(-18 * time.Minute)
	uB.Topic = "性能优化"

	uExplicit := sp.addEntryLocked("user", mainThread, "先确认指标口径", "", "")
	uExplicit.At = now.Add(-15 * time.Minute)
	uExplicit.Topic = "性能优化"

	pickedCard := sp.addEntryLocked("calico", mainThread, "要启用全量压测吗？", "", "")
	pickedCard.At = now.Add(-14 * time.Minute)
	pickedCard.Topic = "性能优化"
	pickedCard.Options = []string{"全量压测", "仅抽样"}
	pickedCard.Pick = &DecisionPick{State: "picked", Text: "全量压测", At: now.Add(-13 * time.Minute)}

	standaloneCalico := sp.addEntryLocked("calico", mainThread, "基线巡检已开始", "", "")
	standaloneCalico.At = now.Add(-12 * time.Minute)
	standaloneCalico.Topic = "性能优化"

	sp.st.Workers["wk-a"] = &Worker{
		Name: "wk-a", Label: "修分页", Kind: "codex", Thread: mainThread,
		OriginEntry: uA.ID, Topic: "性能优化", CreatedAt: now.Add(-19 * time.Minute),
	}
	sp.st.Workers["wk-b"] = &Worker{
		Name: "wk-b", Label: "压测验证", Kind: "claude", Thread: mainThread,
		OriginEntry: uB.ID, Topic: "性能优化", CreatedAt: now.Add(-17 * time.Minute),
	}
	sp.st.Workers["wk-picked"] = &Worker{
		Name: "wk-picked", Label: "全量压测", Kind: "codex", Thread: mainThread,
		OriginEntry: pickedCard.ID, Topic: "性能优化", CreatedAt: now.Add(-13 * time.Minute),
	}
	sp.st.Workers["wk-calico-orig"] = &Worker{
		Name: "wk-calico-orig", Label: "基线复核", Kind: "codex", Thread: mainThread,
		OriginEntry: standaloneCalico.ID, Topic: "性能优化", CreatedAt: now.Add(-11 * time.Minute),
	}
	sp.st.Workers["wk-label-only"] = &Worker{
		Name: "wk-label-only", Label: "后台压测", Kind: "claude", Thread: mainThread,
		Topic: "性能优化", CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-unnamed"] = &Worker{
		Name: "wk-unnamed", Kind: "claude", Thread: mainThread,
		Topic: "性能优化", CreatedAt: now.Add(-9 * time.Minute),
	}
	sp.st.Workers["wk-other-topic"] = &Worker{
		Name: "wk-other-topic", Label: "其他任务", Kind: "claude", Thread: mainThread,
		Topic: "其他话题", CreatedAt: now.Add(-8 * time.Minute),
	}

	tWkA := sp.ingestLocked("worker", mainThread, "wk-a", "report from wk-a:\n分页已修", "", "", "wk-a")
	tWkB := sp.ingestLocked("worker", mainThread, "wk-b", "report from wk-b:\n压测 QPS +30%", "", "", "wk-b")
	tWkLabel := sp.ingestLocked("worker", mainThread, "wk-label-only", "report from wk-label-only:\n后台压测完成", "", "", "wk-label-only")
	tWkUnnamed := sp.ingestLocked("worker", mainThread, "wk-unnamed", "report from wk-unnamed:\ndone", "", "", "wk-unnamed")
	tWkOther := sp.ingestLocked("worker", mainThread, "wk-other-topic", "report from wk-other-topic:\ndone", "", "", "wk-other-topic")
	tChat := sp.ingestLocked("chat", mainThread, "you", "顺便问下指标", "", "", uExplicit.ID)
	sp.mu.Unlock()

	// 1) Explicit --re strictly beats explicit --worker and active single-worker turn.
	deliverRouterTurnForTest(sp, tWkB.ID)
	eExplicit, warn := sp.ReplyWithTopicWorker(mainThread, "先回答指标口径。", uExplicit.ID, "wk-a", nil, false, nil, SourceMeta{}, false, "性能优化")
	if warn != "" {
		t.Fatalf("explicit --re unexpected warn: %q", warn)
	}
	if eExplicit.Re == nil || eExplicit.Re.Entry != uExplicit.ID || eExplicit.Re.Worker != "" {
		t.Fatalf("explicit --re must win over --worker and turn worker, got %+v", eExplicit.Re)
	}

	// 2) Single-worker active turn with omitted --re traces that worker's OriginEntry
	//    even after another parallel worker in the same topic already replied.
	deliverRouterTurnForTest(sp, tWkA.ID)
	eA, warn := sp.ReplyWithTopic(mainThread, "wk-a 分页边界已修复。", "", nil, false, nil, SourceMeta{}, false, "性能优化")
	if warn != "" || eA.Re == nil || eA.Re.Entry != uA.ID {
		t.Fatalf("single-worker turn wk-a = (%+v, warn=%q), want OriginEntry %s", eA.Re, warn, uA.ID)
	}
	deliverRouterTurnForTest(sp, tWkB.ID)
	eB, warn := sp.ReplyWithTopic(mainThread, "wk-b 并发压测 QPS 提升 30%。", "", nil, false, nil, SourceMeta{}, false, "性能优化")
	if warn != "" || eB.Re == nil || eB.Re.Entry != uB.ID {
		t.Fatalf("single-worker turn wk-b = (%+v, warn=%q), want OriginEntry %s", eB.Re, warn, uB.ID)
	}

	// 3) Single-worker turn with no OriginEntry falls back to worker label (or worker name).
	deliverRouterTurnForTest(sp, tWkLabel.ID)
	eLabel, warn := sp.ReplyWithTopic(mainThread, "后台压测已完成。", "", nil, false, nil, SourceMeta{}, false, "性能优化")
	if warn != "" || eLabel.Re == nil || eLabel.Re.Entry != "" || eLabel.Re.Worker != "wk-label-only" || eLabel.Re.Who != "后台压测" || eLabel.Re.Text != "" {
		t.Fatalf("label fallback = (%+v, warn=%q), want Worker=wk-label-only Who=后台压测 Text=''", eLabel.Re, warn)
	}
	if got := eLabel.Re.line(); got != "后台压测" {
		t.Fatalf("Quote.line() for label-only quote = %q, want 后台压测", got)
	}
	deliverRouterTurnForTest(sp, tWkUnnamed.ID)
	eUnnamed, warn := sp.ReplyWithTopic(mainThread, "未命名标签 worker 已完成。", "", nil, false, nil, SourceMeta{}, false, "性能优化")
	if warn != "" || eUnnamed.Re == nil || eUnnamed.Re.Worker != "wk-unnamed" || eUnnamed.Re.Who != "wk-unnamed" {
		t.Fatalf("unnamed worker fallback = (%+v, warn=%q), want Worker=wk-unnamed Who=wk-unnamed", eUnnamed.Re, warn)
	}

	// 4) Ambiguous multi-worker batch, mixed worker+chat batch, cross-topic worker,
	//    and cold turn without --re/--worker leave Re nil (pure topic).
	deliverRouterTurnForTest(sp, tWkA.ID, tWkB.ID)
	if eMulti, _ := sp.ReplyWithTopic(mainThread, "两路并行汇总。", "", nil, false, nil, SourceMeta{}, false, "性能优化"); eMulti.Re != nil || eMulti.Topic != "性能优化" {
		t.Fatalf("multi-worker batch must keep pure topic (Re=nil), got Re=%+v Topic=%q", eMulti.Re, eMulti.Topic)
	}
	deliverRouterTurnForTest(sp, tWkA.ID, tChat.ID)
	if eMixed, _ := sp.ReplyWithTopic(mainThread, "混合回合回复。", "", nil, false, nil, SourceMeta{}, false, "性能优化"); eMixed.Re != nil {
		t.Fatalf("mixed worker+chat batch must keep Re=nil, got %+v", eMixed.Re)
	}
	deliverRouterTurnForTest(sp, tWkOther.ID)
	if eConflict, _ := sp.ReplyWithTopic(mainThread, "跨话题不串台。", "", nil, false, nil, SourceMeta{}, false, "性能优化"); eConflict.Re != nil {
		t.Fatalf("cross-topic worker must not auto-attach to conflicting topic, got %+v", eConflict.Re)
	}
	sp.mu.Lock()
	sp.routerTurnTriggers = nil
	sp.mu.Unlock()
	if eCold, _ := sp.ReplyWithTopic(mainThread, "冷启动纯话题说明。", "", nil, false, nil, SourceMeta{}, false, "性能优化"); eCold.Re != nil || eCold.Topic != "性能优化" {
		t.Fatalf("cold turn without --re/--worker must keep pure topic, got Re=%+v Topic=%q", eCold.Re, eCold.Topic)
	}

	// 5) Explicit --worker works even in multi-worker/cold turns, traces picked card
	//    and standalone Calico OriginEntry, and warns cleanly when unknown.
	deliverRouterTurnForTest(sp, tWkA.ID, tWkB.ID)
	if ePick, warn := sp.ReplyWithTopicWorker(mainThread, "全量压测已启动。", "", "wk-picked", nil, false, nil, SourceMeta{}, false, "性能优化"); warn != "" || ePick.Re == nil || ePick.Re.Entry != pickedCard.ID || ePick.Re.Who != "你选择了" {
		t.Fatalf("explicit --worker picked origin = (%+v, warn=%q), want Entry=%s Who=你选择了", ePick.Re, warn, pickedCard.ID)
	}
	if eColOrig, warn := sp.ReplyWithTopicWorker(mainThread, "基线复核完成。", "", "wk-calico-orig", nil, false, nil, SourceMeta{}, false, "性能优化"); warn != "" || eColOrig.Re == nil || eColOrig.Re.Entry != standaloneCalico.ID {
		t.Fatalf("explicit --worker calico origin = (%+v, warn=%q), want Entry=%s", eColOrig.Re, warn, standaloneCalico.ID)
	}
	if eBadW, warn := sp.ReplyWithTopicWorker(mainThread, "未知 worker 回退纯话题。", "", "no-such-worker", nil, false, nil, SourceMeta{}, false, "性能优化"); eBadW.Re != nil || !strings.Contains(warn, "--worker no-such-worker") {
		t.Fatalf("unknown --worker = (Re=%+v, warn=%q), want nil Re + warning", eBadW.Re, warn)
	}

	// 6) CLI flag parsing (--worker before and after positional text) + HTTP /api/super/reply.
	body1, warn1, err := parseReplyWithWarn([]string{"--topic", "性能优化", "--worker", "wk-label-only", "压测结论已出"}, nil, true)
	if err != nil || warn1 != "" || body1["worker"] != "wk-label-only" || body1["topic"] != "性能优化" {
		t.Fatalf("parseReplyWithWarn(--worker before text) = (%+v, %q, %v)", body1, warn1, err)
	}
	body2, warn2, err := parseReplyWithWarn([]string{"压测结论已出", "--worker", "wk-b", "--topic", "性能优化"}, nil, true)
	if err != nil || warn2 != "" || body2["worker"] != "wk-b" {
		t.Fatalf("parseReplyWithWarn(--worker after text) = (%+v, %q, %v)", body2, warn2, err)
	}
	rawBody, _ := json.Marshal(body2)
	req := httptest.NewRequest(http.MethodPost, "/api/super/reply", bytes.NewReader(rawBody))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST /api/super/reply status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK || resp.Entry == "" {
		t.Fatalf("decode reply resp: %s (%v)", rec.Body.String(), err)
	}
	sp.mu.Lock()
	httpEnt := sp.findEntryLocked(resp.Entry)
	sp.mu.Unlock()
	if httpEnt == nil || httpEnt.Re == nil || httpEnt.Re.Entry != uB.ID {
		t.Fatalf("HTTP /api/super/reply with worker=wk-b got entry %+v, want Re.Entry=%s", httpEnt, uB.ID)
	}

	// 7) SQLite persistence round-trip (zero schema changes).
	sp.flush()
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	findReloaded := func(id string) *Entry {
		for _, e := range reloaded.Entries {
			if e.ID == id {
				return e
			}
		}
		return nil
	}
	if got := findReloaded(eB.ID); got == nil || got.Re == nil || got.Re.Entry != uB.ID {
		t.Fatalf("reloaded OriginEntry reply corrupted: %+v", got)
	}
	if got := findReloaded(eLabel.ID); got == nil || got.Re == nil || got.Re.Worker != "wk-label-only" || got.Re.Who != "后台压测" {
		t.Fatalf("reloaded worker-label reply corrupted: %+v", got)
	}
}

func TestReplyProvenanceWebUIRenderJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));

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
    addEventListener() {},
    removeEventListener() {},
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
  Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
  return el;
}

function runSuite(label, appSrc) {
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
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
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
    navigator: { userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    isSecureContext: true,
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "prov-uuid" },
    performance: { now: () => 0 },
    requestAnimationFrame: (fn) => { fn(); return 0; },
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
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) }),
    innerWidth: 1440,
    innerHeight: 900,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": expected boot() tail");
  const patched = appSrc.replace(marker,
    "  globalThis.__prov = { setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, resetChat: () => { older = []; pendingSays.length = 0; dismissedLocal.clear(); stickyRenderedQuotes.clear(); }, renderSuper };\n})();"
  );
  topicFixture.install(ctx);
  vm.runInNewContext(topicFixture.instrument(patched), ctx, { filename: label });
  const T = ctx.__prov;
  T.setView("calico");

  const now = Date.now();
  const ts = (minAgo) => new Date(now - minAgo * 60000).toISOString();

  // Extract the quote element inside the rendered row for message id.
  const quoteForMsg = (html, id) => {
    const marker = 'data-id="' + id + '"';
    const pos = html.indexOf(marker);
    assert.ok(pos > 0, label + ": missing message " + id);
    const before = html.slice(0, pos);
    const rowStart = Math.max(before.lastIndexOf('<div class="say'), before.lastIndexOf('<div class="mine'));
    assert.ok(rowStart >= 0, label + ": missing row wrapper for " + id);
    const afterStart = html.slice(rowStart);
    const nextRow = afterStart.slice(1).search(/<div class="(?:say|mine|time-sep|day-sep)\b/);
    const rowHtml = nextRow >= 0 ? afterStart.slice(0, nextRow + 1) : afterStart;
    const m = rowHtml.match(/<(?:button|a|div)[^>]*class="re(?:\s+[^"]*)?"[\s\S]*?<\/(?:button|a|div)>/);
    return m ? m[0] : "";
  };

  // 1) Parallel workers in the same topic:
  //    - m3 (wk-a worker-label) -> "性能优化 · 修分页"
  //    - m4 (wk-b worker-label) -> "性能优化 · 压测验证" (consecutive, zero cross-talk!)
  //    - m5/m6 switch to unrelated topic
  //    - m7 (unquoted return to 性能优化, NO e.re) -> pure "性能优化" (NEVER fabricates quote to m4!)
  //    - m8 (after >10m gap, unquoted, NO e.re) -> pure "性能优化" (NEVER fabricates quote to m7!)
  //    - m9 (explicit --re / traced OriginEntry to m1) -> "性能优化 · 修复分页并做压测" with data-goto="m1"
  const parallelEntries = [
    { id: "m1", role: "user", text: "修复分页并做压测", at: ts(40), topic: "性能优化" },
    { id: "m2", role: "calico", text: "已派出两个并行 worker。", at: ts(39), re: { entry: "m1", who: "你", text: "修复分页并做压测" }, topic: "性能优化" },
    { id: "m3", role: "calico", text: "分页边界问题已修完。", at: ts(35), re: { worker: "wk-a", who: "修分页" }, topic: "性能优化" },
    { id: "m4", role: "calico", text: "压测完成，QPS 提升 30%。", at: ts(34), re: { worker: "wk-b", who: "压测验证" }, topic: "性能优化" },
    { id: "m5", role: "user", text: "今天天气怎么样？", at: ts(30) },
    { id: "m6", role: "calico", text: "晴天。", at: ts(29), re: { entry: "m5", who: "你", text: "今天天气怎么样？" } },
    { id: "m7", role: "calico", text: "多路结果综合评估完毕。", at: ts(25), topic: "性能优化" },
    { id: "m8", role: "calico", text: "隔了一段时间补充复核结论。", at: ts(10), topic: "性能优化" },
    { id: "m9", role: "calico", text: "回到最初需求的最终收口。", at: ts(8), re: { entry: "m1", who: "你", text: "修复分页并做压测" }, topic: "性能优化" },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: parallelEntries,
    workers: [
      { name: "wk-a", label: "修分页", kind: "codex", status: "done", ended: true, topic: "性能优化", created_at: ts(39) },
      { name: "wk-b", label: "压测验证", kind: "claude", status: "done", ended: true, topic: "性能优化", created_at: ts(39) },
    ],
  });
  T.renderSuper({ force: true });
  const html = getEl("#super-thread").innerHTML;

  const q3 = quoteForMsg(html, "m3");
  assert.ok(q3.includes('data-open-thread="m1"') && q3.includes('<span class="re-topic">性能优化</span><span class="re-snip">修分页</span>'),
    label + ": m3 should render topic · worker label (修分页), got: " + q3);
  assert.ok(!q3.includes('data-goto='), label + ": m3 worker-label bar must not emit fake data-goto: " + q3);

  const q4 = quoteForMsg(html, "m4");
  assert.ok(q4.includes('data-open-thread="m1"') && q4.includes('<span class="re-topic">性能优化</span><span class="re-snip">压测验证</span>'),
    label + ": m4 should render topic · worker label (压测验证) without cross-talk from m3, got: " + q4);
  assert.ok(!q4.includes("分页边界"), label + ": m4 must never quote sibling m3: " + q4);

  const q7 = quoteForMsg(html, "m7");
  assert.ok(q7.includes('data-open-thread="m1"') && q7.includes('<span class="re-topic">性能优化</span>') && !q7.includes('class="re-snip"') && !q7.includes('data-goto='),
    label + ": unquoted m7 must render pure topic without stealing prevInTh m4, got: " + q7);
  assert.ok(!q7.includes("QPS"), label + ": unquoted m7 must never leak m4 text: " + q7);

  const q8 = quoteForMsg(html, "m8");
  assert.ok(q8.includes('data-open-thread="m1"') && q8.includes('<span class="re-topic">性能优化</span>') && !q8.includes('class="re-snip"') && !q8.includes('data-goto='),
    label + ": unquoted post-gap m8 must render pure topic without stealing m7, got: " + q8);
  assert.ok(!q8.includes("综合评估"), label + ": unquoted m8 must never leak m7 text: " + q8);

  const q9 = quoteForMsg(html, "m9");
  assert.ok(q9.includes('data-open-thread="m1"') && q9.includes('data-goto="m1"') && !q9.includes('class="re-topic"') && q9.includes('<span class="re-snip">修复分页并做压测</span>') && q9.includes('title="性能优化 · 修复分页并做压测"'),
    label + ": same-topic explicit/OriginEntry m9 must render pure origin snippet with data-goto=m1 and full topic tooltip, got: " + q9);

  // 2) Single-message named topic with worker provenance & untagged worker provenance & raw worker-name lookup.
  const singleEntries = [
    { id: "s1", role: "calico", text: "单条带话题的后台任务汇报。", at: ts(5), re: { worker: "wk-solo", who: "wk-solo" }, topic: "夜间巡检" },
    { id: "s2", role: "calico", text: "无话题的后台任务汇报。", at: ts(2), re: { worker: "wk-plain", who: "定时清理" } },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: singleEntries,
    workers: [
      { name: "wk-solo", label: "日志归档", kind: "claude", status: "done", ended: true, topic: "夜间巡检", created_at: ts(6) },
      { name: "wk-plain", label: "定时清理", kind: "claude", status: "done", ended: true, created_at: ts(3) },
    ],
  });
  T.renderSuper({ force: true });
  const singleHtml = getEl("#super-thread").innerHTML;

  const qs1 = quoteForMsg(singleHtml, "s1");
  assert.ok(qs1.includes('data-open-worker="wk-solo"') && qs1.includes('<span class="re-topic">夜间巡检</span><span class="re-snip">日志归档</span>'),
    label + ": single-msg named topic worker quote resolves label from worker lookup and renders topic · label, got: " + qs1);

  const qs2 = quoteForMsg(singleHtml, "s2");
  assert.ok(qs2.includes('data-open-worker="wk-plain"') && qs2.includes('<span class="re-who">定时清理</span>') && !qs2.includes('class="re-snip"'),
    label + ": untagged worker-label quote renders clean worker label link, got: " + qs2);
}

{
  const label = "web/app.js", file = path.join(rootDir, "web", "app.js");
  runSuite(label, bundle.readWebAsset(file));
}
console.log("OK");
`
	out, err := runTopicNodeScript(t, "", jsTest, root)
	if err != nil {
		t.Fatalf("reply provenance Web UI test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected JS test output: %s", string(out))
	}
}
