package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ─── Item 1: Codex readiness, herdr 0.9+ baseline, turn watermark & prompt hygiene ───

func TestPolishBatch2CodexReadinessBaselineAndPrompts(t *testing.T) {
	t.Parallel()

	// 1a) herdr version parsing & 0.9.0 baseline enforcement.
	for _, tc := range []struct {
		raw      string
		wantVer  string
		outdated bool
	}{
		{"herdr 0.8.9", "0.8.9", true},
		{"v0.8.12-dirty", "0.8.12", true},
		{"0.8.0", "0.8.0", true},
		{"herdr 0.9.0", "0.9.0", false},
		{"herdr 0.9.5 (abcdef0)", "0.9.5", false},
		{"v0.10.1", "0.10.1", false},
		{"1.0.0", "1.0.0", false},
		{"", "", false},
		{"dev", "", false},
	} {
		gotVer := parseHerdrVersion(tc.raw)
		if gotVer != tc.wantVer {
			t.Fatalf("parseHerdrVersion(%q) = %q, want %q", tc.raw, gotVer, tc.wantVer)
		}
		if got := herdrVersionOutdated(tc.raw); got != tc.outdated {
			t.Fatalf("herdrVersionOutdated(%q) = %v, want %v", tc.raw, got, tc.outdated)
		}
	}

	// 1b) install.sh enforces herdr 0.9+ upgrade check.
	installBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatalf("read docs/install.sh: %v", err)
	}
	installSrc := string(installBytes)
	if !strings.Contains(installSrc, "herdr 0.9+") || !strings.Contains(installSrc, "https://herdr.dev/install.sh") {
		t.Fatalf("docs/install.sh must check and upgrade herdr <0.9")
	}

	// 1c) Prompt paste-to-enter delay widens proportionally for long payloads.
	oldDelay := promptPasteEnterDelay
	promptPasteEnterDelay = 300 * time.Millisecond
	t.Cleanup(func() { promptPasteEnterDelay = oldDelay })
	dShort := promptPasteDelayForText("short prompt")
	dMed := promptPasteDelayForText(strings.Repeat("a", 2000))
	dLong := promptPasteDelayForText(strings.Repeat("b", 5000))
	if !(dShort < dMed && dMed < dLong) {
		t.Fatalf("promptPasteDelayForText must scale up for long briefs: short=%v med=%v long=%v", dShort, dMed, dLong)
	}

	// 1d) Herdr.Prompt() no longer force-pastes on agent_not_ready (herdr 0.8 bypass removed).
	var promptMu sync.Mutex
	var sendTextCalls, sendKeysCalls, agentPromptCalls int
	mockConn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				promptMu.Lock()
				switch req.Method {
				case "agent.prompt":
					agentPromptCalls++
				case "pane.send_text":
					sendTextCalls++
				case "pane.send_keys":
					sendKeysCalls++
				}
				promptMu.Unlock()
				var resp map[string]any
				switch req.Method {
				case "agent.prompt":
					resp = map[string]any{
						"id":    req.ID,
						"ok":    false,
						"error": map[string]any{"code": "agent_not_ready", "message": "codex TUI still starting"},
					}
				case "agent.get":
					resp = map[string]any{
						"id": req.ID,
						"ok": true,
						"result": map[string]any{
							"type": "agent",
							"agent": map[string]any{
								"pane_id":           "w1:p1",
								"name":              "wk-codex",
								"agent":             "codex",
								"status":            "starting",
								"interactive_ready": false,
								"launch_pending":    true,
							},
						},
					}
				default:
					resp = map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}}
				}
				b, _ := json.Marshal(resp)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
	h.local.conn = mockConn
	err = h.Prompt(context.Background(), "w1:p1", "hello codex")
	if err == nil || !strings.Contains(err.Error(), "agent_not_ready") {
		t.Fatalf("expected agent_not_ready error without force-paste bypass, got: %v", err)
	}
	promptMu.Lock()
	gotText, gotKeys, gotPrompt := sendTextCalls, sendKeysCalls, agentPromptCalls
	promptMu.Unlock()
	if gotPrompt != 1 || gotText != 0 || gotKeys != 0 {
		t.Fatalf("agent_not_ready must NOT fall back to pane.send_text/send_keys: prompt=%d send_text=%d send_keys=%d", gotPrompt, gotText, gotKeys)
	}

	// 1e) Super.tick() gates delivery on LaunchPending and Codex !Ready, and delivers once Ready.
	tickMock := &stabilityMockHerdr{
		agents: []map[string]any{
			{
				"pane_id":           "w2:p1",
				"workspace_id":      "w2",
				"name":              "wk-boot",
				"agent":             "codex",
				"status":            "idle",
				"interactive_ready": false,
				"launch_pending":    true,
				"cwd":               t.TempDir(),
			},
		},
		screens:  map[string]string{"w2:p1": "Booting Codex..."},
		sentKeys: map[string][][]string{},
		sentText: map[string][]string{},
	}
	var tickPrompts []string
	var tickPromptMu sync.Mutex
	tickConn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				if req.Method == "agent.prompt" {
					tickPromptMu.Lock()
					tickPrompts = append(tickPrompts, fmt.Sprint(req.Params["text"]))
					tickPromptMu.Unlock()
					b, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					_, _ = c2.Write(append(b, '\n'))
					return
				}
				res, rpcErr := tickMock.handle(req.Method, req.Params)
				env := map[string]any{"id": req.ID, "ok": rpcErr == nil, "result": res}
				if rpcErr != nil {
					env["error"] = map[string]any{"code": "internal", "message": rpcErr.Error()}
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	dir := t.TempDir()
	srv := &Server{
		herdr: newHerdr(filepath.Join(dir, "herdr.sock"), "local", dir),
		token: "tok",
		home:  dir,
	}
	srv.herdr.local.conn = tickConn
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		// tick launches the router in the background; it writes under dir until done.
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			sp.mu.Lock()
			launching := sp.routerLaunching
			sp.mu.Unlock()
			if !launching {
				break
			}
		}
		_ = sp.db.Close()
	})
	srv.sup = sp

	sp.mu.Lock()
	sp.st.Workers["wk-boot"] = &Worker{
		Name:      "wk-boot",
		Kind:      "codex",
		PaneID:    "w2:p1",
		Thread:    mainThread,
		Status:    "starting",
		CreatedAt: time.Now(),
	}
	sp.ingestLocked("system", mainThread, routerName, "Implement task A", "", "wk-boot", "")
	sp.mu.Unlock()

	sp.tick(context.Background())
	tickPromptMu.Lock()
	n1 := len(tickPrompts)
	tickPromptMu.Unlock()
	if n1 != 0 {
		t.Fatalf("Super.tick delivered brief while LaunchPending=true & Ready=false: prompts=%d", n1)
	}

	// LaunchPending cleared, but Codex still !Ready -> must still wait.
	tickMock.mu.Lock()
	tickMock.agents[0]["launch_pending"] = false
	tickMock.agents[0]["interactive_ready"] = false
	tickMock.mu.Unlock()
	sp.tick(context.Background())
	tickPromptMu.Lock()
	n2 := len(tickPrompts)
	tickPromptMu.Unlock()
	if n2 != 0 {
		t.Fatalf("Super.tick delivered brief to Codex while Ready=false: prompts=%d", n2)
	}

	// Once Codex reports interactive_ready=true, brief is delivered cleanly.
	tickMock.mu.Lock()
	tickMock.agents[0]["interactive_ready"] = true
	tickMock.mu.Unlock()
	sp.tick(context.Background())
	tickPromptMu.Lock()
	n3 := len(tickPrompts)
	tickPromptMu.Unlock()
	if n3 != 1 {
		t.Fatalf("expected brief delivery once Codex Ready=true, got prompts=%d", n3)
	}

	// 1f) workerTurnBaseline watermark prevents replaying stale assistant M1 on --resume.
	t1 := time.Now().Add(-5 * time.Minute).UnixMilli()
	t2 := time.Now().Add(-10 * time.Second).UnixMilli()
	oldMsgs := []*Message{
		{Kind: "user", Text: "Old task", TurnID: "turn-1", StartedAt: t1 - 1000},
		{Kind: "assistant", Text: "Old stale result M1", TurnID: "turn-1", StartedAt: t1},
	}
	base := workerTurnBaseline{
		msgCount:        len(oldMsgs),
		userCount:       1,
		lastTurnID:      "turn-1",
		lastAssistantAt: t1,
		deliveredAt:     time.UnixMilli(t2 - 5000),
		resumed:         true,
	}
	if txt, _, _, fresh := selectAssistantAfterBaseline(oldMsgs, base); fresh || txt != "" {
		t.Fatalf("stale M1 must not be returned after baseline: fresh=%v txt=%q", fresh, txt)
	}
	newMsgs := append(append([]*Message{}, oldMsgs...),
		&Message{Kind: "user", Text: "Resumed task", TurnID: "turn-2", StartedAt: t2 - 2000},
		&Message{Kind: "assistant", Text: "Fresh result M2", TurnID: "turn-2", StartedAt: t2},
	)
	if txt, tid, ts, fresh := selectAssistantAfterBaseline(newMsgs, base); !fresh || txt != "Fresh result M2" || tid != "turn-2" || ts != t2 {
		t.Fatalf("expected fresh M2 after baseline, got fresh=%v txt=%q tid=%q ts=%d", fresh, txt, tid, ts)
	}

	// 1g) screenHasUnsentPrompt detects unsent brief sitting in composer box.
	if !screenHasUnsentPrompt("› Implement task A — please check tests\n  ? for shortcuts", "Implement task A — please check tests\nmore lines") {
		t.Fatalf("expected screenHasUnsentPrompt=true when composer holds brief")
	}
	if screenHasUnsentPrompt("Working on task...\nAll tests passed.", "Implement task A — please check tests") {
		t.Fatalf("expected screenHasUnsentPrompt=false when brief not stuck in composer")
	}

	// 1h) Prompt hygiene across workerBrief, follow-ups, retry, quoted context, gitforge, dreamPrompt.
	wb := workerBrief("/usr/local/bin/calico", &Worker{Name: "wk-clean", Thread: mainThread, Task: "Fix bug"})
	if !strings.Contains(wb, `Local collaboration notes for worker "wk-clean" (thread chat:main):`) {
		t.Fatalf("workerBrief missing fold heading: %q", wb)
	}
	if strings.Contains(wb, "[calico]") {
		t.Fatalf("softened workerBrief must not mention [calico] tag: %q", wb)
	}
	singleFollow := formatWorkerDeliverPrompt("wk-clean", "/usr/local/bin/calico", []*Trigger{{ID: "t42", Source: "router", Thread: mainThread, From: routerName, Text: "Please check edge case", At: time.Now()}})
	if !strings.HasPrefix(singleFollow, "Follow-up (ref #t42):") || strings.Contains(singleFollow, "[calico]") {
		t.Fatalf("single worker follow-up must be bracket-free: %q", singleFollow)
	}
	multiFollow := formatWorkerDeliverPrompt("wk-clean", "/usr/local/bin/calico", []*Trigger{
		{ID: "t43", Source: "router", Thread: mainThread, From: routerName, Text: "First note", At: time.Now()},
		{ID: "t44", Source: "router", Thread: mainThread, From: routerName, Text: "Second note", At: time.Now()},
	})
	if !strings.HasPrefix(multiFollow, "Follow-ups (2):") || !strings.Contains(multiFollow, "Ref #t43:") || strings.Contains(multiFollow, "[calico]") {
		t.Fatalf("multi worker follow-up must be bracket-free: %q", multiFollow)
	}
	if strings.Contains(workerRetryMark, "[calico]") || strings.Contains(workerRetryPrompt, "[calico]") {
		t.Fatalf("workerRetryPrompt must not contain [calico]: %q", workerRetryPrompt)
	}
	quotedBody := formatTriggerBody("wk-clean", &Trigger{ID: "t45", SourceContext: "prior line", Text: "check this"}, "/usr/local/bin/calico")
	if !strings.Contains(quotedBody, "Quoted context:\n") || strings.Contains(quotedBody, "[context]") {
		t.Fatalf("formatTriggerBody must use Quoted context instead of [context]: %q", quotedBody)
	}
	if strings.Contains(dreamPrompt, "Ignore the router instructions") {
		t.Fatalf("dreamPrompt must not contain literal 'Ignore the router instructions'")
	}
	for idx, sample := range []string{
		"Follow-up (ref #t42):\nplease check",
		"Follow-ups (2):\n\nRef #t43:\none\n\nRef #t44:\ntwo",
		"Scheduled offline memory-maintenance session — read memory/ and tidy notes.",
	} {
		mp := filepath.Join(t.TempDir(), fmt.Sprintf("sample-%d.jsonl", idx))
		if err := os.WriteFile(mp, []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
		if !calicoTranscriptMarked(mp) {
			t.Fatalf("calicoTranscriptMarked(%d) failed for %q", idx, sample)
		}
	}
}

