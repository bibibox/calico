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

func TestSuperNotebookAndTopicsWorkerTopicIronLaw(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")

	now := time.Now().UTC().Truncate(time.Second)
	sp.mu.Lock()
	// wk-alpha explicitly declares TopicA, even though its dispatch receipt and
	// OriginEntry live inside TopicB!
	sp.st.Workers["wk-alpha"] = &Worker{
		Name:        "wk-alpha",
		Label:       "Run Alpha Eval",
		Status:      "working",
		Thread:      mainThread,
		Topic:       "TopicA",
		OriginEntry: "e2",
		CreatedAt:   now.Add(-20 * time.Minute),
	}
	// wk-unscoped has empty Topic -> allowed to fall back to TopicB via message thread.
	sp.st.Workers["wk-unscoped"] = &Worker{
		Name:        "wk-unscoped",
		Label:       "Inspect TopicB Logs",
		Status:      "working",
		Thread:      mainThread,
		Topic:       "",
		OriginEntry: "e1",
		CreatedAt:   now.Add(-15 * time.Minute),
	}
	sp.st.Entries = append(sp.st.Entries,
		&Entry{
			ID:     "e1",
			Role:   "user",
			Thread: mainThread,
			Topic:  "TopicB",
			Text:   "Kick off TopicB checks.",
			At:     now.Add(-40 * time.Minute),
		},
		&Entry{
			ID:     "e2",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "TopicB",
			Text:   "Dispatched wk-alpha and wk-unscoped; confirm TopicB plan?",
			Ref:    "wk-alpha",
			Re:     &Quote{Entry: "e1", Who: "you"},
			Options: []string{
				"Proceed",
				"Pause",
			},
			At: now.Add(-18 * time.Minute),
		},
		&Entry{
			ID:     "e3",
			Role:   "user",
			Thread: mainThread,
			Topic:  "TopicB",
			Text:   "Let us wait on TopicB.",
			Re:     &Quote{Entry: "e2", Who: "Calico"},
			At:     now.Add(-10 * time.Minute),
		},
		&Entry{
			ID:     "e4",
			Role:   "user",
			Thread: mainThread,
			Topic:  "TopicA",
			Text:   "Track TopicA evaluation run.",
			At:     now.Add(-30 * time.Minute),
		},
		&Entry{
			ID:     "e5",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "TopicA",
			Text:   "Tracking TopicA.",
			Re:     &Quote{Entry: "e4", Who: "you"},
			At:     now.Add(-25 * time.Minute),
		},
		&Entry{
			ID:     "e6",
			Role:   "user",
			Thread: mainThread,
			Topic:  "TopicC",
			Text:   "TopicC mentioned wk-alpha in passing.",
			At:     now.Add(-36 * time.Hour),
		},
		&Entry{
			ID:     "e7",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "TopicC",
			Text:   "Noted wk-alpha reference.",
			Ref:    "wk-alpha",
			Re:     &Quote{Entry: "e6", Who: "you"},
			At:     now.Add(-35 * time.Hour),
		},
		&Entry{
			ID:     "e8",
			Role:   "user",
			Thread: mainThread,
			Text:   "Recent chat message inside window.",
			At:     now.Add(-2 * time.Minute),
		},
	)
	sp.mu.Unlock()

	// Task card explicitly belonging to TopicB happens to mention wk-alpha in prose.
	topicBCard := "# TopicB Audit\n" +
		"- **Topic**: TopicB\n" +
		"- **Notes**: Also referenced wk-alpha from TopicA while checking wk-unscoped.\n" +
		"- [x] Collect baseline\n" +
		"- [ ] Verify rollout\n"
	if err := os.WriteFile(filepath.Join(tasksDir, "topic-b-audit.md"), []byte(topicBCard), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) GET /api/super/notebook: TopicB task card must NOT hijack wk-alpha, and ad_hoc w:wk-alpha
	//    must stay bound strictly to TopicA without grabbing TopicB's entry/pending.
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

	tb, ok := byID["topic-b-audit"]
	if !ok {
		t.Fatalf("topic-b-audit missing: %+v", nb.Tasks)
	}
	if tb.Topic != "TopicB" {
		t.Fatalf("topic-b-audit topic = %q, want TopicB", tb.Topic)
	}
	for _, w := range tb.Workers {
		if w.Name == "wk-alpha" {
			t.Fatalf("topic-b-audit must NEVER hijack wk-alpha (TopicA): %+v", tb.Workers)
		}
	}
	foundUnscoped := false
	for _, w := range tb.Workers {
		if w.Name == "wk-unscoped" {
			foundUnscoped = true
		}
	}
	if !foundUnscoped {
		t.Fatalf("topic-b-audit should still include unscoped wk-unscoped: %+v", tb.Workers)
	}

	wa, ok := byID["w:wk-alpha"]
	if !ok {
		t.Fatalf("w:wk-alpha ad_hoc card missing (was wrongly covered by TopicB?): %+v", nb.Tasks)
	}
	if wa.Topic != "TopicA" {
		t.Fatalf("w:wk-alpha topic = %q, want TopicA", wa.Topic)
	}
	if wa.EntryID == "e2" {
		t.Fatalf("w:wk-alpha must NOT attach conflicting TopicB entry e2: %+v", wa)
	}

	// 2) superTopicsLocked: TopicC (35h old, mentioned wk-alpha via Ref) must NOT be falsely
	//    promoted to active tier 1 by wk-alpha because wk-alpha owns TopicA, not TopicC!
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, makeFillerEntries(now, 210)...)
	topics := projectFixtureTopics(sp, now, nil, nil)
	sp.mu.Unlock()
	foundTopicA := false
	for _, tp := range topics {
		if tp.Topic == "TopicA" {
			foundTopicA = true
		}
		if tp.Topic == "TopicC" {
			t.Fatalf("stale 35h-old TopicC must NOT be kept alive as active by cross-topic wk-alpha: %+v", tp)
		}
	}
	if !foundTopicA {
		t.Fatalf("TopicA owning active wk-alpha must remain in superTopics: %+v", topics)
	}
}

