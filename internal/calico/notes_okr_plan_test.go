package calico

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseOKRMarkdownObjectivesTriggersAndFallback(t *testing.T) {
	t.Parallel()

	raw := `# OKR — Active Objectives & Key Milestones

> Rolling maintenance: mark [x] when done, archive >3d into memory/okr-done.md.

## O1 · Core Experience & Performance
- ` + "`[x]`" + ` **Shipped v1.2 (12-01)**：All nodes green, zero regressions.
- ` + "`[ ]`" + ` **Safari keyboard regression suite**：触发＝条件已就绪（iOS viewport patch merged）.
- ` + "`[~]`" + ` **WebSocket reconnect backoff**：PR open, running soak test.
- ` + "`[ ]`" + ` **Frontend module split**：触发＝after v1.2 stabilizes 24h（keep zero build）.

## O2 · Reliability & Ops
- [ ] **Clean up orphan temp processes**：触发＝待确认是否保留崩溃日志目录.
- [ ] **Offline cache cold-start benchmark**: Trigger: IndexedDB shard PR merged (not ready yet)
- [x] **CI dependency cache**: Build time dropped from 9m to 4m.
`

	title, summary, objs, plans, counts := parseOKRMarkdown(raw, "~/.calico/router/memory/okr.md")
	if title != "OKR — Active Objectives & Key Milestones" {
		t.Fatalf("title = %q", title)
	}
	if !strings.Contains(summary, "Rolling maintenance") {
		t.Fatalf("summary = %q", summary)
	}
	if len(objs) != 2 {
		t.Fatalf("objectives len = %d, want 2", len(objs))
	}
	if objs[0].Title != "O1 · Core Experience & Performance" || objs[1].Title != "O2 · Reliability & Ops" {
		t.Fatalf("unexpected objective titles: %+v", objs)
	}
	if objs[0].Line != 5 || objs[1].Line != 11 {
		t.Fatalf("unexpected objective line numbers: O1=%d O2=%d, want 5 and 11", objs[0].Line, objs[1].Line)
	}

	// Within O1: [~] doing -> [ ] ready -> [ ] waiting -> [x] done.
	wantO1 := []struct {
		status string
		state  string
		title  string
	}{
		{"doing", "doing", "WebSocket reconnect backoff"},
		{"todo", "ready", "Safari keyboard regression suite"},
		{"todo", "waiting", "Frontend module split"},
		{"done", "done", "Shipped v1.2 (12-01)"},
	}
	if len(objs[0].Items) != len(wantO1) {
		t.Fatalf("O1 items len = %d, want %d", len(objs[0].Items), len(wantO1))
	}
	for i, w := range wantO1 {
		got := objs[0].Items[i]
		if got.Status != w.status || got.State != w.state || got.Title != w.title {
			t.Fatalf("O1[%d] = (%s, %s, %q), want (%s, %s, %q)", i, got.Status, got.State, got.Title, w.status, w.state, w.title)
		}
	}
	if objs[0].Items[1].Trigger != "条件已就绪" {
		t.Fatalf("ready trigger = %q, want 条件已就绪", objs[0].Items[1].Trigger)
	}
	if objs[0].Items[2].Trigger != "after v1.2 stabilizes 24h" && !strings.HasPrefix(objs[0].Items[2].Trigger, "after v1.2") {
		t.Fatalf("waiting trigger = %q", objs[0].Items[2].Trigger)
	}

	// Within O2: "待确认..." -> confirm, "not ready yet" MUST NOT classify as ready!
	if objs[1].Items[0].State != "confirm" {
		t.Fatalf("O2[0].State = %q, want confirm", objs[1].Items[0].State)
	}
	if objs[1].Items[1].State != "waiting" {
		t.Fatalf("O2[1].State = %q, want waiting (negated 'not ready yet' must not be ready)", objs[1].Items[1].State)
	}
	if objs[1].Items[2].Status != "done" || objs[1].Items[2].State != "done" {
		t.Fatalf("O2[2] = %+v, want done", objs[1].Items[2])
	}

	// Counts & flattened compact goal priority: [~] doing first, then [ ] ready, then [ ] todo, then [x] done.
	if counts.Total != 7 || counts.Todo != 4 || counts.Doing != 1 || counts.Done != 2 || counts.Ready != 1 {
		t.Fatalf("counts = %+v", counts)
	}
	if len(plans) != 7 {
		t.Fatalf("plans len = %d, want 7", len(plans))
	}
	if plans[0].Title != "WebSocket reconnect backoff" || plans[0].Status != "doing" {
		t.Fatalf("plans[0] = %+v, want [~] doing item first", plans[0])
	}
	if plans[1].Title != "Safari keyboard regression suite" || plans[1].State != "ready" {
		t.Fatalf("plans[1] = %+v, want [ ] ready item second", plans[1])
	}
	if plans[5].Status != "done" || plans[6].Status != "done" {
		t.Fatalf("unexpected tail ordering: %+v", plans[5:])
	}

	// Fallback plain section format (## Plan Title + - 触发：...)
	plain := "## Run release perf audit\n- 触发：Ready after PR #42 merges\n- 原因：Verify scroll FPS\n"
	_, _, pObjs, pPlans, pCounts := parseOKRMarkdown(plain, "~/.calico/router/memory/okr.md")
	if len(pObjs) != 1 || len(pPlans) != 1 || pCounts.Ready != 1 {
		t.Fatalf("plain fallback failed: objs=%+v plans=%+v counts=%+v", pObjs, pPlans, pCounts)
	}
	if pPlans[0].Title != "Run release perf audit" || pPlans[0].State != "ready" {
		t.Fatalf("plain plan = %+v", pPlans[0])
	}
}

