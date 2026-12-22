package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryTitleAndPreviewExtraction(t *testing.T) {
	t.Parallel()

	// 1) Pure extraction unit cases
	taskDoc := "\uFEFF# Release Rollout Plan (topic: `release-v2`) ##\r\n" +
		"- **已完成（2/3）**：\r\n" +
		"  - Guardrails verified in staging with 0 errors.\r\n" +
		"- **进行中**：[Migration Spec](https://example.com/spec)\r\n"
	if got := memTitleFromText(taskDoc); got != "Release Rollout Plan (topic: release-v2)" {
		t.Fatalf("memTitleFromText(taskDoc) = %q, want %q", got, "Release Rollout Plan (topic: release-v2)")
	}
	// Bare colon-ended section stub is skipped in favor of the first substantive line.
	if got := memPreviewFromText(taskDoc); got != "Guardrails verified in staging with 0 errors." {
		t.Fatalf("memPreviewFromText(taskDoc) = %q, want substantive bullet", got)
	}

	// File containing only a colon-ended stub still falls back to that stub rather than empty.
	stubOnly := "# Stub Task\n- **待确认**：\n"
	if got := memPreviewFromText(stubOnly); got != "待确认：" {
		t.Fatalf("memPreviewFromText(stubOnly) = %q, want %q", got, "待确认：")
	}

	// Dream journal starting with prose followed by a heading later must NOT extract that later heading as Title.
	dreamDoc := "Consolidated 3 notes and archived completed tasks.\n\n# 2026-11-28 Dream Journal\n- Updated notes.\n"
	if got := memTitleFromText(dreamDoc); got != "" {
		t.Fatalf("memTitleFromText(dreamDoc) = %q, want empty when prose precedes heading", got)
	}
	if got := memPreviewFromText(dreamDoc); got != "Consolidated 3 notes and archived completed tasks." {
		t.Fatalf("memPreviewFromText(dreamDoc) = %q", got)
	}

	// Checkbox + markdown links cleaned cleanly in preview.
	checkDoc := "# Dark Mode Fixes\n- [x] Verify [contrast spec](https://example.com/a11y) in dark theme\n"
	if got := memTitleFromText(checkDoc); got != "Dark Mode Fixes" {
		t.Fatalf("memTitleFromText(checkDoc) = %q", got)
	}
	if got := memPreviewFromText(checkDoc); got != "Verify contrast spec in dark theme" {
		t.Fatalf("memPreviewFromText(checkDoc) = %q", got)
	}

	// 2) End-to-end API endpoints emit Title + Preview in summary, done, and file modes.
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()
	now := time.Now().Truncate(time.Second)
	writeFile := func(rel, body string) {
		t.Helper()
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, now, now)
	}
	writeFile("tasks/overnight-rollout.md", taskDoc)
	writeFile("notes/deploy-guide.md", "# Deployment Runbook\n- **Prerequisites**：\n  - Run smoke checks first.\n")
	writeFile("notes/plain-note.md", "- Plain note without leading heading.\n")
	writeFile("tasks/done/2026-11-done-job.md", "# Archive Compaction Fix\n- **Thread**: chat:main (#t101)\n")

	sumRec := call("GET", "/api/super/memory?summary=1&include_done=0", nil)
	if sumRec.Code != 200 {
		t.Fatalf("summary GET = %d: %s", sumRec.Code, sumRec.Body.String())
	}
	var sumOut struct {
		Files []memFile `json:"files"`
	}
	if err := json.Unmarshal(sumRec.Body.Bytes(), &sumOut); err != nil {
		t.Fatal(err)
	}
	byName := map[string]memFile{}
	for _, f := range sumOut.Files {
		byName[f.Name] = f
	}
	if tk := byName["tasks/overnight-rollout.md"]; !tk.SummaryOnly || tk.Text != "" || tk.Title != "Release Rollout Plan (topic: release-v2)" {
		t.Fatalf("active task summary unexpected meta: %+v", tk)
	}
	// Non-redundant Title omits unused Preview in summary mode; headingless files keep Preview.
	if nt := byName["notes/deploy-guide.md"]; !nt.SummaryOnly || nt.Text != "" || nt.Title != "Deployment Runbook" || nt.Preview != "" {
		t.Fatalf("summary note unexpected meta: %+v", nt)
	}
	if pn := byName["notes/plain-note.md"]; !pn.SummaryOnly || pn.Text != "" || pn.Preview != "Plain note without leading heading." {
		t.Fatalf("headingless summary note must keep preview: %+v", pn)
	}

	doneRec := call("GET", "/api/super/memory/done?offset=0&limit=10", nil)
	if doneRec.Code != 200 {
		t.Fatalf("done GET = %d: %s", doneRec.Code, doneRec.Body.String())
	}
	var doneOut struct {
		Files []memFile `json:"files"`
	}
	if err := json.Unmarshal(doneRec.Body.Bytes(), &doneOut); err != nil {
		t.Fatal(err)
	}
	if len(doneOut.Files) != 1 || doneOut.Files[0].Title != "Archive Compaction Fix" {
		t.Fatalf("done endpoint must include Title from H1, got %+v", doneOut.Files)
	}

	fileRec := call("GET", "/api/super/memory/file?path=tasks/done/2026-11-done-job.md", nil)
	if fileRec.Code != 200 {
		t.Fatalf("file GET = %d: %s", fileRec.Code, fileRec.Body.String())
	}
	var fileOut struct {
		File memFile `json:"file"`
	}
	if err := json.Unmarshal(fileRec.Body.Bytes(), &fileOut); err != nil {
		t.Fatal(err)
	}
	if fileOut.File.Title != "Archive Compaction Fix" {
		t.Fatalf("single file endpoint Title = %q, want %q", fileOut.File.Title, "Archive Compaction Fix")
	}
}

