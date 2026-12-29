package calico

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscriptPlanPreservedPastTailWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")

	var lines []string
	lines = append(lines, `{"type":"USER_INPUT","created_at":"2026-12-03T01:00:00Z","content":"Investigate drawer todo click"}`)
	lines = append(lines, `{"type":"PLANNER_RESPONSE","created_at":"2026-12-03T01:00:01Z","thinking":"Plan steps","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Inspect screenshot","status":"done"},{"title":"Trace truncation","status":"in_progress"},{"title":"Fix & verify","status":"pending"}]}}]}`)
	lines = append(lines, `{"type":"GENERIC","content":"OK"}`)

	// Emit enough subsequent tool calls (> maxTailTurnMessages) so update_steps falls off the tail view.
	for i := 0; i < maxTailTurnMessages+10; i++ {
		lines = append(lines, fmt.Sprintf(
			`{"type":"PLANNER_RESPONSE","created_at":"2026-12-03T01:01:%02dZ","tool_calls":[{"name":"read_file","args":{"Path":"/repo/file_%d.js"}}]}`,
			i%60, i,
		))
		lines = append(lines, `{"type":"GENERIC","content":"ok"}`)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	tr := newTranscript(path, "agy")
	tr.openTail()
	view := tr.view()
	if len(view) != maxMessages {
		t.Fatalf("len(view) = %d, want %d", len(view), maxMessages)
	}
	for _, m := range view {
		if m.Kind == "tool" && strings.EqualFold(m.Name, "update_steps") {
			t.Fatalf("expected initial update_steps to be older than tail view")
		}
	}
	if tr.lastPlan == nil || !strings.Contains(tr.lastPlan.Detail, "[>] Trace truncation") {
		t.Fatalf("tr.lastPlan = %+v, want preserved update_steps", tr.lastPlan)
	}

	var ms msgSync
	p1 := ms.patch(tr)
	if p1 == nil || p1.Plan == nil || !strings.Contains(p1.Plan.Detail, "[>] Trace truncation") {
		t.Fatalf("initial patch Plan = %+v, want preserved update_steps", p1)
	}

	// Appending an updated plan emits the new Plan in the incremental patch, and it survives
	// another 130 messages that trigger transcript.update() front-trimming (> maxMessages*2).
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","created_at":"2026-12-03T01:05:00Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Inspect screenshot","status":"done"},{"title":"Trace truncation","status":"done"},{"title":"Fix & verify","status":"in_progress"}]}}]}` + "\n")
	_, _ = f.WriteString(`{"type":"GENERIC","content":"Created At: 2026-12-03T01:05:02Z\nOK"}` + "\n")
	f.Close()

	if !tr.update() {
		t.Fatalf("expected tr.update() to observe new update_steps")
	}
	p2 := ms.patch(tr)
	if p2 == nil || p2.Plan == nil || !strings.Contains(p2.Plan.Detail, "[>] Fix & verify") {
		t.Fatalf("incremental patch Plan = %+v, want updated step 3", p2)
	}
	if got := p2.Plan.PlanSteps; len(got) != 3 || got[1].StartedAt != parseTimestampMs("2026-12-03T01:00:01Z") ||
		got[1].EndedAt != parseTimestampMs("2026-12-03T01:05:02Z") || got[2].StartedAt != got[1].EndedAt {
		t.Fatalf("steps across tail trimming and agy timing backfill: %+v", got)
	}

	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 130; i++ {
		_, _ = fmt.Fprintf(f, `{"type":"PLANNER_RESPONSE","created_at":"2026-12-03T01:06:%02dZ","tool_calls":[{"name":"read_file","args":{"Path":"/repo/later_%d.js"}}]}`+"\n", i%60, i)
		_, _ = f.WriteString(`{"type":"GENERIC","content":"ok"}` + "\n")
	}
	f.Close()

	tr.update()
	if tr.lastPlan == nil || !strings.Contains(tr.lastPlan.Detail, "[>] Fix & verify") {
		t.Fatalf("tr.lastPlan lost after front-trimming: %+v", tr.lastPlan)
	}
}

