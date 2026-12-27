package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSuperWorkerDetailFullUnslimmedAndHistoryMatch(t *testing.T) {
	resetHistoryForTest(t)
	sup, _, call := newPendingTestEnv(t)
	srv := sup.s
	now := time.Now().UTC().Truncate(time.Second)

	longTask := "Task Goal: " + strings.Repeat("detailed-ended-worker-task-segment-", 25) + "TASK_END_MARKER"
	longReport := "Final Report: " + strings.Repeat("full-unclipped-report-paragraph-", 20) + "REPORT_TAIL_MARKER_2026"
	longErr := "Last Error: " + strings.Repeat("detailed-error-diagnostics-line-", 18) + "ERROR_TAIL_MARKER_2026"
	shortReport := "Short summary ok."

	sup.mu.Lock()
	sup.st.Workers["wk-clipped"] = &Worker{
		Name:       "wk-clipped",
		Kind:       "claude",
		Cwd:        "/tmp/demo-project",
		Task:       longTask,
		LastReport: longReport,
		LastError:  longErr,
		Status:     "gone",
		Ended:      true,
		Stopped:    true,
		Session:    "sess-claude-clipped",
		CreatedAt:  now.Add(-20 * time.Minute),
		ReportAt:   now.Add(-5 * time.Minute),
	}
	sup.st.Workers["wk-short"] = &Worker{
		Name:       "wk-short",
		Kind:       "codex",
		Cwd:        "/tmp/demo-project",
		Task:       "Short task",
		LastReport: shortReport,
		Status:     "done",
		Ended:      true,
		CreatedAt:  now.Add(-15 * time.Minute),
		ReportAt:   now.Add(-4 * time.Minute),
	}
	sup.st.Workers["wk-hist-backfill"] = &Worker{
		Name:       "wk-hist-backfill",
		Kind:       "claude",
		Cwd:        "/tmp/demo-project",
		Task:       "Task with session only in history",
		LastReport: longReport,
		Status:     "done",
		Ended:      true,
		CreatedAt:  now.Add(-10 * time.Minute),
		ReportAt:   now.Add(-2 * time.Minute),
	}
	sup.mu.Unlock()

	srv.remember(&Ended{
		Kind:    "claude",
		Cwd:     "/tmp/demo-project",
		Name:    "wk-clipped",
		Reason:  "stopped",
		Session: "sess-claude-clipped",
		Ended:   now.Add(-4 * time.Minute),
	})
	srv.remember(&Ended{
		Kind:    "claude",
		Cwd:     "/tmp/demo-project",
		Name:    "wk-hist-backfill",
		Reason:  "stopped",
		Session: "sess-backfilled-1",
		Ended:   now.Add(-1 * time.Minute),
	})

	// 1) GET /api/super stays slimmed to 160 runes and marks clipped fields accurately.
	rec := call(http.MethodGet, "/api/super", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view superView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("unmarshal /api/super: %v", err)
	}
	byName := map[string]*Worker{}
	for _, w := range view.Workers {
		byName[w.Name] = w
	}
	clipped := byName["wk-clipped"]
	if clipped == nil {
		t.Fatalf("wk-clipped missing from /api/super")
	}
	if !clipped.LastReportClipped || !clipped.LastErrorClipped {
		t.Fatalf("expected clipped flags true, got report=%v err=%v", clipped.LastReportClipped, clipped.LastErrorClipped)
	}
	if utf8.RuneCountInString(clipped.LastReport) > endedWorkerLastReportMaxRunes+1 || !strings.HasSuffix(clipped.LastReport, "…") {
		t.Fatalf("expected /api/super last_report slimmed to <=%d+1 runes, got len=%d", endedWorkerLastReportMaxRunes, utf8.RuneCountInString(clipped.LastReport))
	}
	if strings.Contains(clipped.LastReport, "REPORT_TAIL_MARKER_2026") {
		t.Fatalf("/api/super must keep slimming ended worker last_report")
	}
	short := byName["wk-short"]
	if short == nil || short.LastReport != shortReport || short.LastReportClipped || short.LastErrorClipped {
		t.Fatalf("short ended worker should not be flagged clipped: %+v", short)
	}

	// 2) GET /api/super/worker/{name} returns full unslimmed task, last_report, last_error, and matching history.
	recDetail := call(http.MethodGet, "/api/super/worker/wk-clipped", nil)
	if recDetail.Code != http.StatusOK {
		t.Fatalf("GET /api/super/worker/wk-clipped status=%d body=%s", recDetail.Code, recDetail.Body.String())
	}
	var detail struct {
		Worker  *Worker `json:"worker"`
		History *Ended  `json:"history"`
	}
	if err := json.Unmarshal(recDetail.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal /api/super/worker: %v", err)
	}
	if detail.Worker == nil {
		t.Fatalf("detail.worker is nil")
	}
	if detail.Worker.Task != longTask || detail.Worker.LastReport != longReport || detail.Worker.LastError != longErr {
		t.Fatalf("detail endpoint must return full unslimmed fields; reportMatch=%v errMatch=%v taskMatch=%v",
			detail.Worker.LastReport == longReport, detail.Worker.LastError == longErr, detail.Worker.Task == longTask)
	}
	if detail.Worker.LastReportClipped || detail.Worker.LastErrorClipped {
		t.Fatalf("detail endpoint must not mark full fields clipped")
	}
	if detail.History == nil || detail.History.Session != "sess-claude-clipped" {
		t.Fatalf("expected matching history entry, got %+v", detail.History)
	}

	// 3) Session backfill from ended_sessions when Worker.Session is empty.
	recBackfill := call(http.MethodGet, "/api/super/worker/wk-hist-backfill", nil)
	if recBackfill.Code != http.StatusOK {
		t.Fatalf("GET /api/super/worker/wk-hist-backfill status=%d body=%s", recBackfill.Code, recBackfill.Body.String())
	}
	var backfill struct {
		Worker  *Worker `json:"worker"`
		History *Ended  `json:"history"`
	}
	if err := json.Unmarshal(recBackfill.Body.Bytes(), &backfill); err != nil {
		t.Fatalf("unmarshal backfill: %v", err)
	}
	if backfill.Worker == nil || backfill.Worker.Session != "sess-backfilled-1" || backfill.History == nil || backfill.History.Session != "sess-backfilled-1" {
		t.Fatalf("expected session backfilled from history, got worker=%+v history=%+v", backfill.Worker, backfill.History)
	}

	// 4) Unknown worker returns 404.
	rec404 := call(http.MethodGet, "/api/super/worker/does-not-exist", nil)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown worker status=%d, want 404", rec404.Code)
	}

	// 5) Underlying store remains unslimmed.
	sup.mu.Lock()
	stored := sup.st.Workers["wk-clipped"]
	sup.mu.Unlock()
	if stored.LastReport != longReport || stored.LastError != longErr {
		t.Fatalf("store must stay lossless")
	}
}