// ─── Item 2: iPhone Duo iOS 26 keyboard lock P0-0 + iOS Chrome (CriOS) 5 P0s ───

func TestPolishBatch2IPhoneDuoAndCriOS(t *testing.T) {
	t.Parallel()

	// 2a) Backend SSE heartbeat emits named `event: ping\ndata: {}\n\n` so CriOS EventSource resets zombie timer.
	rec := httptest.NewRecorder()
	sse, ok := newSSE(rec)
	if !ok || sse == nil {
		t.Fatalf("expected non-nil sseWriter")
	}
	sse.comment()
	gotSSE := rec.Body.String()
	if !strings.Contains(gotSSE, "event: ping\ndata: {}\n\n") {
		t.Fatalf("sseWriter.comment must emit named event: ping for CriOS watchdog, got %q", gotSSE)
	}

	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const quotaCssSrc = fs.readFileSync(path.join(rootDir, "web", "quota.css"), "utf8");
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebInlinedAppJS(rootDir);

// Static CSS contracts for P0-0 + CriOS 5 P0s
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes("#v-auto .d-head { flex: none;") || /#v-auto \.d-head\s*\{[^}]*flex:\s*none;/.test(src), name + " #v-auto .d-head must have flex: none");
  assert.ok(/\.tabs\s*\{[^}]*flex:\s*none;/.test(src), name + " .tabs must have flex: none");
  assert.ok(src.includes("@media (min-width: 761px) and (max-height: 700px) and (pointer: coarse)"), name + " must include compact chrome media query for wide-short touchscreens (iPhone Duo)");
  assert.ok(src.includes("dialog:modal { overscroll-behavior: contain; }"), name + " must contain overscroll on modal dialogs");
  assert.ok(src.includes("var(--vh, 100dvh)"), name + " top-layer overlays must use var(--vh, 100dvh)");
  assert.ok(/\.sd-head,\s*\.fv-head,\s*\.td-head,\s*\.wd-head\s*\{[^}]*touch-action:\s*none;/s.test(src), name + " drawer headers must declare touch-action: none for CriOS pull-to-refresh");
}
assert.ok(quotaCssSrc.includes("var(--vh, 100dvh)"), "web/quota.css mobile sheet must use var(--vh, 100dvh)");

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function isIOSCriOS(") && src.includes("function isIOSSafari("), name + " must distinguish isIOSCriOS vs isIOSSafari");
  assert.ok(src.includes("passive: false"), name + " bindDrawerSheetDrag must register non-passive touchmove");
  assert.ok(src.includes('ev.addEventListener("ping"'), name + " SSE stream must listen for named ping heartbeat");
  assert.ok(src.includes("function resetWideKeyboardInsetsOnRoute("), name + " must reset stuck --kb-inset on route change");
}

// Runtime VM simulation for iPhone Duo 874x674 P0-0 + CriOS UA checks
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
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 1200, clientHeight: 500, scrollWidth: 800, clientWidth: 800,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    _qs: {}, _qsa: {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { return el._qs[sel] || getEl(sel); },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() { doc.activeElement = el; },
    blur() { if (doc.activeElement === el) doc.activeElement = null; },
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 800, bottom: 500, width: 800, height: 500 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":p");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const sel of [
  "#app", ".side", "#side-full", "#side-rail", "#side-scrim", ".main",
  "#v-calico", "#v-auto", "#super-thread", "#super-composer", "#super-input",
  "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim",
  "#notes-pane", "#super-search", "#quota-popover", "#wd-more-menu",
]) getEl(sel);
getEl("#super-input").tagName = "TEXTAREA";
getEl("#super-input").matches = (s) => /textarea|input/.test(s);
getEl("#app").clientWidth = 874; getEl("#app").clientHeight = 674;

let mockUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/135.0.0.0 Mobile/15E148 Safari/604.1";
const fakeVV = {
  width: 874, height: 674, offsetTop: 0, scale: 1,
  _l: new Map(),
  addEventListener(t, fn) { if (!this._l.has(t)) this._l.set(t, []); this._l.get(t).push(fn); },
  dispatch(t) { for (const fn of [...(this._l.get(t) || [])]) fn({ type: t }); },
};
let nowMs = 1000, timerSeq = 1;
const timers = new Map(), rafs = [], docListeners = new Map(), winListeners = new Map();
const openCalls = [], scrollToCalls = [];
const rootEl = makeEl("html", "HTML"), bodyEl = makeEl("body", "BODY");
rootEl.clientWidth = 874; rootEl.clientHeight = 674;
const doc = {
  documentElement: rootEl, body: bodyEl, hidden: false, activeElement: null, visibilityState: "visible",
  querySelector: (s) => getEl(s),
  querySelectorAll: (s) => (s === "dialog[open]" ? [] : []),
  getElementById: (id) => getEl("#" + id),
  createElement: (t) => makeEl("", t.toUpperCase()),
  addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: () => {},
  dispatch: (t, ev = {}) => { for (const fn of [...(docListeners.get(t) || [])]) fn({ type: t, target: doc.activeElement || bodyEl, ...ev }); },
};
const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  innerWidth: 874, innerHeight: 674, scrollY: 0, pageYOffset: 0, devicePixelRatio: 3,
  visualViewport: fakeVV,
  navigator: { get userAgent() { return mockUA; }, platform: "iPhone", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    matches: (q.includes("pointer: coarse") || q.includes("hover: none")) ? true
      : q.includes("max-width: 760px") ? ctx.innerWidth <= 760
      : q.includes("max-width: 1000px") ? ctx.innerWidth <= 1000
      : false,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px", paddingLeft: "0", paddingRight: "0" }),
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { const id = timerSeq++; rafs.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, ms) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => timerSeq++, clearInterval: () => {},
  addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: () => {},
  scrollTo: (x, y) => scrollToCalls.push([x, y]),
  open: (...args) => { openCalls.push(args); return {}; },
  fetch: () => new Promise(() => {}),
  EventSource: class { constructor(u) { this.url = u; this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s) },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

const probe =
  "\nwindow.__DUO = {\n" +
  "  setVH, isIOSCriOS, isIOSSafari, isIOSWebKit, renderSourceBadgeHtml, openHandoffExternalUrl,\n" +
  "  resetWideKeyboardInsetsOnRoute, applyWideKeyboardInsets,\n" +
  "};\n";
const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
vm.runInNewContext(patched, ctx, { filename: "web/app.js" });
const T = ctx.__DUO;
function flushRAF(dt = 16) { nowMs += dt; const batch = rafs.splice(0); for (const r of batch) r.fn(nowMs); }
function advanceTimers(ms) {
  const end = nowMs + ms;
  while (true) {
    let next = null;
    for (const [id, t] of timers) if (t.due <= end && (!next || t.due < next.due)) next = { id, ...t };
    if (!next) break;
    nowMs = next.due;
    timers.delete(next.id);
    next.fn();
  }
  nowMs = end;
}

// 1) CriOS vs Safari handoff link target differentiation
assert.equal(T.isIOSCriOS(), true, "CriOS UA detected");
assert.equal(T.isIOSSafari(), false, "CriOS is NOT iOS Safari");
const badgeCriOS = T.renderSourceBadgeHtml({ source_label: "Feishu", source_url: "https://example.com/doc", source_handoff: true });
assert.ok(badgeCriOS.includes('target="_blank"'), "CriOS HTTP(S) handoff must stay target=_blank: " + badgeCriOS);
openCalls.length = 0;
T.openHandoffExternalUrl("https://example.com/doc", true);
assert.equal(openCalls.length, 1, "CriOS openHandoffExternalUrl uses window.open(_blank)");
assert.equal(openCalls[0][1], "_blank");

mockUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1";
assert.equal(T.isIOSCriOS(), false);
assert.equal(T.isIOSSafari(), true);
const badgeSafari = T.renderSourceBadgeHtml({ source_label: "Feishu", source_url: "https://example.com/doc", source_handoff: true });
assert.ok(!badgeSafari.includes('target="_blank"'), "iOS Safari HTTP(S) handoff omits target=_blank for Universal Link handoff: " + badgeSafari);

// 2) iPhone Duo 874x674 P0-0: keyboard open -> focusout -> glitch shrink (vv=110) must NOT lock/grow -> 380ms watchdog resets to 0px
const mainEl = getEl(".main");
const superInput = getEl("#super-input");
superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 299;
fakeVV.dispatch("resize");
flushRAF(16);
const openInset = parseFloat(mainEl.style.getPropertyValue("--kb-inset") || "0");
assert.ok(openInset >= 350 && openInset <= 410, "keyboard open sets --kb-inset ~375px, got " + openInset);

// User taps outside -> focusout -> iOS 26 glitch fires anomalous shrink vv=110 while unfocused
superInput.blur();
doc.dispatch("focusout", { target: superInput });
fakeVV.height = 110;
fakeVV.dispatch("resize");
flushRAF(16);
const afterGlitchInset = parseFloat(mainEl.style.getPropertyValue("--kb-inset") || "0");
assert.ok(afterGlitchInset <= openInset, "focusout shrink-rejection must prevent --kb-inset from growing on anomalous shrink: got " + afterGlitchInset + " vs " + openInset);

// After 380ms blur-reset watchdog, --kb-inset MUST snap cleanly back to 0px even if visualViewport stayed stuck at 110
advanceTimers(420);
flushRAF(16);
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "380ms watchdog resets stuck --kb-inset to 0px");

