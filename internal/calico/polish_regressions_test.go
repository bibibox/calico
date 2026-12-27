package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStreamChatNoStaleCompactingTailAfterAgentExits(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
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
				var res any
				switch req.Method {
				case "agent.get":
					// Agent process already exited back to shell (agent: null).
					res = map[string]any{"agent": map[string]any{
						"agent":        nil,
						"agent_status": "",
					}}
				case "pane.read":
					// Scrollback still contains the last status line from before exit.
					res = map[string]any{
						"read": map[string]any{
							"text": "✻ Compacting… (12s · esc to interrupt)\n$ ",
						},
					}
				default:
					res = map[string]any{}
				}
				resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
				_, _ = c2.Write(append(resp, '\n'))
			}()
			return c1, nil
		},
	}

	srv := &Server{
		herdr: newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		home:  home,
		token: "tok",
	}
	srv.herdr.local.conn = mockConn
	sp := &Super{
		s:  srv,
		st: &State{Workers: map[string]*Worker{}},
	}
	// Worker is still briefly marked working during the noAgent grace window.
	sp.st.Workers["wk-compact"] = &Worker{
		Name:   "wk-compact",
		Kind:   "claude",
		PaneID: "w1:p1",
		Status: workerStatusWorking,
		Ended:  false,
	}
	srv.sup = sp

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/panes/w1:p1/chat", nil).WithContext(ctx)
	req.SetPathValue("id", "w1:p1")

	pr, pw := ioPipeRecorder(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.streamChat(pw, req)
	}()

	var livePayload string
	sc := bufio.NewScanner(pr)
	var curEvent string
	for sc.Scan() {
		ln := sc.Text()
		if strings.HasPrefix(ln, "event: ") {
			curEvent = strings.TrimPrefix(ln, "event: ")
			continue
		}
		if curEvent == "live" && strings.HasPrefix(ln, "data: ") {
			livePayload = strings.TrimPrefix(ln, "data: ")
			cancel()
			break
		}
	}
	<-done

	if livePayload == "" {
		t.Fatal("expected SSE live event from streamChat")
	}
	if strings.Contains(livePayload, "Compacting") || strings.Contains(livePayload, `"tail"`) {
		t.Fatalf("exited agent pane leaked stale Compacting tail in live SSE: %s", livePayload)
	}
}

type ssePipeWriter struct {
	hdr    http.Header
	w      *os.File
	cancel context.CancelFunc
}

func ioPipeRecorder(cancel context.CancelFunc) (*os.File, *ssePipeWriter) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	return r, &ssePipeWriter{hdr: http.Header{}, w: w, cancel: cancel}
}

func (p *ssePipeWriter) Header() http.Header         { return p.hdr }
func (p *ssePipeWriter) WriteHeader(int)             {}
func (p *ssePipeWriter) Flush()                      {}
func (p *ssePipeWriter) Write(b []byte) (int, error) { return p.w.Write(b) }

