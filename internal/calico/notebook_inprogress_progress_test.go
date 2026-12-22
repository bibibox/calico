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

func TestParseTaskMarkdownProgressAndStages(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		stem       string
		raw        string
		wantTitle  string
		wantNote   string
		wantDone   int
		wantDoing  int
		wantTotal  int
		wantPhases []notebookTaskPhase
	}{
		{
			name: "parses okr-style checkboxes including backticks and ignores fenced code",
			stem: "orders-rollout",
			raw: "# 订单分页灰度上线\n" +
				"- **Thread**: chat:main (#t101) · **Workers**: wk-a, wk-b\n" +
				"- **阶段**：正在跑 200 轮并发压测并比对 P99\n" +
				"- [x] 定位复合游标排序抖动\n" +
				"- `[X]` 修复 SQL 排序键\n" +
				"- `[~]` 执行 200 轮压测回归\n" +
				"- [/] 核对监控指标\n" +
				"- [ ] 切换 100% 流量\n" +
				"```markdown\n" +
				"- [x] code-block checkbox should be ignored\n" +
				"- [ ] also ignored\n" +
				"```\n",
			wantTitle: "订单分页灰度上线",
			wantNote:  "正在跑 200 轮并发压测并比对 P99",
			wantDone:  2,
			wantDoing: 2,
			wantTotal: 5,
			wantPhases: []notebookTaskPhase{
				{Text: "定位复合游标排序抖动", Status: "done"},
				{Text: "修复 SQL 排序键", Status: "done"},
				{Text: "执行 200 轮压测回归", Status: "doing"},
				{Text: "核对监控指标", Status: "doing"},
			},
		},
		{
			name: "supports current and section-heading stage extraction",
			stem: "index-upgrade",
			raw: "# 检索索引升级\n\n" +
				"## 当前\n" +
				"全量切片已导入完成，正在做抽样对账。\n\n" +
				"## 下一步\n" +
				"切换只读流量验证延迟。\n",
			wantTitle: "检索索引升级",
			wantNote:  "全量切片已导入完成，正在做抽样对账。",
			wantDone:  0,
			wantDoing: 0,
			wantTotal: 0,
		},
		{
			name: "falls back to in-progress checklist item when no explicit stage exists",
			stem: "cache-warmup",
			raw: "# 缓存预热改造\n" +
				"- [x] 整理热点键分布\n" +
				"- [~] 实现启动异步预热队列\n" +
				"- [ ] 补充冷启动回归单测\n",
			wantTitle: "缓存预热改造",
			wantNote:  "实现启动异步预热队列",
			wantDone:  1,
			wantDoing: 1,
			wantTotal: 3,
			wantPhases: []notebookTaskPhase{
				{Text: "整理热点键分布", Status: "done"},
				{Text: "实现启动异步预热队列", Status: "doing"},
				{Text: "补充冷启动回归单测", Status: "todo"},
			},
		},
		{
			name: "falls back to next unchecked item when only done and todo items exist",
			stem: "docs-sync",
			raw: "# 文档同步流水线\n" +
				"- [x] 校验构建脚本\n" +
				"- [ ] 核对中英文示例链接\n",
			wantTitle: "文档同步流水线",
			wantNote:  "核对中英文示例链接",
			wantDone:  1,
			wantDoing: 0,
			wantTotal: 2,
			wantPhases: []notebookTaskPhase{
				{Text: "校验构建脚本", Status: "done"},
				{Text: "核对中英文示例链接", Status: "todo"},
			},
		},
		{
			name: "supports English stage and goal fields cleanly",
			stem: "sdk-v2",
			raw: "# SDK v2 Migration\n" +
				"- **Goal**: Replace legacy HTTP retries\n" +
				"- **Stage**: Running integration tests on macOS\n" +
				"- [x] Implement backoff\n" +
				"- [ ] Tag release\n",
			wantTitle: "SDK v2 Migration",
			wantNote:  "Running integration tests on macOS",
			wantDone:  1,
			wantDoing: 0,
			wantTotal: 2,
			wantPhases: []notebookTaskPhase{
				{Text: "Implement backoff", Status: "done"},
				{Text: "Tag release", Status: "todo"},
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parseTaskMarkdownDetail(tc.stem, tc.raw)
			if got.Title != tc.wantTitle {
				t.Fatalf("title = %q, want %q", got.Title, tc.wantTitle)
			}
			if got.Note != tc.wantNote {
				t.Fatalf("note = %q, want %q", got.Note, tc.wantNote)
			}
			if got.ProgressDone != tc.wantDone || got.ProgressInProgress != tc.wantDoing || got.ProgressTotal != tc.wantTotal {
				t.Fatalf("progress = (%d done, %d in_progress, %d total), want (%d, %d, %d)",
					got.ProgressDone, got.ProgressInProgress, got.ProgressTotal,
					tc.wantDone, tc.wantDoing, tc.wantTotal)
			}
			if len(got.Phases) != len(tc.wantPhases) {
				t.Fatalf("phases len = %d (%+v), want %d (%+v)", len(got.Phases), got.Phases, len(tc.wantPhases), tc.wantPhases)
			}
			for i := range tc.wantPhases {
				if got.Phases[i] != tc.wantPhases[i] {
					t.Fatalf("phases[%d] = %+v, want %+v", i, got.Phases[i], tc.wantPhases[i])
				}
			}
			// Legacy 2-return wrapper remains 100% compatible.
			t2, n2 := parseTaskMarkdown(tc.stem, tc.raw)
			if t2 != got.Title || n2 != got.Note {
				t.Fatalf("parseTaskMarkdown wrapper mismatch: (%q, %q) vs (%q, %q)", t2, n2, got.Title, got.Note)
			}
		})
	}
}

