package calico

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func gzipByteLen(b []byte) int {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return buf.Len()
}

// ---------------------------------------------------------------- P0a: /api/super worker cap + on-demand detail

func TestP0aSuperWorkersCapAllParamAndPayloadReduction(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	// Populate 60 realistic recent chat entries so total /api/super mirrors production proportions.
	for i := 0; i < 60; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID:     sp.st.nextID("e"),
			Role:   "calico",
			Thread: mainThread,
			Topic:  fmt.Sprintf("Topic %02d", i%8),
			Text:   fmt.Sprintf("Progress update #%02d: %s", i, strings.Repeat("summary details and checks. ", 18)),
			At:     now.Add(-time.Duration(60-i) * time.Minute),
		})
	}
	// 9 active workers (must ALL stay present and completely unslimmed).
	for i := 1; i <= 9; i++ {
		name := fmt.Sprintf("wk-active-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name:             name,
			Label:            fmt.Sprintf("Active Task %02d", i),
			Kind:             "claude",
			Cwd:              "/workspace/project",
			Task:             fmt.Sprintf("Active task %02d: %s", i, strings.Repeat("live-context-", 40)),
			LastReport:       fmt.Sprintf("Active progress %02d: %s", i, strings.Repeat("status-line-", 25)),
			Status:           "working",
			WorkspaceID:      fmt.Sprintf("ws-a-%02d", i),
			WorkspaceHistory: []string{"ws-prev-1", fmt.Sprintf("ws-a-%02d", i)},
			CreatedAt:        now.Add(-time.Duration(i*5) * time.Minute),
			ReportAt:         now.Add(-time.Duration(i) * time.Minute),
			Thread:           mainThread,
		}
	}
	// 65 ended workers within 12h (25 recent <1h + 40 older 1-12h), matching the audit profile.
	for i := 1; i <= 65; i++ {
		name := fmt.Sprintf("wk-ended-%02d", i)
		age := time.Duration(i*2) * time.Minute
		if i > 25 {
			age = time.Hour + time.Duration((i-25)*14)*time.Minute
		}
		sp.st.Workers[name] = &Worker{
			Name:             name,
			Label:            fmt.Sprintf("Ended Job %02d", i),
			Kind:             "codex",
			Cwd:              "/workspace/project/sub/dir",
			Task:             fmt.Sprintf("Task %02d goal: %s TASK_TAIL_%02d", i, strings.Repeat("详细任务需求与边界条件说明。", 45), i),
			LastReport:       fmt.Sprintf("Report %02d: %s REPORT_TAIL_%02d", i, strings.Repeat("完整验收报告与对比指标。", 35), i),
			Note:             strings.Repeat("runtime note ", 30),
			Status:           "done",
			Ended:            true,
			Stopped:          true,
			Session:          fmt.Sprintf("sess-ended-%02d", i),
			WorkspaceID:      fmt.Sprintf("ws-e-%02d", i),
			WorkspaceHistory: []string{"ws-old-1", "ws-old-2", fmt.Sprintf("ws-e-%02d", i)},
			CreatedAt:        now.Add(-age - 10*time.Minute),
			EndedAt:          now.Add(-age),
			ReportAt:         now.Add(-age),
			Thread:           mainThread,
		}
	}
	// 1 expired ended worker (>12h ago) to verify ?workers=all vs default 12h window.
	sp.st.Workers["wk-ended-ancient"] = &Worker{
		Name:      "wk-ended-ancient",
		Kind:      "claude",
		Task:      "Ancient task",
		Status:    "done",
		Ended:     true,
		CreatedAt: now.Add(-36 * time.Hour),
		EndedAt:   now.Add(-35 * time.Hour),
		Thread:    mainThread,
	}
	sp.mu.Unlock()

	// 1) Measure full ?workers=all payload (comparable to pre-P0a uncapped 74 workers + 1 ancient).
	allRec := call(http.MethodGet, "/api/super?workers=all", nil)
	if allRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super?workers=all = %d: %s", allRec.Code, allRec.Body.String())
	}
	var allView superView
	if err := json.Unmarshal(allRec.Body.Bytes(), &allView); err != nil {
		t.Fatalf("unmarshal allView: %v", err)
	}
	if len(allView.Workers) != 75 || allView.EndedWorkersOmitted != 0 || allView.EndedWorkersTotal != 66 || allView.EndedWorkersTruncated {
		t.Fatalf("?workers=all len=%d total=%d omitted=%d, want 75, 66, and 0", len(allView.Workers), allView.EndedWorkersTotal, allView.EndedWorkersOmitted)
	}
	allWorkersBytes, _ := json.Marshal(allView.Workers)

	// 2) Measure default /api/super payload (9 active + 15 most recent ended = 24 workers).
	defRec := call(http.MethodGet, "/api/super", nil)
	if defRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super = %d: %s", defRec.Code, defRec.Body.String())
	}
	var defView superView
	if err := json.Unmarshal(defRec.Body.Bytes(), &defView); err != nil {
		t.Fatalf("unmarshal defView: %v", err)
	}
	if len(defView.Workers) != 9+superDefaultEndedWorkersCap {
		t.Fatalf("default /api/super workers len=%d, want %d (9 active + %d ended)", len(defView.Workers), 9+superDefaultEndedWorkersCap, superDefaultEndedWorkersCap)
	}
	if defView.EndedWorkersTotal != 65 || defView.EndedWorkersOmitted != 50 {
		t.Fatalf("ended worker counts total=%d omitted=%d, want 65 and 50", defView.EndedWorkersTotal, defView.EndedWorkersOmitted)
	}
	if !defView.EndedWorkersTruncated {
		t.Fatal("the view does not say that it leaves out a worker ended 35h ago")
	}

	byName := map[string]*Worker{}
	for _, w := range defView.Workers {
		byName[w.Name] = w
	}
	// All 9 active workers preserved unslimmed.
	for i := 1; i <= 9; i++ {
		name := fmt.Sprintf("wk-active-%02d", i)
		w := byName[name]
		if w == nil || w.TaskClipped || w.LastReportClipped || len(w.WorkspaceHistory) != 2 {
			t.Fatalf("active worker %s unexpectedly missing or slimmed: %+v", name, w)
		}
	}
	// Most recent 15 ended workers (wk-ended-01 .. wk-ended-15) kept with clipped flags & no workspace_history.
	for i := 1; i <= superDefaultEndedWorkersCap; i++ {
		name := fmt.Sprintf("wk-ended-%02d", i)
		w := byName[name]
		if w == nil {
			t.Fatalf("recent ended worker %s missing from top-%d", name, superDefaultEndedWorkersCap)
		}
		if !w.TaskClipped || !w.LastReportClipped || !w.NoteClipped {
			t.Fatalf("ended worker %s must set task_clipped, last_report_clipped, and note_clipped: %+v", name, w)
		}
		if len(w.WorkspaceHistory) != 0 {
			t.Fatalf("ended worker %s must omit workspace_history in /api/super", name)
		}
		if utf8.RuneCountInString(w.Note) > endedWorkerNoteMaxRunes+1 {
			t.Fatalf("ended worker %s note not clipped: runes=%d", name, utf8.RuneCountInString(w.Note))
		}
	}
	// Older ended workers (wk-ended-16 .. wk-ended-65) omitted from default /api/super Workers,
	// but preserved in compact EndedWorkerIndex with name/label/status/session/created_by and its times.
	if len(defView.EndedWorkerIndex) != 50 {
		t.Fatalf("EndedWorkerIndex len=%d, want 50", len(defView.EndedWorkerIndex))
	}
	idxByName := map[string]EndedWorkerIndexEntry{}
	for _, entry := range defView.EndedWorkerIndex {
		idxByName[entry.Name] = entry
	}
	for i := superDefaultEndedWorkersCap + 1; i <= 65; i++ {
		name := fmt.Sprintf("wk-ended-%02d", i)
		if byName[name] != nil {
			t.Fatalf("older ended worker %s should be omitted from default /api/super", name)
		}
		ie, ok := idxByName[name]
		if !ok {
			t.Fatalf("older ended worker %s missing from EndedWorkerIndex", name)
		}
		wantLabel := fmt.Sprintf("Ended Job %02d", i)
		wantSess := fmt.Sprintf("sess-ended-%02d", i)
		if ie.Label != wantLabel || ie.CreatedAt == 0 || ie.EndedAt == 0 || ie.Status != "done" || ie.DisplayStatus != workerStatusGone || ie.Session != wantSess {
			t.Fatalf("unexpected EndedWorkerIndex entry for %s: %+v", name, ie)
		}
	}

	// 3) Single worker detail endpoint returns 100% lossless full fields even for an omitted worker.
	detRec := call(http.MethodGet, "/api/super/worker/wk-ended-50", nil)
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/worker/wk-ended-50 = %d: %s", detRec.Code, detRec.Body.String())
	}
	var detOut struct {
		Worker *Worker `json:"worker"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &detOut); err != nil {
		t.Fatal(err)
	}
	if detOut.Worker == nil || !strings.Contains(detOut.Worker.Task, "TASK_TAIL_50") || !strings.Contains(detOut.Worker.LastReport, "REPORT_TAIL_50") {
		t.Fatalf("single worker detail must be lossless: %+v", detOut.Worker)
	}
	if detOut.Worker.TaskClipped || detOut.Worker.LastReportClipped || detOut.Worker.LastErrorClipped || detOut.Worker.NoteClipped {
		t.Fatalf("single worker detail must clear clipped flags: %+v", detOut.Worker)
	}

	// 4) SSE broadcaster snapshot matches the slimmed default snapshot.
	sseSnap := sp.s.superStateWithLive(map[string]liveAgent{})
	if len(sseSnap.Workers) != 9+superDefaultEndedWorkersCap {
		t.Fatalf("SSE superStateWithLive workers len=%d, want %d", len(sseSnap.Workers), 9+superDefaultEndedWorkersCap)
	}

	defWorkersBytes, _ := json.Marshal(defView.Workers)
	workersPct := float64(len(allWorkersBytes)-len(defWorkersBytes)) * 100 / float64(len(allWorkersBytes))
	totalPct := float64(allRec.Body.Len()-defRec.Body.Len()) * 100 / float64(allRec.Body.Len())
	if workersPct < 60.0 {
		t.Fatalf("expected workers payload reduction >= 60%%, got %.1f%% (%dB -> %dB)", workersPct, len(allWorkersBytes), len(defWorkersBytes))
	}
	t.Logf("P0a /api/super workers: %dB (gz %dB) -> %dB (gz %dB) (-%.1f%% raw)",
		len(allWorkersBytes), gzipByteLen(allWorkersBytes), len(defWorkersBytes), gzipByteLen(defWorkersBytes), workersPct)
	t.Logf("P0a /api/super total:   %dB (gz %dB) -> %dB (gz %dB) (-%.1f%% raw)",
		allRec.Body.Len(), gzipByteLen(allRec.Body.Bytes()), defRec.Body.Len(), gzipByteLen(defRec.Body.Bytes()), totalPct)
}

func TestP0aWorkerDrawerTaskClippedAndOmittedHydrationJS(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

function makeClassList(el) {
  const set = new Set();
  return {
    add(...cs) { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
    remove(...cs) { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); el._className = [...set].join(" "); return on; },
    contains(c) { return set.has(c); },
  };
}
function makeEl(id = "", tag = "DIV") {
  const el = {
    id, tagName: tag, hidden: false, disabled: false, value: "", _innerHTML: "", _textContent: "",
    _className: "", title: "", dataset: {}, attrs: {}, children: [],
    style: { setProperty(k, v) { this[k] = v; }, removeProperty(k) { delete this[k]; } },
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetHeight: 400, offsetWidth: 480, isConnected: true,
    get className() { return this._className; },
    set className(v) { this._className = String(v || ""); },
    get innerHTML() { return this._innerHTML; },
    set innerHTML(v) { this._innerHTML = String(v || ""); this._textContent = this._innerHTML.replace(/<[^>]+>/g, ""); },
    get textContent() { return this._textContent; },
    set textContent(v) { this._textContent = String(v || ""); this._innerHTML = this._textContent; },
    get childElementCount() { return this.children.length; },
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    getAttribute(k) { return this.attrs[k] ?? null; },
    removeAttribute(k) { delete this.attrs[k]; },
    querySelector(sel) {
      if (!this._qs) this._qs = new Map();
      if (!this._qs.has(sel)) this._qs.set(sel, makeEl(id + ":" + sel));
      return this._qs.get(sel);
    }, querySelectorAll() { return []; },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, focus() {}, blur() {},
    getBoundingClientRect() { return { top: 0, bottom: 400, left: 0, right: 480, width: 480, height: 400 }; },
  };
  el.classList = makeClassList(el);
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + id + ">", enumerable: false });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  if (!byId.has(sel)) byId.set(sel, makeEl(sel));
  return byId.get(sel);
};
const fetchCalls = [];
let mockFetch = async () => ({ ok: false, status: 404, headers: { get: () => "" }, text: async () => '{"error":"not found"}' });

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn) => { fn(); return 1; }, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  queueMicrotask,
  requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "wd-p0a-uuid" },
  performance: { now: () => Date.now() },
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
  fetch: async (url, init) => {
    const u = String(url);
    fetchCalls.push(u);
    return mockFetch(u, init);
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__wd = { openWorkerDrawer, closeWorkerDrawer, isClippedWorkerSummary, setSup: (s) => { sup = normSup(s); }, setHist: (h) => { hist = h; }, setState: (s) => { state = s; } };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const W = ctx.__wd;

const flushAsync = async () => {
  for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
};

(async () => {
  // 1) isClippedWorkerSummary recognizes task_clipped directly.
  assert.equal(W.isClippedWorkerSummary({ task_clipped: true }), true);
  assert.equal(W.isClippedWorkerSummary({ task_clipped: false, last_report_clipped: false }), false);

  W.setState({ agents: [], machines: [] });
  W.setHist([]);

  // 2) Case A: ended worker with task_clipped=true and short unclipped error fetches full task on open.
  W.setSup({
    workers: [{
      name: "wk-task-clipped",
      label: "Clipped Task Worker",
      kind: "claude",
      status: "error",
      ended: true,
      task: "Short clipped prefix…",
      task_clipped: true,
      last_error: "exit 1",
      created_at: new Date().toISOString(),
    }],
  });
  mockFetch = async (u) => {
    if (u === "/api/super/worker/wk-task-clipped") {
      return {
        ok: true, status: 200, headers: { get: () => "" },
        text: async () => JSON.stringify({
          worker: {
            name: "wk-task-clipped", label: "Clipped Task Worker", kind: "claude", status: "error", ended: true,
            task: "FULL_UNCLIPPED_TASK_BODY_MARKER_771", last_error: "exit 1",
          },
        }),
      };
    }
    if (u.startsWith("/api/history")) return { ok: true, status: 200, headers: { get: () => "" }, text: async () => '{"sessions":[]}' };
    return { ok: false, status: 404, headers: { get: () => "" }, text: async () => '{"error":"not found"}' };
  };
  W.openWorkerDrawer({ worker: "wk-task-clipped" });
  await flushAsync();
  assert.equal(fetchCalls.includes("/api/super/worker/wk-task-clipped"), true, "task_clipped worker must fetch /api/super/worker/{name}");
  assert.equal(getEl("#wd-thread").innerHTML.includes("FULL_UNCLIPPED_TASK_BODY_MARKER_771"), true, "drawer must render full unclipped task body");
  W.closeWorkerDrawer();

  // 3) Case B: ended worker omitted from /api/super top-15 hydrates header label + full report via /api/super/worker/{name}.
  fetchCalls.length = 0;
  W.setSup({ workers: [] });
  mockFetch = async (u) => {
    if (u === "/api/super/worker/wk-omitted-42") {
      return {
        ok: true, status: 200, headers: { get: () => "" },
        text: async () => JSON.stringify({
          worker: {
            name: "wk-omitted-42", label: "Hydrated Omitted Label", kind: "codex", cwd: "/repo/app",
            status: "done", ended: true, task: "Full task 42", last_report: "OMITTED_WORKER_FULL_REPORT_42",
          },
        }),
      };
    }
    if (u.startsWith("/api/history")) return { ok: true, status: 200, headers: { get: () => "" }, text: async () => '{"sessions":[]}' };
    return { ok: false, status: 404, headers: { get: () => "" }, text: async () => '{"error":"not found"}' };
  };
  W.openWorkerDrawer({ worker: "wk-omitted-42" });
  await flushAsync();
  assert.equal(fetchCalls.includes("/api/super/worker/wk-omitted-42"), true, "omitted worker must fetch /api/super/worker/{name}");
  assert.equal(getEl("#wd-title").textContent, "Hydrated Omitted Label", "omitted worker drawer header must hydrate label from detail");
  assert.equal(getEl("#wd-thread").innerHTML.includes("OMITTED_WORKER_FULL_REPORT_42"), true, "omitted worker drawer must render full report");
  W.closeWorkerDrawer();

  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("P0a worker drawer JS test failed: %v\n%s", err, out)
	}
}

// ---------------------------------------------------------------- P0b: Batch-1 DB governance

func TestP0bDBGovernancePureHelpers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	cutoff30 := now.Add(-30 * 24 * time.Hour)

	if got := dbFragPct(1000, 269); got != 26.9 {
		t.Fatalf("dbFragPct = %v, want 26.9", got)
	}
	if got := dbFragPct(0, 10); got != 0 {
		t.Fatalf("dbFragPct(0, 10) = %v, want 0", got)
	}

	// auto_vacuum=0 migrates via full VACUUM when allowed; skips when disallowed.
	if act := decideDBVacuumAction(0, 500, 10, true); act != "vacuum" {
		t.Fatalf("auto_vacuum=0 allowFull=true -> %q, want vacuum", act)
	}
	if act := decideDBVacuumAction(0, 500, 10, false); act != "none" {
		t.Fatalf("auto_vacuum=0 allowFull=false -> %q, want none", act)
	}
	// auto_vacuum=2 (INCREMENTAL): <=20% uses incremental, >20% uses full vacuum if allowed.
	if act := decideDBVacuumAction(2, 1000, 150, true); act != "incremental" {
		t.Fatalf("auto_vacuum=2 frag=15%% -> %q, want incremental", act)
	}
	if act := decideDBVacuumAction(2, 1000, 250, true); act != "vacuum" {
		t.Fatalf("auto_vacuum=2 frag=25%% allowFull=true -> %q, want vacuum", act)
	}
	if act := decideDBVacuumAction(2, 1000, 250, false); act != "incremental" {
		t.Fatalf("auto_vacuum=2 frag=25%% allowFull=false -> %q, want incremental", act)
	}
	if act := decideDBVacuumAction(2, 1000, 0, true); act != "none" {
		t.Fatalf("auto_vacuum=2 freelist=0 -> %q, want none", act)
	}

	oldTime := now.Add(-45 * 24 * time.Hour)
	recentTime := now.Add(-5 * 24 * time.Hour)
	if isStaleDisabledTimer(&Timer{ID: "t1", Spec: "at 2026-10-20 09:00", Enabled: true, LastRun: &oldTime}, cutoff30) {
		t.Fatalf("enabled timer must never be considered stale")
	}
	if isStaleDisabledTimer(&Timer{ID: "t2", Spec: "at 2026-12-07 09:00", Enabled: false, LastRun: &recentTime}, cutoff30) {
		t.Fatalf("recently disabled timer must be kept")
	}
	if isStaleDisabledTimer(&Timer{ID: "t3", Spec: "at 2026-10-20 09:00", Enabled: false}, cutoff30) {
		t.Fatalf("disabled timer without timestamps must fail safe and be kept")
	}
	if isStaleDisabledTimer(&Timer{ID: "t3b", Spec: "at 2026-10-20 09:00", Enabled: false, NextRun: oldTime}, cutoff30) {
		t.Fatalf("unfired disabled one-shot timer must be kept")
	}
	for _, spec := range []string{"daily 09:00", "weekdays 09:00", "weekly mon,thu 09:00", "every 2h", "0 9 * * 1-5", ""} {
		if isStaleDisabledTimer(&Timer{ID: "t-rec", Spec: spec, Enabled: false, LastRun: &oldTime, NextRun: oldTime, FireCount: 3}, cutoff30) {
			t.Fatalf("user-paused recurring/non-oneshot timer (%q) must NEVER be pruned", spec)
		}
	}
	if !isStaleDisabledTimer(&Timer{ID: "t4", Spec: "at 2026-10-20 09:00", Enabled: false, LastRun: &oldTime, NextRun: oldTime}, cutoff30) {
		t.Fatalf("completed disabled 'at' one-shot timer idle >30d should be pruned")
	}
	if !isStaleDisabledTimer(&Timer{ID: "t5", Spec: "in 30m", Enabled: false, LastRun: &oldTime, FireCount: 1}, cutoff30) {
		t.Fatalf("completed disabled 'in' one-shot timer idle >30d should be pruned")
	}
}

func TestP2DBMaintenanceAsyncReentrancyPausedRecurringAndKVPersist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	srv := &Server{token: "p2-maint-tok", home: dir}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	lowPeak := time.Date(2026, 12, 10, 3, 15, 0, 0, time.Local)
	old45d := lowPeak.Add(-45 * 24 * time.Hour)

	sp.mu.Lock()
	sp.st.Timers = append(sp.st.Timers,
		&Timer{ID: "tm-paused-daily", Spec: "daily 09:00", Thread: mainThread, Text: "Paused daily", NextRun: old45d, LastRun: &old45d, FireCount: 5, Enabled: false},
		&Timer{ID: "tm-paused-weekly", Spec: "weekly mon 09:00", Thread: mainThread, Text: "Paused weekly", NextRun: old45d, LastRun: &old45d, FireCount: 2, Enabled: false},
		&Timer{ID: "tm-paused-every", Spec: "every 4h", Thread: mainThread, Text: "Paused every", NextRun: old45d, LastRun: &old45d, FireCount: 4, Enabled: false},
		&Timer{ID: "tm-done-oneshot", Spec: "in 15m", Thread: mainThread, Text: "Done once", NextRun: old45d, LastRun: &old45d, FireCount: 1, Enabled: false},
	)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// 1) Atomic re-entrancy guard blocks overlapping async runs while dbMaintRunning is set.
	sp.dbMaintRunning.Store(true)
	if started := sp.maybeRunScheduledDBMaintenance(lowPeak); started {
		t.Fatalf("maybeRunScheduledDBMaintenance must not start while dbMaintRunning=true")
	}
	if started := sp.maybeRunNightlyDBMaintenance(lowPeak); started {
		t.Fatalf("maybeRunNightlyDBMaintenance must not start while dbMaintRunning=true")
	}
	sp.dbMaintRunning.Store(false)

	// 2) Async scheduled maintenance runs in background goroutine and completes cleanly.
	if started := sp.maybeRunScheduledDBMaintenance(lowPeak); !started {
		t.Fatalf("expected maybeRunScheduledDBMaintenance to start async pass at low-peak %v", lowPeak)
	}
	sp.waitDBMaintenance()

	// Verify ONLY completed one-shot timer was pruned; all 3 paused recurring timers are preserved.
	sp.mu.Lock()
	var keptIDs []string
	for _, tm := range sp.st.Timers {
		keptIDs = append(keptIDs, tm.ID)
	}
	sp.mu.Unlock()
	if len(keptIDs) != 3 {
		t.Fatalf("expected 3 paused recurring timers preserved, got %v", keptIDs)
	}
	for _, want := range []string{"tm-paused-daily", "tm-paused-weekly", "tm-paused-every"} {
		found := false
		for _, id := range keptIDs {
			if id == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("paused recurring timer %q was wrongly pruned; kept=%v", want, keptIDs)
		}
	}

	// 3) Verify last_db_maint was persisted in kv and prevents duplicate VACUUM after restart within 02:00-05:00.
	persisted := loadLastDBMaintFromDB(db)
	if persisted.IsZero() {
		t.Fatalf("expected %s to be persisted in kv table", dbMaintLastRunKVKey)
	}
	st2, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("reload state: %v", err)
	}
	spRestarted := &Super{s: srv, db: db, dir: dir, st: st2, subs: map[chan struct{}]bool{}}
	if started := spRestarted.maybeRunScheduledDBMaintenance(lowPeak.Add(30 * time.Minute)); started {
		spRestarted.waitDBMaintenance()
		t.Fatalf("restarted hub within low-peak window must respect persisted kv[%s] and skip duplicate maintenance", dbMaintLastRunKVKey)
	}
	if started := spRestarted.maybeRunNightlyDBMaintenance(lowPeak.Add(time.Hour)); started {
		spRestarted.waitDBMaintenance()
		t.Fatalf("restarted hub must respect persisted kv[%s] for nightly maintenance too", dbMaintLastRunKVKey)
	}
}

func TestP0bDBGovernanceBatch1PruneVacuumWALAndHealth(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	// 1) Simulate a legacy auto_vacuum=0 database (like production herd.db before Batch-1).
	raw, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA auto_vacuum=NONE;
		CREATE TABLE peers(id TEXT PRIMARY KEY, hub_id TEXT, name TEXT, created_at INTEGER, updated_at INTEGER);`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	// Connection init MUST enforce journal_size_limit = 16 MiB.
	initHealth, err := readDBHealth(db, dbPath)
	if err != nil {
		t.Fatalf("readDBHealth init: %v", err)
	}
	if initHealth.JournalSizeLimit != dbJournalSizeLimitBytes {
		t.Fatalf("journal_size_limit = %d, want %d", initHealth.JournalSizeLimit, dbJournalSizeLimitBytes)
	}
	if initHealth.AutoVacuum != 0 {
		t.Fatalf("legacy pre-seeded DB expected auto_vacuum=0 before maintenance, got %d", initHealth.AutoVacuum)
	}

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	srv := &Server{token: "maint-tok", home: dir}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	now := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	old20d := now.Add(-20 * 24 * time.Hour)
	recent3d := now.Add(-3 * 24 * time.Hour)
	old45d := now.Add(-45 * 24 * time.Hour)

	// Seed core protected tables: entries (50), threads (6), peers (2), kv (custom key), workers (4).
	sp.mu.Lock()
	for i := 1; i <= 50; i++ {
		e := &Entry{
			ID:     sp.st.nextID("e"),
			Role:   "calico",
			Thread: mainThread,
			Topic:  "DB Governance",
			Text:   fmt.Sprintf("Conserved entry #%02d with unique needle conservationtoken%02d", i, i),
			At:     old45d.Add(time.Duration(i) * time.Minute),
		}
		sp.st.Entries = append(sp.st.Entries, e)
	}
	for i := 1; i <= 6; i++ {
		tid := fmt.Sprintf("thread:keep-%02d", i)
		sp.st.Threads[tid] = &Thread{ID: tid, Title: fmt.Sprintf("Keep Thread %d", i), LastAt: old45d}
	}
	for i := 1; i <= 4; i++ {
		wn := fmt.Sprintf("wk-keep-%02d", i)
		sp.st.Workers[wn] = &Worker{
			Name: wn, Kind: "claude", Task: fmt.Sprintf("Keep worker %d workerneedle%02d", i, i),
			Status: "done", Ended: true, CreatedAt: old45d, EndedAt: old45d, Thread: mainThread,
		}
	}
	// Seed timers: 10 stale disabled (>30d), 3 enabled old, 3 recent disabled (<30d).
	for i := 1; i <= 10; i++ {
		lr := old45d.Add(time.Duration(i) * time.Minute)
		sp.st.Timers = append(sp.st.Timers, &Timer{
			ID: fmt.Sprintf("tm-stale-%02d", i), Spec: "at 2026-10-20 09:00", Thread: mainThread,
			Text: "old finished timer", NextRun: lr, LastRun: &lr, Enabled: false,
		})
	}
	for i := 1; i <= 3; i++ {
		lr := old45d
		sp.st.Timers = append(sp.st.Timers, &Timer{
			ID: fmt.Sprintf("tm-enabled-%02d", i), Spec: "daily 09:00", Thread: mainThread,
			Text: "active routine", NextRun: now.Add(time.Hour), LastRun: &lr, Enabled: true,
		})
	}
	for i := 1; i <= 3; i++ {
		lr := recent3d
		sp.st.Timers = append(sp.st.Timers, &Timer{
			ID: fmt.Sprintf("tm-recent-off-%02d", i), Spec: "at 2026-12-07 09:00", Thread: mainThread,
			Text: "recently stopped", NextRun: lr, LastRun: &lr, Enabled: false,
		})
	}
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Seed kv + peers directly (must never be touched).
	if _, err := db.Exec(`INSERT OR REPLACE INTO kv(k,v) VALUES('custom_guard_key','must-stay')`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := db.Exec(`INSERT INTO peers(id,hub_id,name,created_at,updated_at) VALUES(?,?,?,?,?)`,
			fmt.Sprintf("peer-%d", i), fmt.Sprintf("hub-%d", i), fmt.Sprintf("Pal %d", i), old45d.Unix(), old45d.Unix()); err != nil {
			t.Fatal(err)
		}
	}

	// Seed 2,200 bulky expired terminal triggers (>14d), 15 recent terminal triggers, and 5 old queued triggers.
	bulkyPayload := strings.Repeat("historical-trigger-payload-block-", 60) // ~2 KiB each -> >4 MiB
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	trigStmt, err := tx.Prepare(`INSERT INTO triggers(id,n,at,status,source,thread,data) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2200; i++ {
		status := "delivered"
		if i%4 == 0 {
			status = "ignored"
		}
		at := old20d.Add(-time.Duration(i) * time.Minute)
		id := fmt.Sprintf("t-old-%04d", i)
		rawJSON := fmt.Sprintf(`{"id":%q,"source":"worker","thread":"chat:main","text":%q,"at":%q,"action":"respond","status":%q}`,
			id, bulkyPayload, at.Format(time.RFC3339), status)
		if _, err := trigStmt.Exec(id, i, at.Unix(), status, "worker", mainThread, rawJSON); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 15; i++ {
		id := fmt.Sprintf("t-recent-%02d", i)
		rawJSON := fmt.Sprintf(`{"id":%q,"source":"chat","thread":"chat:main","text":"recent","at":%q,"action":"respond","status":"delivered"}`,
			id, recent3d.Format(time.RFC3339))
		if _, err := trigStmt.Exec(id, 3000+i, recent3d.Unix(), "delivered", "chat", mainThread, rawJSON); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("t-queued-old-%02d", i)
		rawJSON := fmt.Sprintf(`{"id":%q,"source":"chat","thread":"chat:main","text":"still queued","at":%q,"action":"respond","status":"queued"}`,
			id, old20d.Format(time.RFC3339))
		if _, err := trigStmt.Exec(id, 4000+i, old20d.Unix(), "queued", "chat", mainThread, rawJSON); err != nil {
			t.Fatal(err)
		}
	}
	trigStmt.Close()

	// Seed approval_tokens: 40 old/expired (>14d), 5 recent used (<14d), 5 pending unexpired.
	apStmt, err := tx.Prepare(`INSERT INTO approval_tokens(token,entry_id,status,created_at,expires_at,used_at) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 25; i++ {
		if _, err := apStmt.Exec(fmt.Sprintf("tok-used-old-%02d", i), "e1", "used", old20d.Unix(), old20d.Add(time.Hour).Unix(), old20d.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 15; i++ {
		if _, err := apStmt.Exec(fmt.Sprintf("tok-exp-old-%02d", i), "e1", "pending", old20d.Unix(), old20d.Add(time.Hour).Unix(), 0); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := apStmt.Exec(fmt.Sprintf("tok-used-recent-%02d", i), "e1", "used", recent3d.Unix(), recent3d.Add(time.Hour).Unix(), recent3d.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := apStmt.Exec(fmt.Sprintf("tok-pending-live-%02d", i), "e1", "pending", now.Unix(), now.Add(24*time.Hour).Unix(), 0); err != nil {
			t.Fatal(err)
		}
	}
	apStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Also churn a few FTS5 docs + delete a dead scratch table to create pre-maintenance dead pages + WAL backlog.
	if _, err := db.Exec(`CREATE TABLE tmp_bloat(id INTEGER PRIMARY KEY, pad TEXT)`); err != nil {
		t.Fatal(err)
	}
	tx2, _ := db.Begin()
	for i := 0; i < 400; i++ {
		_, _ = tx2.Exec(`INSERT INTO tmp_bloat(pad) VALUES(?)`, strings.Repeat("X", 3000))
	}
	_ = tx2.Commit()
	_, _ = db.Exec(`DROP TABLE tmp_bloat`)

	// Checkpoint PASSIVE so dead pages materialize in herd.db while keeping WAL non-zero from one more write.
	_, _ = walCheckpoint(db, "PASSIVE")
	for i := 0; i < 40; i++ {
		if err := upsertSearchDoc(db, searchDoc{
			DocID: fmt.Sprintf("entry:churn-%02d", i), Kind: searchKindEntry,
			Body: fmt.Sprintf("fts churn row %d %s", i, strings.Repeat("segment ", 20)), Hash: fmt.Sprintf("ch%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		if err := deleteSearchDoc(db, fmt.Sprintf("entry:churn-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}

	before, err := sp.DBHealth()
	if err != nil {
		t.Fatalf("DBHealth before: %v", err)
	}
	if before.RowCounts["entries"] != 50 || before.RowCounts["triggers"] != 2220 || before.WALBytes == 0 {
		t.Fatalf("unexpected before health: %+v", before)
	}

	// 2) Run Batch-1 DB maintenance.
	rep, err := sp.runDBMaintenance(now, defaultDBMaintenanceOpts())
	if err != nil {
		t.Fatalf("runDBMaintenance: %v", err)
	}

	// Verify deletions and strict red-line conservation.
	if rep.DeletedTriggers != 2200 {
		t.Fatalf("DeletedTriggers = %d, want 2200", rep.DeletedTriggers)
	}
	if rep.DeletedApprovalTokens != 40 {
		t.Fatalf("DeletedApprovalTokens = %d, want 40", rep.DeletedApprovalTokens)
	}
	if rep.DeletedTimers != 10 {
		t.Fatalf("DeletedTimers = %d, want 10", rep.DeletedTimers)
	}
	if !rep.FTSOptimized || !rep.WALCheckpointed || rep.VacuumAction != "vacuum" {
		t.Fatalf("unexpected maintenance flags: fts=%v wal=%v vacuum=%q", rep.FTSOptimized, rep.WALCheckpointed, rep.VacuumAction)
	}

	// Core protected tables 100% conserved.
	if rep.After.RowCounts["entries"] != 50 {
		t.Fatalf("entries NOT conserved: got %d want 50", rep.After.RowCounts["entries"])
	}
	if rep.After.RowCounts["threads"] != 6 {
		t.Fatalf("threads NOT conserved: got %d want 6", rep.After.RowCounts["threads"])
	}
	var legacyRows int
	if err := db.QueryRow("SELECT count(*) FROM peers").Scan(&legacyRows); err != nil || legacyRows != 2 {
		t.Fatalf("legacy records not preserved: got %d want 2, err=%v", legacyRows, err)
	}
	if rep.After.RowCounts["workers"] != 4 {
		t.Fatalf("workers NOT conserved: got %d want 4", rep.After.RowCounts["workers"])
	}
	var guardKV string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k='custom_guard_key'`).Scan(&guardKV); err != nil || guardKV != "must-stay" {
		t.Fatalf("kv NOT conserved: %q err=%v", guardKV, err)
	}
	if rep.After.RowCounts["triggers"] != 20 {
		t.Fatalf("remaining triggers = %d, want 20 (15 recent + 5 queued)", rep.After.RowCounts["triggers"])
	}
	if rep.After.RowCounts["approval_tokens"] != 10 {
		t.Fatalf("remaining approval_tokens = %d, want 10 (5 recent + 5 live)", rep.After.RowCounts["approval_tokens"])
	}
	if rep.After.RowCounts["timers"] != 6 {
		t.Fatalf("remaining timers = %d, want 6 (3 enabled + 3 recent disabled)", rep.After.RowCounts["timers"])
	}

	// Subsequent flush must NOT resurrect pruned timers!
	sp.mu.Lock()
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()
	afterFlush, _ := sp.DBHealth()
	if afterFlush.RowCounts["timers"] != 6 {
		t.Fatalf("flush resurrected pruned timers: got %d want 6", afterFlush.RowCounts["timers"])
	}

	// Verify space reclamation, auto_vacuum upgrade to INCREMENTAL (2), frag drop, and WAL truncation.
	if rep.After.AutoVacuum != 2 {
		t.Fatalf("auto_vacuum after maintenance = %d, want 2 (INCREMENTAL)", rep.After.AutoVacuum)
	}
	if rep.After.FragPct != 0 || rep.After.FreelistCount != 0 {
		t.Fatalf("expected 0 fragmentation after VACUUM, got frag=%.2f%% free=%d", rep.After.FragPct, rep.After.FreelistCount)
	}
	if rep.After.DBBytes*2 >= rep.Before.DBBytes {
		t.Fatalf("expected >50%% DB size shrinkage: before=%dB after=%dB", rep.Before.DBBytes, rep.After.DBBytes)
	}
	if rep.After.WALBytes != 0 {
		t.Fatalf("expected WAL truncated to 0 bytes, got %dB", rep.After.WALBytes)
	}

	// Verify FTS5 integrity & zero search regression after optimize + VACUUM.
	if _, err := db.Exec(`INSERT INTO search_fts(search_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("search_fts integrity-check failed after maintenance: %v", err)
	}
	if res := sp.SearchScoped(mainThread, "conservationtoken25", 10, searchScopeChat, ""); res.Total != 1 {
		t.Fatalf("post-maintenance entry FTS search regressed: %+v", res)
	}
	if res := sp.SearchScoped(mainThread, "workerneedle03", 10, searchScopeWorker, ""); res.Total != 1 {
		t.Fatalf("post-maintenance worker FTS search regressed: %+v", res)
	}

	t.Logf("P0b Batch-1 BEFORE: %s", formatDBHealthSummary(rep.Before))
	t.Logf("P0b Batch-1 AFTER:  %s (deleted triggers=%d approvals=%d timers=%d, vacuum=%s, dur=%s)",
		formatDBHealthSummary(rep.After), rep.DeletedTriggers, rep.DeletedApprovalTokens, rep.DeletedTimers, rep.VacuumAction, rep.Duration)

	// 3) Second run on INCREMENTAL DB with modest dead pages (<20%): uses incremental_vacuum without full VACUUM!
	if _, err := db.Exec(`CREATE TABLE inc_tmp(id INTEGER PRIMARY KEY, pad TEXT)`); err != nil {
		t.Fatal(err)
	}
	tx3, _ := db.Begin()
	for i := 0; i < 30; i++ {
		_, _ = tx3.Exec(`INSERT INTO inc_tmp(pad) VALUES(?)`, strings.Repeat("Z", 1000))
	}
	_ = tx3.Commit()
	// Delete only ~20% of inc_tmp so overall DB frag stays <=20% while freelist > 0.
	if _, err := db.Exec(`DELETE FROM inc_tmp WHERE id <= 6`); err != nil {
		t.Fatal(err)
	}
	rep2, err := sp.runDBMaintenance(now.Add(24*time.Hour), dbMaintenanceOpts{AllowFullVacuum: false})
	if err != nil {
		t.Fatalf("second maintenance (incremental): %v", err)
	}
	if rep2.Before.FreelistCount > 0 && rep2.VacuumAction != "incremental" {
		t.Fatalf("expected incremental vacuum on auto_vacuum=2 with freelist=%d, got %q", rep2.Before.FreelistCount, rep2.VacuumAction)
	}
	if rep2.After.FreelistCount >= rep2.Before.FreelistCount && rep2.Before.FreelistCount > 0 {
		t.Fatalf("incremental vacuum did not reduce freelist: before=%d after=%d", rep2.Before.FreelistCount, rep2.After.FreelistCount)
	}
}

// ---------------------------------------------------------------- P2b: /api/super/memory default slim + /api/super/notebook ETag 304

func TestP2bMemory584FilesPayloadReductionAndNotebookETag(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(base, rel, body string, mod time.Time) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, mod, mod)
	}

	now := time.Now().Truncate(time.Second)
	mustWrite(memDir, "instructions.md", "# Instructions\n- Keep answers concise.\n", now)
	mustWrite(memDir, "notes/index.md", "# Notes Index\n- architecture.md\n", now)
	mustWrite(memDir, "messages.md", "# Recent\n- Shipped v1.\n", now)
	mustWrite(memDir, "okr.md", "# OKR\n- [~] Improve latency\n", now)
	for i := 1; i <= 15; i++ {
		mustWrite(memDir, fmt.Sprintf("tasks/active-%02d.md", i),
			fmt.Sprintf("# Active Task %02d\n- Status: in progress\n%s\n", i, strings.Repeat("Checklist line.\n", 15)),
			now.Add(-time.Duration(i)*time.Minute))
	}
	for i := 1; i <= 65; i++ {
		mustWrite(memDir, fmt.Sprintf("notes/note-%03d.md", i),
			fmt.Sprintf("# Note %03d\n\nSummary for note %03d.\n\n%s\n", i, i, strings.Repeat("Detailed technical note paragraph for testing.\n", 40)),
			now.Add(-time.Duration(i)*time.Hour))
	}
	for i := 1; i <= 500; i++ {
		mustWrite(memDir, fmt.Sprintf("tasks/done/2026-11-task-%03d.md", i),
			fmt.Sprintf("# Done %03d\n\nCompleted cleanly.\n\n%s\n", i, strings.Repeat("Archived execution record line.\n", 42)),
			now.Add(-time.Duration(i)*time.Hour))
	}
	for i := 1; i <= 10; i++ {
		mustWrite(dreamsDir, fmt.Sprintf("2026-12-%02d-0400.md", i),
			fmt.Sprintf("# Dream %02d\n\nConsolidated nightly memory.\n\n%s\n", i, strings.Repeat("Nightly journal details.\n", 45)),
			now.Add(-time.Duration(11-i)*24*time.Hour))
	}

	tFullStart := time.Now()
	fullRec := call(http.MethodGet, "/api/super/memory?full=1", nil)
	fullDur := time.Since(tFullStart)
	if fullRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/memory?full=1 = %d", fullRec.Code)
	}

	tDefStart := time.Now()
	defRec := call(http.MethodGet, "/api/super/memory", nil)
	defDur := time.Since(tDefStart)
	if defRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/memory = %d", defRec.Code)
	}

	tMetaStart := time.Now()
	metaRec := call(http.MethodGet, "/api/super/memory?meta=1", nil)
	metaDur := time.Since(tMetaStart)
	if metaRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/memory?meta=1 = %d", metaRec.Code)
	}

	if defRec.Body.Len()*10 >= fullRec.Body.Len() {
		t.Fatalf("expected >=90%% reduction on default /api/super/memory: full=%dB default=%dB", fullRec.Body.Len(), defRec.Body.Len())
	}
	if gzDef := gzipByteLen(defRec.Body.Bytes()); gzDef >= 8<<10 {
		t.Fatalf("expected default /api/super/memory gzip (%dB) < 8 KiB", gzDef)
	}
	var defSnap struct {
		Files  []memFile `json:"files"`
		Dreams []memFile `json:"dreams"`
	}
	if err := json.Unmarshal(defRec.Body.Bytes(), &defSnap); err != nil {
		t.Fatal(err)
	}
	for _, f := range defSnap.Files {
		if !f.SummaryOnly || f.Text != "" {
			t.Fatalf("default /api/super/memory must omit body for %s: %+v", f.Name, f)
		}
	}
	for _, d := range defSnap.Dreams {
		if !d.SummaryOnly || d.Text != "" {
			t.Fatalf("default /api/super/memory must omit dream body for %s: %+v", d.Name, d)
		}
	}
	if metaRec.Body.Len() > defRec.Body.Len()+64 {
		t.Fatalf("expected ?meta=1 (%dB) parity with default summary (%dB)", metaRec.Body.Len(), defRec.Body.Len())
	}

	t.Logf("P2b /api/super/memory (584 files): ?full=1 %dB (gz %dB, %s) -> default %dB (gz %dB, %s, -%.1f%%) -> ?meta=1 %dB (gz %dB, %s, -%.1f%%)",
		fullRec.Body.Len(), gzipByteLen(fullRec.Body.Bytes()), fullDur.Round(time.Microsecond),
		defRec.Body.Len(), gzipByteLen(defRec.Body.Bytes()), defDur.Round(time.Microsecond),
		float64(fullRec.Body.Len()-defRec.Body.Len())*100/float64(fullRec.Body.Len()),
		metaRec.Body.Len(), gzipByteLen(metaRec.Body.Bytes()), metaDur.Round(time.Microsecond),
		float64(fullRec.Body.Len()-metaRec.Body.Len())*100/float64(fullRec.Body.Len()),
	)

	// /api/super/notebook ETag stability, 304 Not Modified, and invalidation on task edit.
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	getNB := func(inm string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/super/notebook", nil)
		req.Header.Set("Authorization", "Bearer "+sp.s.token)
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	nb1 := getNB("")
	if nb1.Code != http.StatusOK {
		t.Fatalf("GET /api/super/notebook = %d", nb1.Code)
	}
	etag1 := nb1.Header().Get("ETag")
	if etag1 == "" || nb1.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("notebook missing ETag or Cache-Control: etag=%q cc=%q", etag1, nb1.Header().Get("Cache-Control"))
	}
	nb2 := getNB(etag1)
	if nb2.Code != http.StatusNotModified || nb2.Body.Len() != 0 {
		t.Fatalf("notebook matching If-None-Match expected 304 empty body, got %d len=%d", nb2.Code, nb2.Body.Len())
	}
	// Mutating a task file changes notebook ETag and returns 200.
	mustWrite(memDir, "tasks/active-01.md", "# Active Task 01 Updated\n- Status: done soon\n", now.Add(2*time.Second))
	nb3 := getNB(etag1)
	if nb3.Code != http.StatusOK || nb3.Header().Get("ETag") == etag1 {
		t.Fatalf("notebook after mutation expected 200 + new ETag, got %d etag=%q (old=%q)", nb3.Code, nb3.Header().Get("ETag"), etag1)
	}
}

// ---------------------------------------------------------------- Hygiene: FTS5 query escaping

func TestFTS5QueryEscapingAndZeroSyntaxErrors(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	now := time.Now()

	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "Testing AND (parentheses) with alpha 示例机组 and scan_word.py", At: now},
		&Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "Please check title:foo OR NOT NEAR/3 quotes \"hello\" 抽样检测", At: now.Add(time.Minute)},
	)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Verify quoteFTSToken escapes embedded double quotes cleanly.
	if got := quoteFTSToken(`a"b`); got != `"a""b"` {
		t.Fatalf("quoteFTSToken = %q, want %q", got, `"a""b"`)
	}
	// Verify multi-group CJK fallback joins parenthesized groups with explicit AND.
	_, multiGroups := buildFTSQuery("alpha 示例文本 抽样检测")
	fbs := ftsFallbackQueries(multiGroups)
	if len(fbs) != 2 {
		t.Fatalf("expected 2 fallback tiers, got %d", len(fbs))
	}
	if !strings.Contains(fbs[0].query, `"alpha" AND ("示例" AND "例文" AND "文本") AND ("抽样" AND "样检" AND "检测")`) {
		t.Fatalf("AND fallback tier missing explicit AND before parens: %q", fbs[0].query)
	}

	adversarial := []string{
		"AND",
		"OR",
		"NOT",
		"NEAR",
		"NEAR/3",
		"foo AND bar",
		"foo OR (bar NOT baz)",
		"AND (",
		") AND (",
		"(((",
		")))",
		"foo (bar",
		`"unclosed quote`,
		`foo"bar`,
		`"""`,
		"*",
		"**",
		"*foo",
		"foo*",
		"scan_word*",
		"foo-bar*",
		"renderSample*",
		"示例文本*",
		"title:foo",
		"^start",
		"-negate",
		"+plus",
		"a:b:c",
		"alpha 示例文本",
		"示例文本 抽样检测",
		"中文 AND (测试)",
		"示例文本 AND (核对)",
		"()[]{}:;\"'\\",
	}

	for _, q := range adversarial {
		match, groups := buildFTSQuery(q)
		if match != "" {
			var cnt int
			if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH ?`, match).Scan(&cnt); err != nil {
				t.Fatalf("strict FTS5 MATCH failed for q=%q (expr=%q): %v", q, match, err)
			}
		}
		for _, fb := range ftsFallbackQueries(groups) {
			if fb.query == "" {
				continue
			}
			var cnt int
			if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH ?`, fb.query).Scan(&cnt); err != nil {
				t.Fatalf("fallback FTS5 MATCH failed for q=%q (expr=%q): %v", q, fb.query, err)
			}
		}
		// End-to-end HTTP search must also succeed with 200.
		rec := call(http.MethodGet, "/api/super/search?q="+url.QueryEscape(q), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/search?q=%q = %d: %s", q, rec.Code, rec.Body.String())
		}
	}

	// Verify real recall still works on tricky queries containing operators & parens & multi-group CJK fallback!
	if r := searchGET(t, call, "q="+url.QueryEscape("AND (parentheses)")); r.Total != 1 {
		t.Fatalf("expected 1 hit for 'AND (parentheses)', got %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("alpha 示例文本")); r.Total != 1 {
		t.Fatalf("expected 1 hit via multi-group CJK fallback for 'alpha 示例文本', got %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("scan_word*")); r.Total != 1 {
		t.Fatalf("expected 1 hit for multi-token prefix 'scan_word*', got %+v", r)
	}
}

func TestP3AsyncWALCheckpointNonBlockingReentrancyAndShutdown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	sp := &Super{dir: dir, db: db}
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int
	sp.walCheckpointFn = func(time.Time) (string, walCheckpointResult, bool) {
		calls++
		close(started)
		<-release
		return "TRUNCATE", walCheckpointResult{}, true
	}

	now := time.Now()
	t0 := time.Now()
	if ok := sp.startWALCheckpointAsync(now); !ok {
		t.Fatal("first startWALCheckpointAsync must launch background goroutine")
	}
	if elapsed := time.Since(t0); elapsed > 50*time.Millisecond {
		t.Fatalf("startWALCheckpointAsync blocked caller for %v", elapsed)
	}

	<-started
	// Re-entrancy guard rejects overlapping ticks while one checkpoint is running.
	if ok := sp.startWALCheckpointAsync(now.Add(walPassiveInterval)); ok {
		t.Fatal("overlapping startWALCheckpointAsync must be rejected while already running")
	}

	// waitDBMaintenance blocks cleanly until the in-flight WAL checkpoint exits.
	waitDone := make(chan struct{})
	go func() {
		sp.waitDBMaintenance()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("waitDBMaintenance returned before in-flight async WAL checkpoint completed")
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("waitDBMaintenance did not return after async WAL checkpoint finished")
	}
	if sp.walCheckpointRun.Load() {
		t.Fatal("walCheckpointRun must be false after waitDBMaintenance completes")
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 WAL checkpoint invocation, got %d", calls)
	}

	// Mutual exclusion: must skip when nightly/low-peak DB maintenance is running.
	sp.dbMaintRunning.Store(true)
	if ok := sp.startWALCheckpointAsync(now.Add(2 * walPassiveInterval)); ok {
		t.Fatal("startWALCheckpointAsync must skip while dbMaintRunning is true")
	}
	sp.dbMaintRunning.Store(false)
}