func TestTranscriptPlanReverseScanBeyondInitialByteWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "claude.jsonl")

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// Early TodoWrite near byte 0, well before the last 1 MiB tail window.
	_, _ = f.WriteString(`{"type":"user","timestamp":"2026-12-03T01:00:00Z","message":{"role":"user","content":"Fix worker drawer"}}` + "\n")
	_, _ = f.WriteString(`{"type":"assistant","timestamp":"2026-12-03T01:00:02Z","message":{"id":"m0","role":"assistant","content":[{"type":"tool_use","id":"tu-plan-1","name":"TodoWrite","input":{"todos":[{"content":"Audit layout","status":"completed"},{"content":"Patch backend","status":"in_progress"},{"content":"Verify UI","status":"pending"}]}}]}}` + "\n")

	// Write ~5 MiB of later messages (with a second user turn in the last 1 MiB)
	// so openTail(), reading back for the first turn's start, stops at its 4 MiB
	// cap with t.began > 0.
	pad := strings.Repeat("a", 32*1024)
	for i := 0; i < 160; i++ {
		if i == 143 {
			_, _ = f.WriteString(`{"type":"user","timestamp":"2026-12-03T01:02:35Z","message":{"role":"user","content":"Continue verification"}}` + "\n")
		}
		rec := map[string]any{
			"type":      "assistant",
			"timestamp": fmt.Sprintf("2026-12-03T01:02:%02dZ", i%60),
			"message": map[string]any{
				"id":   fmt.Sprintf("m-%d", i+1),
				"role": "assistant",
				"content": []map[string]any{
					{"type": "text", "text": fmt.Sprintf("note %d %s", i, pad)},
				},
			},
		}
		b, _ := json.Marshal(rec)
		_, _ = f.Write(b)
		_, _ = f.WriteString("\n")
	}
	f.Close()

	tr := newTranscript(path, "claude")
	tr.openTail()
	if tr.began <= 0 {
		t.Fatalf("expected openTail() to begin mid-file for >1MiB log, got began=%d", tr.began)
	}
	if tr.lastPlan == nil {
		t.Fatalf("expected findLatestPlanBefore() to recover TodoWrite from before t.began=%d", tr.began)
	}
	if !strings.Contains(tr.lastPlan.Detail, "[>] Patch backend") || !strings.Contains(tr.lastPlan.Detail, "[x] Audit layout") {
		t.Fatalf("unexpected recovered plan detail: %q", tr.lastPlan.Detail)
	}
}

