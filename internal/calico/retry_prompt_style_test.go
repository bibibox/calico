package calico

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemRetryPromptBackendClassification(t *testing.T) {
	t.Parallel()

	// 1. Direct classifier coverage: all Hub-injected retry/resume prompts match,
	//    while ordinary human messages (including ones quoting/discussing retries) do NOT.
	shouldMatch := []struct {
		name string
		text string
	}{
		{"current worker retry", workerRetryPrompt},
		{"legacy prefixed worker retry", "[calico] " + workerRetryPrompt},
		{"wrapped multiline worker retry", "Retrying after a temporary model interruption --\n  please continue your previous task from where you left off."},
		{"ascii hyphen no trailing dot", "Retrying after a temporary model interruption - please continue your previous task from where you left off"},
		{"router temporary retry", routerRetryPrompt},
		{"router watchdog interrupt", fmt.Sprintf("%s: nothing on your screen changed for 15 min, so Calico interrupted it. Carry on with what you were doing; the events you had are still yours to handle. A command that hangs is a job for a worker: hand it over.", routerRetryMark)},
		{"router watchdog auto nudge v2", fmt.Sprintf("%s: screen unchanged for 12m; interrupted. Resume your pending events.", routerRetryMark)},
		{"router watchdog manual nudge v2", fmt.Sprintf("%s: interrupted by human after 5m without progress. Resume your pending events.", routerRetryMark)},
	}
	for _, tc := range shouldMatch {
		if !isSystemRetryPrompt(tc.text) {
			t.Errorf("isSystemRetryPrompt(%s) = false, want true for %q", tc.name, tc.text)
		}
	}

	shouldNotMatch := []struct {
		name string
		text string
	}{
		{"empty", ""},
		{"plain chinese continue", "请继续从刚才中断的地方往下做"},
		{"plain english continue", "please continue your previous task from where you left off"},
		{"short retry command", "retry"},
		{"human quoting worker retry", "帮我查一下为什么抽屉里出现了 " + workerRetryPrompt},
		{"human prefix plus worker retry", "Why did the worker print: " + workerRetryPrompt},
		{"worker retry plus extra human instruction", workerRetryPrompt + " Also run go vet."},
		{"task brief discussing retry bubble", "修复 Worker 抽屉中 `" + workerRetryPrompt + "` 被当成人类黑底气泡渲染的问题"},
		{"router mark with human question", "[calico] Your last turn stopped — why did it stop?"},
	}
	for _, tc := range shouldNotMatch {
		if isSystemRetryPrompt(tc.text) {
			t.Errorf("isSystemRetryPrompt(%s) = true, want false for %q", tc.name, tc.text)
		}
	}

	// 2. Codex transcript parser: workerRetryPrompt parses as Kind="retry" (never "user"),
	//    preserves TurnID, does not bump userCount, and leaves human follow-ups intact.
	codexLines := []string{
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:00Z",
			"payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"text": "Run audit on cache module"}},
			},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:05Z",
			"payload": map[string]any{
				"type": "message", "role": "assistant",
				"content": []map[string]any{{"text": "Checked first 3 files."}},
			},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:20Z",
			"payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"text": workerRetryPrompt}},
			},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:25Z",
			"payload": map[string]any{
				"type": "function_call", "call_id": "call_1", "name": "shell", "arguments": `{"command":"go test ./..."}`,
			},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:28Z",
			"payload": map[string]any{
				"type": "function_call_output", "call_id": "call_1", "output": "ok\n",
			},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-06T03:00:35Z",
			"payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"text": "顺便看一下边界条件"}},
			},
		}),
	}
	codexTr := newTranscript("", "codex")
	var off int64
	for _, ln := range codexLines {
		codexTr.lineAt = off
		codexTr.line([]byte(ln))
		off += int64(len(ln)) + 1
	}
	if codexTr.userCount != 2 {
		t.Fatalf("codex userCount = %d, want 2 (retry must not bump userCount)", codexTr.userCount)
	}
	if len(codexTr.msgs) != 5 {
		t.Fatalf("codex parsed %d msgs, want 5", len(codexTr.msgs))
	}
	if codexTr.msgs[0].Kind != "user" {
		t.Fatalf("codex msg[0].Kind = %q, want user", codexTr.msgs[0].Kind)
	}
	if codexTr.msgs[1].Kind != "assistant" || codexTr.msgs[1].Phase != "" {
		t.Fatalf("pre-retry assistant must keep Phase='', got kind=%q phase=%q", codexTr.msgs[1].Kind, codexTr.msgs[1].Phase)
	}
	if codexTr.msgs[2].Kind != "retry" || codexTr.msgs[2].Text != workerRetryPrompt {
		t.Fatalf("codex retry msg = %+v, want Kind=retry", codexTr.msgs[2])
	}
	if codexTr.msgs[2].TurnID != codexTr.msgs[0].TurnID {
		t.Fatalf("codex retry TurnID = %q, want same turn as initial prompt %q", codexTr.msgs[2].TurnID, codexTr.msgs[0].TurnID)
	}
	if codexTr.msgs[4].Kind != "user" || codexTr.msgs[4].Text != "顺便看一下边界条件" {
		t.Fatalf("codex human follow-up msg = %+v, want Kind=user", codexTr.msgs[4])
	}

	// 3. Claude (with <pasted_content>), Antigravity, and ACP (including chunked user stream) parsers.
	claudeTr := newTranscript("", "claude")
	claudeLines := []string{
		`{"type":"user","timestamp":"2026-12-06T03:00:00Z","message":{"content":"<pasted_content>` + workerRetryPrompt + `</pasted_content>"}}`,
		`{"type":"user","timestamp":"2026-12-06T03:00:05Z","message":{"content":"Real Claude prompt"}}`,
	}
	for i, ln := range claudeLines {
		claudeTr.lineAt = int64(i * 100)
		claudeTr.line([]byte(ln))
	}
	if len(claudeTr.msgs) != 2 || claudeTr.msgs[0].Kind != "retry" || claudeTr.msgs[1].Kind != "user" {
		t.Fatalf("claude msgs = %+v, want [retry, user]", claudeTr.msgs)
	}
	claudeFile := filepath.Join(t.TempDir(), "retry-first.jsonl")
	if err := os.WriteFile(claudeFile, []byte(strings.Join(claudeLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if title := firstUserLine(claudeFile, "claude"); title != "Real Claude prompt" {
		t.Fatalf("firstUserLine skipped retry = %q, want %q", title, "Real Claude prompt")
	}

	agyTr := newTranscript("", "agy")
	agyLine := mustJSON(t, map[string]any{
		"type": "USER_INPUT", "created_at": "2026-12-06T03:01:00Z",
		"content": "<USER_REQUEST>\n" + workerRetryPrompt + "\n</USER_REQUEST>",
	})
	agyTr.line([]byte(agyLine))
	if len(agyTr.msgs) != 1 || agyTr.msgs[0].Kind != "retry" {
		t.Fatalf("agy retry msg = %+v, want Kind=retry", agyTr.msgs)
	}

	acpTr := newTranscript("", "acp")
	part1, _ := json.Marshal(acpLogEntry{Type: "user", ID: "u1", Text: workerRetryMark + " — ", TS: 1000})
	part2, _ := json.Marshal(acpLogEntry{Type: "user", ID: "u1", Text: "please continue your previous task from where you left off.", TS: 1001})
	acpTr.line(part1)
	acpTr.line(part2)
	if len(acpTr.msgs) != 1 || acpTr.msgs[0].Kind != "retry" || acpTr.userCount != 0 {
		t.Fatalf("acp chunked retry msg = %+v (userCount=%d), want Kind=retry userCount=0", acpTr.msgs, acpTr.userCount)
	}
}

func TestWebSystemRetryPromptNoticeRenderingAndContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. CSS & i18n contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    /\.tl-sys-note\s*\{[^}]*align-self:\s*flex-start;[^}]*border:\s*0;[^}]*background:\s*transparent;[^}]*color:\s*var\(--fg-3\);/s.test(src),
    name + " must style .tl-sys-note as frameless left-aligned muted gray row"
  );
  assert.ok(src.includes(".tl-sys-ico") && src.includes(".tl-sys-text"), name + " must declare .tl-sys-ico and .tl-sys-text");
  assert.ok(src.includes("white-space: nowrap") && src.includes("text-overflow: ellipsis"), name + " must keep .tl-sys-text single-line");
  assert.ok(/@media\s*\(forced-colors:\s*active\)[\s\S]*?\.tl-sys-note/.test(src), name + " must support forced-colors on .tl-sys-note");
}
assert.ok(appSrc.includes("function renderSystemRetryNoticeHtml("), "web/app.js must define renderSystemRetryNoticeHtml");