func makeFillerEntries(now time.Time, n int) []*Entry {
	out := make([]*Entry, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, &Entry{
			ID:     "e" + strings.TrimSpace(string(rune('0'+i%10))) + "fill" + string(rune('a'+i%26)),
			Role:   "user",
			Thread: mainThread,
			Text:   "filler",
			At:     now.Add(-time.Duration(n-i) * time.Second),
		})
	}
	return out
}

func TestWebNotebookFivePolishFixes(t *testing.T) {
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
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS checks for Fixes 1, 2, 3, and 5 ───
{
  const label = "web/app.css", css = cssSrc;
  // Fix 1: hover reveal applies to ALL hover-capable fine-pointer viewports (both wide card and drawer),
  //        zero resting unpinned pin fence in drawer or touch modes; single interactive pin lives beside title.
  assert.ok(
    css.includes("@media (hover: hover) and (pointer: fine) {\n  .th-row-wrap:not(.no-pin):hover .th-pin-btn:not(.is-pinned),"),
    label + ": Fix 1 enables hover/focus pin reveal across all hover-capable viewports (including drawer)",
  );
  assert.ok(
    !css.includes(':root[data-theme="dark"] .notepane .th-pin-btn:not(.is-pinned)') &&
      !css.includes(':root:not([data-theme="light"]) .notepane .th-pin-btn:not(.is-pinned)'),
    label + ": Fix 1 removes dark-mode resting unpinned pin fence overrides",
  );
  assert.ok(
    css.includes("@media (hover: none), (pointer: coarse)") &&
      css.includes(".notepane .th-pin-btn.is-pinned {") &&
      !css.includes(".th-pin-mark"),
    label + ": Fix 1 touch mode displays ONLY pinned rows' solid pin beside title without duplicate pin mark or unpinned fence",
  );

  // Fix 2: worker sub-row +N tail badge styled
  assert.ok(css.includes(".th-wk-sub-more {"), label + ": Fix 2 styles .th-wk-sub-more +N count");

  // Fix 3: high-contrast progress ring (light 16% track, strong fg arc from 12 o'clock, done checkmark) + lively worker spinner
  assert.ok(
    css.includes("stroke: color-mix(in srgb, var(--fg) 16%, transparent);") &&
      css.includes("transform: rotate(-90deg);") &&
      css.includes(".np-task-ring.is-done .np-ring-chk {"),
    label + ": Fix 3 defines high-contrast taskRingSVG track/arc and .is-done checkmark styles",
  );
  assert.ok(
    !css.includes(".notepane:not(.is-expanded) .th-pop-main > .th-pop-dot.is-worker:not(.is-stuck)"),
    label + ": Fix 3 preserves lively worker spinner in compact mode instead of collapsing to static black dot",
  );

  // Fix 5: subtle breathing divider between dynamic and quiet tracked rows
  assert.ok(css.includes(".np-th-calm-sep {"), label + ": Fix 5 styles subtle .np-th-calm-sep divider");

  // 2-nits polish:
  // (a) No stacked double spinner on running topics that already render .th-wk-sub below
  assert.ok(
    css.includes(".th-card.has-worker-sub .th-pop-main > .th-pop-dot.is-worker:not(.is-stuck)") &&
      css.includes(".th-card.has-worker-sub .th-pop-main > .th-pop-dot.is-worker:not(.is-stuck)::after") &&
      css.includes("animation: none;"),
    label + ": 2-nits calms title-row spinner to static live beacon when .th-wk-sub already carries the spinner",
  );
  // (b) Wide floating card soft bottom edge fade + breathing padding + keyboard scroll-padding-bottom
  assert.ok(
    css.includes(".notepane > .np-inner::after") &&
      css.includes("scroll-padding-bottom: 36px;") &&
      css.includes("color-mix(in srgb, var(--np-bg) 0%, transparent)") &&
      css.includes(".notepane.has-scroll-bottom:not(.is-hidden) > .np-inner::after"),
    label + ": 2-nits defines wide-card bottom fade veil, breathing room, and scroll-boundary toggle",
  );
  const fadeBlock = (css.match(/\.notepane\s*>\s*\.np-inner::after\s*\{[^}]*\}/) || [""])[0];
  assert.ok(fadeBlock && !fadeBlock.includes("backdrop-filter"), label + ": 2-nits bottom fade veil avoids backdrop-filter");
}