func TestCustomCommandTimeoutPersistsLastError(t *testing.T) {
	t.Parallel()

	newMockServer := func(t *testing.T, screenText string) (*Server, *Super, string) {
		t.Helper()
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		binDir := filepath.Join(home, "bin")
		workDir := filepath.Join(home, "work")
		for _, d := range []string{dataDir, binDir, workDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExecutable(t, binDir, "custom-slow-cli", "#!/bin/sh\nsleep 10\n")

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
					var res any
					switch req.Method {
					case "workspace.create":
						res = map[string]any{
							"workspace": map[string]any{"workspace_id": "ws-slow"},
							"root_pane": map[string]any{"pane_id": "ws-slow:p1"},
						}
					case "pane.send_input":
						res = map[string]any{"ok": true}
					case "agent.get":
						res = map[string]any{"agent": map[string]any{
							"agent":        nil,
							"agent_status": "",
						}}
					case "pane.read":
						res = map[string]any{"read": map[string]any{"text": screenText}}
					case "workspace.close":
						res = map[string]any{"ok": true}
					default:
						res = map[string]any{}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = c2.Write(append(resp, '\n'))
				}()
				return c1, nil
			},
		}

		srv := &Server{
			herdr:                     newHerdr(filepath.Join(home, "unused.sock"), "local", home),
			home:                      home,
			dataDir:                   dataDir,
			token:                     "tok",
			customCommandReadyTimeout: 80 * time.Millisecond,
			customCommandPollInterval: 15 * time.Millisecond,
		}
		srv.herdr.local.conn = mockConn
		sp := &Super{
			s:    srv,
			dir:  dataDir,
			bin:  "calico",
			st:   defaultState(dataDir),
			subs: map[chan struct{}]bool{},
			workerRuntime: workerRuntime{
				lastScreen:  map[string]screenMark{},
				transcripts: map[string]*transcript{},
				noAgent:     map[string]time.Time{},
			},
		}
		sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
			"codex": {
				Command:  filepath.Join(binDir, "custom-slow-cli"),
				DetectAs: "codex",
			},
		}
		srv.sup = sp
		return srv, sp, workDir
	}

	t.Run("timeout_writes_diagnostic_LastError_on_worker", func(t *testing.T) {
		t.Parallel()
		_, sp, workDir := newMockServer(t, "starting wrapper...\n")
		wk, started, err := sp.SpawnWithTopic("codex", workDir, "run check", mainThread, "wk-timeout", "Timeout Check", "router", "", "", "", true, "", "", "")
		if err != nil {
			t.Fatalf("SpawnWithTopic returned sync err: %v", err)
		}
		spawnErr := <-started
		if spawnErr == nil || !strings.Contains(spawnErr.Error(), "custom command did not become ready in time") {
			t.Fatalf("spawnErr = %v, want custom command timeout error", spawnErr)
		}
		sp.mu.Lock()
		got := sp.st.Workers[wk.Name]
		status, ended, lastErr, note := got.Status, got.Ended, got.LastError, got.Note
		sp.mu.Unlock()
		if status != workerStatusFailed || !ended {
			t.Fatalf("worker state = (status=%q ended=%v), want (failed, true)", status, ended)
		}
		if !strings.Contains(lastErr, "custom command did not become ready in time") {
			t.Fatalf("worker LastError = %q, want diagnostic timeout message", lastErr)
		}
		if !strings.Contains(note, "custom command did not become ready in time") {
			t.Fatalf("worker Note = %q, want diagnostic timeout message", note)
		}
	})

	t.Run("parent_ctx_deadline_still_reads_screen_deathReason", func(t *testing.T) {
		t.Parallel()
		srv, _, workDir := newMockServer(t, "booting...\nError: upstream gateway returned 503\n")
		srv.customCommandReadyTimeout = 5 * time.Second
		srv.customCommandPollInterval = 250 * time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()
		ov := EngineLaunchOverride{Command: filepath.Join(srv.home, "bin", "custom-slow-cli"), DetectAs: "codex"}
		_, _, err := srv.startCustomCommandAgentWithPrompt(ctx, "", "codex", ov, "wk-ctx", workDir, "wk-ctx", nil, "")
		if err == nil || !strings.Contains(err.Error(), "Error: upstream gateway returned 503") {
			t.Fatalf("err = %v, want extracted screen error even when parent ctx expired", err)
		}
	})

	t.Run("workerDead_sets_fallback_LastError_when_screen_has_no_deathReason", func(t *testing.T) {
		t.Parallel()
		_, sp, _ := newMockServer(t, "user@host:~$ \n")
		w := &Worker{
			Name:   "wk-silent-exit",
			Kind:   "codex",
			Thread: mainThread,
			PaneID: "ws-slow:p1",
			Status: workerStatusFailed,
			Ended:  true,
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		sp.workerDead(context.Background(), sp.testWorkerObservation(w).workerRef)

		sp.mu.Lock()
		gotErr := w.LastError
		sp.mu.Unlock()
		if !strings.Contains(gotErr, "codex agent exited or failed to start in pane") {
			t.Fatalf("workerDead fallback LastError = %q, want descriptive fallback", gotErr)
		}
	})
}

