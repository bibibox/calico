package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanIntentSummary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "strips markdown heading shell and promotes goal body",
			in:   "### 目标\n修复缓存击穿导致的偶发超时\n\n### 细节\n补充单测",
			want: "修复缓存击穿导致的偶发超时",
		},
		{
			name: "strips bare goal label prefix",
			in:   "目标：优化侧栏搜索排序\n其他补充",
			want: "优化侧栏搜索排序",
		},
		{
			name: "skips code fences and images",
			in:   "```bash\ngo test ./...\n```\n![shot](a.png)\n重构 worker 折叠逻辑",
			want: "重构 worker 折叠逻辑",
		},
		{
			name: "strips collaboration footer",
			in:   "排查同步脚本超时\n\nLocal collaboration notes for worker \"w1\" (thread chat:main):\n- report when done",
			want: "排查同步脚本超时",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cleanIntentSummary(tc.in)
			if got != tc.want {
				t.Fatalf("cleanIntentSummary(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFilterCalicoOwnedExternal(t *testing.T) {
	t.Parallel()
	sp := &Super{
		st: &State{
			Workers: map[string]*Worker{
				"wk-stopped": {
					Name:    "wk-stopped",
					Machine: "",
					Session: "sess-worker-1",
					Ended:   true,
				},
				"wk-remote": {
					Name:    "wk-remote",
					Machine: "devbox",
					Session: "sess-remote-1",
					Ended:   true,
				},
			},
		},
	}
	srv := &Server{sup: sp}
	in := []*External{
		{ID: "ext-1", Machine: "", Session: "sess-worker-1", Title: "Refactor cache"},
		{ID: "ext-2", Machine: "devbox", Session: "sess-remote-1", Title: "Remote task"},
		{ID: "ext-3", Machine: "", Session: "sess-router-raw", Title: "[calico] wake router"},
		{ID: "ext-4", Machine: "", Session: "sess-worker-raw", Title: "You are worker foo"},
		{ID: "ext-user-1", Machine: "", Session: "sess-human-1", Title: "My standalone Claude chat"},
		{ID: "ext-user-2", Machine: "devbox", Session: "sess-human-2", Title: "Standalone remote chat"},
	}
	got := srv.filterCalicoOwnedExternal(in)
	if len(got) != 2 {
		t.Fatalf("filterCalicoOwnedExternal kept %d items, want 2: %+v", len(got), got)
	}
	if got[0].ID != "ext-user-1" || got[1].ID != "ext-user-2" {
		t.Fatalf("unexpected kept externals: %q, %q", got[0].ID, got[1].ID)
	}
}

func TestSessionStartTaskAndPreviousTurnOrder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	sp := &Super{
		dir: dir,
		db:  db,
		st:  &State{Workers: map[string]*Worker{}},
	}
	sp.ensureMemory()
	if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte(strings.Repeat("Build and verify.\n", 900)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "tasks", "build.md"), []byte("# Build\n\nTask in progress.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.routerPrevUnflushed = &routerUnflushedPrev{Session: "previous-session"}
	sp.addEntryLocked("user", mainThread, "Previous turn context", "", "")
	sp.mu.Unlock()
	nextStart := sp.sessionStart()
	last := -1
	for _, marker := range []string{"Open individual", "1 open task(s) indexed", "Previous session", unflushedSnapshotStartMarker, "Previous turn context"} {
		i := strings.Index(nextStart, marker)
		if i <= last {
			t.Fatalf("preamble is missing or misorders %q:\n%s", marker, nextStart)
		}
		last = i
	}

}

func TestWebCotV2AdoptionIPadAndStreamContracts(t *testing.T) {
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

// ─── 1. Static CSS & HTML Contracts (Zero backdrop-filter, iPad 460px + full scrim, #crew, --check ghost, stream motion) ───
const v2BlockStart = cssSrc.indexOf("Worker CoT v2 (Cardless + 3-Cut Subtraction)");
assert.ok(v2BlockStart > 0, "new Worker CoT v2 + Adoption CSS section must exist");
const v2Css = cssSrc.slice(v2BlockStart);
assert.ok(!/backdrop-filter\s*:/i.test(v2Css), "new CSS must NEVER use backdrop-filter");
assert.ok(v2Css.includes(".event.is-dispatch") && v2Css.includes(".dl-spin") && v2Css.includes(".dl-dot"), "compact dispatch line styles present");
assert.ok(v2Css.includes(".tl-capsule") && v2Css.includes(".shimmer-phrase") && v2Css.includes(".tl-ticker-viewport") && v2Css.includes(".tl-rail-shell"), "cardless CoT v2 styles present");
assert.ok(v2Css.includes("@keyframes wd-enter-up") && v2Css.includes(".turn.is-entering") && v2Css.includes(".tl-ticker-row.is-entering"), "pure-GPU worker stream entrance motion present (#t21066)");
assert.ok(v2Css.includes("prefers-reduced-motion: no-preference") && v2Css.includes("prefers-reduced-motion: reduce"), "motion rules honor prefers-reduced-motion");
assert.ok(cssSrc.includes("--co-pri-bg: transparent;") && cssSrc.includes("--co-pri-shadow: none;"), "--check copy-open primary button calmed to restrained 1px outline ghost (#t21053)");
assert.match(cssSrc, /\.dot:is\(\.working,[^{]*::after,\s*\.sr-dot:is\(\.working,[^{]*\{[^}]*--purr-motion/, "expanded and collapsed sidebar use the same running indicator");
assert.ok(cssSrc.includes("@media (max-width: 1280px), (hover: none), (pointer: coarse)") && cssSrc.includes("width: min(460px, 92vw);"), "iPad notes drawer aligned to 460px + touch MQ (#t21025)");
assert.ok(!cssSrc.includes(".app.is-side-closing #v-calico #crew { display: none; }"), "iPad sidebar collapse must never hide #crew (#t21041)");

// ─── 2. Runtime VM Contracts: Dispatch line, Handoff disambiguation, Neutral Nudge 4-guards, ext leak filter, + menu ───
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    [Symbol.iterator]: () => set.values(),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    value: "", textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 400, clientHeight: 600, offsetWidth: 260, offsetHeight: 160,
    isConnected: true, dataset: {}, children: [], selectedOptions: [], options: [],
    classList: makeClassList(),
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      getPropertyValue: (k) => styles.get(k) || "",
      removeProperty: (k) => styles.delete(k),
      transform: "", opacity: "", left: "", top: "",
    },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    querySelector(s) {
      if (!el._qs) el._qs = new Map();
      if (!el._qs.has(s)) el._qs.set(s, makeEl(id + ":" + s));
      return el._qs.get(s);
    },
    querySelectorAll() { return []; },
    closest() { return null; },
    focus() { doc.activeElement = el; },
    blur() {},
    getBoundingClientRect: () => ({ left: 12, top: 10, right: 44, bottom: 42, width: 32, height: 32 }),
    showModal() { el.open = true; },
    close() { el.open = false; },
    appendChild(c) { el.children.push(c); return c; },
    append(...cs) { cs.forEach((c) => el.children.push(c)); },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
    insertBefore(c) { el.children.push(c); return c; },
    remove() {},
    replaceWith() {},
    contains() { return false; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  if (!sel) return null;
  if (sel.startsWith("#")) {
    const k = sel.slice(1);
    if (!byId.has(k)) byId.set(k, makeEl(k));
    return byId.get(k);
  }
  if (!byId.has(sel)) byId.set(sel, makeEl(sel));
  return byId.get(sel);
};
getEl("#plus-menu").hidden = true;
getEl("#super-thread").parentElement = getEl(".viewer.chatbg");
getEl("#super-thread").closest = (s) => (s === ".viewer.chatbg" ? getEl(".viewer.chatbg") : null);
const storage = new Map();
const doc = {
  body: makeEl("body", "BODY"),
  documentElement: makeEl("html", "HTML"),
  hidden: false,
  activeElement: null,
  querySelector: (s) => getEl(s),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createElement: (tag) => makeEl("", tag.toUpperCase()),
  createDocumentFragment: () => ({ children: [], appendChild(c) { this.children.push(c); return c; }, get firstChild() { return this.children[0] || null; } }),
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  requestAnimationFrame: () => 0,
  cancelAnimationFrame() {},
};
let mockInnerW = 1440;
let mockUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)";
const ctx = vm.createContext({
  console, setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
  URLSearchParams, Date, Math, JSON, Map, Set, RegExp, Array, Object, String, Number, Boolean, Error, Promise,
  CSS: { escape: (s) => String(s) },
  performance: { now: () => 1000 },
  navigator: { get userAgent() { return mockUA; }, language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  get innerWidth() { return mockInnerW; },
  get innerHeight() { return 900; },
  matchMedia: (q) => ({
    matches: (q.includes("max-width: 760px") && mockInnerW <= 760)
      || (q.includes("min-width: 1px")),
    addEventListener() {},
  }),
  document: doc,
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  requestAnimationFrame: () => 0,
  cancelAnimationFrame() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({}) }),
  HTMLDialogElement: { prototype: {} },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: { permission: "default", requestPermission: async () => "default" },
  Intl,
});
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__T = {",
  "    setView: (v) => { view = v; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setState: (s) => { state = { agents: [], machines: [], ...s }; },",
  "    setExt: (l) => { ext = l || []; },",
  "    setHist: (l) => { hist = l || []; },",
  "    renderSuper: (o) => renderSuper(o),",
  "    renderSessions: () => renderSessions(),",
  "    renderExtHead: (g) => renderExtHead(g),",
  "    setExtCur: (id) => { extCur = id; },",
  "    shouldShowMobileNudge: () => shouldShowMobileNudge(),",
  "    renderMobileNudgeHtml: (slot) => renderMobileNudgeHtml(slot),",
  "    store,",
  "    extractCleanIntent: (s, l) => extractCleanIntent(s, l),",
  "  };",
].join("\n");
vm.runInContext(appSrc.replace(marker, hook + "\n})();"), ctx, { filename: "web/app.js" });
const T = ctx.__T;

// A) Clean intent is WYSIWYG first clean body line (strips markdown & collaboration footer, skips exact duplicate of --label)
assert.equal(T.extractCleanIntent("### 任务背景：检查发布清单\n- **目标**：base/E65cbk123", ""), "任务背景：检查发布清单");
assert.equal(T.extractCleanIntent("修复列表过滤\n补充边界用例\n\nLocal collaboration notes for worker w1:\n- local only", "修复列表过滤"), "补充边界用例");

// B) Main-chat dispatch strip: paired spawn mounts inline inside Calico reply (.msg-workers / .msg-worker-row),
//    while silent spawns without a paired reply keep compact standalone .event.is-dispatch; no ↗, no 已派出, coaxial ring/dot
T.setView("calico");
T.setState({ agents: [
  { pane_id: "w1:p1", name: "wk-check", kind: "codex", is_agent: true, status: "working" },
  { pane_id: "w1:p2", name: "wk-silent", kind: "codex", is_agent: true, status: "working" },
] });
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    { id: "e-wait", role: "event", tone: "spawn", ref: "wk-wait", text: "派出 wk-wait", at: "2026-12-02T08:48:00Z" },
    { id: "e0", role: "event", tone: "spawn", ref: "wk-silent", topic: "定时例检", text: "派出 wk-silent（codex）：例检", at: "2026-12-02T08:50:00Z" },
    { id: "e1", role: "user", text: "帮我检查一下单测", at: "2026-12-02T09:00:00Z" },
    { id: "e2", role: "event", tone: "spawn", ref: "wk-check", text: "派出 wk-check（codex）：检查单测", at: "2026-12-02T09:00:02Z" },
    { id: "e3", role: "calico", text: "已安排查单测。", at: "2026-12-02T09:00:03Z" },
  ],
  workers: [
    { name: "wk-wait", label: "等待构建", kind: "codex", status: "waiting", pane_id: "w1:p3" },
    { name: "wk-silent", label: "定时例检", kind: "codex", status: "working", pane_id: "w1:p2", topic: "定时例检" },
    { name: "wk-check", label: "查单测回归", kind: "codex", status: "working", pane_id: "w1:p1" },
  ],
  pending: [], pinned: [],
});
T.renderSuper({ force: true });
const superHtml = getEl("#super-thread").innerHTML;
assert.ok(superHtml.includes('class="event is-dispatch state-running"') && superHtml.includes('<span class="dl-label">定时例检</span>'), "silent spawn keeps compact standalone .event.is-dispatch");
assert.ok(superHtml.includes('class="msg-worker-row state-running"') && !superHtml.includes('class="event is-dispatch state-running" data-id="e2"'), "paired spawn mounts inline inside Calico reply without duplicate standalone row");
assert.ok(superHtml.includes("state-waiting") && superHtml.includes('class="dot waiting"') && superHtml.includes("在等后台任务"), "dispatch distinguishes waiting from running");
assert.ok(superHtml.includes('class="dl-spin"'), "running dispatch uses the live waveform");
assert.ok(superHtml.includes('<span class="dl-label">查单测回归</span>') && superHtml.includes("进行中"), "dispatch line shows label + state");
assert.ok(!superHtml.includes("↗") && !superHtml.includes("已派出"), "dispatch line drops ↗ arrow and 已派出 prefix");

// C) Neutral mobile nudge line: zero Feishu mention, respects all 4 hide guards
assert.equal(T.shouldShowMobileNudge(), true, "desktop unpaired unconfigured user sees neutral mobile nudge");
const nudgeHtml = T.renderMobileNudgeHtml("onb");
assert.ok(nudgeHtml.includes("合上电脑也能用手机接着看") && !nudgeHtml.includes("飞书") && !/feishu|lark/i.test(nudgeHtml), "neutral nudge line must NEVER name Feishu/Lark");
// Guard 1: mobile viewport <= 760px
mockInnerW = 390;
assert.equal(T.shouldShowMobileNudge(), false, "hide guard: mobile viewport <=760px suppresses nudge");
mockInnerW = 1440;
// Guard 2: paired phone
T.setSup({ router: { status: "idle" }, entries: [], workers: [], paired_browsers: 1 });
assert.equal(T.shouldShowMobileNudge(), false, "hide guard: paired phone suppresses nudge");
// Guard 3: connected notify channel
T.setSup({ router: { status: "idle" }, entries: [], workers: [], paired_browsers: 0, notify_configured: true });
assert.equal(T.shouldShowMobileNudge(), false, "hide guard: connected notify channel suppresses nudge");
// Guard 4: user dismissed ×
T.setSup({ router: { status: "idle" }, entries: [], workers: [], paired_browsers: 0, notify_configured: false });
assert.equal(T.shouldShowMobileNudge(), true);
T.store.set("nudge.mobileDismissed", true);
assert.equal(T.shouldShowMobileNudge(), false, "hide guard: localStorage dismiss suppresses nudge permanently");

// E) External head: takeover renamed to 一键接管 + demoted to btn ghost small
T.setExt([
  { id: "ext-uniq", live: true, status: "working", kind: "claude", app: "Claude Code", cwd: "/work/docs", title: "写发布说明", session: "sess-uniq" },
]);
T.setExtCur("ext-uniq");
T.renderExtHead(false);
assert.equal(getEl("#x-takeover").textContent, "一键接管");
assert.equal(getEl("#x-takeover").className, "btn ghost small");

// F) Part B #4: Stopped Calico worker disk session in ext MUST NOT leak into 最近
T.setSup({
  router: { status: "idle" },
  entries: [],
  workers: [{ name: "wk-done", label: "已完成任务", kind: "claude", ended: true, machine: "", session: "sess-calico-worker-99" }],
});
T.setExt([
  { id: "ext-leak", live: false, status: "idle", kind: "claude", app: "Claude Code", cwd: "/work/repo", title: "Worker prompt", session: "sess-calico-worker-99", updated: "2026-12-02T09:05:00Z" },
  { id: "ext-real", live: false, status: "idle", kind: "claude", app: "Claude Code", cwd: "/work/notes", title: "独立外部对话", session: "sess-human-42", updated: "2026-12-02T09:04:00Z" },
]);
T.setHist([
  { id: "h-calico", name: "wk-old", kind: "codex", created_by: "calico", cwd: "/work/repo", session: "sess-calico-hist-1", ended: "2026-12-02T09:03:00Z" },
  { id: "h-human", name: "my-chat", title: "我手动开的会话", kind: "codex", cwd: "/work/app", session: "sess-human-43", ended: "2026-12-02T09:02:00Z" },
]);
T.renderSessions();
const recentHtml = getEl("#recent-list").innerHTML;
assert.ok(!recentHtml.includes("ext-leak") && !recentHtml.includes("Worker prompt"), "stopped Calico worker ext session MUST NOT leak into 最近");
assert.ok(!recentHtml.includes("h-calico"), "Calico-created history MUST NOT leak into 最近");
assert.ok(recentHtml.includes("独立外部对话") && recentHtml.includes("我手动开的会话"), "genuine external & manual sessions stay in 最近");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("CoT v2 / adoption / iPad / stream contract tests failed: %v\n%s", err, out)
	}
}