// ─── 2. Runtime VM checks for Fixes 2, 3, 4, and 5 in web/app.js ───
async function runSuite(label, src) {
  const storage = new Map();
  const nowMs = Date.now();
  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const openedWorkers = [];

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
      insertBefore(c) { return this.appendChild(c); },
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
    crypto: { randomUUID: () => "nb-5fixes-uuid" },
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
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return ctx.innerWidth >= 1281;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ results: [] }), text: async () => '{"results":[]}' }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  openWorkerDrawer = (o) => { globalThis.__openedWorkers.push(o); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    setReadCursorId: (id) => { readCursorId = id; },",
    "    syncNotebookVisibility, setNotesExpanded, renderNotebook, renderCalicoThreadsMenu, markTopicReadByEntryId,",
    "    scheduleNotebookScrollEdge,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedWorkers = openedWorkers;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  const entries = [
    // 1) Pinned quiet topic
    { id: "e10", role: "user", text: "长期观察项", at: isoAgo(120), topic: "置顶主题" },
    { id: "e11", role: "calico", text: "已记录", at: isoAgo(115), re: { entry: "e10" }, topic: "置顶主题" },
    { id: "e12", role: "user", text: "好", at: isoAgo(110), re: { entry: "e11" }, topic: "置顶主题" },

    // 2) Pending decision topic (--opt)
    { id: "e20", role: "user", text: "是否切主链路", at: isoAgo(90), topic: "主链路拍板" },
    { id: "e21", role: "calico", text: "两种方案已整理，请拍板。", at: isoAgo(85), re: { entry: "e20" }, topic: "主链路拍板", options: ["方案A", "方案B"] },

    // 3) Task-card topic with 2 running workers (must show .th-wk-sub + "+1" AND rank in Group ②!)
    { id: "e30", role: "user", text: "推进全量质检", at: isoAgo(100), topic: "任务带在跑" },
    { id: "e31", role: "calico", text: "两路并发在跑中。", at: isoAgo(95), re: { entry: "e30" }, topic: "任务带在跑" },
    { id: "e32", role: "user", text: "好", at: isoAgo(92), re: { entry: "e31" }, topic: "任务带在跑" },

    // 4) Non-task topic with 1 running worker (must render lively .is-worker spinner, NOT static black dot)
    { id: "e40", role: "user", text: "排查向量召回", at: isoAgo(80), topic: "纯在跑话题" },
    { id: "e41", role: "calico", text: "已启动排查。", at: isoAgo(75), re: { entry: "e40" }, topic: "纯在跑话题" },
    { id: "e42", role: "user", text: "继续", at: isoAgo(70), re: { entry: "e41" }, topic: "纯在跑话题" },

    // 5) TopicB: dispatch receipt mentions wk-cross (whose worker.topic = "独立隐身话题"), plus unread reply!
    //    Iron law: wk-cross MUST NOT attach to TopicB; TopicB stays pure Group ③ unread!
    { id: "e50", role: "user", text: "整理今日待办", at: isoAgo(50), topic: "错挂目标话题B" },
    { id: "e51", role: "user", text: "再补两条日程", at: isoAgo(20), re: { entry: "e50" }, topic: "错挂目标话题B" },
    { id: "e52", role: "calico", text: "顺手派了 wk-cross 去做别的话题，这里已记好待办。", at: isoAgo(10), re: { entry: "e51", worker: "wk-cross" }, ref: "wk-cross", topic: "错挂目标话题B" },

    // 6) Quiet static task (incomplete 2/4, older)
    { id: "e60", role: "user", text: "补齐索引字段", at: isoAgo(180), topic: "静态未完2/4" },
    { id: "e61", role: "calico", text: "已完成前两步。", at: isoAgo(175), re: { entry: "e60" }, topic: "静态未完2/4" },
    { id: "e62", role: "user", text: "收到", at: isoAgo(170), re: { entry: "e61" }, topic: "静态未完2/4" },

    // 7) Quiet static task (100% done 3/3, NEWEST timestamp among quiet tasks -> MUST sink to very bottom!)
    { id: "e70", role: "user", text: "去重定标收尾", at: isoAgo(65), topic: "静态已完成3/3" },
    { id: "e71", role: "calico", text: "三步全部勾选完成。", at: isoAgo(62), re: { entry: "e70" }, topic: "静态已完成3/3" },
    { id: "e72", role: "user", text: "好", at: isoAgo(60), re: { entry: "e71" }, topic: "静态已完成3/3" },
  ];

  const workers = [
    { name: "wk-t-old", label: "旧分片校验", status: "working", pane_id: "p1", topic: "任务带在跑", created_at: isoAgo(50), report_at: isoAgo(40) },
    { name: "wk-t-new", label: "新分片抽检", status: "working", pane_id: "p2", topic: "任务带在跑", created_at: isoAgo(20), report_at: isoAgo(5) },
    { name: "wk-plain", label: "检索召回实测", status: "working", pane_id: "p3", topic: "纯在跑话题", created_at: isoAgo(30), report_at: isoAgo(15) },
    // Cross-topic worker: worker.topic = "独立隐身话题" (NO messages exist in entries!),
    // origin_entry points into TopicB ("e50")!
    { name: "wk-cross", label: "跨话题专属任务", status: "working", pane_id: "p4", topic: "独立隐身话题", origin_entry: "e50", created_at: isoAgo(12), report_at: isoAgo(8) },
    { name: "wk-solo", label: "独立无子行任务", status: "working", pane_id: "p5", topic: "", created_at: isoAgo(18), report_at: isoAgo(14) },
  ];
  const agents = [
    { pane_id: "p1", name: "wk-t-old", status: "working", is_agent: true },
    { pane_id: "p2", name: "wk-t-new", status: "working", is_agent: true },
    { pane_id: "p3", name: "wk-plain", status: "working", is_agent: true },
    { pane_id: "p4", name: "wk-cross", status: "working", is_agent: true },
    { pane_id: "p5", name: "wk-solo", status: "working", is_agent: true },
  ];
  const pending = [
    { id: "e21", at: isoAgo(85), summary: "两种方案已整理，请拍板。", options: ["方案A", "方案B"], topic: "主链路拍板" },
  ];

  T.setState({ agents });
  T.setSup({
    router: { status: "idle", alive: true },
    entries,
    workers,
    pending,
    pinned: [],
    pinned_topics: ["置顶主题"],
    last_read_entry_id: "e5",
  });
  T.setNotebookData({
    date: "2026-12-12",
    tasks: [
      {
        id: "tk-running-2w",
        title: "任务带在跑",
        topic: "任务带在跑",
        tone: "active",
        workers: [
          { name: "wk-t-old", label: "旧分片校验", status: "working" },
          { name: "wk-t-new", label: "新分片抽检", status: "working" },
        ],
        progress_done: 2, progress_in_progress: 1, progress_total: 4,
        updated_at: isoAgo(5),
      },
      {
        id: "tk-calm-24",
        title: "静态未完2/4",
        topic: "静态未完2/4",
        tone: "idle",
        progress_done: 2, progress_in_progress: 0, progress_total: 4,
        updated_at: isoAgo(170),
      },
      {
        id: "tk-done-33",
        title: "静态已完成3/3",
        topic: "静态已完成3/3",
        tone: "idle",
        progress_done: 3, progress_in_progress: 0, progress_total: 3,
        updated_at: isoAgo(60),
      },
      {
        id: "w:wk-cross",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "跨话题专属任务",
        topic: "独立隐身话题",
        tone: "active",
        worker: "wk-cross",
        workers: [{ name: "wk-cross", label: "跨话题专属任务", status: "working" }],
        updated_at: isoAgo(8),
      },
      {
        id: "w:wk-solo",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "独立无子行任务",
        tone: "active",
        worker: "wk-solo",
        workers: [{ name: "wk-solo", label: "独立无子行任务", status: "working" }],
        updated_at: isoAgo(14),
      },
    ],
    plans: [], artifacts: [], timers: [],
  });

  T.syncNotebookVisibility({ immediate: true });
  T.setNotesExpanded(true);
  T.renderNotebook();
  T.renderCalicoThreadsMenu();

  const html = getEl("#calico-threads-list").innerHTML;
  const cards = html.split('<div class="th-card').slice(1).map((c) => '<div class="th-card' + c);
  const titleOf = (c) => (c.match(/class="th-pop-title">([^<]+)</) || [])[1] || "";
  const cardByTitle = (t) => cards.find((c) => titleOf(c) === t) || "";
  const titles = cards.map(titleOf);

  // Fix 4: TopicB must NOT have wk-cross; synthesized row "独立隐身话题" MUST own wk-cross with zero duplicate standalone row!
  const cTopicB = cardByTitle("错挂目标话题B");
  assert.ok(cTopicB, label + ": TopicB rendered");
  assert.equal(cTopicB.includes("wk-cross") || cTopicB.includes("th-wk-sub"), false, label + ": Fix 4 forbids cross-topic wk-cross on TopicB");
  assert.ok(cTopicB.includes('class="th-pop-dot is-unread"') && cTopicB.includes(">未读<"), label + ": TopicB stays pure unread row");

  assert.equal(cardByTitle("独立隐身话题"), "", label + ": a worker topic without a conversation stays out of Topics");
  assert.equal(cardByTitle("独立无子行任务"), "", label + ": a standalone worker stays out of Topics");
  assert.ok(html.includes("data-th-worker=") && html.includes("np-task-ring"), label + ": running topics restore live worker sub-row and task progress ring");

  const cTaskRun = cardByTitle("任务带在跑");
  assert.ok(cTaskRun.includes(">2/4<") && cTaskRun.includes("is-worker") && cTaskRun.includes("np-task-ring") && cTaskRun.includes("th-wk-sub"), label + ": running task conversation shows 2/4 progress, progress ring, and live worker sub-row");
  assert.ok(cardByTitle("纯在跑话题").includes('class="th-pop-dot is-worker"'), label + ": running conversation without progress keeps its activity indicator");
  assert.ok(cardByTitle("静态已完成3/3").includes(">3/3<"), label + ": completed task shows 3/3 progress");

  // Fix 5: Strict priority order + breathing divider strictly between dynamic/attention and quiet tracked rows
  assert.deepEqual(
    titles,
    ["置顶主题", "主链路拍板", "错挂目标话题B", "纯在跑话题", "任务带在跑", "静态未完2/4", "静态已完成3/3"],
    label + ": Fix 5 enforces pinned > pending > unread > running workers > quiet incomplete tasks > 100% done tasks; got " + JSON.stringify(titles),
  );
  const sepIdx = html.indexOf('class="np-th-calm-sep"');
  const unreadIdx = html.indexOf(">错挂目标话题B<");
  const calmIdx = html.indexOf(">静态未完2/4<");
  assert.ok(sepIdx > unreadIdx && sepIdx < calmIdx, label + ": Fix 5 places subtle .np-th-calm-sep divider strictly between dynamic/attention zone and quiet tracked tasks");

  // ── C. 2-nits: Wide floating card bottom scroll edge state (.has-scroll-bottom) ──
  const notesPaneEl = getEl("#notes-pane");
  const npBodyEl = getEl("#np-body");
  npBodyEl.scrollHeight = 820;
  npBodyEl.clientHeight = 400;
  npBodyEl.scrollTop = 0;
  npBodyEl.dispatch("scroll");
  assert.equal(notesPaneEl.classList.contains("has-scroll-bottom"), true, label + ": overflowing wide card enables .has-scroll-bottom fade");

  npBodyEl.scrollTop = 419; // within 2px sub-pixel tolerance of bottom
  npBodyEl.dispatch("scroll");
  assert.equal(notesPaneEl.classList.contains("has-scroll-bottom"), false, label + ": scrolled-to-bottom wide card clears .has-scroll-bottom so last row stays sharp");

  npBodyEl.scrollTop = 120;
  npBodyEl.dispatch("scroll");
  assert.equal(notesPaneEl.classList.contains("has-scroll-bottom"), true, label + ": scrolling back up re-enables .has-scroll-bottom fade");

  npBodyEl.scrollHeight = 360;
  npBodyEl.scrollTop = 0;
  T.scheduleNotebookScrollEdge();
  assert.equal(notesPaneEl.classList.contains("has-scroll-bottom"), false, label + ": non-overflowing wide card never shows bottom fade");

  npBodyEl.scrollHeight = 820;
  ctx.innerWidth = 1200; // narrow drawer mode (< 1280px)
  T.scheduleNotebookScrollEdge();
  assert.equal(notesPaneEl.classList.contains("has-scroll-bottom"), false, label + ": narrow drawer mode clears .has-scroll-bottom");
  ctx.innerWidth = 1440;
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_FIVE_POLISH_FIXES");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook 5 polish fixes test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_FIVE_POLISH_FIXES") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