func TestWorkerExitCompactingClearedAndWebPolish(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("node:assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebInlinedAppJS();
const allAppSrc = bundle.readWebAllAppJS();

// 1) CSS polish checks (zero !important added on new rules, unclipped grips, cursor shield, icon/copy polish)
{
  const label = "web/app.css", src = cssSrc;
  const dragAfter = src.match(/body\.dragging::after\s*\{([^}]*)\}/);
  assert.ok(dragAfter, label + " must define body.dragging::after viewport col-resize shield");
  assert.ok(dragAfter[1].includes("position: fixed;") && dragAfter[1].includes("inset: 0;") && dragAfter[1].includes("cursor: col-resize;"), label + " body.dragging::after must cover viewport with col-resize");
  assert.ok(!dragAfter[1].includes("!important"), label + " body.dragging::after must not use !important");

  const gripBlock = src.match(/\.sd-grip,\s*\.fv-grip,\s*\.td-grip,\s*\.wd-grip\s*\{([^}]*)\}/);
  assert.ok(gripBlock && gripBlock[1].includes("left: 0;") && gripBlock[1].includes("cursor: col-resize;"), label + " drawer grips must anchor at left: 0 so overflow: hidden never clips half the handle");
  assert.ok(src.includes(".sd-grip::after, .fv-grip::after, .td-grip::after, .wd-grip::after"), label + " drawer grips must highlight all four drawer handles cleanly");

  const iconBtnBlock = src.match(/\.icon-btn\s*\{([^}]*)\}/);
  assert.ok(iconBtnBlock && iconBtnBlock[1].includes("cursor: pointer;") && iconBtnBlock[1].includes("transition:"), label + " .icon-btn must include cursor: pointer and smooth hover transition");
  assert.ok(src.includes(".icon-btn svg { pointer-events: none; }"), label + " .icon-btn svg must disable pointer-events to avoid hover jitter");
  assert.ok(src.includes(".router-auth-note .ra-copy[data-copied]:hover"), label + " .ra-copy[data-copied]:hover must stay locked to sage confirmation state");
  assert.ok(src.includes(".td-act:hover { background: var(--st-tint); color: var(--fg); }"), label + " .td-act:hover must use unified --st-tint hover background");
  assert.ok(src.includes(".md-code-bar .md-copy-btn.is-done,\n.md-code-bar .md-copy-btn.is-done:hover,\n.md-code-bar .md-copy-btn.is-done:focus-visible {\n  opacity: 1;"), label + " .md-copy-btn.is-done must remain visible (opacity: 1)");
}

for (const [label, src] of [["web/app.js", allAppSrc]]) {
  const lostCaptureMatches = src.match(/addEventListener\("lostpointercapture",\s*up/g) || [];
  assert.ok(lostCaptureMatches.length >= 3, label + " must attach lostpointercapture cleanup on all three drawer resize grips");
}

// 2) Runtime JS behavior: worker exit clears lingering "Compacting..." in both worker drawer and full-screen pane view
const patchedSrc = appSrc.replace(
  /\n\}\)\(\);\s*$/,
  "\n  globalThis.__polish = {\n" +
  "    setState: (s) => { state = s; },\n" +
  "    setSup: (s) => { sup = s; },\n" +
  "    setView: (v) => { view = v; },\n" +
  "    setCurrent: (c) => { current = c; },\n" +
  "    openWorkerDrawer,\n" +
  "    closeWorkerDrawer,\n" +
  "    drawWdLive,\n" +
  "    renderWdPeekNote,\n" +
  "    syncWorkerDrawerMeta,\n" +
  "    drawLive,\n" +
  "    renderHead,\n" +
  "    resolveThreadLiveContext,\n" +
  "  };\n})();\n"
);