// Subsequent bogus vv resize while still unfocused stays at 0px until next focusin
fakeVV.height = 120;
fakeVV.dispatch("resize");
flushRAF(16);
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "staleVVUntilNextFocus keeps --kb-inset at 0px");

// Re-focusing, blurring on navigation tap, and routing away resets stuck --kb-inset immediately
superInput.focus();
doc.dispatch("focusin", { target: superInput });
fakeVV.height = 310;
fakeVV.dispatch("resize");
flushRAF(16);
assert.ok(parseFloat(mainEl.style.getPropertyValue("--kb-inset")) > 300);
superInput.blur();
T.resetWideKeyboardInsetsOnRoute();
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "route change clears stuck --kb-inset immediately");

// 3) Narrow CriOS (390x844) keyboard dismiss calibrates scrollTo(0, 0)
mockUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/135.0.0.0 Mobile/15E148 Safari/604.1";
ctx.innerWidth = 390; ctx.innerHeight = 844; rootEl.clientWidth = 390; rootEl.clientHeight = 844; fakeVV.width = 390; fakeVV.height = 500; fakeVV.offsetTop = 0;
superInput.focus();
doc.dispatch("focusin", { target: superInput });
T.setVH();
superInput.blur();
doc.dispatch("focusout", { target: superInput });
ctx.scrollY = 44;
fakeVV.height = 844;
scrollToCalls.length = 0;
T.setVH();
assert.ok(scrollToCalls.some(([x, y]) => x === 0 && y === 0), "narrow CriOS keyboard dismiss calls scrollTo(0, 0)");