func TestSuperNotebookProgressAllWorkersAndAdHocLayering(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")

	mainWithChecklist := "# 联调发布主线\n" +
		"- **Workers**: wk-api, wk-ui, wk-verify\n" +
		"- **当前**：三路并行推进，等待验收排查权限\n" +
		"- [x] 完成接口字段改造\n" +
		"- [x] 补齐前端样式\n" +
		"- [~] 跑通集成验证\n"
	mainNoChecklist := "# 索引巡检主线\n" +
		"- **Workers**: wk-scan\n" +
		"- **下一步**：核对异常分片报告\n"
	if err := os.WriteFile(filepath.Join(tasksDir, "release-main.md"), []byte(mainWithChecklist), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "index-audit.md"), []byte(mainNoChecklist), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	sp.mu.Lock()
	sp.st.Workers["wk-api"] = &Worker{
		Name: "wk-api", Label: "后端接口", Status: "working", Thread: mainThread, CreatedAt: now.Add(-15 * time.Minute),
	}
	sp.st.Workers["wk-ui"] = &Worker{
		Name: "wk-ui", Label: "前端交互", Status: "idle", Thread: mainThread, CreatedAt: now.Add(-12 * time.Minute),
	}
	sp.st.Workers["wk-verify"] = &Worker{
		Name: "wk-verify", Label: "集成验收", Status: "blocked", Thread: mainThread, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-scan"] = &Worker{
		Name: "wk-scan", Label: "索引扫描", Status: "working", Thread: mainThread, CreatedAt: now.Add(-8 * time.Minute),
	}
	sp.st.Workers["wk-adhoc-1"] = &Worker{
		Name: "wk-adhoc-1", Label: "查构建日志", Status: "working", Thread: mainThread, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-adhoc-2"] = &Worker{
		Name: "wk-adhoc-2", Label: "修 lint 告警", Status: "error", Thread: mainThread, CreatedAt: now.Add(-3 * time.Minute),
	}
	sp.st.Workers["wk-done-ignored"] = &Worker{
		Name: "wk-done-ignored", Label: "已完成", Status: "done", Ended: true, Thread: mainThread, CreatedAt: now.Add(-2 * time.Minute),
	}
	sp.mu.Unlock()

	rec := call(http.MethodGet, "/api/super/notebook", nil)
	if rec.Code != 200 {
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

	// 1) Main task preserves ALL active workers sorted blocked > working > idle, plus progress & legacy Worker field.
	rel, ok := byID["release-main"]
	if !ok {
		t.Fatalf("release-main missing: %+v", nb.Tasks)
	}
	if rel.Kind != "task" || rel.AdHoc {
		t.Fatalf("release-main must be marked kind=task ad_hoc=false: %+v", rel)
	}
	if rel.ProgressDone != 2 || rel.ProgressInProgress != 1 || rel.ProgressTotal != 3 {
		t.Fatalf("release-main progress unexpected: %+v", rel)
	}
	if len(rel.Phases) != 3 || rel.Phases[0].Status != "done" || rel.Phases[1].Status != "done" || rel.Phases[2].Status != "doing" || rel.Phases[2].Text != "跑通集成验证" {
		t.Fatalf("release-main phases unexpected: %+v", rel.Phases)
	}
	if rel.Tone != "attn" || rel.Worker != "wk-verify" {
		t.Fatalf("release-main backward-compat worker/tone unexpected: %+v", rel)
	}
	if len(rel.Workers) != 3 {
		t.Fatalf("release-main workers len = %d, want 3: %+v", len(rel.Workers), rel.Workers)
	}
	if rel.Workers[0].Name != "wk-verify" || rel.Workers[0].Status != "blocked" || rel.Workers[0].Label != "集成验收" {
		t.Fatalf("release-main workers[0] should prioritize blocked worker: %+v", rel.Workers)
	}
	if rel.Workers[1].Name != "wk-api" || rel.Workers[1].Status != "working" || rel.Workers[2].Name != "wk-ui" || rel.Workers[2].Status != "idle" {
		t.Fatalf("release-main workers[1..2] unexpected order/fields: %+v", rel.Workers)
	}

	// 2) Main task without checkboxes omits progress fields (all 0) & phases and keeps its single worker in Workers[].
	aud, ok := byID["index-audit"]
	if !ok || aud.Kind != "task" || aud.AdHoc || aud.ProgressTotal != 0 || len(aud.Phases) != 0 || len(aud.Workers) != 1 || aud.Workers[0].Name != "wk-scan" {
		t.Fatalf("index-audit unexpected: ok=%v card=%+v", ok, aud)
	}

	// 3) Uncovered active workers are explicitly tagged kind=ad_hoc, ad_hoc=true with single-item Workers[].
	ad1, ok := byID["w:wk-adhoc-1"]
	if !ok || ad1.Kind != "ad_hoc" || !ad1.AdHoc || ad1.Tone != "active" || len(ad1.Workers) != 1 || ad1.Workers[0].Name != "wk-adhoc-1" {
		t.Fatalf("w:wk-adhoc-1 unexpected: ok=%v card=%+v", ok, ad1)
	}
	ad2, ok := byID["w:wk-adhoc-2"]
	if !ok || ad2.Kind != "ad_hoc" || !ad2.AdHoc || ad2.Tone != "attn" || len(ad2.Workers) != 1 || ad2.Workers[0].Status != "error" {
		t.Fatalf("w:wk-adhoc-2 unexpected: ok=%v card=%+v", ok, ad2)
	}
	if _, bad := byID["w:wk-done-ignored"]; bad {
		t.Fatalf("ended worker must not appear in notebook")
	}
}

func TestSuperSnapshotTasksDirSignatureChangesOnFileMutations(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	srv := sp.s
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")

	getSuperSig := func() string {
		t.Helper()
		rec := call(http.MethodGet, "/api/super", nil)
		if rec.Code != 200 {
			t.Fatalf("GET /api/super = %d: %s", rec.Code, rec.Body.String())
		}
		var sv superView
		if err := json.Unmarshal(rec.Body.Bytes(), &sv); err != nil {
			t.Fatalf("unmarshal /api/super: %v", err)
		}
		return sv.TasksSig
	}

	// 1) Empty directory (and index.md / hidden files only) yields empty signature.
	if err := os.WriteFile(filepath.Join(tasksDir, "index.md"), []byte("# index\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, ".draft.md"), []byte("# hidden\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sig0 := getSuperSig(); sig0 != "" {
		t.Fatalf("empty/index-only tasks dir sig = %q, want empty", sig0)
	}

	// 2) Creating first task card produces "1:<hash>" signature.
	p1 := filepath.Join(tasksDir, "alpha.md")
	if err := os.WriteFile(p1, []byte("# Alpha\n- [ ] Step 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sig1 := getSuperSig()
	if !strings.HasPrefix(sig1, "1:") || len(sig1) < 10 {
		t.Fatalf("1-task sig = %q, want prefix 1:<hash>", sig1)
	}

	// 3) Modifying file content / mtime updates signature immediately.
	if err := os.WriteFile(p1, []byte("# Alpha\n- [x] Step 1\n- [~] Step 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tNext := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(p1, tNext, tNext)
	sig2 := getSuperSig()
	if sig2 == sig1 || !strings.HasPrefix(sig2, "1:") {
		t.Fatalf("edited task sig = %q (prev %q), expected updated 1:<hash>", sig2, sig1)
	}

	// 4) Splitting/adding a second task file updates count prefix and hash.
	p2 := filepath.Join(tasksDir, "beta.md")
	if err := os.WriteFile(p2, []byte("# Beta\n- [~] Work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sig3 := getSuperSig()
	if sig3 == sig2 || !strings.HasPrefix(sig3, "2:") {
		t.Fatalf("2-task sig = %q (prev %q), expected prefix 2:<hash>", sig3, sig2)
	}

	// 5) Broadcaster detects background tasks/ write on tick and rebuilds super snapshot.
	bc := srv.broadcaster()
	bc.pollInterval = 20 * time.Millisecond
	ch, unsub := bc.subscribe(srv)
	defer unsub()
	// Ticks may publish intermediate states (e.g. "2:"/"1:" mid-deletion), so
	// wait for the state the step expects rather than the first change. A
	// non-empty prefix waits for that prefix; an empty one waits for "".
	waitSnapSig := func(prefix string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		last := ""
		for time.Now().Before(deadline) {
			var sv superView
			if snap := bc.snapshot(); snap.hasSuper && json.Unmarshal(snap.superJSON, &sv) == nil {
				last = sv.TasksSig
				if prefix == "" && last == "" || prefix != "" && strings.HasPrefix(last, prefix) {
					return
				}
			}
			select {
			case <-ch:
			case <-time.After(15 * time.Millisecond):
			}
		}
		t.Fatalf("broadcaster did not publish tasks_sig with prefix %q (last %q)", prefix, last)
	}
	waitSnapSig("2:")
	p3 := filepath.Join(tasksDir, "gamma.md")
	if err := os.WriteFile(p3, []byte("# Gamma\n- [ ] Check\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// sig3 starts with "2:", so a "3:" signature is necessarily a new one.
	waitSnapSig("3:")

	// 6) Removing all open task cards returns tasks_sig to empty.
	for _, p := range []string{p1, p2, p3} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	waitSnapSig("")
}

func TestRouterDocTaskChecklistConciseAndBudget(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	checkRouterDocBudget(t, b)
	for _, want := range []string{
		"`[x]/[~]/[ ]`",
		"tasks/<slug>.md",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md Tasks guidance missing %q:\n%s", want, doc)
		}
	}
	talkStart := strings.Index(doc, "## Turn & Reply\n")
	talkEnd := strings.Index(doc, "\n## Memory ")
	if talkStart < 0 || talkEnd <= talkStart {
		t.Fatalf("missing Turn & Reply section")
	}
}

func TestWebNotebookInProgressLightProgressAndLayeringContracts(t *testing.T) {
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
const webCss = bundle.readWebAppCSS(rootDir);
const nbCss = fs.readFileSync(path.join(rootDir, "web", "css", "05-notebook-sidecard.css"), "utf8");
const nbJs = fs.readFileSync(path.join(rootDir, "web", "js", "16-notebook.js"), "utf8");
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ── 1) Static CSS & guardrail contracts (dual-theme tokens, zero left vertical guide lines, pure opacity motion, ad-hoc ellipsis, zero archive buttons) ──
assert.equal(nbJs.includes("mem-task-state"), false, "16-notebook.js must never add archive buttons");
assert.equal(nbJs.includes("mem-task-act"), false, "16-notebook.js must never add archive button styles");
assert.equal(/transition:[^;]*max-height/.test(nbCss), false, "05-notebook-sidecard.css must not transition max-height");
assert.equal(/transition:[^;]*grid-template-rows/.test(nbCss), false, "05-notebook-sidecard.css must not transition grid-template-rows");

const ruleBody = (css, sel) => {
  const esc = sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = css.match(new RegExp("(?:^|\\n)" + esc + "\\s*\\{([^}]*)\\}"));
  return m ? m[1] : "";
};

{
  const label = "web/app.css", css = webCss;
  assert.equal(css.includes(".np-item .np-task-ring .np-ring-fl { stroke: var(--fg);"), true, label + ": task ring active stroke uses monochrome --fg");
  assert.equal(css.includes(".np-item.is-stuck .np-task-ring .np-ring-fl { stroke: var(--danger); }"), true, label + ": task ring stuck stroke uses --danger");
  assert.equal(css.includes(".np-item-stat {"), true, label + ": defines monospace .np-item-stat single-signal tail");
  const adHocLinksRule = ruleBody(css, ".np-adhoc-links");
  assert.equal(adHocLinksRule.length > 0 && !adHocLinksRule.includes("border-left"), true, label + ": .np-adhoc-links removes left vertical guide line");
  const adHocLinkRule = ruleBody(css, ".np-adhoc-link");
  assert.equal(
    adHocLinkRule.includes("overflow: hidden") && adHocLinkRule.includes("text-overflow: ellipsis") && adHocLinkRule.includes("white-space: nowrap"),
    true,
    label + ": .np-adhoc-link enforces single-line ellipsis truncation",
  );
  assert.equal(adHocLinkRule.includes("text-decoration: underline"), false, label + ": .np-adhoc-link stays frameless without underline");
  assert.equal(css.includes(".np-adhoc-toggle {"), true, label + ": defines compact bottom ad-hoc toggle row");
  assert.equal(css.includes(".np-adhoc-body > .np-adhoc-body-inner"), true, label + ": pure opacity transition & reduced-motion coverage");
  assert.equal(css.includes(".np-task-exp") || css.includes(".np-task-detail") || css.includes(".np-task-foot-btn"), false, label + ": removes obsolete inline task accordion CSS");
}

// ── 2) Runtime VM suite (Node v22 OOM-safe: scalar assertions only) ──
async function runSuite(label, appSrc) {
  const storage = new Map();
  let timerSeq = 0;
  const scheduledTimers = [];
  const fetchUrls = [];
  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); },
      remove: (...cs) => { for (const c of cs) set.delete(c); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(id = "", tag = "DIV") {
    const listeners = new Map(), attrs = new Map();
    const el = {
      id, tagName: tag, value: "", textContent: "", _innerHTML: "",
      hidden: false, disabled: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 248, offsetHeight: 40,
      offsetParent: {}, isConnected: true, _qs: {}, _qsa: {},
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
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
      closest() { return null; }, contains() { return false; },
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, left: 0, right: 248, bottom: 40, width: 248, height: 40 }; },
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
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;

  // Live DOM mirror for #calico-threads-list so syncNotebookExpanded() & single-item toggles
  // mutate .th-card[data-np-task-card] in-place without rebuilding innerHTML.
  const tasksListEl = getEl("#calico-threads-list");
  const secTasksEl = getEl("#np-sec-tasks");
  let liveCards = new Map();
  let tasksListInnerSetCount = 0;
  const rebuildTasksDomMirror = (html) => {
    liveCards = new Map();
    const cardRe = /<div class="(th-card[^"]*)" role="listitem" data-np-task-card="([^"]+)" data-np-has-exp="([01])">/g;
    let m;
    while ((m = cardRe.exec(html)) !== null) {
      const clsStr = m[1], id = m[2], hasExp = m[3];
      const open = clsStr.includes("is-open");
      const card = makeEl("card:" + id, "DIV");
      card.dataset.npTaskCard = id;
      card.dataset.npHasExp = hasExp;
      if (open) card.classList.add("is-open");
      const btn = makeEl("toggle:" + id, "BUTTON");
      btn.setAttribute("aria-expanded", open ? "true" : "false");
      card._qs["[data-np-task-toggle]"] = btn;
      if (hasExp === "1") {
        const exp = makeEl("exp:" + id, "DIV");
        exp.setAttribute("aria-hidden", open ? "false" : "true");
        exp.inert = !open;
        const inner = makeEl("exp-inner:" + id, "DIV");
        exp._qs[".np-task-exp-inner"] = inner;
        card._qs[".np-task-exp"] = exp;
        card._qs[".np-task-exp-inner"] = inner;
      } else {
        card._qs[".np-task-exp"] = null;
      }
      liveCards.set(id, card);
    }
    secTasksEl._qsa["[data-np-task-card]"] = [...liveCards.values()];
  };
  Object.defineProperty(tasksListEl, "innerHTML", {
    get() { return tasksListEl._innerHTML; },
    set(v) { tasksListInnerSetCount++; tasksListEl._innerHTML = String(v ?? ""); rebuildTasksDomMirror(tasksListEl._innerHTML); },
  });
  tasksListEl.querySelector = (sel) => {
    const cm = /data-np-task-card="([^"]+)"/.exec(sel || "");
    if (cm) return liveCards.get(cm[1].replace(/\\/g, "")) || null;
    return null;
  };
  tasksListEl.querySelectorAll = (sel) => {
    if (sel === "[data-np-task-card]") return [...liveCards.values()];
    return tasksListEl._qsa[sel] || [];
  };
  secTasksEl.querySelector = (sel) => secTasksEl._qs[sel] || null;
  secTasksEl.querySelectorAll = (sel) => {
    if (sel === "[data-np-task-card]") return [...liveCards.values()];
    return secTasksEl._qsa[sel] || [];
  };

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
    document: doc, window: null, globalThis: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440, innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(100); return 1; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; scheduledTimers.push({ id, fn, ms, cancelled: false }); return id; },
    clearTimeout: (id) => { const t = scheduledTimers.find((x) => x.id === id); if (t) t.cancelled = true; },
    setInterval: () => 0, clearInterval() {},
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async (url) => {
      fetchUrls.push(String(url || ""));
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, date: "2026-12-07", tasks: [], plans: [], artifacts: [], timers: [] }), text: async () => '{"ok":true}' };
    },
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error, TypeError, DOMException, Uint8Array, Intl,
    performance: { now: () => 100 },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const openedFiles = [];
  const openedWorkers = [];
  const marker = "  boot();\n})();";
  const hook = [
    "  openFile = (p, o) => { globalThis.__openedFiles.push({ path: String(p || ''), hasReturn: Boolean(o && o.returnTo) }); };",
    "  openWorkerDrawer = (o) => { globalThis.__openedWorkers.push({ worker: String(o && o.worker || ''), title: String(o && o.title || ''), hasReturn: Boolean(o && o.returnTo) }); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    syncNotebookVisibility, switchNotebookTab, renderNotebook, renderCalicoThreadsMenu, renderSuper, setNotesExpanded,",
    "    getNotesExpanded: () => notesExpanded,",
    "    getNotebookRefreshSig: () => notebookLastRefreshSig,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedFiles = openedFiles;
  ctx.__openedWorkers = openedWorkers;
  assert.equal(appSrc.includes(marker), true, label + ": expected boot marker");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.replace(marker, hook)), ctx, { filename: label });
  const T = ctx.__T;

  const cardHtmlOf = (taskId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const parts = html.split('<div class="th-card');
    for (const p of parts) if (p.includes('data-np-task="' + taskId + '"')) return '<div class="th-card' + p;
    return "";
  };
  const mainBtnOf = (taskId) => {
    const card = cardHtmlOf(taskId);
    const m = card.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/);
    return m ? m[0] : "";
  };

  const isoMinAgo = (m) => new Date(Date.now() - m * 60000).toISOString();
  const baseEntries = [
    { id: "e1", role: "user", text: "推进发布灰度回归", at: isoMinAgo(20), topic: "发布灰度回归" },
    { id: "e2", role: "calico", text: "集成验收等待审批权限", at: isoMinAgo(18), re: { entry: "e1" }, topic: "发布灰度回归" },
    { id: "e10", role: "user", text: "推进索引重构主线", at: isoMinAgo(16), topic: "索引重构主线" },
    { id: "e11", role: "calico", text: "正在写入首批分片", at: isoMinAgo(15), re: { entry: "e10" }, topic: "索引重构主线" },
    { id: "e20", role: "user", text: "日志采样清理", at: isoMinAgo(12), topic: "日志采样清理" },
    { id: "e21", role: "calico", text: "三路并行扫描归档目录", at: isoMinAgo(11), re: { entry: "e20" }, topic: "日志采样清理" },
    { id: "e30", role: "user", text: "冷启动基准排期", at: isoMinAgo(120), topic: "冷启动基准排期" },
    { id: "e31", role: "calico", text: "已登记排期", at: isoMinAgo(119), re: { entry: "e30" }, topic: "冷启动基准排期" },
  ];
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");
  T.setState({ agents: [] });
  T.setSup({ router: { status: "idle", alive: true }, entries: baseEntries, workers: [], pending: [], tasks_sig: "3:aaa111",
    topics: [
      { root_id: "e1", latest_id: "e2", topic: "发布灰度回归", total_count: 2, entry_ids: ["e1", "e2"], stuck: true, active_workers: ["wk-ver"], focus_id: "e2", progress: { task_id: "t-stuck-ring", done: 2, total: 3 } },
      { root_id: "e10", latest_id: "e11", topic: "索引重构主线", total_count: 2, entry_ids: ["e10", "e11"], active_workers: ["wk-1"], progress: { task_id: "t-zero-running", done: 0, total: 4 } },
      { root_id: "e20", latest_id: "e21", topic: "日志采样清理", total_count: 2, entry_ids: ["e20", "e21"], active_workers: ["wk-s1", "wk-s2", "wk-s3"] },
      { root_id: "e30", latest_id: "e31", topic: "冷启动基准排期", total_count: 2, entry_ids: ["e30", "e31"], progress: { task_id: "t-zero-idle", done: 0, total: 3 } },
    ],
  });
  T.setNotebookData({
    date: "2026-12-07",
    tasks: [
      // 1) Stuck + checklist + phases + 2 workers -> red 12px np-ring, single-signal tail 卡住
      {
        id: "t-stuck-ring",
        kind: "task",
        title: "发布灰度回归",
        note: "集成验收等待审批权限，先排查环境变量配置。",
        tone: "attn",
        worker: "wk-ver",
        workers: [
          { name: "wk-ver", label: "集成验收长名称不应堆砌到正文里", status: "blocked" },
          { name: "wk-api", label: "后端接口长名称不应堆砌到正文里", status: "working" },
        ],
        phases: [
          { text: "完成接口字段改造", status: "done" },
          { text: "补齐前端样式", status: "done" },
          { text: "排查审批权限阻塞", status: "doing" },
        ],
        progress_done: 2,
        progress_in_progress: 1,
        progress_total: 3,
        path: "tasks/t-stuck-ring.md",
        file_path: "~/.calico/router/memory/tasks/t-stuck-ring.md",
      },
      // 2) Active + 0/4 checklist + running worker -> 12px np-ring MUST draw >=22% arc (NOT empty gray circle)
      {
        id: "t-zero-running",
        kind: "task",
        title: "索引重构主线",
        note: "正在写入首批分片。",
        tone: "active",
        worker: "wk-1",
        workers: [
          { name: "wk-1", label: "写入切片长标题", status: "working" },
          { name: "wk-2", label: "抽样校验长标题", status: "working" },
        ],
        phases: [
          { text: "写入首批分片", status: "doing" },
          { text: "核对抽样精度", status: "todo" },
          { text: "回归压测对账", status: "todo" },
          { text: "切换全量读流", status: "todo" },
        ],
        progress_done: 0,
        progress_in_progress: 0,
        progress_total: 4,
        path: "tasks/t-zero-running.md",
        file_path: "~/.calico/router/memory/tasks/t-zero-running.md",
      },
      // 3) Active + NO checklist/phases + 3 workers -> degrades to .np-dot + note fallback, tail 3 在跑
      {
        id: "t-workers-only",
        kind: "task",
        title: "日志采样清理",
        note: "三路并行扫描归档目录。",
        tone: "active",
        worker: "wk-s1",
        workers: [
          { name: "wk-s1", label: "节点 A", status: "working" },
          { name: "wk-s2", label: "节点 B", status: "working" },
          { name: "wk-s3", label: "节点 C", status: "working" },
        ],
        path: "tasks/t-workers-only.md",
        file_path: "~/.calico/router/memory/tasks/t-workers-only.md",
      },
      // 4) Idle 0/3 task with NO doing phase & NO worker -> empty ring (stroke-opacity="0")
      {
        id: "t-zero-idle",
        kind: "task",
        title: "冷启动基准排期",
        note: "排在主线之后启动。",
        tone: "idle",
        phases: [
          { text: "准备冷启动脚本", status: "todo" },
          { text: "收集冷启动基线", status: "todo" },
          { text: "输出对比表", status: "todo" },
        ],
        progress_done: 0,
        progress_in_progress: 0,
        progress_total: 3,
        path: "tasks/t-zero-idle.md",
        file_path: "~/.calico/router/memory/tasks/t-zero-idle.md",
      },
      // 5) Two ad-hoc uncovered active workers (1 running, 1 stuck) -> folded at bottom
      {
        id: "w:wk-quick-1",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "查构建日志与长文件名截断边界验证任务",
        note: "正在检查失败步骤",
        tone: "active",
        worker: "wk-quick-1",
        workers: [{ name: "wk-quick-1", label: "查构建日志", status: "working" }],
      },
      {
        id: "w:wk-quick-2",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "修 lint 告警",
        note: "等待确认依赖版本",
        tone: "attn",
        worker: "wk-quick-2",
        workers: [{ name: "wk-quick-2", label: "修 lint 告警", status: "blocked" }],
      },
    ],
    plans: [],
    artifacts: [],
    timers: [{ id: "tm1", spec: "daily 09:00", text: "每日巡检", next_run: "2026-12-08T09:00:00Z" }],
  });
  T.syncNotebookVisibility({ immediate: true });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();

  // Only the four conversation topics contribute to the badge.
  assert.equal(getEl("#np-threads-cnt").textContent, "4", label + ": badge counts conversation topics");
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": four active conversations expose the overflow pill");

  // Unified leading column (stuck dot for 卡住; monochrome ring for calm tracked tasks; dot for non-checklist) + read-only tail without accordion/chevron
  const bStuck = mainBtnOf("t-stuck-ring");
  assert.equal(bStuck.includes('class="th-pop-dot is-stuck"'), true, label + ": stuck fused topic renders unified red .th-pop-dot.is-stuck");
  assert.equal(bStuck.includes('class="th-pop-cue is-stuck"') && bStuck.includes(">卡住<"), true, label + ": stuck priority tail includes 卡住");
  assert.equal(bStuck.includes('class="th-pop-cue is-stat"') && bStuck.includes(">2/3<"), true, label + ": stuck fused topic keeps concise 2-item read-only tail (卡住 + 2/3)");

  const bZeroRun = mainBtnOf("t-zero-running");
  assert.ok(bZeroRun.includes("is-worker") && bZeroRun.includes("np-task-ring") && bZeroRun.includes(">0/4<"), label + ": running topic shows its worker status, progress ring, and 0/4 progress");
  assert.ok(mainBtnOf("t-zero-idle").includes(">0/3<") && mainBtnOf("t-zero-idle").includes("np-task-ring"), label + ": idle unstarted task renders progress ring and 0/3 progress");

  // Zero inline accordion / phase list / archive / timer duplication inside topic list
  const listHtml = getEl("#calico-threads-list").innerHTML;
  assert.equal(listHtml.includes("np-task-exp") || listHtml.includes("np-task-phases") || listHtml.includes("th-task-toggle") || listHtml.includes("th-task-chev"), false, label + ": omits inline task accordion, phases, toggle, and chevron");
  assert.equal(listHtml.includes("每日巡检"), false, label + ": topic list must NOT duplicate timer rows");
  assert.equal(listHtml.includes("归档"), false, label + ": topic list must NOT contain archive buttons");

  // Global expand/collapse keeps #calico-threads-list.innerHTML byte-identical (0 rebuilds)
  const rendersBeforeExpand = tasksListInnerSetCount;
  const htmlBeforeExpand = tasksListEl.innerHTML;
  T.setNotesExpanded(true);
  assert.equal(T.getNotesExpanded(), true, label + ": global expand active");
  assert.equal(tasksListInnerSetCount, rendersBeforeExpand, label + ": global expand must NOT rebuild #calico-threads-list.innerHTML");
  assert.equal(tasksListEl.innerHTML, htmlBeforeExpand, label + ": #calico-threads-list.innerHTML string stays byte-identical on global expand");
  T.setNotesExpanded(false);
  assert.equal(T.getNotesExpanded(), false, label + ": global collapse active");
  assert.equal(tasksListInnerSetCount, rendersBeforeExpand, label + ": global collapse must NOT rebuild #calico-threads-list.innerHTML");

  assert.ok(!listHtml.includes("data-th-standalone-worker"), label + ": unowned workers stay out of Topics");
  ctx.window.CalicoI18n.setLang("en");
  T.renderCalicoThreadsMenu();
  assert.ok(getEl("#calico-threads-list").innerHTML.includes(">Stuck<"), label + ": linked stuck conversation retains a localized status cue");
  ctx.window.CalicoI18n.setLang("zh");

  // ── 2c) tasks_sig change inside /api/super snapshot triggers notebook refresh via nbSig ──
  const flushNotebookRefreshTimers = async () => {
    const batch = scheduledTimers.splice(0, scheduledTimers.length);
    for (const tm of batch) if (!tm.cancelled && tm.ms === 2500) tm.fn();
    await new Promise((r) => setImmediate(r));
  };
  T.renderSuper({ force: true });
  const sig1 = T.getNotebookRefreshSig();
  assert.equal(sig1.endsWith("|3:aaa111"), true, label + ": nbSig includes initial sup.tasks_sig");
  await flushNotebookRefreshTimers();
  const fetchesAfterFirst = fetchUrls.filter((u) => u === "/api/super/notebook").length;
  assert.equal(fetchesAfterFirst >= 1, true, label + ": initial nbSig schedules /api/super/notebook fetch");

  // Same entries/workers/pending, ONLY tasks_sig changed -> nbSig MUST change and schedule refresh
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], tasks_sig: "4:bbb222" });
  T.renderSuper({ force: false });
  const sig2 = T.getNotebookRefreshSig();
  assert.equal(sig2.endsWith("|4:bbb222") && sig2 !== sig1, true, label + ": nbSig updates when only sup.tasks_sig changes");
  await flushNotebookRefreshTimers();
  const fetchesAfterSigChange = fetchUrls.filter((u) => u === "/api/super/notebook").length;
  assert.equal(fetchesAfterSigChange > fetchesAfterFirst, true, label + ": tasks_sig change triggers fresh /api/super/notebook fetch");

  // Standalone worker only: Topics remains empty
  T.setNotesExpanded(false);
  T.setNotebookData({
    date: "2026-12-07",
    tasks: [
      { id: "w:wk-solo", kind: "ad_hoc", ad_hoc: true, title: "临时跑脚本", tone: "active", worker: "wk-solo", workers: [{ name: "wk-solo", label: "临时跑脚本", status: "working" }] },
    ],
    plans: [], artifacts: [], timers: [],
  });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();
  assert.equal(getEl("#np-threads-cnt").textContent, "", label + ": ad-hoc-only state leaves badge empty");
  assert.equal(getEl("#calico-threads-list").innerHTML.includes('data-th-standalone-worker="wk-solo"'), false, label + ": ad-hoc-only state has no conversation row");
  assert.equal(getEl("#calico-threads-list").innerHTML.includes("暂无多轮话题线"), true, label + ": ad-hoc-only state shows empty Topics");
}

(async () => {
  await runSuite("web/app.js", bundle.readWebAppJS(rootDir));
  console.log("OK_NOTEBOOK_INPROGRESS_LIGHT_PROGRESS");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook in-progress contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_INPROGRESS_LIGHT_PROGRESS") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