const byId = new Map();
function makeClassList(el) {
  const set = new Set();
  return {
    add: (...cs) => { for (const c of cs) if (c) set.add(c); el._cls = [...set].join(" "); },
    remove: (...cs) => { for (const c of cs) set.delete(c); el._cls = [...set].join(" "); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); el._cls = [...set].join(" "); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "", tag = "DIV") {
  const el = {
    id, tagName: tag, hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    value: "", title: "", href: "", src: "", _cls: "", _html: "", _text: "",
    style: { transform: "", opacity: "", transition: "", setProperty() {}, getPropertyValue: () => "", removeProperty() {} },
    dataset: {}, children: [], selectedOptions: [], options: [], attrs: {}, _qs: {},
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetWidth: 400, offsetHeight: 40, isConnected: true,
    set className(v) { this._cls = String(v || ""); },
    get className() { return this._cls; },
    set innerHTML(v) { this._html = String(v || ""); this._text = this._html.replace(/<[^>]+>/g, ""); },
    get innerHTML() { return this._html; },
    set textContent(v) { this._text = String(v || ""); this._html = this._text; },
    get textContent() { return this._text; },
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    getAttribute(k) { return this.attrs[k] ?? ""; },
    removeAttribute(k) { delete this.attrs[k]; },
    hasAttribute(k) { return k in this.attrs; },
    querySelector(sel) {
      if (sel === ".wd-peek-note-txt") {
        if (!this._html.includes("wd-peek-note-txt")) return null;
        return this._txtNode || (this._txtNode = makeEl("", "SPAN"));
      }
      if (sel === ".live-working") {
        if (!this._html.includes("live-working")) return null;
        return this._lwNode || (this._lwNode = {
          querySelector: (s) => s === "pre" ? (this._preNode || (this._preNode = makeEl("", "PRE"))) : (this._metaNode || (this._metaNode = makeEl("", "SPAN"))),
        });
      }
      if (this._qs[sel]) return this._qs[sel];
      const c = makeEl(id + ":" + sel);
      this._qs[sel] = c;
      return c;
    },
    querySelectorAll() { return []; },
    closest() { return null; },
    contains() { return false; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") this.children.push(n); },
    prepend(...ns) { for (const n of ns) if (n && typeof n === "object") this.children.unshift(n); },
    appendChild(c) { this.children.push(c); return c; },
    insertBefore(n) { this.children.push(n); return n; },
    removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); return c; },
    replaceChildren(...ns) { this.children = ns.filter((n) => n && typeof n === "object"); },
    remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() { this.open = true; }, close() { this.open = false; },
    getBoundingClientRect: () => ({ left: 0, top: 0, width: 400, height: 600, right: 400, bottom: 600 }),
  };
  el.classList = makeClassList(el);
  if (id) byId.set(id, el);
  return el;
}
function getEl(sel) {
  if (!sel || !sel.startsWith("#")) return makeEl();
  const id = sel.slice(1);
  if (!byId.has(id)) {
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    byId.set(id, el);
  }
  return byId.get(id);
}