func TestEndedRememberPreservesIDAndClaudeTranscriptLookup(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Now().UTC().Truncate(time.Second)

	tmp := t.TempDir()
	claudeCfg := filepath.Join(tmp, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeCfg)

	realCwd := filepath.Join(tmp, "real-workspace")
	linkCwd := filepath.Join(tmp, "link-workspace")
	if err := os.MkdirAll(realCwd, 0o755); err != nil {
		t.Fatalf("mkdir realCwd: %v", err)
	}
	if err := os.Symlink(realCwd, linkCwd); err != nil {
		t.Fatalf("symlink linkCwd: %v", err)
	}

	sid := "11111111-2222-4333-8444-555555555555"
	projDir := filepath.Join(claudeCfg, "projects", claudeProjectSlug(realCwd))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	jsonlPath := filepath.Join(projDir, sid+".jsonl")
	jsonlBody := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"Audit module status"}}`,
		`{"type":"assistant","timestamp":"2026-12-03T10:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Full Claude transcript body verified."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(jsonlBody), 0o600); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	srv := &Server{home: tmp}

	// 1) remember() preserves the existing history ID when watchEndings deduplicates an archived worker.
	first := &Ended{
		Kind: "claude", Cwd: linkCwd, Name: "audit-mod", Label: "Audit Module",
		Reason: "stopped", Session: sid, Ended: now,
	}
	srv.remember(first)
	origID := first.ID
	if origID == "" {
		t.Fatalf("expected non-empty history ID")
	}
	second := &Ended{
		Kind: "claude", Cwd: realCwd, Name: "audit-mod", Title: "AI Title",
		Session: sid, Ended: now.Add(4 * time.Second),
	}
	srv.remember(second)
	got := srv.findEndedByName("audit-mod")
	if got == nil {
		t.Fatalf("findEndedByName returned nil")
	}
	if got.ID != origID {
		t.Fatalf("remember() churned history ID: got %q, want stable %q", got.ID, origID)
	}
	if got.Label != "Audit Module" || got.Reason != "stopped" || got.Title != "AI Title" {
		t.Fatalf("remember() lost merged metadata: %+v", got)
	}

	// 2) getTranscript resolves Claude JSONL via symlinked cwd and normalized kind.
	for _, kindParam := range []string{"claude", "Claude"} {
		req := httptest.NewRequest(http.MethodGet, "/api/transcript?kind="+kindParam+"&session="+sid+"&cwd="+linkCwd, nil)
		rec := httptest.NewRecorder()
		srv.getTranscript(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("getTranscript(%s) status=%d body=%s", kindParam, rec.Code, rec.Body.String())
		}
		var out struct {
			Messages []*Message `json:"messages"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal transcript: %v", err)
		}
		if len(out.Messages) < 2 || !strings.Contains(out.Messages[len(out.Messages)-1].Text, "Full Claude transcript body verified.") {
			t.Fatalf("unexpected transcript messages: %+v", out.Messages)
		}
	}
}

func TestEndedWorkerDrawerFullReportAndTranscriptUpgrade(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes("function fetchWdWorkerDetail(") &&
      src.includes("function makeWorkerTranscriptTarget(") &&
      src.includes("/api/super/worker/"),
    name + " must include on-demand full worker detail and direct session transcript support",
  );
}

function createHarness() {
  const byId = new Map();
  const makeClassList = (el) => ({
    _set: new Set(),
    add(...cs) { cs.forEach((c) => c && this._set.add(c)); el._syncClass(); },
    remove(...cs) { cs.forEach((c) => this._set.delete(c)); el._syncClass(); },
    toggle(c, force) {
      const on = force === undefined ? !this._set.has(c) : !!force;
      if (on) this._set.add(c); else this._set.delete(c);
      el._syncClass();
      return on;
    },
    contains(c) { return this._set.has(c); },
  });
  const makeEl = (id = "", tag = "DIV") => {
    const el = {
      id, tagName: tag, hidden: false, style: { setProperty(k, v) { this[k] = v; }, removeProperty(k) { delete this[k]; } },
      dataset: {}, attrs: {}, children: [], _innerHTML: "", _textContent: "",
      _listeners: new Map(), _className: "",
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetHeight: 400, offsetWidth: 480,
      get className() { return this._className; },
      set className(v) {
        this._className = String(v || "");
        this.classList._set = new Set(this._className.split(/\s+/).filter(Boolean));
      },
      _syncClass() { this._className = [...this.classList._set].join(" "); },
      get innerHTML() {
        const childHtml = this.children.map((c) => (typeof c === "string" ? c : (c.innerHTML || c.textContent || ""))).join("");
        return this._innerHTML + childHtml;
      },
      set innerHTML(v) { this._innerHTML = String(v ?? ""); this.children = []; },
      get textContent() { return this._textContent; },
      set textContent(v) { this._textContent = String(v ?? ""); },
      get childElementCount() { return this._innerHTML ? 1 : 0; },
      setAttribute(k, v) { this.attrs[k] = String(v); if (k === "href") this.href = String(v); },
      getAttribute(k) { return this.attrs[k] ?? null; },
      removeAttribute(k) { delete this.attrs[k]; },
      addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); },
      removeEventListener() {},
      contains() { return false; },
      closest() { return null; },
      appendChild(c) { this.children.push(c); if (c && typeof c === "object") c.parentElement = this; return c; },
      append(...cs) { cs.forEach((c) => this.appendChild(c)); },
      prepend(...cs) { cs.reverse().forEach((c) => { this.children.unshift(c); if (c && typeof c === "object") c.parentElement = this; }); },
      insertBefore(c) { return this.appendChild(c); },
      removeChild(c) { this.children = this.children.filter((x) => x !== c); return c; },
      replaceChildren(...cs) { this.children = []; this.append(...cs); },
      remove() { if (this.parentElement) this.parentElement.removeChild(this); },
      after() {}, before() {},
      matches() { return false; },
      get firstElementChild() { return this.children[0] || null; },
      get lastElementChild() { return this.children[this.children.length - 1] || null; },
      querySelector(sel) {
        if (this.id === "wd-thread") {
          if (sel === ".thread-skel") return this._innerHTML.includes("thread-skel") ? {} : null;
          if (sel === ".msg.assistant") return this._innerHTML.includes("msg assistant") ? {} : null;
          if (sel === ".wd-startup-note") return this._innerHTML.includes("wd-startup-note") ? {} : null;
          if (sel.includes("is-task-fold")) return this._innerHTML.includes("is-task-fold") ? {} : null;
          return null;
        }
        if (sel.startsWith("#")) return getEl(sel);
        return makeEl("");
      },
      querySelectorAll() { return []; },
      scrollTo() {},
      scrollIntoView() {},
      getBoundingClientRect() { return { top: 0, bottom: 400, left: 0, right: 480, width: 480, height: 400 }; },
      focus() {}, blur() {},
    };
    el.classList = makeClassList(el);
    if (id) byId.set(id, el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  };
  const getEl = (sel) => {
    if (sel.startsWith("#")) {
      const id = sel.slice(1);
      if (!byId.has(id)) {
        const el = makeEl(id);
        el.parentElement = makeEl(id + ":p");
      }
      return byId.get(id);
    }
    return makeEl("");
  };
  const doc = {
    hidden: false, visibilityState: "visible", activeElement: null,
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    getElementById: (id) => byId.get(id) || makeEl(id),
    querySelector: (sel) => getEl(sel),
    querySelectorAll: () => [],
    createElement: (tag) => {
      const el = makeEl("", String(tag || "DIV").toUpperCase());
      if (String(tag || "").toLowerCase() === "template") {
        Object.defineProperty(el, "content", {
          get() {
            const child = makeEl("", "DIV");
            child.innerHTML = el._innerHTML;
            return { firstElementChild: child, children: [child] };
          },
        });
      }
      return el;
    },
    createDocumentFragment: () => makeEl("", "FRAG"),
    addEventListener() {}, removeEventListener() {},
    hasFocus: () => true,
  };
  const wdDrawer = getEl("#worker-drawer");
  wdDrawer.hidden = true;
  for (const s of ["#wd-thread", "#wd-popout", "#wd-mp-popout", "#wd-title", "#wd-status", "#wd-summary", "#wd-summary-text", "#wd-live", "#wd-gone", "#wd-peek-note", "#wd-composer", "#wd-interject-btn", "#wd-interrupt", "#wd-stop-session", "#app", "#super-thread"]) {
    getEl(s);
  }

  let nowMs = 1000;
  let timerSeq = 1;
  const timers = new Map();
  let fetchCalls = [];
  let fetchHandler = async () => mkResp({ ok: true });
  const mkResp = (body, status = 200) => ({
    ok: status >= 200 && status < 300,
    status,
    headers: { get: () => "application/json" },
    json: async () => body,
    text: async () => JSON.stringify(body),
  });

  const ctx = {
    window: null, self: null, globalThis: null, document: doc, Element: Object, Node: { ELEMENT_NODE: 1 },
    location: { href: "http://localhost/#/calico", hash: "#/calico", origin: "http://localhost", pathname: "/", search: "", protocol: "http:" },
    history: { replaceState() {}, pushState() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", userAgent: "Desktop", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, width: 1440, offsetTop: 0, addEventListener() {}, removeEventListener() {} },
    devicePixelRatio: 2,
    CSS: { escape: (s) => String(s), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "ended-wk-uuid" },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => {
      const s = String(q || "");
      const minM = /min-width:\s*(\d+)px/.exec(s);
      const maxM = /max-width:\s*(\d+)px/.exec(s);
      const matches = (minM ? 1440 >= Number(minM[1]) : true) && (maxM ? 1440 <= Number(maxM[1]) : true) && !s.includes("prefers-reduced-motion");
      return { matches: (minM || maxM) ? matches : false, addEventListener() {}, removeEventListener() {} };
    },
    getComputedStyle: () => ({ overflowY: "auto", display: "block", paddingTop: "0px", getPropertyValue: () => "" }),
    performance: { now: () => nowMs },
    Date, Math, JSON, Number, String, Boolean, Array, Object, Map, Set, RegExp, Error, Promise, URLSearchParams, URL,
    encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(nowMs += 16); return 1; },
    cancelAnimationFrame() {},
    queueMicrotask: (fn) => Promise.resolve().then(fn),
    fetch: (url, opts) => { fetchCalls.push(String(url || "")); return fetchHandler(String(url || ""), opts || {}); },
    EventSource: class { addEventListener() {} close() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Event: class { constructor(t) { this.type = t; } },
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const exportHook = [
    "window.__test = {",
    "  openWorkerDrawer, closeWorkerDrawer, syncWorkerDrawerMeta, loadHistory, resolveWorkerContext,",
    "  getHist: () => hist,",
    "  setState: (s) => { state = s; },",
    "  setSup: (s) => { sup = normSup(s); },",
    "  setHist: (h) => { hist = h; },",
    "  setView: (v) => { view = v; },",
    "  quietOnboarding: () => { onb.loadState = 'fail'; onb.fetchSeq += 1; },",
    "};",
  ].join("\n");
  const marker = "  boot();\n})();";
  const cut = appSrc.indexOf(marker);
  assert.ok(cut > 0, "boot marker present");
  vm.runInContext(appSrc.slice(0, cut) + exportHook + "\n})();", ctx, { filename: "web/app.js" });
  ctx.CalicoI18n.setLang("zh-CN", { persist: false });

  const flushMicrotasks = async (rounds = 4) => {
    for (let i = 0; i < rounds; i++) await new Promise((r) => setImmediate(r));
  };
  return {
    T: ctx.__test,
    getEl,
    mkResp,
    setFetch: (fn) => { fetchHandler = fn; },
    getFetchCalls: () => fetchCalls.slice(),
    clearFetchCalls: () => { fetchCalls = []; },
    flushMicrotasks,
  };
}

const CLIPPED_240 = "Summary prefix: " + "a".repeat(224) + "…";
const FULL_REPORT = "Summary prefix: " + "a".repeat(260) + " FULL_REPORT_TAIL_VERIFIED";
const CLIPPED_ERR = "Error prefix: " + "e".repeat(226) + "…";
const FULL_ERR = "Error prefix: " + "e".repeat(260) + " FULL_ERROR_TAIL_VERIFIED";

(async () => {
  // ─── Case 1: Ended Claude worker with supW.session loads full transcript immediately even when hist is empty (just stopped or evicted past 200) ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "wk-claude-evicted",
        kind: "claude",
        cwd: "/tmp/proj",
        status: "gone",
        ended: true,
        session: "sess-claude-evicted",
        last_report: CLIPPED_240,
        last_report_clipped: true,
      }],
      entries: [],
    });
    let resolveHist;
    H.setFetch((u) => {
      if (u.includes("/api/history")) return new Promise((res) => { resolveHist = res; });
      if (u.includes("/api/transcript") && u.includes("sess-claude-evicted")) {
        return Promise.resolve(H.mkResp({
          messages: [
            { kind: "user", turn_id: "t1", text: "Run audit" },
            { kind: "assistant", turn_id: "t1", phase: "final", text: "FULL_CLAUDE_CONVERSATION_BODY" },
          ],
          earlier: 0,
        }));
      }
      return Promise.resolve(H.mkResp({ ok: true }));
    });
    H.T.openWorkerDrawer({ worker: "wk-claude-evicted", immediate: true });
    await H.flushMicrotasks();
    const th = H.getEl("#wd-thread");
    assert.ok(th.innerHTML.includes("FULL_CLAUDE_CONVERSATION_BODY"), "must load full transcript directly via supW.session without waiting for /api/history");
    assert.equal(th.innerHTML.includes(CLIPPED_240), false, "must never render 240-rune clipped last_report when transcript is available");
    assert.equal(H.getFetchCalls().filter((u) => u.includes("/api/super/worker/")).length, 0, "no redundant worker detail call when transcript succeeds");

    // Background /api/history resolves later: popout link activates without re-fetching transcript.
    resolveHist(H.mkResp({
      stream: "hist-a", revision: 1,
      sessions: [{ id: "h-cl-1", name: "wk-claude-evicted", kind: "claude", session: "sess-claude-evicted", cwd: "/tmp/proj", ended: "2026-12-03T10:00:00Z" }],
    }));
    await H.flushMicrotasks();
    assert.equal(H.getEl("#wd-popout").hidden, false, "popout link appears once history catches up");
    assert.equal(H.getFetchCalls().filter((u) => u.includes("/api/transcript")).length, 1, "transcript fetched only once");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 2: Reused worker name prefers current supW.session over older hist entry ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([
      { id: "h-old-run", name: "audit-worker", kind: "claude", session: "sess-old-run", cwd: "/tmp/proj", ended: "2026-12-01T00:00:00Z" },
    ]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "audit-worker",
        kind: "claude",
        cwd: "/tmp/proj",
        status: "gone",
        ended: true,
        created_at: "2026-12-03T10:00:00Z",
        session: "sess-new-run",
        last_report: CLIPPED_240,
        last_report_clipped: true,
      }],
      entries: [],
    });
    H.setFetch((u) => {
      if (u.includes("/api/transcript") && u.includes("sess-new-run")) {
        return Promise.resolve(H.mkResp({ messages: [{ kind: "assistant", text: "NEW_RUN_TRANSCRIPT" }], earlier: 0 }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "audit-worker", immediate: true });
    await H.flushMicrotasks();
    const txCalls = H.getFetchCalls().filter((u) => u.includes("/api/transcript"));
    assert.ok(txCalls.some((u) => u.includes("sess-new-run")), "must request current supW.session");
    assert.equal(txCalls.some((u) => u.includes("sess-old-run")), false, "must NOT bind to stale older hist run");
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("NEW_RUN_TRANSCRIPT"), "renders new run transcript");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 3: Transcript 404 fallback fetches full unclipped last_report + last_error on demand ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([
      { id: "h-gone-file", name: "wk-404", kind: "claude", session: "sess-missing-disk", cwd: "/tmp/proj", ended: "2026-12-03T10:00:00Z" },
    ]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "wk-404",
        kind: "claude",
        cwd: "/tmp/proj",
        status: "gone",
        ended: true,
        session: "sess-missing-disk",
        last_report: CLIPPED_240,
        last_report_clipped: true,
        last_error: CLIPPED_ERR,
        last_error_clipped: true,
        report_at: "2026-12-03T10:00:00Z",
      }],
      entries: [],
    });
    H.setFetch((u) => {
      if (u.includes("/api/transcript")) return Promise.resolve(H.mkResp({ error: "transcript not found" }, 404));
      if (u.includes("/api/super/worker/wk-404")) {
        return Promise.resolve(H.mkResp({
          worker: {
            name: "wk-404", kind: "claude", cwd: "/tmp/proj", status: "gone", ended: true,
            session: "sess-missing-disk", last_report: FULL_REPORT, last_error: FULL_ERR,
          },
        }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "wk-404", immediate: true });
    await H.flushMicrotasks(12);
    const th = H.getEl("#wd-thread");
    assert.ok(th.innerHTML.includes("FULL_REPORT_TAIL_VERIFIED"), "404 fallback must render full unclipped last_report");
    assert.ok(th.innerHTML.includes("FULL_ERROR_TAIL_VERIFIED"), "404 fallback must render full unclipped last_error");
    assert.equal(th.innerHTML.includes(CLIPPED_240), false, "404 fallback must never display 240-rune clipped text");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 4: No transcript anywhere + clipped last_report (with slow /api/history) renders full report fast and quietly upgrades if history later appears ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "wk-no-tx-clipped",
        kind: "claude",
        cwd: "/tmp/proj",
        status: "done",
        ended: true,
        last_report: CLIPPED_240,
        last_report_clipped: true,
        report_at: "2026-12-03T10:05:00Z",
      }],
      entries: [],
    });
    let resolveSlowHist;
    H.setFetch((u) => {
      if (u.includes("/api/history")) return new Promise((res) => { resolveSlowHist = res; });
      if (u.includes("/api/super/worker/wk-no-tx-clipped")) {
        return Promise.resolve(H.mkResp({
          worker: { name: "wk-no-tx-clipped", kind: "claude", status: "done", ended: true, last_report: FULL_REPORT },
        }));
      }
      if (u.includes("/api/transcript") && u.includes("sess-from-slow-hist")) {
        return Promise.resolve(H.mkResp({ messages: [{ kind: "assistant", text: "UPGRADED_FROM_SLOW_HIST" }], earlier: 0 }));
      }
      return Promise.resolve(H.mkResp({ ok: true }));
    });
    H.T.openWorkerDrawer({ worker: "wk-no-tx-clipped", immediate: true });
    const th = H.getEl("#wd-thread");
    assert.equal(th.innerHTML.includes(CLIPPED_240), false, "clipped 240-rune report must never flash before full detail arrives");
    await H.flushMicrotasks(10);
    assert.ok(th.innerHTML.includes("FULL_REPORT_TAIL_VERIFIED"), "renders full unclipped report immediately without blocking on slow /api/history");
    assert.equal(H.getFetchCalls().filter((u) => u.includes("/api/history")).length, 1, "fires /api/history only once");

    resolveSlowHist(H.mkResp({
      stream: "hist-a", revision: 1,
      sessions: [{ id: "h-slow-2", name: "wk-no-tx-clipped", kind: "claude", session: "sess-from-slow-hist", cwd: "/tmp/proj", ended: "2026-12-03T10:06:00Z" }],
    }));
    await H.flushMicrotasks(12);
    assert.ok(th.innerHTML.includes("UPGRADED_FROM_SLOW_HIST"), "quietly upgrades to full transcript when slow /api/history resolves");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 4b: Ended failed worker with empty last_report and clipped last_error renders full last_error ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "wk-err-only",
        kind: "codex",
        cwd: "/tmp/proj",
        status: "failed",
        ended: true,
        last_report: "",
        last_error: CLIPPED_ERR,
        last_error_clipped: true,
      }],
      entries: [],
    });
    H.setFetch((u) => {
      if (u.includes("/api/super/worker/wk-err-only")) {
        return Promise.resolve(H.mkResp({
          worker: { name: "wk-err-only", kind: "codex", status: "failed", ended: true, last_report: "", last_error: FULL_ERR },
        }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "wk-err-only", immediate: true });
    await H.flushMicrotasks(12);
    const th = H.getEl("#wd-thread");
    assert.ok(th.innerHTML.includes("FULL_ERROR_TAIL_VERIFIED"), "failed worker without transcript renders full unclipped last_error");
    assert.equal(th.innerHTML.includes(CLIPPED_ERR), false, "must never display clipped last_error");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 5: Empty 200 transcript ({messages:[]}) falls back to full unclipped last_report ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([
      { id: "h-empty", name: "wk-empty-tx", kind: "claude", session: "sess-empty", cwd: "/tmp/proj", ended: "2026-12-03T10:10:00Z" },
    ]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "wk-empty-tx",
        kind: "claude",
        cwd: "/tmp/proj",
        status: "done",
        ended: true,
        session: "sess-empty",
        last_report: CLIPPED_240,
        last_report_clipped: true,
      }],
      entries: [],
    });
    H.setFetch((u) => {
      if (u.includes("/api/transcript")) return Promise.resolve(H.mkResp({ messages: [], earlier: 0 }));
      if (u.includes("/api/super/worker/wk-empty-tx")) {
        return Promise.resolve(H.mkResp({
          worker: { name: "wk-empty-tx", kind: "claude", status: "done", ended: true, session: "sess-empty", last_report: FULL_REPORT },
        }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "wk-empty-tx", immediate: true });
    await H.flushMicrotasks(12);
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("FULL_REPORT_TAIL_VERIFIED"), "empty transcript falls back to full unclipped report");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 6: Open drawer on fallback upgrades seamlessly when SSE delivers supW.session ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setHist([]);
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-late-sess", kind: "claude", cwd: "/tmp/proj", status: "gone", ended: true, last_report: "Done short." }],
      entries: [],
    });
    H.setFetch((u) => {
      if (u.includes("/api/transcript") && u.includes("sess-late-sse")) {
        return Promise.resolve(H.mkResp({ messages: [{ kind: "assistant", text: "SSE_UPGRADED_TRANSCRIPT" }], earlier: 0 }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "wk-late-sess", immediate: true });
    await H.flushMicrotasks(8);
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("Done short."));

    // SSE pushes supW with newly captured session ID.
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-late-sess", kind: "claude", cwd: "/tmp/proj", status: "gone", ended: true, session: "sess-late-sse", last_report: "Done short." }],
      entries: [],
    });
    H.T.syncWorkerDrawerMeta();
    await H.flushMicrotasks(10);
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("SSE_UPGRADED_TRANSCRIPT"), "syncWorkerDrawerMeta upgrades open fallback drawer once supW.session lands");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 7: loadHistory() deduplicates concurrent calls by default & force-refresh guards stale responses ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    let callIdx = 0;
    let resolveFirst, resolveSecond;
    H.setFetch((u) => {
      if (u.includes("/api/history")) {
        callIdx++;
        if (callIdx === 1) return new Promise((r) => { resolveFirst = r; });
        return new Promise((r) => { resolveSecond = r; });
      }
      return Promise.resolve(H.mkResp({ ok: true }));
    });
    // Default concurrent calls share the single in-flight request (like loadExternal).
    const p1 = H.T.loadHistory();
    const p1Dup = H.T.loadHistory();
    assert.equal(callIdx, 1, "concurrent loadHistory() calls must share one in-flight fetch");
    assert.equal(p1, p1Dup, "concurrent loadHistory() must return the same in-flight promise");
    // Forced concurrent refresh still preserves sequence ordering so stale first response never clobbers newer hist.
    const p2 = H.T.loadHistory({ force: true });
    assert.equal(callIdx, 2, "forced loadHistory({ force: true }) starts a fresh request");
    resolveSecond(H.mkResp({ stream: "hist-a", revision: 2, sessions: [{ id: "h-fresh", name: "wk-new", kind: "claude", session: "s-fresh", cwd: "/tmp" }] }));
    await p2;
    assert.equal(H.T.getHist().length, 1);
    assert.equal(H.T.getHist()[0].id, "h-fresh");
    resolveFirst(H.mkResp({ stream: "hist-a", revision: 1, sessions: [] }));
    await p1;
    assert.equal(H.T.getHist().length, 1, "stale older loadHistory() response must not clobber newer hist");
    assert.equal(H.T.getHist()[0].id, "h-fresh");
  }

  // ─── Case 8: >12h archive-only Calico worker opens in read-only drawer without supW or #/h/... popout ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, workers: [], entries: [] });
    H.T.setHist([
      {
        id: "h-ancient-1", name: "db-migrate", label: "数据库分库迁移", created_by: "calico",
        kind: "claude", model: "opus", effort: "high", session: "sess-ancient-1",
        cwd: "/tmp/db-repo", ended: "2026-12-01T08:00:00Z",
      },
    ]);
    H.setFetch((u) => {
      if (u.includes("/api/transcript") && u.includes("sess-ancient-1")) {
        return Promise.resolve(H.mkResp({
          messages: [
            { kind: "user", turn_id: "t1", text: "Migrate shard tables" },
            { kind: "assistant", turn_id: "t1", phase: "final", text: "ANCIENT_ARCHIVE_TRANSCRIPT_OK" },
          ],
          earlier: 0,
        }));
      }
      return Promise.resolve(H.mkResp({ ok: true }));
    });
    H.T.openWorkerDrawer({ worker: "db-migrate", histId: "h-ancient-1", archiveOnly: true, immediate: true });
    await H.flushMicrotasks();
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("ANCIENT_ARCHIVE_TRANSCRIPT_OK"), "archive-only worker renders full transcript via /api/transcript");
    assert.equal(H.getEl("#wd-title").textContent, "数据库分库迁移", "drawer header uses archived worker label");
    assert.ok(H.getEl("#wd-status").innerHTML.includes("已归档"), "drawer status shows Archived label for archive-only run");
    assert.equal(H.getEl("#wd-peek-note").textContent, "任务已结束 · 只读记录", "drawer footer stays read-only");
    assert.equal(H.getEl("#wd-composer").hidden, true, "archive-only drawer hides composer");
    assert.equal(H.getEl("#wd-interject-btn").hidden, true, "archive-only drawer hides interject button");
    assert.equal(H.getEl("#wd-mp-popout").hidden, true, "archive-only drawer hides #/h/... popout link");
    assert.equal(H.getEl("#wd-popout").hidden, true, "archive-only drawer hides inline popout link");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 9: Earlier archived run of a currently LIVE same-name worker stays isolated & never leaks live report on 404 ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({
      agents: [{ pane_id: "w9:p1", name: "audit-worker", label: "当前运行中审计", kind: "claude", is_agent: true, status: "working", cwd: "/tmp/proj" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{
        name: "audit-worker", label: "当前运行中审计", pane_id: "w9:p1", kind: "claude",
        cwd: "/tmp/proj", status: "working", ended: false, session: "sess-live-run",
        last_report: "LIVE_RUN_SECRET_REPORT",
      }],
      entries: [],
    });
    H.T.setHist([
      {
        id: "h-old-audit", name: "audit-worker", label: "上周审计归档", created_by: "calico",
        kind: "claude", session: "sess-old-audit", cwd: "/tmp/proj", ended: "2026-12-01T00:00:00Z",
      },
    ]);
    H.setFetch((u) => {
      if (u.includes("/api/transcript") && u.includes("sess-old-audit")) {
        return Promise.resolve(H.mkResp({ error: "transcript not found" }, 404));
      }
      if (u.includes("/api/super/worker/audit-worker")) {
        return Promise.resolve(H.mkResp({
          worker: {
            name: "audit-worker", kind: "claude", cwd: "/tmp/proj", status: "working", ended: false,
            session: "sess-live-run", last_report: "LIVE_RUN_SECRET_REPORT",
          },
        }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "audit-worker", histId: "h-old-audit", archiveOnly: true, immediate: true });
    await H.flushMicrotasks(12);
    const ctxNow = H.T.resolveWorkerContext();
    assert.equal(ctxNow.livePaneId, "", "archive-only open must NOT attach to live pane of same name");
    assert.equal(ctxNow.supW, null, "archive-only open must NOT bind to mismatched live supW");
    assert.equal(H.getEl("#wd-title").textContent, "上周审计归档", "uses archived run title, not live worker label");
    assert.equal(H.getEl("#wd-thread").innerHTML.includes("LIVE_RUN_SECRET_REPORT"), false, "404 fallback must NEVER leak newer/live run report when sessions mismatch");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 10: >12h un-reused archive-only worker still falls back to /api/super/worker when session matches ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, workers: [], entries: [] });
    H.T.setHist([
      {
        id: "h-ancient-404", name: "old-report-only", label: "旧任务兜底报告", created_by: "calico",
        kind: "claude", session: "sess-ancient-404", cwd: "/tmp/proj", ended: "2026-12-01T00:00:00Z",
      },
    ]);
    H.setFetch((u) => {
      if (u.includes("/api/transcript") && u.includes("sess-ancient-404")) {
        return Promise.resolve(H.mkResp({ error: "transcript not found" }, 404));
      }
      if (u.includes("/api/super/worker/old-report-only")) {
        return Promise.resolve(H.mkResp({
          worker: {
            name: "old-report-only", kind: "claude", cwd: "/tmp/proj", status: "done", ended: true,
            session: "sess-ancient-404", last_report: "ANCIENT_MATCHED_SESSION_REPORT",
          },
        }));
      }
      return Promise.resolve(H.mkResp({ sessions: [] }));
    });
    H.T.openWorkerDrawer({ worker: "old-report-only", histId: "h-ancient-404", archiveOnly: true, immediate: true });
    await H.flushMicrotasks(12);
    assert.ok(H.getEl("#wd-thread").innerHTML.includes("ANCIENT_MATCHED_SESSION_REPORT"), ">12h archive-only worker with matching backend session renders full fallback report on 404");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  console.log("ALL_ENDED_WORKER_REPORT_TESTS_OK");
})();
`

	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("ended worker drawer regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_ENDED_WORKER_REPORT_TESTS_OK") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
