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
)

func TestCleanTitleRejectsBridgeAndPathTitles(t *testing.T) {
	t.Parallel()

	dirty := []string{
		"/usr/local/bin/calico _bridge cursor --model sonnet",
		"/data/home/alice/.local/bin/calico _bridge custom-acp --name wk-1",
		"data00/home/alice/.local/bin/calico _bridge custom-acp --na …",
		"calico _bridge doubao",
		"⠋ /home/alice/.local/bin/calico _bridge pi",
		"home/alice/.local/bin/calico _br …",
		"data00/home/alice/.local/bin/calico …",
		"/Users/alice/work/calico",
		"~/projects/calico",
		"Users/alice/.local/bin/agent --flag",
		"/home/alice/workspace/repo --mode fast",
	}
	for _, in := range dirty {
		if got := cleanTitle(in); got != "" {
			t.Errorf("cleanTitle(%q) = %q, want empty", in, got)
		}
		if !isDirtyTerminalTitle(in) {
			t.Errorf("isDirtyTerminalTitle(%q) = false, want true", in)
		}
	}

	if !isBridgeTerminalTitle("data00/home/alice/.local/bin/calico _br…") {
		t.Errorf("expected clipped calico _bridge title to match isBridgeTerminalTitle")
	}
	if isBridgeTerminalTitle("calico list") {
		t.Errorf("expected non-bridge calico command not to match isBridgeTerminalTitle")
	}

	clean := []struct {
		in, want string
	}{
		{"⠋ Fix login flow", "Fix login flow"},
		{"修复分页边界条件", "修复分页边界条件"},
		{"Fix internal/calico/history.go", "Fix internal/calico/history.go"},
		{"internal/calico/history.go bugfix", "internal/calico/history.go bugfix"},
		{"https://github.com/org/repo", "https://github.com/org/repo"},
		{"/api/transcript bug", "api/transcript bug"},
		{"✳ Debug /api/health timeout", "Debug /api/health timeout"},
	}
	for _, tc := range clean {
		if got := cleanTitle(tc.in); got != tc.want {
			t.Errorf("cleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if isDirtyTerminalTitle(tc.in) {
			t.Errorf("isDirtyTerminalTitle(%q) = true, want false", tc.in)
		}
	}
}

func TestHistorySelfHealsDirtyTitlesAndProtectsMerge(t *testing.T) {
	resetHistoryForTest(t)

	dbPath := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	now := time.Now().UTC().Truncate(time.Second)
	wkJSON, _ := json.Marshal(&Worker{
		Name:      "wk-backfill",
		Label:     "回填中文标签",
		Kind:      "custom-acp",
		Cwd:       "/tmp/project",
		Task:      "backfill test",
		CreatedAt: now.Add(-10 * time.Minute),
		Ended:     true,
		Status:    "gone",
	})
	if _, err := db.Exec(`INSERT INTO workers(name, created_at, label, data) VALUES(?, ?, ?, ?)`,
		"wk-backfill", now.Unix(), "回填中文标签", string(wkJSON)); err != nil {
		t.Fatalf("insert worker: %v", err)
	}

	longCleanTitle := "【调研】对照长运行会话设计盲审轮换与记忆分层边界核查（保留完整标题不截断）"
	dirtyTitle := "data00/home/alice/.local/bin/calico _bridge custom-acp --na …"
	seeded := []*Ended{
		{
			ID: "h-labeled", Kind: "custom-acp", Cwd: "/tmp/project",
			Title: dirtyTitle, Name: "wk-labeled", Label: "修复导出脚本",
			Reason: "stopped", Session: "sess-1", Ended: now,
		},
		{
			ID: "h-backfill", Kind: "custom-acp", Cwd: "/tmp/project",
			Title: dirtyTitle, Name: "wk-backfill", Label: "",
			Reason: "stopped", Session: "sess-2", Ended: now.Add(-time.Minute),
		},
		{
			ID: "h-orphan", Kind: "custom-acp", Cwd: "/tmp/project",
			Title: dirtyTitle, Name: "wk-orphan", Label: "",
			Reason: "stopped", Session: "sess-3", Ended: now.Add(-2 * time.Minute),
		},
		{
			ID: "h-clean", Kind: "agy", Cwd: "/tmp/project",
			Title: longCleanTitle, Name: "wk-clean", Label: "长标题任务",
			Reason: "stopped", Session: "sess-4", Ended: now.Add(-3 * time.Minute),
		},
	}
	rawSeed, _ := json.Marshal(seeded)
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('ended_sessions',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(rawSeed)); err != nil {
		t.Fatalf("seed ended_sessions: %v", err)
	}

	srv := &Server{sup: &Super{db: db}}

	// 1) loadHistory auto-heals dirty titles and persists cleaned JSON back to SQLite.
	got1 := srv.findEndedByName("wk-labeled")
	if got1 == nil || got1.Title != "修复导出脚本" || got1.Label != "修复导出脚本" {
		t.Fatalf("labeled dirty ended not healed: %+v", got1)
	}
	got2 := srv.findEndedByName("wk-backfill")
	if got2 == nil || got2.Title != "回填中文标签" || got2.Label != "回填中文标签" {
		t.Fatalf("unlabeled dirty ended not backfilled from workers: %+v", got2)
	}
	got3 := srv.findEndedByName("wk-orphan")
	if got3 == nil || got3.Title != "" {
		t.Fatalf("orphan dirty ended title not cleared: %+v", got3)
	}
	got4 := srv.findEndedByName("wk-clean")
	if got4 == nil || got4.Title != longCleanTitle {
		t.Fatalf("clean long title must remain untouched: %+v", got4)
	}

	var persisted string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k='ended_sessions'`).Scan(&persisted); err != nil {
		t.Fatalf("read persisted ended_sessions: %v", err)
	}
	if strings.Contains(persisted, "_bridge") || strings.Contains(persisted, "data00/home") {
		t.Fatalf("persisted ended_sessions still contains dirty bridge title: %s", persisted)
	}

	// 2) Late remember() with a dirty bridge title must never overwrite an existing clean title/label.
	origID := got1.ID
	srv.remember(&Ended{
		Kind:    "custom-acp",
		Cwd:     "/tmp/project",
		Title:   "/data/home/alice/.local/bin/calico _bridge custom-acp --name wk-labeled",
		Name:    "wk-labeled",
		Session: "sess-1",
		Ended:   now.Add(5 * time.Second),
	})
	after := srv.findEndedByName("wk-labeled")
	if after == nil || after.ID != origID || after.Title != "修复导出脚本" || after.Label != "修复导出脚本" || after.Reason != "stopped" {
		t.Fatalf("remember() allowed dirty bridge title to clobber clean metadata: %+v", after)
	}

	// 3) mergeEndedMeta ignores dirty prev.Title and falls back to clean Label.
	dst := &Ended{Title: dirtyTitle}
	prev := &Ended{Title: dirtyTitle, Label: "干净标签"}
	mergeEndedMeta(dst, prev)
	if dst.Title != "干净标签" || dst.Label != "干净标签" {
		t.Fatalf("mergeEndedMeta did not heal dirty titles via label: %+v", dst)
	}
}

func TestGetTranscriptSettlesRunningToolsOnEndedSession(t *testing.T) {
	tmp := t.TempDir()
	claudeCfg := filepath.Join(tmp, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeCfg)

	cwd := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatalf("mkdir cwd: %v", err)
	}

	// 1) Claude transcript with one finished tool and one dangling mid-execution tool.
	claudeSID := "22222222-3333-4444-8555-666666666666"
	projDir := filepath.Join(claudeCfg, "projects", claudeProjectSlug(cwd))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	claudeLog := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"Run tests and check logs"}}`,
		`{"type":"assistant","timestamp":"2026-12-03T10:00:01Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tool-done","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","timestamp":"2026-12-03T10:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-done","content":"PASS"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-03T10:00:05Z","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"tool-dangling","name":"Bash","input":{"command":"sleep 3600"}}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, claudeSID+".jsonl"), []byte(claudeLog), 0o600); err != nil {
		t.Fatalf("write claude log: %v", err)
	}

	srv := &Server{home: tmp}
	req := httptest.NewRequest(http.MethodGet, "/api/transcript?kind=claude&session="+claudeSID+"&cwd="+cwd, nil)
	rec := httptest.NewRecorder()
	srv.getTranscript(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("getTranscript(claude) status=%d body=%s", rec.Code, rec.Body.String())
	}
	var claudeOut struct {
		Messages []*Message `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &claudeOut); err != nil {
		t.Fatalf("unmarshal claude transcript: %v", err)
	}
	var doneTool, danglingTool *Message
	for _, m := range claudeOut.Messages {
		if m.StepID == "tool:tool-done" {
			doneTool = m
		}
		if m.StepID == "tool:tool-dangling" {
			danglingTool = m
		}
	}
	if doneTool == nil || doneTool.Status != "done" {
		t.Fatalf("completed tool should remain done, got %+v", doneTool)
	}
	if danglingTool == nil || danglingTool.Status != "interrupted" {
		t.Fatalf("dangling running tool must settle to interrupted, got %+v", danglingTool)
	}

	// 2) ACP bridge transcript with a dangling thought_chunk and dangling in_progress tool.
	acpSID := "acp-ended-1"
	acpDir := srv.bridgeTranscriptDir("cursor")
	if err := os.MkdirAll(acpDir, 0o755); err != nil {
		t.Fatalf("mkdir acpDir: %v", err)
	}
	ts0 := time.Now().Add(-21 * time.Hour).UnixMilli()
	acpLog := strings.Join([]string{
		`{"type":"user","text":"Inspect failing build","ts":` + jsonInt(ts0) + `}`,
		`{"type":"thought_chunk","id":"th-1","text":"Checking compiler output...","ts":` + jsonInt(ts0+1000) + `}`,
		`{"type":"tool","id":"tc-1","title":"run_command","kind":"execute","input":"{\"command\":\"go build ./...\"}","status":"in_progress","ts":` + jsonInt(ts0+2000) + `}`,
		`{"type":"thought_chunk","id":"th-2","text":"Waiting for final tool...","ts":` + jsonInt(ts0+3000) + `}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(acpDir, acpSID+".jsonl"), []byte(acpLog), 0o600); err != nil {
		t.Fatalf("write acp log: %v", err)
	}

	reqACP := httptest.NewRequest(http.MethodGet, "/api/transcript?kind=cursor&session="+acpSID+"&cwd="+cwd, nil)
	recACP := httptest.NewRecorder()
	srv.getTranscript(recACP, reqACP)
	if recACP.Code != http.StatusOK {
		t.Fatalf("getTranscript(cursor) status=%d body=%s", recACP.Code, recACP.Body.String())
	}
	var acpOut struct {
		Messages []*Message `json:"messages"`
	}
	if err := json.Unmarshal(recACP.Body.Bytes(), &acpOut); err != nil {
		t.Fatalf("unmarshal acp transcript: %v", err)
	}
	foundTool, foundThought := false, false
	for _, m := range acpOut.Messages {
		if m.Status == "running" || m.Status == "in_progress" || m.Status == "pending" {
			t.Fatalf("ended /api/transcript leaked non-terminal status: %+v", m)
		}
		if m.Kind == "tool" && strings.HasPrefix(m.StepID, "tool:tc-1:") {
			foundTool = true
			if m.Status != "interrupted" {
				t.Fatalf("dangling ACP tool status = %q, want interrupted", m.Status)
			}
		}
		if m.Kind == "thought" && strings.Contains(m.Text, "Waiting for final tool") {
			foundThought = true
			if m.Status != "interrupted" {
				t.Fatalf("dangling ACP thought status = %q, want interrupted", m.Status)
			}
		}
	}
	if !foundTool || !foundThought {
		t.Fatalf("expected both ACP tool and trailing thought in transcript, got tool=%v thought=%v msgs=%+v", foundTool, foundThought, acpOut.Messages)
	}

	// 2b) Earlier pagination (?before=<offset>) on /api/transcript also settles dangling running tools.
	acpInfo, err := os.Stat(filepath.Join(acpDir, acpSID+".jsonl"))
	if err != nil {
		t.Fatalf("stat acp log: %v", err)
	}
	reqEarlier := httptest.NewRequest(http.MethodGet, "/api/transcript?kind=cursor&session="+acpSID+"&cwd="+cwd+"&before="+jsonInt(acpInfo.Size()+1), nil)
	recEarlier := httptest.NewRecorder()
	srv.getTranscript(recEarlier, reqEarlier)
	if recEarlier.Code != http.StatusOK {
		t.Fatalf("getTranscript(earlier) status=%d body=%s", recEarlier.Code, recEarlier.Body.String())
	}
	var earlierOut struct {
		Messages []*Message `json:"messages"`
	}
	if err := json.Unmarshal(recEarlier.Body.Bytes(), &earlierOut); err != nil {
		t.Fatalf("unmarshal earlier transcript: %v", err)
	}
	for _, m := range earlierOut.Messages {
		if m.Status == "running" || m.Status == "in_progress" || m.Status == "pending" {
			t.Fatalf("earlier /api/transcript leaked non-terminal status: %+v", m)
		}
	}

	// 3) Direct unit check on settleEndedTranscriptMessages edge cases.
	settled := settleEndedTranscriptMessages([]*Message{
		{Kind: "tool", Status: "running"},
		{Kind: "tool", Status: "pending"},
		{Kind: "tool", Status: ""},
		{Kind: "tool", Status: "", Output: "ok"},
		{Kind: "tool", Status: "error", Error: true},
		{Kind: "tool", Status: "done"},
		{Kind: "thought", Status: "running"},
		{Kind: "thought", Status: "done"},
	})
	want := []string{"interrupted", "interrupted", "interrupted", "", "error", "done", "interrupted", "done"}
	for i, w := range want {
		if settled[i].Status != w {
			t.Errorf("settled[%d].Status = %q, want %q", i, settled[i].Status, w)
		}
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestWebEndedWorkerTitleAndStoppedSpinnerTimer(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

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
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 480, clientHeight: 720, scrollWidth: 480, scrollHeight: 720,
    dataset: {}, children: [], parentElement: null, isConnected: true,
    classList: makeClassList(),
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
      transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
      strokeDasharray: "", strokeDashoffset: "",
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => attrs.set(k, String(v)),
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    querySelector: (sel) => (sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel)),
    querySelectorAll: () => [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {}, blur: () => {},
    append: () => {}, appendChild: (n) => n, removeChild: (n) => n,
    getBoundingClientRect: () => ({ top: 0, left: 0, right: 480, bottom: 720, width: 480, height: 720 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  const id = key.startsWith("#") ? key.slice(1) : key;
  if (!byId.has(key)) byId.set(key, makeEl(id));
  return byId.get(key);
};
for (const id of [
  "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
  "worker-drawer", "worker-scrim", "wd-thread", "wd-live", "wd-todo-list", "thread", "x-thread",
]) {
  getEl("#" + id);
}

let nextIntervalId = 1;
const activeIntervals = new Map();
const noop = () => {};
const storeMap = new Map();
const ctx = {
  console,
  setTimeout: () => 1, clearTimeout: noop,
  setInterval: (fn, ms) => { const id = nextIntervalId++; activeIntervals.set(id, { fn, ms }); return id; },
  clearInterval: (id) => { activeIntervals.delete(id); },
  requestAnimationFrame: () => 1, cancelAnimationFrame: noop,
  performance: { now: () => 1000 },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: {
    getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
    setItem: (k, v) => storeMap.set(k, String(v)),
    removeItem: (k) => storeMap.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: { onbeforematch: null } },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: async () => ({ ok: true, json: async () => ({}), text: async () => "{}" }),
  addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    visibilityState: "visible",
    querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", tag),
    addEventListener: noop, removeEventListener: noop,
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__endedUiTest = {",
  "    histName, isDirtyHistTitle, drawThread, groupThreadMsgs, syncTlLiveTicker, syncWorkerTodoUI, resolveThreadLiveContext,",
  "    setLiveWorker: () => {",
  "      activeWorkerKey = 'wk-1'; wdWorkerName = 'wk-1'; wdPaneId = 'w5:p1'; wdHistId = '';",
  "      state = { ok: true, agents: [{ pane_id: 'w5:p1', name: 'wk-1', kind: 'custom-acp', status: 'working', is_agent: true }], shells: [], machines: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-1', label: '核对双表质量', pane_id: 'w5:p1', status: 'working', ended: false }] };",
  "      wdLastLive = { status: 'working', tail: 'running command' };",
  "    },",
  "    setEndedWorker: () => {",
  "      activeWorkerKey = 'wk-1'; wdWorkerName = 'wk-1'; wdPaneId = ''; wdHistId = 'h-1';",
  "      state = { ok: true, agents: [], shells: [], machines: [] };",
  "      hist = [{ id: 'h-1', kind: 'custom-acp', name: 'wk-1', label: '核对双表质量', title: 'data00/home/alice/.local/bin/calico _bridge custom-acp --na …', cwd: '/tmp/proj', session: 'sess-1', ended: new Date().toISOString() }];",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-1', label: '核对双表质量', status: 'gone', ended: true, session: 'sess-1' }] };",
  "      wdLastLive = null;",
  "    },",
  "    setEndedHistView: () => {",
  "      view = 'ext'; extCur = 'h:h-1'; $('#x-thread')._live = endedLiveCtx; // as openHist sets it",
  "    },",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__endedUiTest;

// 1) histName prefers Chinese label over dirty or English titles and never leaks bridge/path titles.
assert.equal(
  T.histName({ label: "核对双表质量", title: "data00/home/alice/.local/bin/calico _bridge custom-acp --na …", name: "wk-1", cwd: "/tmp/proj" }),
  "核对双表质量",
  "histName must prefer label over dirty bridge title"
);
assert.equal(
  T.histName({ label: "核对双表质量", title: "Audit Table Quality", name: "wk-1", cwd: "/tmp/proj" }),
  "核对双表质量",
  "histName must prefer existing label over terminal/AI title"
);
assert.equal(
  T.histName({ label: "", title: "data00/home/alice/.local/bin/calico _bridge custom-acp --na …", name: "audit-tables", created_by: "calico", cwd: "/tmp/proj" }),
  "audit-tables",
  "histName must drop dirty bridge title and fall back to worker name"
);
assert.equal(
  T.histName({ label: "", title: "/Users/alice/projects/my-app", name: "claude-2", created_by: "calico", cwd: "/Users/alice/projects/my-app" }),
  "my-app",
  "histName must drop path-like title and fall back to folder basename for auto names"
);
assert.equal(
  T.histName({ label: "", title: "/Users/alice/projects/my-app", name: "fix-login", cwd: "/Users/alice/projects/my-app" }),
  "新会话",
  "a personal session its agent never titled goes by 新会话, never its own name or folder"
);
assert.equal(
  T.histName({ label: "", title: "Fix API pagination", name: "claude-2", cwd: "/Users/alice/projects/my-app" }),
  "Fix API pagination",
  "histName must preserve clean titles when no label exists"
);

const active100msCount = () => [...activeIntervals.values()].filter((x) => x.ms === 100).length;

// 2) Live worker starts spinner & 100ms timer; ended worker immediately stops both even with stale running status & 21h-old started_at.
const oldStartedAt = Date.now() - (1290 * 60 + 31) * 1000;
const staleRunningMsgs = [
  { kind: "user", turn_id: "turn-1", text: "执行大表校验" },
  { kind: "tool", turn_id: "turn-1", step_id: "step-run", name: "run_command", category: "command", input: "python3 check.py", status: "running", started_at: oldStartedAt },
];
const wdThread = getEl("#wd-thread");

T.setLiveWorker();
T.drawThread(staleRunningMsgs, wdThread);
assert.ok(wdThread.innerHTML.includes("tl-capsule is-live"), "live worker renders live capsule");
assert.ok(wdThread.innerHTML.includes("tl-spin") && wdThread.innerHTML.includes("tl-node-live"), "live worker renders spinner");
assert.ok(wdThread.innerHTML.includes("data-started-at="), "live worker renders live duration node");
assert.equal(active100msCount(), 1, "live worker starts 100ms ticker interval");
assert.ok(wdThread._tlTicker > 0, "live worker records _tlTicker handle");

T.setEndedWorker();
const endedCtx = T.resolveThreadLiveContext(wdThread);
assert.equal(endedCtx.isEnded, true, "resolveThreadLiveContext marks ended worker as isEnded=true");
T.drawThread(staleRunningMsgs, wdThread);
const endedHtml = wdThread.innerHTML;
assert.equal(active100msCount(), 0, "ended worker MUST clear 100ms ticker interval");
assert.equal(wdThread._tlTicker, 0, "ended worker clears _tlTicker handle");
assert.ok(!endedHtml.includes("tl-spin"), "ended worker must not render tl-spin");
assert.ok(!endedHtml.includes("tl-node-live"), "ended worker must not render breathing tl-node-live");
assert.ok(!endedHtml.includes("is-running"), "ended worker must not render is-running class");
assert.ok(!endedHtml.includes("tl-capsule is-live"), "ended worker must not render live capsule");
assert.ok(!endedHtml.includes("data-started-at="), "ended worker must not attach data-started-at timer attribute");
assert.ok(!endedHtml.includes("1290m"), "ended worker must not compute runaway elapsed duration from old started_at");
assert.ok(endedHtml.includes("tl-capsule is-done"), "ended worker settles capsule to is-done");
assert.ok(endedHtml.includes("已中断"), "ended worker surfaces interrupted badge for unfinished tool");

// Direct syncTlLiveTicker call on ended thread must remain a no-op.
T.syncTlLiveTicker(wdThread);
assert.equal(active100msCount(), 0, "syncTlLiveTicker must never start 100ms interval on ended thread");

// 3) English locale badge verification.
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.drawThread(staleRunningMsgs, wdThread);
assert.ok(wdThread.innerHTML.includes("Interrupted"), "en locale renders Interrupted badge");

// 4) Ended history view (#x-thread, h:<id>) with settled status="interrupted" tool never spins or ticks.
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const xThread = getEl("#x-thread");
T.setEndedHistView();
T.drawThread([
  { kind: "user", turn_id: "turn-h", text: "查看日志" },
  { kind: "tool", turn_id: "turn-h", step_id: "h-step", name: "Bash", category: "command", input: "tail -f app.log", status: "interrupted", started_at: oldStartedAt },
], xThread);
assert.equal(active100msCount(), 0, "ended history view must not start 100ms ticker");
assert.ok(!xThread.innerHTML.includes("tl-spin") && !xThread.innerHTML.includes("data-started-at=") && xThread.innerHTML.includes("已中断"), "ended history view renders settled interrupted tool without spinner or timer");

// 5) Ended worker todo sheet must not spin active step.
const todoList = getEl("#wd-todo-list");
T.syncWorkerTodoUI({ items: [{ title: "校验表结构", status: "active" }], done: 0, total: 1, displayStep: 1, activeTitle: "校验表结构" });
assert.ok(!todoList.innerHTML.includes("tl-spin"), "ended worker todo sheet must not render tl-spin on active item");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("ended worker UI regression test failed: %v\n%s", err, out)
	}
}