console.log("OK: iPhone Duo P0-0 and CriOS 5 P0s verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("iPhone Duo & CriOS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: iPhone Duo P0-0 and CriOS 5 P0s verified") {
		t.Fatalf("unexpected output: %s", out)
	}
}

// ─── Item 4: Clickable main-chat worker report banners (including just-stopped) ───

func TestPolishBatch2ClickableWorkerReportBanner(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebInlinedAppJS(rootDir);
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);

assert.ok(cssSrc.includes("a.event, button.event { cursor: pointer;"), "a.event must declare cursor: pointer");
assert.ok(cssSrc.includes(".event.has-chev { grid-template-columns:"), ".event.has-chev must use 4-col grid for subtle chevron");
assert.ok(cssSrc.includes(".event .ev-chev"), "CSS must style .ev-chev");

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
    textContent: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 800, clientWidth: 800,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get childElementCount() { return el.children.length; },
    get firstElementChild() { return el.children[0] || null; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : (k === "href" ? el.href : null); },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    querySelector(sel) { return sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel); },
    querySelectorAll() { return []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() {}, blur() {},
    append(...ns) {
      for (const n of ns) {
        if (!n || typeof n !== "object") continue;
        if (n._isFrag) { for (const c of n.children) { c.parentNode = el; el.children.push(c); } }
        else { n.parentNode = el; el.children.push(n); }
      }
    },
    appendChild(n) {
      if (n && typeof n === "object") {
        if (n._isFrag) { for (const c of n.children) { c.parentNode = el; el.children.push(c); } }
        else { n.parentNode = el; el.children.push(n); }
      }
      return n;
    },
    insertBefore(n, ref) {
      el.children = el.children.filter((x) => x !== n);
      const idx = ref ? el.children.indexOf(ref) : -1;
      n.parentNode = el;
      if (idx >= 0) el.children.splice(idx, 0, n); else el.children.push(n);
      return n;
    },
    removeChild(n) { el.children = el.children.filter((x) => x !== n); return n; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 800, bottom: 600, width: 800, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":p");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const sel of [
  "#app", "#v-calico", "#super-thread", "#super-composer", "#super-input", "#worker-drawer", "#worker-scrim", "#wd-thread", "#wd-live",
]) getEl(sel);