func TestWebMemoryCardHeaderAndPaperFlowJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	prefix := "web"
	cssBytes, err := readWebBundleFile(filepath.Join(root, prefix, "app.css"))
	if err != nil {
		t.Fatalf("read %s/app.css: %v", prefix, err)
	}
	css := string(cssBytes)
	for _, needle := range []string{
		".mem-fold > summary {",
		".mem-fold > summary .mem-sub {",
		".mem-fold.is-label-only > summary .mem-sub { display: none; }",
		".mem-fold.is-label-only > summary .mem-name { flex: 1; max-width: none; }",
		".mem-fold.is-plain.is-label-only > summary .mem-name {",
		".mem-chev {",
		".mem-dream-sum {",
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("%s/app.css missing restored memory card rule %q", prefix, needle)
		}
	}

	script := `
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const root = process.argv[1];
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(root);
const panelsSrc = bundle.readWebAppPanelsJS(root);

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "") {
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, open: false,
    className: "", title: "", style: { setProperty() {}, removeProperty() {} }, dataset: {},
    classList: makeClassList(), children: [], isConnected: true, _qs: {}, _qsa: {},
    addEventListener() {}, removeEventListener() {},
    querySelector(sel) { return el._qs[sel] || (el._qs[sel] = makeEl(id + ":" + sel)); },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, insertAdjacentHTML() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 390, width: 390, height: 40 }; },
  };
  return el;
}
const bySel = new Map();
const getEl = (sel) => bySel.get(sel) || (bySel.set(sel, makeEl(sel)), bySel.get(sel));
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  document: {
    documentElement: makeEl("html"), body: makeEl("body"), hidden: false, hasFocus: () => true,
    createElement: (t) => makeEl(t), getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)), querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  },
  location: { hash: "#/auto", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/auto", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 390, innerHeight: 844,
  visualViewport: { height: 844, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "card-header-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, text: async () => "{}" }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setMemData: (d) => { memData = d; }, mountAppPanelsIfRegistered };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { memTitleFromText, memFirstLine, isRedundantMemTitle, stripLeadingMemHeading, resolveMemoryCardTitle, renderMemoryCardHTML, renderMemoryHTML, hydrateMemoryFold });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();
const T = ctx.__test;

// 1) Task starting with # Main Title + "- **已完成（2/3）**：" picks H1 title and deduplicates H1 in expanded body.
const overnightTask = {
  name: "tasks/overnight-prep.md",
  text: "# 目录系统通宵推进与排期（topic: \x60目录进展\x60）\n- **已完成（2/3）**：\n  - 聚类护栏已线上验活\n- **进行中**：离线去重任务按计划巡检\n",
  size: 1620,
  mod: new Date().toISOString(),
};
const resTitle = T.resolveMemoryCardTitle(overnightTask, "overnight-prep.md", {});
assert.equal(resTitle.subText, "目录系统通宵推进与排期（topic: 目录进展）");
assert.equal(resTitle.usedHeadingTitle, true);

const openCard = T.renderMemoryCardHTML(overnightTask, { label: "overnight-prep.md", open: true, crew: true }, null, [], {});
assert.ok(openCard.includes('<span class="grow mem-sub">目录系统通宵推进与排期（topic: 目录进展）</span>'), "card header must show H1 title");
assert.ok(!openCard.includes('<span class="grow mem-sub">已完成（2/3）：</span>'), "card header must not grab bullet stub");
assert.ok(openCard.indexOf('class="grow mem-sub"') < openCard.indexOf('class="mem-name"'), "DOM order puts primary title before secondary filename");
assert.ok(openCard.indexOf('class="mem-name"') < openCard.indexOf('class="mem-meta-r"'), "DOM order puts filename before right meta/size");
assert.ok(openCard.includes('title="tasks/overnight-prep.md">overnight-prep.md</span>'), "task label strips tasks/ prefix while keeping full path tooltip");
const bodyChunk = openCard.slice(openCard.indexOf('class="mem-body'));
assert.ok(!bodyChunk.includes("<h1>"), "expanded body must strip duplicate leading H1");
assert.ok(bodyChunk.includes("已完成（2/3）"), "expanded body retains bullet content cleanly");

// 2) Collapsed card flags data-mem-strip-h1="1" so lazy hydrateMemoryFold also deduplicates H1.
const lazyCard = T.renderMemoryCardHTML(overnightTask, { label: "overnight-prep.md" }, null, [], {});
assert.ok(lazyCard.includes('data-mem-strip-h1="1"'), "collapsed card with heading title marks lazy body for H1 dedup");

// 3) Heading matching filename stem falls back to body preview (e.g. notes/shop-api.md with "# shop-api").
const shopNote = {
  name: "notes/shop-api.md",
  text: "# shop-api\n- Repo ~/code/shop-api, Go 1.25\n",
  size: 400,
  mod: new Date().toISOString(),
};
const noteRes = T.resolveMemoryCardTitle(shopNote, "shop-api.md", {});
assert.equal(noteRes.usedHeadingTitle, false);
assert.equal(noteRes.subText, "Repo ~/code/shop-api, Go 1.25");

// 4) Note with descriptive H1 uses H1 even in summary_only mode (empty text).
const sumNote = {
  name: "notes/deploy-guide.md",
  text: "",
  title: "Deployment Runbook",
  preview: "Run smoke checks first.",
  summary_only: true,
  size: 1200,
  mod: new Date().toISOString(),
};
const sumNoteRes = T.resolveMemoryCardTitle(sumNote, "deploy-guide.md", {});
assert.equal(sumNoteRes.usedHeadingTitle, true);
assert.equal(sumNoteRes.subText, "Deployment Runbook");

// 5) Summary-only done task uses Title instead of boilerplate "- **Thread**: chat:main".
const sumDone = {
  name: "tasks/done/archive-job.md",
  text: "",
  title: "Archive Compaction Fix",
  preview: "Thread: chat:main (#t101)",
  summary_only: true,
  size: 800,
  mod: new Date().toISOString(),
};
const sumDoneRes = T.resolveMemoryCardTitle(sumDone, "archive-job.md", {});
assert.equal(sumDoneRes.usedHeadingTitle, true);
assert.equal(sumDoneRes.subText, "Archive Compaction Fix");

// 6) instructions.md (sub: "") gets .is-label-only for crisp single-row layout.
const insCard = T.renderMemoryCardHTML(
  { name: "instructions.md", text: "# Instructions\n- Keep clean.\n", size: 512, mod: new Date().toISOString() },
  { label: "instructions.md", sub: "", open: true },
  null,
  [],
  {}
);
assert.ok(insCard.includes('class="mem-fold is-label-only"'), "label-only card must carry .is-label-only");

// 7) messages.md skips hub boilerplate heading and keeps recent message line.
const memAll = T.renderMemoryHTML({
  dir: "~/.calico", up_front: 2000, messages: 500, loaded: 2500, budget: 10240, dreams: [],
  okr: { file_path: "~/.calico/memory/okr.md" },
  files: [
    { name: "okr.md", text: "# Q4\n## O1 · Launch v1.4\n- [ ] Verify load test\n", size: 120, mod: new Date().toISOString() },
    overnightTask,
    { name: "messages.md", text: "# What Calico recently told the human (written by the hub, oldest first)\n\n- 12-03 03:00 [chat:main] All checks green.\n", size: 500, mod: new Date().toISOString() },
  ],
}, "");
assert.ok(!memAll.html.includes("What Calico recently told the human</span>"), "messages.md must not surface hub boilerplate H1");
assert.ok(memAll.html.includes("12-03 03:00 [chat:main] All checks green."), "messages.md must surface recent message preview");
assert.ok(memAll.html.includes('<h4 class="mem-h">目标<span class="muted">按需读</span></h4>'), "okr.md heading must show on-demand subtitle");
assert.ok(memAll.html.includes('<details class="mem-fold is-label-only is-plain" data-path="okr.md" data-mem-key="file:okr.md">') && memAll.html.includes('class="mem-chev"') && !memAll.html.includes("预览全文"), "okr.md must render as collapsed plain MD fold row inside .card");

// 8) Heading-only document and link-bearing heading keep body content safe.
assert.equal(T.stripLeadingMemHeading("# Solo Title\n"), "# Solo Title\n");
assert.ok(T.stripLeadingMemHeading("# See [Spec](https://example.com)\nBody\n").includes("[Spec](https://example.com)"));

// 9) Lazy hydrateMemoryFold respects data-mem-strip-h1="1".
(async () => {
  T.setMemData({ files: [overnightTask], dreams: [] });
  const detailsEl = makeEl("lazy-fold");
  detailsEl.open = true;
  detailsEl.dataset = { path: "tasks/overnight-prep.md" };
  const viewEl = makeEl("lazy-view");
  viewEl.dataset = { memLazy: "1", memKind: "file", memStripH1: "1", memEdit: "0" };
  detailsEl._qs['[data-view][data-mem-lazy="1"]'] = viewEl;
  await T.hydrateMemoryFold(detailsEl);
  assert.ok(!viewEl.innerHTML.includes("<h1>"), "lazy hydration must strip duplicate H1 when data-mem-strip-h1=1");
  assert.ok(viewEl.innerHTML.includes("已完成（2/3）"), "lazy hydration must render full body below H1");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, script, root); err != nil {
		t.Fatalf("memory card header JS contract failed: %v\n%s", err, string(out))
	}
}