const sandbox = {
  console, queueMicrotask,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  Promise, Map, Set, WeakMap, URL, URLSearchParams, Date, Math, JSON, RegExp, Error, Number, String, Boolean, Array, Object,
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  innerWidth: 1440, innerHeight: 900, isSecureContext: true,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  crypto: { randomUUID: () => "polish-uuid" },
  performance: { now: () => Date.now() },
  navigator: { userAgent: "Mozilla/5.0", platform: "Linux", clipboard: { writeText: async () => {} } },
  location: { origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "", href: "http://127.0.0.1:7788/" },
  history: { replaceState() {}, pushState() {}, back() {}, state: null },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({ matches: String(q || "").includes("min-width: 1024px"), addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame() {},
  fetch: () => new Promise(() => {}),
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  EventSource: function FakeES() { this.addEventListener = () => {}; this.close = () => {}; },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  HTMLElement: function HTMLElement() {},
  document: {
    hidden: false, visibilityState: "visible",
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    activeElement: null,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (t) => makeEl("", t.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    hasFocus: () => true,
    addEventListener() {}, removeEventListener() {},
  },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
vm.runInContext(patchedSrc, sandbox);
const T = sandbox.__polish;
assert.ok(T, "polish test harness must initialize");

// Case A: Worker drawer showing "Compacting..." clears immediately when worker exits even if shell pane briefly remains in state.shells
T.setSup({
  workers: [{ name: "wk-1", label: "Fixer", kind: "claude", pane_id: "p1", status: "working", ended: false }],
  entries: [], pending: [], pinned: [], pinned_topics: [],
});
T.setState({
  agents: [{ pane_id: "p1", name: "wk-1", kind: "claude", status: "working", is_agent: true }],
  shells: [], machines: [],
});
T.openWorkerDrawer({ worker: "wk-1", paneId: "p1", title: "Fixer" });
T.drawWdLive({ status: "working", tail: "Compacting...", meta: "12s" });
const peekEl = getEl("#wd-peek-note");
const peekWorkingTxt = peekEl._txtNode?.textContent || peekEl.textContent;
assert.equal(peekEl._mode, "working", "working worker drawer should display working peek note");
assert.ok(peekWorkingTxt.includes("Compacting..."), "peek note should show live Compacting... while working, got: " + JSON.stringify(peekWorkingTxt));

// Worker exits to shell: sup.workers[0].ended = true, pane moved from state.agents to state.shells
T.setSup({
  workers: [{ name: "wk-1", label: "Fixer", kind: "claude", pane_id: "p1", status: "gone", ended: true }],
  entries: [], pending: [], pinned: [], pinned_topics: [],
});
T.setState({
  agents: [],
  shells: [{ pane_id: "p1", name: "wk-1", status: "shell", is_agent: false }],
  machines: [],
});
// Late buffered live event must NOT resurrect Compacting...
T.drawWdLive({ status: "working", tail: "Compacting...", meta: "13s" });
assert.equal(peekEl._mode, "plain", "ended worker must reset peek note mode to plain");
assert.ok(!peekEl.textContent.includes("Compacting"), "ended worker must never retain Compacting... in peek note");
assert.equal(T.resolveThreadLiveContext(getEl("#wd-thread")).isEnded, true, "wd-thread live context must report ended=true");

// Case B: Full-screen pane view (#thread + #live) redraws and drops running Compacting state on worker exit
T.setView("pane");
T.setCurrent("p2");
T.setSup({
  workers: [{ name: "wk-2", label: "Builder", kind: "claude", pane_id: "p2", status: "working", ended: false }],
  entries: [], pending: [], pinned: [], pinned_topics: [],
});
T.setState({
  agents: [{ pane_id: "p2", name: "wk-2", kind: "claude", status: "working", is_agent: true }],
  shells: [], machines: [],
});
const th = getEl("#thread");
let redrawCalls = 0;
th._msgs = [{ kind: "tool", name: "Bash", text: "go test" }];
th._lastLiveWorking = true;
th._isEnded = false;
th._redraw = () => { redrawCalls++; th._lastLiveWorking = false; th._isEnded = true; };
T.drawLive({ status: "working", tail: "Compacting...", meta: "8s" });
assert.equal(getEl("#live").hidden, false, "live working bar shown while active");

// Pane exits back to shell and worker ends
T.setSup({
  workers: [{ name: "wk-2", label: "Builder", kind: "claude", pane_id: "p2", status: "failed", ended: true }],
  entries: [], pending: [], pinned: [], pinned_topics: [],
});
T.setState({
  agents: [],
  shells: [{ pane_id: "p2", name: "wk-2", status: "shell", is_agent: false }],
  machines: [],
});
T.renderHead();
assert.equal(getEl("#live").hidden, true, "#live must hide when worker ends");
assert.equal(redrawCalls, 1, "renderHead must trigger #thread redraw to clear running Compacting whisper");
assert.equal(T.resolveThreadLiveContext(th).isEnded, true, "#thread live context must report ended=true");
assert.equal(T.resolveThreadLiveContext(th).liveTail, "", "#thread liveTail must be empty once ended");

console.log("ALL_POLISH_REGRESSION_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("web polish regression test failed: %v\n%s", err, out)
	}
}