const historyFetches = [];
let histFetchResp = { stream: "hist-a", revision: 1, sessions: [] };
let transcriptResp = { messages: [{ kind: "user", text: "Run check" }, { kind: "assistant", text: "Just-stopped full transcript" }], earlier: 0 };
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false, activeElement: null, visibilityState: "visible",
  querySelector: (s) => getEl(s),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createDocumentFragment: () => ({ _isFrag: true, children: [], appendChild(c) { this.children.push(c); return c; } }),
  createElement: (t) => {
    const el = makeEl("", t.toUpperCase());
    if (t.toLowerCase() === "template") {
      Object.defineProperty(el, "content", {
        get() {
          const m = /^<([a-z]+)\b([^>]*)>([\s\S]*)<\/\1>$/i.exec(el.innerHTML.trim());
          const child = makeEl("", m ? m[1].toUpperCase() : "DIV");
          child.outerHTML = el.innerHTML.trim();
          child.innerHTML = m ? m[3] : el.innerHTML;
          if (m) {
            const attrs = m[2];
            const cm = /class="([^"]*)"/.exec(attrs);
            if (cm) { child.className = cm[1]; child.classList.add(...cm[1].split(/\s+/)); }
            const hm = /href="([^"]*)"/.exec(attrs);
            if (hm) { child.href = hm[1]; child.setAttribute("href", hm[1]); }
            const rm = /data-ref="([^"]*)"/.exec(attrs);
            if (rm) child.dataset.ref = rm[1];
          }
          return { firstElementChild: child, children: [child] };
        },
      });
    }
    return el;
  },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
};
const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams, AbortController,
  document: doc,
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
  requestAnimationFrame: (fn) => { fn(1016); return 1; }, cancelAnimationFrame() {},
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (u) => {
    const s = String(u);
    if (s.includes("/api/history")) {
      historyFetches.push(s);
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => histFetchResp, text: async () => JSON.stringify(histFetchResp) };
    }
    if (s.includes("/api/transcript")) {
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => transcriptResp, text: async () => JSON.stringify(transcriptResp) };
    }
    return new Promise(() => {});
  },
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

const probe =
  "\nwindow.__EV = {\n" +
  "  setState: (s) => { state = s; },\n" +
  "  setSup: (s) => { sup = s; },\n" +
  "  setHist: (h) => { hist = h; },\n" +
  "  renderSuper, extractWorkerTargetFromEl, openWorkerDrawer,\n" +
  "  getActiveWorkerKey: () => activeWorkerKey,\n" +
  "};\n";
vm.runInNewContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
const T = ctx.__EV;

