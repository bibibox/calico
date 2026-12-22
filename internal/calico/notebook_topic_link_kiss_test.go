package calico

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSuperNotebookTaskTopicLinkageAcrossStoppedWorkersAndRefs(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")

	now := time.Now().UTC().Truncate(time.Second)

	// Seed off-window entries & trigger directly in SQLite (absent from sp.st.Entries)
	// to verify batch SQLite resolution for older e<num> and #t<num> references in task cards.
	offEntry := &Entry{
		ID:     "e50",
		Role:   "calico",
		Thread: mainThread,
		Text:   "Batch pipeline verification completed.",
		Topic:  "Stream-Pipeline",
		At:     now.Add(-4 * time.Hour),
	}
	trigEntry := &Entry{
		ID:     "e60",
		Role:   "user",
		Thread: mainThread,
		Text:   "Please verify release checklist.",
		Topic:  "Release-Checklist",
		At:     now.Add(-2 * time.Hour),
	}
	offTrig := &Trigger{
		ID:     "t99",
		Source: "chat",
		Thread: mainThread,
		Topic:  "Release-Checklist",
		Entry:  "e60",
		Text:   "Please verify release checklist.",
		At:     now.Add(-2 * time.Hour),
		Action: "respond",
		Status: "delivered",
	}
	if err := saveState(sp.db, &State{
		Entries:  []*Entry{offEntry, trigEntry},
		Triggers: []*Trigger{offTrig},
	}, nil); err != nil {
		t.Fatalf("saveState off-window refs: %v", err)
	}

	sp.mu.Lock()
	// Older ended worker in Legacy-Track, newer ended worker in Console-UI-Polish.
	sp.st.Workers["design-ui-old"] = &Worker{
		Name:      "design-ui-old",
		Label:     "Old Mockup",
		Status:    "done",
		Ended:     true,
		Stopped:   true,
		Topic:     "Legacy-Track",
		Thread:    mainThread,
		CreatedAt: now.Add(-3 * time.Hour),
		EndedAt:   now.Add(-2 * time.Hour),
	}
	sp.st.Workers["impl-ui-polish"] = &Worker{
		Name:      "impl-ui-polish",
		Label:     "UI Polish",
		Status:    "stopped",
		Ended:     true,
		Stopped:   true,
		Topic:     "Console-UI-Polish",
		Thread:    mainThread,
		CreatedAt: now.Add(-30 * time.Minute),
		EndedAt:   now.Add(-10 * time.Minute),
	}
	// In-memory entry for Console-UI-Polish.
	sp.st.Entries = append(sp.st.Entries,
		&Entry{
			ID:     "e101",
			Role:   "user",
			Thread: mainThread,
			Text:   "Audit web console UI.",
			Topic:  "Console-UI-Polish",
			At:     now.Add(-35 * time.Minute),
		},
		&Entry{
			ID:      "e102",
			Role:    "calico",
			Thread:  mainThread,
			Text:    "Ready for review, ship now?",
			Topic:   "Console-UI-Polish",
			Options: []string{"Ship", "Hold"},
			Re:      &Quote{Entry: "e101"},
			At:      now.Add(-8 * time.Minute),
		},
	)
	sp.mu.Unlock()

	files := map[string]string{
		// 1) Title differs from topic; mentions older & newer stopped workers (no live workers).
		"webui-fixes.md": "# webui-fixes\n" +
			"- [x] Mockup pass (`design-ui-old`)\n" +
			"- [x] Code landing (`impl-ui-polish` stopped)\n" +
			"- [ ] Awaiting final sign-off (`e102`)\n",
		// 2) Worker already GC'd; mentions off-window SQLite entry e50 + stale old markdown topic hint.
		"stream-audit.md": "# Stream Batch Delivery\n" +
			"- **进度**（话题 `Old-Renamed-Topic`）：\n" +
			"  - [x] Exported batch (`e50`)\n" +
			"  - [ ] Archive metrics\n",
		// 3) Mentions only trigger #t99 (loaded from SQLite -> resolves e60 & Release-Checklist).
		"release-pack.md": "# Release Pack v0.4.10\n" +
			"- [x] Pre-flight check (`#t99`)\n" +
			"- [ ] Stage-2 publish\n",
		// 4) Pure markdown Topic hint only (no workers/entries).
		"topic-hint-only.md": "# Draft Spec\n" +
			"- **Topic**: Docs-Cleanup\n" +
			"- [x] Outline\n" +
			"- [ ] Review\n",
		// 5) Pure offline task file with no worker/entry/trigger/topic hints.
		"offline-standalone.md": "# Offline Inventory\n" +
			"- [x] Step 1\n" +
			"- [ ] Step 2\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(tasksDir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	rec := call(http.MethodGet, "/api/super/notebook", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/notebook = %d: %s", rec.Code, rec.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil {
		t.Fatalf("unmarshal notebook: %v", err)
	}
	byID := map[string]notebookTask{}
	for _, tk := range nb.Tasks {
		byID[tk.ID] = tk
	}

	// 1) Stopped workers must bind newer topic Console-UI-Polish without ever marking ended workers active.
	uiTk, ok := byID["webui-fixes"]
	if !ok {
		t.Fatalf("webui-fixes missing: %+v", nb.Tasks)
	}
	if uiTk.Topic != "Console-UI-Polish" {
		t.Fatalf("webui-fixes topic = %q, want %q", uiTk.Topic, "Console-UI-Polish")
	}
	if uiTk.EntryID != "e102" {
		t.Fatalf("webui-fixes entry_id = %q, want %q", uiTk.EntryID, "e102")
	}
	if uiTk.Worker != "" || len(uiTk.Workers) != 0 {
		t.Fatalf("ended/stopped workers must NEVER populate active worker fields: %+v", uiTk)
	}
	if uiTk.ProgressDone != 2 || uiTk.ProgressTotal != 3 {
		t.Fatalf("webui-fixes progress = %d/%d, want 2/3", uiTk.ProgressDone, uiTk.ProgressTotal)
	}

	// 2) Off-window DB entry e50 resolves renamed live topic Stream-Pipeline (outranking stale markdown hint).
	stTk, ok := byID["stream-audit"]
	if !ok {
		t.Fatalf("stream-audit missing: %+v", nb.Tasks)
	}
	if stTk.Topic != "Stream-Pipeline" || stTk.EntryID != "e50" {
		t.Fatalf("stream-audit topic/entry_id = (%q, %q), want (Stream-Pipeline, e50)", stTk.Topic, stTk.EntryID)
	}
	if stTk.Tone != "idle" || len(stTk.Workers) != 0 {
		t.Fatalf("stream-audit with no live workers must stay idle: %+v", stTk)
	}

	// 3) Off-window trigger #t99 resolves e60 + Release-Checklist.
	relTk, ok := byID["release-pack"]
	if !ok {
		t.Fatalf("release-pack missing: %+v", nb.Tasks)
	}
	if relTk.Topic != "Release-Checklist" || relTk.EntryID != "e60" || relTk.Tone != "idle" {
		t.Fatalf("release-pack = %+v, want topic=Release-Checklist entry_id=e60 tone=idle", relTk)
	}

	// 4) Explicit markdown Topic field fallback works cleanly and is not mistaken for Note.
	hintTk, ok := byID["topic-hint-only"]
	if !ok {
		t.Fatalf("topic-hint-only missing: %+v", nb.Tasks)
	}
	if hintTk.Topic != "Docs-Cleanup" || hintTk.Note == "Docs-Cleanup" {
		t.Fatalf("topic-hint-only = %+v, want topic=Docs-Cleanup and non-meta note", hintTk)
	}

	// 5) Pure offline task file stays unlinked and idle.
	offTk, ok := byID["offline-standalone"]
	if !ok {
		t.Fatalf("offline-standalone missing: %+v", nb.Tasks)
	}
	if offTk.Topic != "" || offTk.EntryID != "" || offTk.Tone != "idle" || len(offTk.Workers) != 0 {
		t.Fatalf("offline-standalone = %+v, want empty topic/entry/workers and tone=idle", offTk)
	}
}

func TestWebNotebookTopicLinkAndKISSConvergence(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebAppJS(rootDir);
const threadSrc = bundle.readWebAppThreadJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// 1) CSS checks: restrained pinning (never hides left dot/ring, never grays out resting pinned row),
//    zero accordion/chevron/toggle remnants.
{
  const label = "web/app.css", css = cssSrc;
  assert.equal(css.includes(".th-task-toggle") || css.includes(".th-task-chev") || css.includes(".np-task-exp"), false, label + ": zero accordion/toggle/chevron CSS");
  assert.equal(css.includes(".th-row-wrap.is-pinned:not(.is-active) { background: transparent; }"), true, label + ": pinned rows stay background-free at rest");
  assert.equal(css.includes(".th-row-wrap:not(.no-pin):hover .th-pop-main > .th-pop-dot"), false, label + ": hover never hides leading status dot");
  assert.equal(css.includes(".th-row-wrap:not(.no-pin):hover .th-pop-main > .np-task-ring"), false, label + ": hover never hides leading progress ring");
  assert.equal(css.includes(".th-row-wrap:not(.no-pin):hover .th-pin-mark"), true, label + ": hover fades title-trailing pin mark while right-edge pin action button takes over (no duplicate pins)");
}

async function runSuite(label, src) {
  const storage = new Map();
  const nowMs = Date.now();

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
    const listeners = new Map(), attrs = new Map();
    const el = {
      id, tagName, value: "", textContent: "", _innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 256, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {},
      style: { setProperty() {}, getPropertyValue: () => "", removeProperty() {} },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el, matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 256, width: 256, height: 40 }; },
    };
    return el;
  }

  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "nb-kiss-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({
      get matches() {
        if (q === "(min-width: 1px)") return true;
        if (q.includes("prefers-reduced-motion: reduce")) return true;
        if (q.includes("min-width: 1280px") && q.includes("hover: hover")) return true;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    syncNotebookVisibility, setNotesExpanded, renderNotebook, renderCalicoThreadsMenu, closeThreadDrawer, markTopicReadByEntryId,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "  };",
    "})();",
  ].join("\n");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  vm.runInContext(threadSrc, ctx, { filename: label + ":thread" });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const entries = [
    // 1) Decision-pending topic whose worker already stopped; task title != topic name!
    { id: "e10", role: "user", text: "优化控制台 UI", at: isoAgo(25), topic: "控制台-界面优化" },
    { id: "e11", role: "calico", text: "实现完成，审批卡已发出，是否直接发布？", at: isoAgo(5), re: { entry: "e10" }, topic: "控制台-界面优化", options: ["发布", "暂缓"] },
    // 2) Check-pending topic
    { id: "e20", role: "user", text: "复核批量报告", at: isoAgo(20), topic: "数据-批量复核" },
    { id: "e21", role: "calico", text: "实测报告已整理完毕，空了看一眼。", at: isoAgo(4), re: { entry: "e20" }, topic: "数据-批量复核", check: true },
    // 3) Plain unread topic (MUST stay compact single line, NO .th-pop-preview!)
    { id: "e30", role: "user", text: "记到明天待办", at: isoAgo(15), topic: "协作-日常待办" },
    { id: "e31", role: "calico", text: "好，已记在明天待办里，未代发。", at: isoAgo(3), re: { entry: "e30" }, topic: "协作-日常待办" },
    // 4) Pinned calm running task topic (must show progress ring + trailing pin mark, NO preview, NO chevron)
    { id: "e40", role: "user", text: "推进流式任务", at: isoAgo(45), topic: "产线-流式补写" },
    { id: "e41", role: "calico", text: "后台分片推进中", at: isoAgo(40), re: { entry: "e40" }, topic: "产线-流式补写" },
    { id: "e42", role: "user", text: "收到", at: isoAgo(39), re: { entry: "e41" }, topic: "产线-流式补写" },
  ];
  const workers = [
    { name: "impl-console-ui", label: "界面改造", status: "stopped", ended: true, stopped: true, topic: "控制台-界面优化", created_at: isoAgo(22) },
    { name: "pub-stream-batch", label: "流式补写", status: "working", pane_id: "p4", topic: "产线-流式补写", created_at: isoAgo(30) },
  ];
  const agents = [
    { pane_id: "p4", name: "pub-stream-batch", status: "working", is_agent: true },
  ];
  const pending = [
    { id: "e11", at: isoAgo(5), summary: "是否直接发布？", options: ["发布", "暂缓"], topic: "控制台-界面优化" },
    { id: "e21", at: isoAgo(4), summary: "实测报告已整理完毕", check: true, topic: "数据-批量复核" },
  ];

  T.setState({ agents });
  T.setSup({
    router: { status: "idle", alive: true },
    entries,
    workers,
    pending,
    pinned: [],
    pinned_topics: ["产线-流式补写"],
    last_read_entry_id: "e5",
  });

  // Phase A: Cached notebookData BEFORE backend refresh (still references ended/stopped worker, NO topic field)
  T.setNotebookData({
    date: "2026-12-12",
    tasks: [
      {
        id: "webui-fixes",
        title: "webui-fixes",
        tone: "idle",
        worker: "impl-console-ui",
        workers: [{ name: "impl-console-ui", label: "界面改造", status: "working" }],
        progress_done: 3, progress_in_progress: 0, progress_total: 4,
      },
      {
        id: "stream-batch",
        title: "流式分片补写",
        tone: "active",
        worker: "pub-stream-batch",
        workers: [{ name: "pub-stream-batch", label: "流式补写", status: "working" }],
        progress_done: 1, progress_in_progress: 1, progress_total: 2,
      },
      {
        id: "offline-orphan",
        title: "纯离线孤立任务卡",
        tone: "idle",
        progress_done: 2, progress_in_progress: 0, progress_total: 3,
      },
    ],
    plans: [], artifacts: [], timers: [],
  });

  T.syncNotebookVisibility({ immediate: true });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();

  const extractCard = (html, rootId) => {
    const part = html.split('<div class="th-card').slice(1).find((c) => c.includes('data-th-pick="' + rootId + '"')) || "";
    return part ? '<div class="th-card' + part : "";
  };

  const checkRendered = (phase) => {
    const html = getEl("#calico-threads-list").innerHTML;
    // Zero standalone/duplicate task rows
    assert.equal(html.includes(">webui-fixes<"), false, label + " " + phase + ": webui-fixes never duplicates as standalone row");
    assert.equal(html.includes("纯离线孤立任务卡"), false, label + " " + phase + ": unlinked offline task card omitted from Topics list");
    assert.equal((html.match(/<div class="th-card/g) || []).length, 4, label + " " + phase + ": renders exactly the 4 conversation topics");
    // Zero inline accordion / toggle / chevron
    assert.equal(html.includes("np-task-exp") || html.includes("th-task-toggle") || html.includes("th-task-chev"), false, label + " " + phase + ": zero accordion/toggle/chevron");

    // Topic e10 (待拍板 + fused 3/4 task): unified orange dot, 1-line preview kept, read-only 待拍板 + 3/4 tail
    const c10 = extractCard(html, "e10");
    assert.ok(c10.includes('data-np-task="webui-fixes"') && c10.includes(">3/4<") && c10.includes(">待拍板<"), label + " " + phase + ": e10 fuses webui-fixes with read-only 待拍板 + 3/4");
    assert.ok(c10.includes('class="th-pop-dot is-attn"') && !c10.includes("np-task-ring"), label + " " + phase + ": 待拍板 topic uses unified orange dot (not ring)");
    assert.ok(c10.includes('class="th-pop-preview"') && c10.includes("审批卡已发出"), label + " " + phase + ": 待拍板 topic preserves 1-line preview even when fused with task");

    // Topic e20 (待处理): monochrome gray dot + 1-line preview kept
    const c20 = extractCard(html, "e20");
    assert.ok(c20.includes("is-pending-check") && c20.includes('class="th-pop-dot is-attn"') && c20.includes('class="th-pop-preview"'), label + " " + phase + ": 待处理 topic preserves gray dot and 1-line preview");

    // Topic e30 (普通未读): gray dot + strictly single-line (NO .th-pop-preview)
    const c30 = extractCard(html, "e30");
    assert.ok(c30.includes('class="th-pop-dot is-unread"') && c30.includes(">未读<"), label + " " + phase + ": plain unread topic uses gray dot + 未读 cue");
    assert.equal(c30.includes("th-pop-preview"), false, label + " " + phase + ": plain unread topic omits 2nd-line preview");

    // Topic e40 (pinned calm tracked task): title-trailing pin mark + progress ring + read-only 1/2 + single line
    const c40 = extractCard(html, "e40");
    assert.ok(c40.includes("np-task-ring") && c40.includes(">1/2<"), label + " " + phase + ": calm tracked topic renders progress ring and read-only 1/2");
    assert.ok(c40.indexOf('class="th-pin-mark"') > c40.indexOf('class="th-pop-title"'), label + " " + phase + ": pinned mark sits after title");
    assert.equal(c40.includes("th-pop-preview"), false, label + " " + phase + ": calm pinned topic stays single line");
  };

  checkRendered("[cached-stopped-worker]");

  // Phase B: Fresh /api/super/notebook response after worker stopped (empty workers[], topic + entry_id provided)
  T.setNotebookData({
    date: "2026-12-12",
    tasks: [
      {
        id: "webui-fixes",
        title: "webui-fixes",
        tone: "idle",
        topic: "控制台-界面优化",
        entry_id: "e11",
        progress_done: 3, progress_in_progress: 0, progress_total: 4,
      },
      {
        id: "stream-batch",
        title: "流式分片补写",
        tone: "active",
        topic: "产线-流式补写",
        worker: "pub-stream-batch",
        workers: [{ name: "pub-stream-batch", label: "流式补写", status: "working" }],
        progress_done: 1, progress_in_progress: 1, progress_total: 2,
      },
      {
        id: "offline-orphan",
        title: "纯离线孤立任务卡",
        tone: "idle",
        progress_done: 2, progress_in_progress: 0, progress_total: 3,
      },
    ],
    plans: [], artifacts: [], timers: [],
  });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();
  checkRendered("[fresh-topic-and-entry]");

  // Whole-row single click opens e10 directly
  const thListEl = getEl("#calico-threads-list");
  const c10BtnHtml = (extractCard(thListEl.innerHTML, "e10").match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/) || [""])[0];
  const fakeBtn = makeEl("pick-e10", "BUTTON");
  for (const m of c10BtnHtml.matchAll(/data-([a-z0-9-]+)="([^"]*)"/g)) {
    fakeBtn.dataset[m[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = m[2];
  }
  fakeBtn.closest = (sel) => (sel === "[data-th-pick]" ? fakeBtn : null);
  thListEl.dispatch("click", { target: fakeBtn });
  assert.equal(T.getActiveThreadRoot(), "e10", label + ": whole-row click opens owning topic e10 directly");
  T.closeThreadDrawer({ immediate: true });
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_TOPIC_LINK_KISS_CONVERGENCE");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook topic link & KISS convergence test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_TOPIC_LINK_KISS_CONVERGENCE") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