func TestTranscriptPlanACPFormat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "acp.jsonl")
	raw := strings.Join([]string{
		`{"type":"user","ts":1700000001000,"text":"Run plan"}`,
		`{"type":"tool","id":"t1","ts":1700000002000,"title":"update_steps","status":"running"}`,
		`{"type":"tool","id":"t1","ts":1700000003000,"title":"update_steps","status":"completed","input":"[{\"title\":\"Step A\",\"status\":\"done\"},{\"title\":\"Step B\",\"status\":\"in_progress\"}]"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	tr := newTranscript(path, "acp")
	tr.openTail()
	if tr.lastPlan == nil || !strings.EqualFold(tr.lastPlan.Name, "update_steps") {
		t.Fatalf("expected ACP tool update to populate tr.lastPlan, got %+v", tr.lastPlan)
	}
	if got := tr.lastPlan.PlanSteps; len(got) != 2 || got[1].Status != "in_progress" || got[1].StartedAt != 1700000002000 {
		t.Fatalf("split ACP tool: %+v", got)
	}
}

func TestWebWorkerTodoBottomClickAndSingleSource(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static HTML / CSS Contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  assert.ok(
    src.includes('id="wd-todo-sheet"') && /id="wd-todo-sheet"[^>]*\binert\b/.test(src),
    name + " must mark closed #wd-todo-sheet inert by default",
  );
}
{
  const name = "web/app.css", src = cssSrc;
  const dockMatch = src.match(/\.wd-dock-wrap\s*\{([^}]*)\}/);
  assert.ok(dockMatch && /z-index:\s*14;/.test(dockMatch[1]), name + " .wd-dock-wrap must stack above .jump (z-index: 10)");
  assert.ok(src.includes(".wd-todo-trigger > * { pointer-events: none; }"), name + " must direct taps cleanly onto #wd-todo-trigger");
  assert.ok(/@media \(pointer: coarse\)[\s\S]*?\.wd-todo-trigger\s*\{\s*min-block-size:\s*36px;\s*height:\s*36px;\s*\}/.test(src), name + " must give coarse-pointer #wd-todo-trigger a 36px touch target");
}
for (const sym of ["function parseWorkerTodoMsg(", "function keepThreadPlan("]) {
  assert.ok(appSrc.includes(sym), "web/app.js must declare " + sym);
}

// ─── 2. Runtime VM Harness ───
function makeClassList(initial = "") {
  const set = new Set(String(initial).split(/\s+/).filter(Boolean));
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
const docListeners = new Map();
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, open: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 520, clientHeight: 740, scrollWidth: 520, scrollHeight: 1600,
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
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "inert") el.inert = true; },
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => { attrs.delete(k); if (k === "inert") el.inert = false; },
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch: (type, ev = {}) => {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector: (sel) => (sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel)),
    querySelectorAll: () => [],
    closest: (sel) => {
      const parts = String(sel || "").split(",").map((s) => s.trim());
      for (const p of parts) {
        if (p === "#" + id) return el;
      }
      return null;
    },
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
    appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    removeChild: (n) => { el.children = el.children.filter((x) => x !== n); return n; },
    getBoundingClientRect: () => ({ top: 0, left: 0, right: 520, bottom: 740, width: 520, height: 740 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  if (!bySel.has(key)) bySel.set(key, makeEl(key.startsWith("#") ? key.slice(1) : key));
  return bySel.get(key);
};
for (const id of [
  "app", "v-calico", "worker-drawer", "worker-scrim", "wd-thread", "wd-live",
  "wd-title", "wd-kind", "wd-meta-kind", "wd-role", "wd-status", "wd-model", "wd-cwd",
  "wd-dock-wrap", "wd-todo-sheet", "wd-todo-list", "wd-todo-trigger", "wd-todo-count", "wd-todo-cur", "wd-todo-ring-arc",
  "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-composer-collapse",
]) {
  getEl("#" + id);
}
getEl("#wd-composer").hidden = true;
getEl("#wd-peek-foot").hidden = false;
getEl("#wd-todo-sheet").inert = true;

const noop = () => {};
const storeMap = new Map();
const ctx = {
  console, AbortController,
  queueMicrotask: (fn) => fn(),
  setTimeout: () => 1, clearTimeout: noop,
  setInterval: () => 1, clearInterval: noop,
  requestAnimationFrame: (fn) => { fn(1000); return 1; },
  cancelAnimationFrame: noop,
  performance: { now: () => 1000 },
  innerWidth: 1194, innerHeight: 834, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: {
    getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
    setItem: (k, v) => storeMap.set(k, String(v)),
    removeItem: (k) => storeMap.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  CSS: { escape: (s) => String(s), supports: () => true },
  URL, URLSearchParams,
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class {
    constructor(url) { this.url = url; this._ls = new Map(); ctx.__lastES = this; }
    addEventListener(t, fn) { if (!this._ls.has(t)) this._ls.set(t, []); this._ls.get(t).push(fn); }
    emit(t, data) { for (const fn of (this._ls.get(t) || [])) fn({ data: JSON.stringify(data) }); }
    close() {}
  },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: async (url) => {
    if (ctx.__mockFetch) return ctx.__mockFetch(url);
    return { ok: true, json: async () => ({}), text: async () => "{}" };
  },
  addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    activeElement: null, hidden: false, visibilityState: "visible",
    querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", tag),
    addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener: noop,
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__wdTodo = {",
  "    applyPatch, drawThread, drawWdLive, syncWorkerDrawerMeta, resetWdChatStateOnly,",
  "    extractWorkerTodos, setWdTodoOpen, renderWdPeekNote, openWorkerDrawer, closeWorkerDrawer,",
  "    openWorkerDrawerStream, loadWdHistory, keepThread, keepThreadPlan,",
  "    setWorkerEnv: ({ status, ended = false, past = null }) => {",
  "      activeWorkerKey = 'wk-todo'; wdWorkerName = 'wk-todo'; wdPaneId = ended ? '' : 'w2:p1'; wdHistId = past ? past.id : '';",
  "      wdWasLive = !ended; wdComposerOpen = false;",
  "      hist = past ? [past] : [];",
  "      state = { ok: true, machines: [{ id: '', name: 'hub', home: '/home/dev', local: true, online: true }], agents: ended ? [] : [{ pane_id: 'w2:p1', name: 'wk-todo', label: 'Repair drawer todo', kind: 'agy', status, is_agent: true, cwd: '/repo' }], shells: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-todo', label: 'Repair drawer todo', pane_id: ended ? '' : 'w2:p1', kind: 'agy', status, cwd: '/repo', ended }] };",
  "      wdLastLive = status === 'working' ? { status: 'working', tail: '1/6 steps · Message truncation thresholds...' } : null;",
  "    },",
  "    getLastES: () => globalThis.__lastES,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__wdTodo;
const wd = getEl("#wd-thread");
const trigger = getEl("#wd-todo-trigger");
const peekNote = getEl("#wd-peek-note");
const dockWrap = getEl("#wd-dock-wrap");
const todoSheet = getEl("#wd-todo-sheet");

const serverPlan6 = {
  kind: "tool",
  name: "update_steps",
  input: "1/6 · Trace root cause",
  detail: [
    "[x] Inspect screenshot and create worktree",
    "[>] Trace root cause",
    "[ ] Fix interaction and check UI",
    "[ ] Add unit tests",
    "[ ] Run browser verification",
    "[ ] Commit and report",
  ].join("\n"),
};

// ─── 3. Tail-Truncated Live Working Worker (Pinned at Bottom) -> #wd-todo-trigger Clickable Immediately ───
T.resetWdChatStateOnly();
T.setWorkerEnv({ status: "working" });
const tailOnlyMsgs = [
  { kind: "thought", turn_id: "t1", step_id: "th1", summary: "Check scroll pin", duration_ms: 1400, text: "Inspecting scroll pin" },
  { kind: "tool", turn_id: "t1", step_id: "rd1", name: "read_file", category: "read", input: "web/app.js", output: "ok" },
  { kind: "assistant", turn_id: "t1", phase: "interim", text: "Checking live stream truncation and bottom footer interaction." },
  { kind: "tool", turn_id: "t1", step_id: "rd2", name: "run_command", category: "command", input: "go test ./...", status: "running" },
];
const patched1 = T.applyPatch(wd, { base: 80, from: 80, msgs: tailOnlyMsgs, earlier: 4096, plan: serverPlan6 });
wd.scrollTop = wd.scrollHeight - wd.clientHeight; // pinned at bottom
T.drawThread(patched1, wd);
T.drawWdLive({ status: "working", tail: "1/6 steps · Message truncation thresholds in backend..." });

assert.ok(!wd.innerHTML.includes('class="wd-plan-inline"'), "working state must NOT duplicate an inline plan above the bottom todo bar");
assert.ok(getEl("#wd-todo-list").innerHTML.includes('class="tl-spin"'), "the active step of a running plan moves");
assert.equal(trigger.hidden, false, "tail-truncated working worker still shows clickable #wd-todo-trigger at bottom");
assert.equal(peekNote.hidden, true, "#wd-peek-note must hide so raw terminal 1/6 steps never conflicts with #wd-todo-trigger");
assert.equal(getEl("#wd-todo-count").textContent, "2/6 步", "bottom trigger uses single structured step count (2/6)");
assert.equal(getEl("#wd-todo-cur").textContent, "Trace root cause");

// Click #wd-todo-trigger directly while pinned at bottom
trigger.dispatch("click");
assert.equal(dockWrap.classList.contains("is-todo-open"), true, "clicking #wd-todo-trigger at bottom opens todo sheet immediately");
assert.equal(todoSheet.getAttribute("aria-hidden"), "false");
assert.equal(todoSheet.inert, false, "opened todo sheet clears inert");

// High-frequency SSE patch + live update while todo sheet is open MUST NOT close it
const patched2 = T.applyPatch(wd, {
  base: 81,
  from: 83,
  msgs: [
    { kind: "tool", turn_id: "t1", step_id: "rd2", name: "run_command", category: "command", input: "go test ./...", output: "PASS", status: "done" },
    { kind: "tool", turn_id: "t1", step_id: "rd3", name: "read_file", category: "read", input: "internal/calico/chat.go", status: "running" },
  ],
  earlier: 4096,
});
T.drawThread(patched2, wd);
T.drawWdLive({ status: "working", tail: "1/6 steps · Still reading chat.go..." });
assert.equal(dockWrap.classList.contains("is-todo-open"), true, "SSE patch + live tick must keep todo sheet open");
assert.equal(trigger.hidden, false, "#wd-todo-trigger stays visible across incremental patches without plan re-send");

// Outside pointerdown closes todo sheet cleanly and restores inert
for (const fn of (docListeners.get("pointerdown") || [])) fn({ target: wd });
assert.equal(dockWrap.classList.contains("is-todo-open"), false, "outside pointerdown dismisses todo sheet");
assert.equal(todoSheet.inert, true, "closed todo sheet restores inert");

// ─── 4. Older Remote Node Fallback: Plan Evicted From Window Without p.plan Still Persists ───
T.resetWdChatStateOnly();
T.setWorkerEnv({ status: "working" });
const initialWithInlinePlan = [
  serverPlan6,
  { kind: "tool", turn_id: "t1", step_id: "a1", name: "read_file", category: "read", input: "a.go", output: "ok" },
];
T.drawThread(T.applyPatch(wd, { base: 0, from: 0, msgs: initialWithInlinePlan, earlier: 0 }), wd);
assert.equal(trigger.hidden, false);
// Next patch shifts base=1 (dropping serverPlan6 from el._msgs) without sending p.plan
const afterEvict = T.applyPatch(wd, {
  base: 1,
  from: 2,
  msgs: [{ kind: "tool", turn_id: "t1", step_id: "a2", name: "read_file", category: "read", input: "b.go", status: "running" }],
  earlier: 128,
});
T.drawThread(afterEvict, wd);
assert.equal(trigger.hidden, false, "evicted plan stays sticky in el._serverPlan even without server p.plan");
assert.equal(getEl("#wd-todo-count").textContent, "2/6 步");

// ─── 5. Waiting State Keeps CoT Active/Expanded (#t23640) + Single Bottom #wd-todo-trigger; Idle Folds Concisely (#t23656) ───
T.resetWdChatStateOnly();
T.setWorkerEnv({ status: "waiting" });
const waitingMsgs = [
  { kind: "user", turn_id: "t1", text: "Wait for CI build" },
  { kind: "thought", turn_id: "t1", step_id: "th-w", summary: "Inspect workflow", duration_ms: 2400, text: "Checking CI" },
  { kind: "tool", turn_id: "t1", step_id: "ed-w", name: "edit_file", category: "edit", input: "web/app.js", output: "ok", diff_stat: { added: 10, removed: 2 } },
  serverPlan6,
  { kind: "assistant", turn_id: "t1", text: "CI 已触发，等待 5 分钟后巡检结果。" },
];
T.drawThread(waitingMsgs, wd);
assert.ok(!wd.innerHTML.includes('class="wd-plan-inline"') && !wd.innerHTML.includes('class="wd-plan-fold"'), "inline step rail is fully removed");
assert.ok(!getEl("#wd-todo-list").innerHTML.includes('class="tl-spin"'), "the plan stays still while waiting for a background task");
assert.equal(trigger.hidden, false, "waiting state keeps single clickable #wd-todo-trigger in bottom dock");
assert.equal(peekNote.hidden, true, "#wd-peek-note yields to #wd-todo-trigger");
trigger.dispatch("click");
assert.equal(dockWrap.classList.contains("is-todo-open"), true, "waiting state bottom todo opens cleanly");
trigger.dispatch("click");
// Waiting state must NOT prematurely stamp 已完成 or collapse CoT
assert.ok(wd.innerHTML.includes('class="tl-capsule is-live is-waiting is-expanded"'), "waiting state keeps CoT live and uncollapsed: " + wd.innerHTML);
assert.ok(wd.innerHTML.includes("等待后台任务") && wd.innerHTML.includes("· 改 1 个文件"), "waiting state displays calm waiting headline with rich progress summary: " + wd.innerHTML);
assert.ok(!wd.innerHTML.includes("已完成"), "waiting state must NOT falsely stamp 已完成");
// Once worker settles to idle, CoT folds into concise rich summary (never generic 已完成前置步骤)
T.setWorkerEnv({ status: "idle" });
T.drawThread(waitingMsgs, wd);
assert.ok(wd.innerHTML.includes('class="tl-capsule is-done"') && !wd.innerHTML.includes("is-expanded"), "settling waiting -> idle auto-folds CoT cleanly: " + wd.innerHTML);
assert.ok(wd.innerHTML.includes(">改 1 个文件<") && !wd.innerHTML.includes("已完成 ·"), "CoT collapsed capsule restores concise tool summary: " + wd.innerHTML);
assert.ok(!wd.innerHTML.includes("已完成前置步骤"), "generic 已完成前置步骤 copy must not replace CoT summary");

// ─── 6. Ended Worker With Unfinished Steps Keeps #wd-todo-trigger Clickable ───
T.resetWdChatStateOnly();
T.setWorkerEnv({ status: "done", ended: true });
wd._serverPlan = serverPlan6;
T.drawThread([
  { kind: "user", turn_id: "t1", text: "Run task" },
  { kind: "assistant", turn_id: "t1", text: "Stopped after step 2." },
], wd);
assert.equal(trigger.hidden, false, "ended worker with incomplete steps keeps clickable #wd-todo-trigger");
trigger.dispatch("click");
assert.equal(dockWrap.classList.contains("is-todo-open"), true, "ended worker todo sheet opens on click");

// ─── 7. Warm Reopen (Live & History sameRendered Fast-Path) Preserves Bottom #wd-todo-trigger ───
(async () => {
  // 7a) Live stream warm reopen: open -> receive patch with plan -> close (clears wdTodosState) -> reopen same worker
  T.resetWdChatStateOnly();
  T.setWorkerEnv({ status: "working" });
  T.openWorkerDrawerStream();
  const es1 = T.getLastES();
  es1.emit("patch", { base: 80, from: 80, msgs: tailOnlyMsgs, earlier: 4096, plan: serverPlan6 });
  assert.equal(trigger.hidden, false, "live worker initial mount shows #wd-todo-trigger");
  assert.equal(getEl("#wd-todo-count").textContent, "2/6 步");

  // Close drawer (calls syncWorkerTodoUI(null)) -> trigger hides
  T.closeWorkerDrawer({ immediate: true });
  assert.equal(trigger.hidden, true, "closing drawer clears active todo UI");

  // Reopen SAME live worker -> hits sameRendered fast-path BEFORE SSE arrives AND when identical patch arrives!
  T.setWorkerEnv({ status: "working" });
  T.openWorkerDrawerStream();
  assert.equal(trigger.hidden, false, "live warm reopen restores #wd-todo-trigger immediately on sameRendered");
  const es2 = T.getLastES();
  es2.emit("patch", { base: 80, from: 80, msgs: tailOnlyMsgs, earlier: 4096, plan: serverPlan6 });
  assert.equal(trigger.hidden, false, "live warm reopen keeps #wd-todo-trigger after identical rawMsgsSig fast-path return");
  trigger.dispatch("click");
  assert.equal(dockWrap.classList.contains("is-todo-open"), true, "live warm reopened #wd-todo-trigger opens todo sheet on click");
  trigger.dispatch("click");

  // 7b) Historical transcript warm reopen: open ended worker -> close -> reopen same ended worker
  const pastRec = { id: "h-warm-1", name: "wk-todo", kind: "agy", session: "s-warm-1", cwd: "/repo" };
  ctx.__mockFetch = async () => ({
    ok: true,
    json: async () => ({ messages: tailOnlyMsgs, earlier: 2048, plan: serverPlan6 }),
    text: async () => JSON.stringify({ messages: tailOnlyMsgs, earlier: 2048, plan: serverPlan6 }),
  });
  const endedSupW = { name: "wk-todo", label: "Repair drawer todo", kind: "agy", status: "done", cwd: "/repo", ended: true };
  T.resetWdChatStateOnly();
  T.setWorkerEnv({ status: "done", ended: true, past: pastRec });
  await T.loadWdHistory(pastRec, endedSupW);
  assert.equal(trigger.hidden, false, "history initial load shows #wd-todo-trigger from response.plan");
  T.closeWorkerDrawer({ immediate: true });
  assert.equal(trigger.hidden, true, "closing history drawer clears todo UI");

  T.setWorkerEnv({ status: "done", ended: true, past: pastRec });
  await T.loadWdHistory(pastRec, endedSupW);
  assert.equal(trigger.hidden, false, "history warm reopen restores #wd-todo-trigger through sameRendered + rawMsgsSig fast-path");
  trigger.dispatch("click");
  assert.equal(dockWrap.classList.contains("is-todo-open"), true, "history warm reopened #wd-todo-trigger opens todo sheet on click");

  console.log("ALL_WORKER_TODO_CLICK_AND_SINGLE_SOURCE_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("worker todo click & single-source contract test failed: %v\n%s", err, out)
	}
}