func TestNotebookAndMemoryAPIOKRIntegration(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	// 1. Without memory/okr.md: graceful empty state, sessionStart does not mention okr.md.
	if strings.Contains(sp.sessionStart(), "memory/okr.md") {
		t.Fatalf("sessionStart should not mention memory/okr.md when file is absent")
	}
	rec := call("GET", "/api/super/notebook", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/notebook (empty) = %d: %s", rec.Code, rec.Body.String())
	}
	var nbEmpty notebookView
	if err := json.Unmarshal(rec.Body.Bytes(), &nbEmpty); err != nil {
		t.Fatal(err)
	}
	if nbEmpty.OKR == nil || nbEmpty.OKR.Exists || len(nbEmpty.Plans) != 0 {
		t.Fatalf("expected exists=false and empty plans, got okr=%+v plans=%+v", nbEmpty.OKR, nbEmpty.Plans)
	}

	// 2. Write memory/okr.md and memory/okr-done.md.
	if err := os.MkdirAll(sp.memDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	okrBody := "# OKR\n\n## O1 · Launch\n- `[~]` **Cut release**：Testing RC1.\n- `[ ]` **Publish docs**：触发＝条件已就绪。\n- `[x]` **Tag beta**：Done.\n"
	doneBody := "# OKR Done\n\n## O0 · Setup\n- `[x]` **Init repo**：Archived.\n"
	if err := os.WriteFile(filepath.Join(sp.memDir(), "okr.md"), []byte(okrBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "okr-done.md"), []byte(doneBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// sessionStart does NOT require reading memory/okr.md even when present (read on demand).
	if strings.Contains(sp.sessionStart(), "memory/okr.md") {
		t.Fatalf("sessionStart must not include memory/okr.md (on-demand only): %s", sp.sessionStart())
	}
	// upFrontSize excludes okr.md (only instructions.md, notes/index.md, and tasks/*.md count).
	if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("# Rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := sp.upFrontSize(), int64(len("# Rules\n")); got != want {
		t.Fatalf("upFrontSize() = %d, want %d (must exclude okr.md)", got, want)
	}

	// GET /api/super/notebook returns structured objectives, counts, plans, and archive paths.
	rec2 := call("GET", "/api/super/notebook", nil)
	if rec2.Code != 200 {
		t.Fatalf("GET /api/super/notebook = %d: %s", rec2.Code, rec2.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(rec2.Body.Bytes(), &nb); err != nil {
		t.Fatal(err)
	}
	if nb.OKR == nil || !nb.OKR.Exists || !nb.OKR.DoneExists {
		t.Fatalf("expected okr.exists=true & done_exists=true, got %+v", nb.OKR)
	}
	if !strings.HasSuffix(nb.OKR.FilePath, "/okr.md") || !strings.HasSuffix(nb.OKR.DoneFilePath, "/okr-done.md") {
		t.Fatalf("unexpected file paths: %+v", nb.OKR)
	}
	if len(nb.OKR.Objectives) != 1 || len(nb.OKR.Objectives[0].Items) != 3 || nb.OKR.Counts.Ready != 1 {
		t.Fatalf("unexpected okr structure: %+v", nb.OKR)
	}
	if len(nb.Plans) != 3 || nb.Plans[0].Title != "Cut release" || nb.Plans[0].Status != "doing" || nb.Plans[1].Title != "Publish docs" || nb.Plans[1].State != "ready" {
		t.Fatalf("unexpected plans list: %+v", nb.Plans)
	}

	// GET /api/super/memory?summary=1 serves okr.md and okr-done.md as summary_only (on-demand)
	// without redundantly recomputing the notebook's structured okr summary.
	memRec := call("GET", "/api/super/memory?summary=1", nil)
	if memRec.Code != 200 {
		t.Fatalf("GET /api/super/memory?summary=1 = %d", memRec.Code)
	}
	var memOut struct {
		Files   []*memFile `json:"files"`
		UpFront int64      `json:"up_front"`
	}
	if err := json.Unmarshal(memRec.Body.Bytes(), &memOut); err != nil {
		t.Fatal(err)
	}
	if memOut.UpFront != int64(len("# Rules\n")) {
		t.Fatalf("memory API up_front = %d, want %d (excluding okr.md)", memOut.UpFront, len("# Rules\n"))
	}
	var foundOKR, foundDone *memFile
	for _, f := range memOut.Files {
		if f.Name == "okr.md" {
			foundOKR = f
		} else if f.Name == "okr-done.md" {
			foundDone = f
		}
	}
	if foundOKR == nil || !foundOKR.SummaryOnly || foundOKR.Size != int64(len(okrBody)) {
		t.Fatalf("okr.md should be summary_only (on-demand) in memory summary mode: %+v", foundOKR)
	}
	if foundDone == nil || !foundDone.SummaryOnly {
		t.Fatalf("okr-done.md should be summary_only in memory summary mode: %+v", foundDone)
	}

	// GET /api/super/memory/file reads both okr.md and okr-done.md cleanly.
	for _, p := range []string{"okr.md", "okr-done.md"} {
		fr := call("GET", "/api/super/memory/file?path="+p, nil)
		if fr.Code != 200 {
			t.Fatalf("GET /api/super/memory/file?path=%s = %d: %s", p, fr.Code, fr.Body.String())
		}
	}

	// ROUTER.md & dreamPrompt include open-source generic OKR guidance.
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatal(err)
	}
	rBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	rDoc := string(rBytes)
	for _, want := range []string{
		"okr.md",
		"okr-done.md",
		"[x]`/`[~]`/`[ ]",
		"on demand",
		"Up-front (`instructions.md`, `notes/index.md`, `tasks/index.md`)",
	} {
		if !strings.Contains(rDoc, want) {
			t.Fatalf("ROUTER.md missing %q", want)
		}
	}
	if strings.Contains(rDoc, "Up-front (`instructions.md`, `notes/index.md`, `okr.md`") {
		t.Fatalf("ROUTER.md must not include okr.md in up-front budget list")
	}
	dPrompt := renderDreamPrompt("2026-12-03-0400", "calico", 10, "", false)
	for _, want := range []string{"okr.md", "okr-done.md", "Preserve unconfirmed objectives as written"} {
		if !strings.Contains(dPrompt, want) {
			t.Fatalf("dreamPrompt missing %q", want)
		}
	}
	_ = httptest.NewRecorder()
}

func TestWebNotesSchemeAOKRContracts(t *testing.T) {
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

const rootDir = process.argv[1];
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// 1) Standalone Goals section inside lower reference zone (#np-ref); upper tabs are 话题 / 进行中 / 钉住 (default 话题);
//    #np-sec-plans is an independent collapsible <section class="np-sec np-ref-sec"> inside #np-ref (NOT nested inside #np-panel-tasks)
{
  const label = "web/index.html", src = htmlSrc;
  const tabsBlock = src.match(/<div class="np-slash-tabs" id="np-tabs"[\s\S]*?<\/div>/);
  assert.ok(tabsBlock, label + ": #np-tabs exists");
  const tabMatches = tabsBlock[0].match(/role="tab"/g) || [];
  assert.equal(tabMatches.length, 2, label + ": #np-tabs has 2 upper tabs (话题 / 书签)");
  assert.ok(!tabsBlock[0].includes("np-tab-plans"), label + ": rejected Scheme B plans tab must not exist");
  assert.ok(src.includes('id="np-tab-threads" role="tab" aria-selected="true"'), label + ": 话题 remains default selected tab");

  const tasksSection = src.match(/<section class="np-sec np-sec-primary" id="np-sec-tasks"[\s\S]*?<\/section>/);
  assert.ok(tasksSection, label + ": #np-sec-tasks exists");
  assert.ok(!tasksSection[0].includes('id="np-sec-plans"'), label + ": #np-sec-plans MUST NOT be nested inside #np-sec-tasks / #np-panel-tasks");

  const bodyBlock = src.match(/<div class="np-body" id="np-body">[\s\S]*?<\/aside>/);
  assert.ok(bodyBlock, label + ": #np-body exists");
  assert.ok(
    bodyBlock[0].indexOf('id="np-sec-tasks"') < bodyBlock[0].indexOf('id="np-sec-plans"') &&
    bodyBlock[0].indexOf('id="np-sec-plans"') < bodyBlock[0].indexOf('id="np-sec-files"'),
    label + ": standalone #np-sec-plans sits between #np-sec-tasks and #np-sec-files"
  );
  assert.ok(bodyBlock[0].includes('<span data-i18n="notes.plans">目标</span>'), label + ": Goals heading copy is 目标");
  assert.ok(bodyBlock[0].includes('id="np-plans-list"') && bodyBlock[0].includes('id="np-plans-tree"') && bodyBlock[0].includes('id="np-plans-groups"'), label + ": compact list & grouped tree exist");
  assert.ok(bodyBlock[0].includes('data-np-fold="plans"') && bodyBlock[0].includes('id="np-plans-more" data-np-ref-more="plans"'), label + ": #np-sec-plans has independent fold toggle & in-place +N button");
  assert.ok(bodyBlock[0].includes('id="np-ref"') && !bodyBlock[0].includes('id="np-summary-strip"'), label + ": lower reference zone stays intact without bottom summary strip");
}

// 2) CSS contract: standalone .np-sec[hidden] hiding, 12px SVG rings, frameless OKR headings, anchor pulse, zero max-height reflow transition
assert.ok(cssSrc.includes(".np-sec[hidden], .np-ref[hidden] { display: none !important; }"), "standalone hidden section must collapse cleanly");
assert.ok(cssSrc.includes(".np-okr-obj") && cssSrc.includes(".np-okr-obj-btn") && cssSrc.includes(".np-okr-group + .np-okr-group"), "frameless clickable OKR group subheadings defined");
assert.ok(cssSrc.includes(".np-ring { width: 12px; height: 12px;") && cssSrc.includes(".np-plan-row.is-ready .np-ring .np-ring-fl"), "12px SVG progress ring styles defined");
assert.ok(cssSrc.includes("max-height: min(calc(100% - var(--calico-top-h, var(--head-h, 60px)) - 16px), 560px)") && cssSrc.includes("max-height: min(calc(100% - var(--calico-top-h, var(--head-h, 60px)) - 16px), 760px)"), "compact keeps 560px cap while expanded relaxes max-height to 760px");
const expNotepaneRule = (cssSrc.match(/\.notepane\.is-expanded\s*\{[^}]*\}/) || [""])[0];
assert.ok(expNotepaneRule.includes("width: var(--notes-w);") && expNotepaneRule.includes("max-height: min(calc(100% - var(--calico-top-h, var(--head-h, 60px)) - 16px), 760px);"), ".notepane.is-expanded keeps fixed 256px width and relaxes max-height");
assert.ok(
  cssSrc.includes(".fv-md .is-anchor-pulse")
    && cssSrc.includes("isolation: isolate;")
    && cssSrc.includes(".fv-md .is-anchor-pulse::after")
    && cssSrc.includes("@keyframes fv-anchor-pulse")
    && cssSrc.includes("2200ms cubic-bezier(.22, 1, .36, 1) 180ms both"),
  "file preview defines unmistakable delayed light/dark adaptive anchor pulse on ::after (collision-free with li::before)"
);
const nbCssSlice = fs.readFileSync(path.join(rootDir, "web", "css", "05-notebook-sidecard.css"), "utf8");
assert.ok(
  !/transition:[^;]*max-height/.test(nbCssSlice) && !/transition:[^;]*grid-template-rows/.test(nbCssSlice),
  "floating notebook card uses pure GPU transform/opacity without max-height or grid-template-rows layout reflow transitions"
);

async function runSuite(label, appSrc) {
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
    const listeners = new Map(), attrs = new Map();
    const el = {
      id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, offsetWidth: 248, offsetHeight: 98, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {},
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      dispatch(type, ev = {}) {
        const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains() { return false; },
      append() {}, remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 248, width: 248, height: 40 }; },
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
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#np-plans-tree").hidden = true;

  const storage = new Map();
  let openedFile = null;
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "okr-test-uuid" },
    performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  const __origOpenFile = openFile;",
    "  openFile = (p, o) => { globalThis.__openedFile = { path: p, opts: o }; };",
    "  globalThis.__test = {",
    "    setView: (v) => { view = v; },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    renderNotebook, syncNotebookVisibility, setNotesExpanded,",
    "    getMode: () => sidePaneActiveMode,",
    "    getNotesExpanded: () => notesExpanded,",
    "    origOpenFile: __origOpenFile,",
    "    findMarkdownAnchorTarget, applyFileAnchor, pulseMarkdownAnchor, md,",
    "    setFvCur: (c) => { fvCur = c; },",
    "    getFvCur: () => fvCur,",
    "    getFileSeq: () => fileSeq,",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), label + ": expected boot marker");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: label });
  const T = ctx.__test;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  // Default tab MUST be threads (话题), and empty Goals section MUST stay hidden
  T.setNotebookData({ date: "2026-12-03", tasks: [], plans: [], okr: { exists: false }, artifacts: [], timers: [] });
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.getMode(), "threads", label + ": default tab must remain threads (话题)");
  assert.equal(getEl("#np-panel-threads").hidden, false, label + ": threads panel visible by default");
  assert.equal(getEl("#np-panel-pins").hidden, true, label + ": bookmarks panel hidden by default");
  assert.equal(getEl("#np-sec-plans").hidden, true, label + ": empty Goals section MUST be hidden");
  assert.equal(getEl("#np-plans-more").hidden, true, label + ": +N pill hidden when empty");

  // Populate structured OKR data (4 todo + 1 doing + 1 done across O1 & O2) WHILE staying on default 话题 tab
  const okrFile = "~/.calico/router/memory/okr.md";
  const okrDoneFile = "~/.calico/router/memory/okr-done.md";
  const pReady = { id: "okr-1", objective: "O1 · 极简体验", title: "Safari 键盘回归", trigger: "条件已就绪", trigger_detail: "视口补丁已合并", status: "todo", state: "ready", line: 7, file_path: okrFile };
  const pWait1 = { id: "okr-2", objective: "O1 · 极简体验", title: "前端模块拆分", trigger: "发版稳定 24h 后", status: "todo", state: "waiting", line: 8, file_path: okrFile };
  const pConf = { id: "okr-3", objective: "O2 · 运维自动化", title: "孤立进程巡检", trigger: "待确认", status: "todo", state: "confirm", line: 12, file_path: okrFile };
  const pWait2 = { id: "okr-4", objective: "O2 · 运维自动化", title: "离线缓存基准", trigger: "存储重构后", status: "todo", state: "waiting", line: 13, file_path: okrFile };
  const pDoing = { id: "okr-5", objective: "O1 · 极简体验", title: "重连退避 PR", detail: "压测中", status: "doing", state: "doing", line: 6, file_path: okrFile };
  const pDone = { id: "okr-6", objective: "O1 · 极简体验", title: "v1.2 发布", detail: "全绿", status: "done", state: "done", line: 9, file_path: okrFile };

  T.setNotebookData({
    date: "2026-12-03",
    tasks: [{ id: "t1", title: "合并 PR", tone: "active" }],
    // Intentionally pass out-of-order array to verify frontend pickCompactGoals prioritizes [~] doing first
    plans: [pReady, pWait1, pConf, pWait2, pDoing, pDone],
    okr: {
      exists: true, path: "okr.md", file_path: okrFile,
      done_exists: true, done_path: "okr-done.md", done_file_path: okrDoneFile,
      objectives: [
        { id: "obj-1", title: "O1 · 极简体验", line: 5, items: [pDoing, pReady, pWait1, pDone] },
        { id: "obj-2", title: "O2 · 运维自动化", line: 11, items: [pConf, pWait2] },
      ],
      counts: { todo: 4, doing: 1, done: 1, ready: 1, total: 6 },
    },
    artifacts: [], timers: [],
  });
  T.renderNotebook();

  // Standalone visibility on default 话题 tab + collapsed state: strictly top 2 core items ([~] doing -> [ ] ready) + aligned +3 pill (2 visible + 3 = 5 active)
  assert.equal(T.getMode(), "threads", label + ": stays on default 话题 tab");
  assert.equal(getEl("#np-sec-plans").hidden, false, label + ": Goals section visible permanently even on 话题 tab");
  assert.equal(getEl("#np-plans-count").textContent, "5", label + ": header count shows active unfinished count (doing + todo)");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": +N pill visible when compact hides overflow goals");
  assert.equal(getEl("#np-plans-more").textContent, "+3", label + ": +N pill aligns strictly with active count (2 visible + 3 = 5)");
  assert.equal(getEl("#np-plans-list").hidden, false);
  assert.equal(getEl("#np-plans-tree").hidden, true);
  const compactHtml = getEl("#np-plans-list").innerHTML;
  const compactRows = compactHtml.match(/class="np-plan-row/g) || [];
  assert.equal(compactRows.length, 2, label + ": collapsed view on 248px card must render strictly top 2 core rows");
  assert.ok(
    compactHtml.indexOf("重连退避 PR") >= 0 &&
    compactHtml.indexOf("Safari 键盘回归") > compactHtml.indexOf("重连退避 PR") &&
    !compactHtml.includes("前端模块拆分") &&
    !compactHtml.includes("离线缓存基准"),
    label + ": collapsed view prioritizes [~] doing first, then [ ] ready unfinished item"
  );
  assert.ok(compactHtml.includes('data-np-anchor-title="重连退避 PR"') && compactHtml.includes('data-np-anchor-line="6"'), label + ": compact rows carry anchor title & line metadata");

  // Click Goals +4 pill (data-np-ref-more="plans") -> expands Goals in-place without rebuilding DOM
  const groupsHtmlBefore = getEl("#np-plans-groups").innerHTML;
  const refMoreTarget = makeEl("ref-more");
  refMoreTarget.dataset.npRefMore = "plans";
  refMoreTarget.closest = (sel) => (sel === "[data-np-ref-more]" ? refMoreTarget : null);
  getEl("#notes-pane").dispatch("click", { target: refMoreTarget });
  assert.equal(T.getNotesExpanded(), false, label + ": clicking Goals +N expands Goals in-place while keeping compact shell");
  assert.equal(getEl("#np-plans-list").hidden, true, label + ": compact list hidden when Goals expanded in-place");
  assert.equal(getEl("#np-plans-tree").hidden, false, label + ": grouped OKR tree visible when Goals expanded in-place");
  assert.equal(getEl("#np-plans-more").textContent, "收起", label + ": in-place Goals toggle switches to 收起");
  assert.equal(getEl("#np-plans-groups").innerHTML, groupsHtmlBefore, label + ": toggling Goals expand must not rebuild DOM");
  assert.ok(
    groupsHtmlBefore.includes('data-np-okr-obj="obj-1"') &&
    groupsHtmlBefore.includes('data-np-anchor-title="O1 · 极简体验"') &&
    groupsHtmlBefore.includes('data-np-anchor-line="5"') &&
    groupsHtmlBefore.includes('data-np-okr-obj="obj-2"') &&
    groupsHtmlBefore.includes('data-np-anchor-line="11"') &&
    groupsHtmlBefore.includes("is-doing") &&
    groupsHtmlBefore.includes("is-ready") &&
    groupsHtmlBefore.includes("is-done") &&
    groupsHtmlBefore.includes('class="np-ring" viewBox="0 0 12 12"'),
    label + ": expanded tree renders clickable frameless O1/O2 headings with line/title anchors and 12px progress rings"
  );
  assert.ok(getEl("#np-plans-foot").innerHTML.includes("okr.md") && getEl("#np-plans-foot").innerHTML.includes("okr-done.md"), label + ": expanded footer exposes okr.md and okr-done.md");

  // Click a goal KR row while on 话题 tab -> opens memory/okr.md in file preview with returnTo + precise anchor metadata
  const rowTarget = makeEl("plan-row");
  rowTarget.dataset.npFilePath = okrFile;
  rowTarget.dataset.npAnchorKind = "item";
  rowTarget.dataset.npAnchorTitle = "重连退避 PR";
  rowTarget.dataset.npAnchorObj = "O1 · 极简体验";
  rowTarget.dataset.npAnchorLine = "6";
  rowTarget.closest = (sel) => (sel.includes("[data-np-plan]") ? rowTarget : null);
  getEl("#notes-pane").dispatch("click", { target: rowTarget });
  assert.equal(ctx.__openedFile?.path, okrFile, label + ": clicking KR opens memory/okr.md preview");
  assert.equal(ctx.__openedFile?.opts?.returnTo?.tab, "threads", label + ": return stack preserves active threads tab");
  assert.deepEqual({ ...(ctx.__openedFile?.opts?.anchor || {}) }, { kind: "item", title: "重连退避 PR", objective: "O1 · 极简体验", line: 6 }, label + ": clicking KR passes item anchor metadata");

  // Click an Objective heading button -> opens memory/okr.md with heading anchor metadata
  const objTarget = makeEl("okr-obj");
  objTarget.dataset.npFilePath = okrFile;
  objTarget.dataset.npAnchorKind = "heading";
  objTarget.dataset.npAnchorTitle = "O2 · 运维自动化";
  objTarget.dataset.npAnchorLine = "11";
  objTarget.closest = (sel) => (sel.includes("[data-np-okr-obj]") ? objTarget : null);
  getEl("#notes-pane").dispatch("click", { target: objTarget });
  assert.equal(ctx.__openedFile?.path, okrFile, label + ": clicking Objective opens memory/okr.md preview");
  assert.deepEqual({ ...(ctx.__openedFile?.opts?.anchor || {}) }, { kind: "heading", title: "O2 · 运维自动化", objective: "", line: 11 }, label + ": clicking Objective passes heading anchor metadata");

  // Switching to 书签 tab keeps Goals in-place expanded tree intact; collapsing Goals returns cleanly to 2-row compact + +4 pill
  getEl("#np-tab-pins").dispatch("click");
  assert.equal(T.getMode(), "pins", label + ": switched to 书签 tab");
  assert.equal(getEl("#np-sec-plans").hidden, false, label + ": Goals remains visible on 书签 tab");
  assert.equal(getEl("#np-plans-tree").hidden, false, label + ": Goals tree stays expanded on 书签 tab");

  getEl("#notes-pane").dispatch("click", { target: refMoreTarget });
  assert.equal(getEl("#np-plans-list").hidden, false);
  assert.equal(getEl("#np-plans-tree").hidden, true);
  assert.equal(getEl("#np-plans-more").textContent, "+3");
  assert.equal(getEl("#np-plans-more").getAttribute("aria-hidden"), "false");

  // Global expand opens lower reference sections in one shot (full OKR tree, hides +N) and collapsing restores compact list + +3 pill
  T.setNotesExpanded(true);
  assert.equal(getEl("#np-ref").hidden, false, label + ": global expand MUST keep lower reference zone visible");
  assert.equal(getEl("#np-sec-plans").hidden, false, label + ": Goals section remains visible when expanded");
  assert.equal(getEl("#np-sec-plans").classList.contains("is-ref-open"), true, label + ": global expand opens Goals section automatically");
  assert.equal(getEl("#np-plans-list").hidden, true, label + ": global expand hides compact 2-row Goals list");
  assert.equal(getEl("#np-plans-tree").hidden, false, label + ": global expand shows full OKR Goals tree");
  assert.equal(getEl("#np-plans-more").hidden, true, label + ": global expand hides Goals +N pill");
  T.setNotesExpanded(false);
  assert.equal(getEl("#np-ref").hidden, false);
  assert.equal(getEl("#np-plans-list").hidden, false, label + ": collapsing restores compact 2-row Goals list");
  assert.equal(getEl("#np-plans-tree").hidden, true, label + ": collapsing hides OKR Goals tree");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": collapsing restores Goals +3 pill");

  // 1 active + 1 done case: compact view shows strictly 1 active row (does not pad with [x] done), with explicit +1 已完成 pill
  T.setNotebookData({
    date: "2026-12-03",
    tasks: [],
    plans: [pDoing, pDone],
    okr: {
      exists: true, path: "okr.md", file_path: okrFile,
      objectives: [{ id: "obj-1", title: "O1 · 极简体验", line: 5, items: [pDoing, pDone] }],
      counts: { todo: 0, doing: 1, done: 1, ready: 0, total: 2 },
    },
    artifacts: [], timers: [],
  });
  T.renderNotebook();
  const oneActiveRows = getEl("#np-plans-list").innerHTML.match(/class="np-plan-row/g) || [];
  assert.equal(oneActiveRows.length, 1, label + ": 1 active + 1 done renders strictly 1 compact row without done padding");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": +1 done pill shown for remaining completed goal");
  assert.equal(getEl("#np-plans-more").textContent, "+1 已完成", label + ": pill labels completed overflow distinctly");

  // Bilingual i18n check (zh 目标 / en Goals)
  assert.equal(ctx.window.CalicoI18n.t("notes.plans"), "目标", label + ": zh Goals label");
  ctx.window.CalicoI18n.setLang("en");
  T.renderNotebook();
  assert.equal(ctx.window.CalicoI18n.t("notes.plans"), "Goals", label + ": en Goals label");
  assert.equal(getEl("#np-plans-more").title, "Show all 2 goals", label + ": English +N pill title");
  assert.ok(getEl("#np-plans-groups").innerHTML.includes("In progress"), label + ": English In progress cue");

  // 3) OKR file preview anchor matching, smooth scroll, repeat-click same-file re-scroll & 1.4s pulse highlight
  const sampleOKR = [
    "# OKR — Active Goals",
    "",
    "> Rolling maintenance",
    "",
    "## O1 · 极简体验",
    "- \x60[~]\x60 **重连退避 PR**：压测中。",
    "- \x60[ ]\x60 **补单测**：触发＝条件已就绪。",
    "- \x60[x]\x60 **v1.2 发布**：全绿。",
    "",
    "## O2 · 运维自动化",
    "- [ ] **补单测**：覆盖孤立进程回收。",
    "- [ ] **离线缓存基准**：存储重构后。",
  ].join("\n");
  const renderedHtml = T.md(sampleOKR, { basePath: okrFile });
  assert.ok(renderedHtml.includes("O1 · 极简体验") && renderedHtml.includes("O2 · 运维自动化"), label + ": md() renders OKR headings");

  // Build lightweight DOM tree from rendered headings & list items to exercise findMarkdownAnchorTarget + applyFileAnchor + same-file openFile
  const makeNode = (tag, text) => {
    const n = makeEl(tag + ":" + text);
    n.tagName = tag.toUpperCase();
    n.textContent = text;
    n.scrolledOpts = [];
    n.scrollIntoView = (opts) => { n.scrolledOpts.push(opts); return Promise.resolve(); };
    return n;
  };
  const hTitle = makeNode("H2", "OKR — Active Goals");
  const hO1 = makeNode("H3", "O1 · 极简体验");
  const liDoing = makeNode("LI", "[~] 重连退避 PR：压测中。");
  const liDup1 = makeNode("LI", "[ ] 补单测：触发＝条件已就绪。");
  const liDone = makeNode("LI", "[x] v1.2 发布：全绿。");
  const hO2 = makeNode("H3", "O2 · 运维自动化");
  const liDup2 = makeNode("LI", "补单测：覆盖孤立进程回收。");
  const liCache = makeNode("LI", "离线缓存基准：存储重构后。");
  const allNodes = [hTitle, hO1, liDoing, liDup1, liDone, hO2, liDup2, liCache];
  const fvSrc = makeEl("#fv-code-src");
  fvSrc.querySelectorAll = (sel) => {
    if (sel === ".is-anchor-pulse") return allNodes.filter((n) => n.classList.contains("is-anchor-pulse"));
    if (sel.includes("li") && sel.includes("h1")) return allNodes;
    if (sel === "li") return allNodes.filter((n) => n.tagName === "LI");
    return allNodes.filter((n) => /^H[1-6]$/.test(n.tagName));
  };
  const fvBody = getEl("#fv-body");
  fvBody._qs["#fv-code-src"] = fvSrc;

  // Exact match by line + disambiguation between two identically-titled KRs ("补单测") under O1 vs O2
  assert.equal(T.findMarkdownAnchorTarget(fvSrc, sampleOKR, { kind: "item", title: "补单测", objective: "O1 · 极简体验", line: 7 }), liDup1, label + ": matches O1 补单测");
  assert.equal(T.findMarkdownAnchorTarget(fvSrc, sampleOKR, { kind: "item", title: "补单测", objective: "O2 · 运维自动化", line: 11 }), liDup2, label + ": matches O2 补单测");
  // Fallback when line drifted after file edit -> still disambiguates via objective heading
  assert.equal(T.findMarkdownAnchorTarget(fvSrc, sampleOKR, { kind: "item", title: "补单测", objective: "O2 · 运维自动化", line: 99 }), liDup2, label + ": falls back to title+objective match when line drifts");
  // Objective heading match
  assert.equal(T.findMarkdownAnchorTarget(fvSrc, sampleOKR, { kind: "heading", title: "O2 · 运维自动化", line: 10 }), hO2, label + ": matches Objective heading");

  // Same-file cached openFile fast path: re-clicking another goal while okr.md is already open re-scrolls & pulses without flashing 读取中
  let fileFetchCalls = 0;
  ctx.fetch = async (u) => { if (String(u || "").includes("/api/file")) fileFetchCalls++; return { ok: true, status: 200, json: async () => ({ ok: true }) }; };
  getEl("#file-view").hidden = false;
  T.setFvCur({ reqPath: okrFile, path: okrFile, machine: "", kind: "text", size: sampleOKR.length, rawText: sampleOKR, truncated: false });
  await T.origOpenFile(okrFile, { anchor: { kind: "item", title: "重连退避 PR", objective: "O1 · 极简体验", line: 6 } });
  await Promise.resolve();
  assert.equal(fileFetchCalls, 0, label + ": same-file cached jump must NOT re-fetch or flash loading");
  assert.equal(liDoing.scrolledOpts.length, 1, label + ": first goal click smooth-scrolls target into view");
  assert.equal(liDoing.scrolledOpts[0]?.behavior, "smooth", label + ": uses smooth scroll behavior");
  assert.equal(liDoing.scrolledOpts[0]?.block, "center", label + ": centers target comfortably in viewport");
  assert.equal(liDoing.classList.contains("is-anchor-pulse"), true, label + ": first target receives anchor pulse");

  // Second click on O2 heading while same file stays open -> clears previous pulse, scrolls & pulses new heading
  await T.origOpenFile(okrFile, { anchor: { kind: "heading", title: "O2 · 运维自动化", line: 10 } });
  await Promise.resolve();
  assert.equal(fileFetchCalls, 0, label + ": repeated goal click reuses mounted preview without re-fetch");
  assert.equal(hO2.scrolledOpts.length, 1, label + ": second click scrolls to O2 heading");
  assert.equal(liDoing.classList.contains("is-anchor-pulse"), false, label + ": prior pulse cleared before new pulse");
  assert.equal(hO2.classList.contains("is-anchor-pulse"), true, label + ": new Objective heading receives anchor pulse");
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAsset(tgt.file));
  }
  console.log("OK_NOTES_OKR_SCHEME_A");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, script, rootDir)
	if err != nil {
		t.Fatalf("notes OKR Scheme A contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTES_OKR_SCHEME_A") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