const nowIso = "2026-12-02T06:00:00Z";
const earlierIso = "2026-12-02T05:59:00Z";
T.setState({
  ok: true,
  machines: [{ id: "", name: "hub", local: true, online: true }],
  agents: [{ pane_id: "w1:p1", name: "wk-live", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/work" }],
  shells: [],
});
T.setHist([
  { id: "h-past-1", name: "wk-hist", kind: "codex", session: "s-past", cwd: "/tmp/work", ended_at: earlierIso },
]);
T.setSup({
  router: { alive: true, status: "idle", pane_id: "w0:p1", kind: "claude" },
  workers: [
    { name: "wk-live", kind: "codex", pane_id: "w1:p1", status: "idle" },
    { name: "wk-just-stopped", kind: "codex", ended: true, status: "done", last_report: "刚停机汇报内容" },
  ],
  entries: [
    { id: "e0", role: "event", ref: "wk-live", tone: "spawn", text: "已派发任务 · 在线任务检查", at: nowIso },
    { id: "e1", role: "event", ref: "wk-live", tone: "done", kind: "worker_report", hidden: true, text: "wk-live 回报：在线任务完成", at: nowIso },
    { id: "e2", role: "event", ref: "wk-hist", tone: "spawn", text: "已派发任务 · 历史任务检查", at: nowIso },
    { id: "e2r", role: "event", ref: "wk-hist", tone: "done", kind: "worker_report", hidden: true, text: "wk-hist 回报：历史任务完成（时间晚于 ended_at）", at: nowIso },
    { id: "e3", role: "event", ref: "wk-just-stopped", tone: "spawn", text: "已派发任务 · 停机任务检查", at: nowIso },
    { id: "e3r", role: "event", ref: "wk-just-stopped", tone: "done", kind: "worker_report", hidden: true, text: "wk-just-stopped 回报：刚停机，尚未刷新 hist", at: nowIso },
    { id: "e4", role: "event", ref: "", tone: "info", kind: "maint", hidden: true, text: "Calico 醒了，记忆整理好了", at: nowIso },
  ],
});

T.renderSuper({ force: true });
const st = getEl("#super-thread");
const html = st.innerHTML || st.children.map((c) => c.outerHTML || c.innerHTML).join("");
assert.ok(html.includes('<a href="#/p/w1%3Ap1"') && html.includes('data-ref="wk-live"') && html.includes("is-dispatch"), "live dispatch bar clickable into worker drawer: " + html);
assert.ok(html.includes('<a href="#/h/h-past-1"') && html.includes('data-ref="wk-hist"') && html.includes("is-dispatch"), "ended worker dispatch bar falls back to hist link: " + html);
assert.ok(html.includes('<a href="#/w/wk-just-stopped"') && html.includes('data-ref="wk-just-stopped"') && html.includes("is-dispatch"), "just-stopped worker dispatch bar is clickable #/w/...: " + html);
assert.ok(!html.includes('data-id="e1"') && !html.includes('data-id="e2r"') && !html.includes('data-id="e3r"'), "raw worker report events stay hidden from main chat: " + html);
assert.ok(!html.includes('data-id="e4"'), "routine internal maintenance event stays silent/hidden from main chat: " + html);

// Clicking the just-stopped report link resolves target and triggers background /api/history refresh to load full transcript.
const stopNode = makeEl("", "A");
stopNode.classList.add("event", "is-report", "has-chev");
stopNode.setAttribute("href", "#/w/wk-just-stopped");
stopNode.dataset.ref = "wk-just-stopped";
const target = T.extractWorkerTargetFromEl(stopNode);
assert.deepEqual({ ...target }, { worker: "wk-just-stopped", paneId: "", histId: "" });

(async () => {
  histFetchResp = { stream: "hist-a", revision: 2, sessions: [{ id: "h-just-stopped", name: "wk-just-stopped", kind: "codex", session: "s-js", cwd: "/tmp/work", ended_at: nowIso }] };
  T.openWorkerDrawer(target);
  assert.equal(T.getActiveWorkerKey(), "wk-just-stopped");
  assert.ok(getEl("#wd-thread").innerHTML.includes("刚停机汇报内容"), "immediately shows last_report while refreshing history");
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(historyFetches.length, 1, "background loadHistory() runs once for just-stopped worker");
  assert.ok(getEl("#wd-thread").innerHTML.includes("Just-stopped full transcript"), "upgrades to full transcript once history lands");
  console.log("OK: clickable worker report banner verified");
})().catch((e) => { console.error(e); process.exit(1); });
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("clickable worker report banner test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: clickable worker report banner verified") {
		t.Fatalf("unexpected output: %s", out)
	}
}

// ─── Item 5: Claude Code auto-compact continuation divider ───

func TestPolishBatch2ClaudeAutoCompactDivider(t *testing.T) {
	t.Parallel()

	// 5a) Backend parser: both isCompactSummary:true and continuation prefix parse as Kind:"compaction" (never "user").
	compactText1 := "This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.\n\n## Summary\n- Fixed parser."
	compactText2 := "This session is being continued from a previous conversation that ran out of context. Summary block array variant."
	jsonl := strings.Join([]string{
		`{"type":"user","isCompactSummary":true,"message":{"content":` + mustJSON(t, compactText1) + `}}`,
		`{"type":"user","message":{"content":"Real user task title"}}`,
		`{"type":"assistant","message":{"id":"a1","content":[{"type":"text","text":"First turn final answer."}]}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":` + mustJSON(t, compactText2) + `}]}}`,
		`{"type":"assistant","message":{"id":"a2","content":[{"type":"tool_use","id":"tool1","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"type":"assistant","message":{"id":"a3","content":[{"type":"text","text":"Continued cleanly after compaction."}]}}`,
	}, "\n") + "\n"

	msgs := parse(t, "claude", jsonl)
	if len(msgs) != 6 {
		t.Fatalf("expected 6 messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Kind != "compaction" || msgs[3].Kind != "compaction" {
		t.Fatalf("auto-compact messages must have Kind=compaction, got [0]=%q [3]=%q", msgs[0].Kind, msgs[3].Kind)
	}
	if msgs[1].Kind != "user" || msgs[1].Text != "Real user task title" {
		t.Fatalf("real user message altered: %+v", msgs[1])
	}
	// Pre-compaction assistant answer must NOT be retroactively demoted to interim when tools run after compaction.
	if msgs[2].Phase != "" {
		t.Fatalf("pre-compaction final assistant must keep Phase='', got %q", msgs[2].Phase)
	}

	// firstUserTitle must skip leading compaction summary and pick the real user message.
	p := filepath.Join(t.TempDir(), "compact-session.jsonl")
	if err := os.WriteFile(p, []byte(jsonl), 0o600); err != nil {
		t.Fatal(err)
	}
	if gotTitle := firstUserLine(p, "claude"); gotTitle != "Real user task title" {
		t.Fatalf("firstUserLine = %q, want %q", gotTitle, "Real user task title")
	}

	// 5b) Frontend rendering: centered light collapsed <details class="compact-sep"> (zero dark .msg.user), open state preserved across updates.
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebInlinedAppJS(rootDir);
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

assert.ok(cssSrc.includes(".compact-sep > summary.compact-sep-sum") && cssSrc.includes("list-style: none"), "CSS styles .compact-sep disclosure");
const i18nBox = { window: {}, globalThis: {}, localStorage: { getItem: () => null, setItem() {} } };
vm.runInNewContext(i18nSrc, i18nBox, { filename: "web/i18n.js" });
assert.equal(i18nBox.globalThis.CalicoI18n.D.zh["thread.compactContinuation"], "上下文已自动压缩续接");
assert.equal(i18nBox.globalThis.CalicoI18n.D.zh["thread.compactViewSummary"], "查看摘要");
assert.ok(i18nBox.globalThis.CalicoI18n.D.en["thread.compactContinuation"]);
assert.ok(i18nBox.globalThis.CalicoI18n.D.en["thread.compactViewSummary"]);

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
  const listeners = new Map(), styles = new Map();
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
    setAttribute() {}, getAttribute() { return null; }, removeAttribute() {}, hasAttribute() { return false; },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) { for (const fn of [...(listeners.get(t) || [])]) fn({ type: t, target: el, ...ev }); },
    querySelector(sel) { return sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel); }, querySelectorAll() { return []; }, closest() { return null; }, contains: (n) => n === el,
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 600, bottom: 600, width: 600, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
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

const probe = "\nwindow.__CMP = { drawThread, groupThreadMsgs, parseWorkerPromptEnvelope };\n";
vm.runInNewContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
const T = ctx.__CMP;

// Also verify Task 1 frontend envelope parser for new & legacy worker follow-ups
const newFollowEnv = T.parseWorkerPromptEnvelope("Follow-up (ref #t99):\nCheck timeout");
assert.equal(newFollowEnv.isDispatched, true, "new single Follow-up recognized as dispatched envelope");
const newBatchEnv = T.parseWorkerPromptEnvelope("Follow-ups (2):\n\nRef #t99:\nOne\n\nRef #t100:\nTwo");
assert.equal(newBatchEnv.isDispatched, true, "new multi Follow-ups recognized as dispatched envelope");
const legacyFollowEnv = T.parseWorkerPromptEnvelope("[calico] Follow-up for this task\n\n#t88 · 12:00\nLegacy");
assert.equal(legacyFollowEnv.isDispatched, true, "legacy [calico] Follow-up remains supported");

// Compaction rendering: both summaries come as kind="compaction" (5a: the parser marks the prefixed one too)
const wdEl = getEl("#wd-thread");
const msgs = [
  { kind: "user", text: "Initial task brief" },
  { kind: "assistant", text: "Completed step 1." },
  { kind: "compaction", text: "This session is being continued from a previous conversation that ran out of context. Summary #1." },
  { kind: "compaction", text: "This session is being continued from a previous conversation that ran out of context. Summary block array variant." },
  { kind: "assistant", text: "Completed step 2." },
];
T.drawThread(msgs, wdEl, "empty");
const html = wdEl.innerHTML;
const compactMatches = html.match(/<details class="compact-sep"/g) || [];
assert.equal(compactMatches.length, 2, "both compactions render as <details class='compact-sep'>: " + html);
assert.ok(html.includes("上下文已自动压缩续接") && html.includes("查看摘要") && html.includes("›"), "divider includes localized label, action, and chevron");
assert.ok(!html.includes('class="compact-sep" data-seg-key="cmp:turn-0:cmp:0" data-compact-key="turn-0:cmp:0" open'), "collapsed by default (no open attr)");
// Only 1 real user bubble (Initial task brief), NOT 2!
const userBubbleMatches = html.match(/class="msg user/g) || [];
assert.equal(userBubbleMatches.length, 1, "continuation messages must never render as dark .msg.user bubbles, got " + userBubbleMatches.length);

// Toggle open -> persists across subsequent drawThread re-render!
const keyMatch = /data-compact-key="([^"]+)"/.exec(html);
assert.ok(keyMatch, "compact-sep exposes data-compact-key");
const fakeDet = { open: true, dataset: { compactKey: keyMatch[1] }, classList: { contains: (c) => c === "compact-sep", remove() {} } };
wdEl.dispatch("toggle", { target: fakeDet });
T.drawThread([...msgs, { kind: "assistant", text: "Step 3" }], wdEl, "empty");
assert.ok(wdEl.innerHTML.includes('data-compact-key="' + keyMatch[1] + '" open>'), "expanded compaction disclosure stays open across re-renders");

console.log("OK: Claude auto-compact continuation divider verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("Claude auto-compact divider test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: Claude auto-compact continuation divider verified") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