{
  const name = "web/i18n.js", src = i18nSrc;
  const sbox = { window: {}, globalThis: {}, localStorage: { getItem: () => null, setItem() {} } };
  vm.runInNewContext(src, sbox, { filename: name });
  const D = sbox.globalThis.CalicoI18n.D;
  assert.equal(D.zh["thread.autoRetryResume"], "模型临时中断，已自动续跑", name + " zh autoRetryResume");
  assert.equal(D.en["thread.autoRetryResume"], "Auto-resumed after a temporary model interruption", name + " en autoRetryResume");
  assert.ok(D.zh["thread.autoRetryWatchdog"] && D.en["thread.autoRetryWatchdog"], name + " bilingual autoRetryWatchdog");
}

// ─── 2. Runtime VM verification in Worker Drawer (#wd-thread) and Agent Detail (#thread) ───
function makeClassList() {
  const s = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && s.add(c)),
    remove: (...cs) => cs.forEach((c) => s.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !s.has(c) : !!f; if (on) s.add(c); else s.delete(c); return on; },
    contains: (c) => s.has(c),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", className: "", title: "",
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 600, clientWidth: 600,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: { setProperty: (k, v) => styles.set(k, String(v)), getPropertyValue: (k) => styles.get(k) || "", removeProperty: (k) => styles.delete(k) },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => attrs.set(k, String(v)),
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) { for (const fn of [...(listeners.get(t) || [])]) fn({ type: t, target: el, ...ev }); },
    querySelector(sel) { return sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel); },
    querySelectorAll() { return []; },
    closest() { return null; },
    contains: (n) => n === el,
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 600, bottom: 600, width: 600, height: 600 }; },
  };
  return el;
}
const bySel = new Map();
const getEl = (sel) => { if (!bySel.has(sel)) bySel.set(sel, makeEl(sel.replace(/^#/, ""))); return bySel.get(sel); };
const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: {
    documentElement: makeEl("html", "HTML"), body: makeEl("body", "BODY"), hidden: false, visibilityState: "visible",
    querySelector: getEl, querySelectorAll: () => [], getElementById: (id) => getEl("#" + id),
    createElement: (t) => makeEl("", t.toUpperCase()), addEventListener() {}, removeEventListener() {},
  },
  innerWidth: 1440, innerHeight: 900, scrollY: 0, devicePixelRatio: 2,
  visualViewport: { width: 1440, height: 900, offsetTop: 0, scale: 1, addEventListener() {} },
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: {}, replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px" }),
  performance: { now: () => 1000 },
  requestAnimationFrame: () => 1, cancelAnimationFrame() {}, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: () => new Promise(() => {}),
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s) },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const probe = "\nwindow.__RTY = { drawThread, groupThreadMsgs, classifySystemRetryPromptText, renderWorkerUserBubble, parseUserParts };\n";
vm.runInNewContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
const T = ctx.__RTY;

const workerRetryText = "Retrying after a temporary model interruption — please continue your previous task from where you left off.";
const legacyWorkerRetryText = "[calico] " + workerRetryText;
const routerRetryText = "[calico] Your last turn stopped after a temporary interruption. Carry on with what you were doing; the events you had are still yours to handle.";
const watchdogRetryText = "[calico] Your last turn stopped: nothing on your screen changed for 12 min, so Calico interrupted it. Carry on with what you were doing; the events you had are still yours to handle. A command that hangs is a job for a worker: hand it over.";

// Classifier precision checks
assert.equal(T.classifySystemRetryPromptText(workerRetryText), "model");
assert.equal(T.classifySystemRetryPromptText(legacyWorkerRetryText), "model");
assert.equal(T.classifySystemRetryPromptText(routerRetryText), "model");
assert.equal(T.classifySystemRetryPromptText(watchdogRetryText), "watchdog");
assert.equal(T.classifySystemRetryPromptText("请继续刚才的任务"), "");
assert.equal(T.classifySystemRetryPromptText("帮我查一下为什么会出现 " + workerRetryText), "");
assert.equal(T.classifySystemRetryPromptText(workerRetryText + " 顺便补单测"), "");
assert.equal(T.classifySystemRetryPromptText("continue"), "");

// Build realistic worker conversation as the hub sends it (the parser marks retry prompts kind="retry", section 1;
// chat_turns.go cuts runs at each): initial brief -> run -> model retry -> run -> watchdog retry -> final reply ->
// real human follow-ups, one quoting the retry prompt.
const msgs = [
  { kind: "user", turn_id: "turn-1", text: "严格只读盲评任务\n\nLocal collaboration notes for worker \"audit-a\" (thread chat:main):\n- run calico report", first: true },
  { kind: "thought", turn_id: "turn-1", block: "th-1", step_id: "th-1", summary: "先查目录结构", duration_ms: 300, text: "查看文件。" },
  { kind: "tool", turn_id: "turn-1", block: "th-1", step_id: "cmd-1", name: "Bash", category: "command", input: "ls -la", output: "ok", duration_ms: 100 },
  { kind: "retry", turn_id: "turn-1", text: workerRetryText },
  { kind: "thought", turn_id: "turn-1", block: "th-2", step_id: "th-2", summary: "续跑后检查日志", duration_ms: 1400, text: "继续分析。" },
  { kind: "tool", turn_id: "turn-1", block: "th-2", step_id: "cmd-2", name: "Bash", category: "command", input: "go test ./...", output: "PASS", duration_ms: 800 },
  { kind: "retry", turn_id: "turn-1", text: watchdogRetryText },
  { kind: "assistant", turn_id: "turn-1", phase: "final", text: "盲评已完成。" },
  { kind: "user", turn_id: "turn-2", text: "好的，顺便把风险点列一下" },
  { kind: "assistant", turn_id: "turn-2", phase: "final", text: "主要有两点风险。" },
  { kind: "user", turn_id: "turn-3", text: "为什么日志里有 " + workerRetryText + "？" },
  { kind: "assistant", turn_id: "turn-3", phase: "final", text: "那是上游模型临时中断触发的自动续跑。" },
];

for (const targetId of ["#wd-thread", "#thread"]) {
  const el = getEl(targetId);
  el._sig = ""; el._blocks = null; el._turnIds = null; el._turnDataSigs = null; el._turnContentKeys = null;
  ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
  T.drawThread(msgs, el, "empty");
  const htmlZh = el.innerHTML;

  // Both retry entries render as .tl-sys-note.is-retry
  const retryNodes = htmlZh.match(/class="tl-sys-note is-retry"/g) || [];
  assert.equal(retryNodes.length, 2, targetId + " must render both retries as .tl-sys-note.is-retry: " + htmlZh);
  assert.ok(htmlZh.includes('role="note"') && htmlZh.includes('data-sys-note="retry"'), targetId + " uses accessible note role");
  assert.ok(htmlZh.includes(">模型临时中断，已自动续跑<"), targetId + " renders Chinese model retry label");
  assert.ok(htmlZh.includes(">长时间无响应，已自动打断并续跑<"), targetId + " renders Chinese watchdog retry label");
  assert.ok(htmlZh.includes('title="' + workerRetryText + '"'), targetId + " puts full original retry text in title");
  assert.ok(htmlZh.includes('title="' + watchdogRetryText + '"'), targetId + " puts full original watchdog text in title");

  // Chronological order: pre-retry capsule -> model retry notice -> post-retry capsule -> watchdog retry notice -> final reply
  const idxCap1 = htmlZh.indexOf('data-capsule="turn-1"');
  const idxRty1 = htmlZh.indexOf('data-seg-key="rty:0"');
  const idxCap2 = htmlZh.indexOf('data-capsule="turn-1:seg1"');
  const idxRty2 = htmlZh.indexOf('data-seg-key="rty:1"');
  const idxRep = htmlZh.indexOf("盲评已完成。");
  assert.ok(idxCap1 > 0 && idxCap1 < idxRty1 && idxRty1 < idxCap2 && idxCap2 < idxRty2 && idxRty2 < idxRep,
    targetId + " preserves exact chronological order around retry notices");

  // Exact .msg.user count: 3 total (1 folded task brief + 2 genuine human messages), NEVER 4 or 5!
  const userBubbles = htmlZh.match(/class="msg user/g) || [];
  assert.equal(userBubbles.length, 3, targetId + " must render only 1 task fold + 2 real human bubbles, got " + userBubbles.length);
  assert.ok(htmlZh.includes('<div data-seg-key="u"') && htmlZh.includes("好的，顺便把风险点列一下"), targetId + " preserves normal human message bubble");
  assert.ok(htmlZh.includes("为什么日志里有 " + workerRetryText + "？"), targetId + " does not misclassify human message quoting retry prompt");

  // English i18n check
  ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
  el._sig = ""; el._blocks = null; el._turnIds = null; el._turnDataSigs = null; el._turnContentKeys = null;
  T.drawThread(msgs, el, "empty");
  const htmlEn = el.innerHTML;
  assert.ok(htmlEn.includes(">Auto-resumed after a temporary model interruption<"), targetId + " renders English model retry label");
  assert.ok(htmlEn.includes(">Auto-resumed after inactivity interrupt<"), targetId + " renders English watchdog retry label");
  assert.ok(htmlEn.includes('title="' + workerRetryText + '"'), targetId + " keeps full original prompt in title under English");
}

// A message of mine is mine as the hub says: never retyped by its text, even one that reads like a retry prompt.
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const directUserHtml = T.renderWorkerUserBubble(T.parseUserParts(workerRetryText), getEl("#wd-thread"), 1, false, "");
assert.ok(directUserHtml.includes("msg user") && !directUserHtml.includes("tl-sys-note"), "a user bubble stays a user bubble");

// Leading retry message in a sliced window must NOT hijack firstUserMsg / _hasTaskBriefFold
const wdEl = getEl("#wd-thread");
wdEl._sig = ""; wdEl._blocks = null; wdEl._turnIds = null; wdEl._turnDataSigs = null; wdEl._turnContentKeys = null;
T.drawThread([
  { kind: "retry", text: workerRetryText },
  { kind: "assistant", text: "Resumed cleanly." },
], wdEl, "empty");
assert.equal(wdEl._hasTaskBriefFold, false, "leading retry message must not set _hasTaskBriefFold");
assert.ok(!wdEl.innerHTML.includes("msg user"), "leading retry message must not render a .msg.user bubble");

// Open wrap_up ask card followed ONLY by a system retry stays open
wdEl._sig = ""; wdEl._blocks = null; wdEl._turnIds = null; wdEl._turnDataSigs = null; wdEl._turnContentKeys = null;
T.drawThread([
  { kind: "user", text: "开始检查" },
  { kind: "ask", name: "wrap_up", text: "是否继续发布？", options: ["继续", "取消"] },
  { kind: "retry", text: workerRetryText },
], wdEl, "empty");
assert.ok(wdEl.innerHTML.includes('class="ask-card open"'), "system retry must not close an unanswered wrap_up ask card");

console.log("OK: system retry prompt notice verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("system retry prompt notice UI test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: system retry prompt notice verified") {
		t.Fatalf("unexpected output: %s", out)
	}
}
