package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAskSilencedStateSuperAndStreamChatSSE(t *testing.T) {
	t.Parallel()

	const trustMenuScreen = "Do you trust the contents of this directory?\n\n" +
		"Working with untrusted contents comes with higher risk of prompt injection.\n\n" +
		"› 1. Yes, continue\n" +
		"  2. No, quit\n\n" +
		"Press enter to continue"

	const idlePromptScreen = "OpenAI Codex\n\nReady for instructions.\n› "

	type mockHerdr struct {
		mu        sync.Mutex
		agentName string
		agentKind string
		agentSt   string
		screen    string
		readErr   error
	}

	makeConn := func(m *mockHerdr) *herdrConn {
		return &herdrConn{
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
					m.mu.Lock()
					name := m.agentName
					kind := m.agentKind
					st := m.agentSt
					scr := m.screen
					rErr := m.readErr
					m.mu.Unlock()

					if req.Method == "pane.read" && rErr != nil {
						b, _ := json.Marshal(map[string]any{
							"id":    req.ID,
							"error": map[string]any{"code": "read_failed", "message": rErr.Error()},
						})
						_, _ = c2.Write(append(b, '\n'))
						return
					}

					var res any
					switch req.Method {
					case "agent.get":
						var ak *string
						if kind != "" {
							k := kind
							ak = &k
						}
						res = map[string]any{
							"agent": map[string]any{
								"name":         name,
								"agent":        ak,
								"agent_status": st,
								"cwd":          "/tmp/repo",
							},
						}
					case "pane.read":
						res = map[string]any{
							"read": map[string]any{
								"text":     scr,
								"revision": 1,
							},
						}
					default:
						res = map[string]any{"ok": true}
					}
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
					_, _ = c2.Write(append(b, '\n'))
				}()
				return c1, nil
			},
		}
	}

	waitLive := func(t *testing.T, rec *sseTestRecorder, pred func(map[string]any) bool) map[string]any {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			evs := rec.events()
			for i := len(evs) - 1; i >= 0; i-- {
				if evs[i].Event == "live" && pred(evs[i].Data) {
					return evs[i].Data
				}
			}
			select {
			case <-rec.flushed:
			case <-deadline:
				t.Fatalf("timed out waiting for live SSE event; got %+v", rec.events())
			}
		}
	}

	t.Run("bypass_silenced_then_escalates_after_grace_and_menu_disappearance", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		nowMu := sync.Mutex{}
		curNow := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
		getNow := func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return curNow
		}
		setNow := func(next time.Time) {
			nowMu.Lock()
			curNow = next
			nowMu.Unlock()
		}

		mh := &mockHerdr{
			agentName: "wk-codex",
			agentKind: "codex",
			agentSt:   "idle", // herdr idle while folder-trust prompt is visible -> idleButAsking -> blocked
			screen:    trustMenuScreen,
		}
		h := newHerdr(filepath.Join(dir, "mock.sock"), "hub", dir)
		h.local.conn = makeConn(mh)

		st := defaultState(dir)
		st.Settings.AskPermissions = false
		st.Workers["wk-codex"] = &Worker{
			Name:      "wk-codex",
			PaneID:    "w2:p1",
			Kind:      "codex",
			Status:    "blocked",
			CreatedAt: curNow.Add(-2 * time.Second),
		}
		sp := &Super{
			dir:   dir,
			st:    st,
			subs:  map[chan struct{}]bool{},
			nowFn: getNow,
			workerRuntime: workerRuntime{
				bypassBlockedGraceOverride: 28 * time.Second,
				workerBlockedAt:            map[string]time.Time{"wk-codex": curNow},
			},
		}
		srv := &Server{herdr: h, home: dir, sup: sp}
		sp.s = srv

		// 1) Inside 28s grace window: /api/state, /api/super, and /api/super/worker keep raw blocked + ask_silenced=true.
		kindStr := "codex"
		nameStr := "wk-codex"
		snap := herdrSnapshot{
			ws: []Workspace{{ID: "w2", Number: 2, Label: "wk-codex"}},
			panes: []Pane{{
				ID:          "w2:p1",
				WorkspaceID: "w2",
				Agent:       &kindStr,
				AgentStatus: "blocked",
			}},
			agents: []Agent{{PaneID: "w2:p1", Name: &nameStr, Agent: &kindStr, AgentStatus: "blocked"}},
		}
		ps := srv.stateFromSnapshot(context.Background(), snap)
		if len(ps.Agents) != 1 || ps.Agents[0].Status != "blocked" || !ps.Agents[0].AskSilenced {
			t.Fatalf("stateFromSnapshot during grace = %+v, want status=blocked ask_silenced=true", ps.Agents)
		}

		sv := srv.superStateWithLive(map[string]liveAgent{})
		if len(sv.Workers) != 1 || sv.Workers[0].Status != "blocked" || !sv.Workers[0].AskSilenced {
			t.Fatalf("superStateWithLive during grace = %+v, want status=blocked ask_silenced=true", sv.Workers)
		}
		// Must stay ephemeral on view copy, never persisted onto sp.st.Workers.
		if sp.st.Workers["wk-codex"].AskSilenced {
			t.Fatal("AskSilenced must not be mutated on sp.st.Workers")
		}

		recDetail := httptest.NewRecorder()
		reqDetail := httptest.NewRequest(http.MethodGet, "/api/super/worker/wk-codex", nil)
		reqDetail.SetPathValue("name", "wk-codex")
		srv.superWorker(recDetail, reqDetail)
		if recDetail.Code != http.StatusOK {
			t.Fatalf("GET /api/super/worker/wk-codex status = %d", recDetail.Code)
		}
		var detailResp struct {
			Worker Worker `json:"worker"`
		}
		if err := json.Unmarshal(recDetail.Body.Bytes(), &detailResp); err != nil {
			t.Fatalf("decode worker detail: %v", err)
		}
		if detailResp.Worker.Status != "blocked" || !detailResp.Worker.AskSilenced || detailResp.Worker.DisplayStatus != "working" {
			t.Fatalf("worker detail during grace = %+v, want status=blocked ask_silenced=true display_status=working", detailResp.Worker)
		}

		// 2) streamChat SSE during grace: status=blocked, ask_silenced=true, asking=false, NO approval!
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w2:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w2:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evSilenced := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "blocked" && d["ask_silenced"] == true
		})
		if evSilenced["asking"] != false || evSilenced["display_status"] != "working" {
			t.Fatalf("silenced live event asking = %v display_status = %v, want asking=false display_status=working: %+v", evSilenced["asking"], evSilenced["display_status"], evSilenced)
		}
		if _, hasApproval := evSilenced["approval"]; hasApproval {
			t.Fatalf("silenced live event must omit approval, got %+v", evSilenced)
		}

		// 3) Advance past 28s grace -> ask_silenced clears and streamChat surfaces approval via screenAsks!
		setNow(curNow.Add(30 * time.Second))
		psAfter := srv.stateFromSnapshot(context.Background(), snap)
		if psAfter.Agents[0].Status != "blocked" || psAfter.Agents[0].AskSilenced {
			t.Fatalf("stateFromSnapshot after 28s = %+v, want status=blocked ask_silenced=false", psAfter.Agents[0])
		}
		svAfter := srv.superStateWithLive(map[string]liveAgent{})
		if svAfter.Workers[0].Status != "blocked" || svAfter.Workers[0].AskSilenced {
			t.Fatalf("superStateWithLive after 28s = %+v, want status=blocked ask_silenced=false", svAfter.Workers[0])
		}

		evEscalated := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "blocked" && d["asking"] == true && d["approval"] != nil
		})
		if evEscalated["ask_silenced"] == true || evEscalated["display_status"] != "blocked" || evEscalated["blocked_kind"] != blockedKindRouter {
			t.Fatalf("escalated live event must not be ask_silenced and must have display_status=blocked blocked_kind=router: %+v", evEscalated)
		}

		// 4) Menu disappears while herdr status stays "blocked" -> streamChat reads screen, sees !screenAsks, emits asking=false without approval!
		mh.mu.Lock()
		mh.agentSt = "blocked"
		mh.screen = idlePromptScreen
		mh.mu.Unlock()

		evMenuGone := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "blocked" && d["asking"] == false && d["ask_silenced"] == nil
		})
		if _, hasApproval := evMenuGone["approval"]; hasApproval {
			t.Fatalf("menu-gone live event must omit approval: %+v", evMenuGone)
		}

		// 5) Grey background waiting -> streamChat emits status=waiting cleanly without ask_silenced or approval.
		mh.mu.Lock()
		mh.agentSt = "waiting"
		mh.mu.Unlock()

		evWaiting := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "waiting"
		})
		if _, hasApproval := evWaiting["approval"]; hasApproval || evWaiting["ask_silenced"] == true {
			t.Fatalf("waiting live event must stay neutral waiting: %+v", evWaiting)
		}

		cancel()
		<-done
	})

	t.Run("read_error_when_unsilenced_blocked_does_not_emit_false_asking_false", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		mh := &mockHerdr{
			agentName: "standalone-codex",
			agentKind: "codex",
			agentSt:   "blocked",
			readErr:   errors.New("transient rpc error"),
		}
		h := newHerdr(filepath.Join(dir, "mock.sock"), "hub", dir)
		h.local.conn = makeConn(mh)
		srv := &Server{herdr: h, home: dir}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w9:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w9:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		ev := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "blocked"
		})
		if _, hasAsking := ev["asking"]; hasAsking {
			t.Fatalf("failed screen read must not falsely emit asking=%v: %+v", ev["asking"], ev)
		}
		if _, hasApproval := ev["approval"]; hasApproval {
			t.Fatalf("failed screen read must not emit approval: %+v", ev)
		}

		cancel()
		<-done
	})

	t.Run("ask_permissions_true_never_silences_and_surfaces_immediately", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		now := time.Now()
		mh := &mockHerdr{
			agentName: "wk-confirm",
			agentKind: "codex",
			agentSt:   "blocked",
			screen:    trustMenuScreen,
		}
		h := newHerdr(filepath.Join(dir, "mock.sock"), "hub", dir)
		h.local.conn = makeConn(mh)

		st := defaultState(dir)
		st.Settings.AskPermissions = true
		st.Workers["wk-confirm"] = &Worker{
			Name:      "wk-confirm",
			PaneID:    "w5:p1",
			Kind:      "codex",
			Status:    "blocked",
			CreatedAt: now,
		}
		sp := &Super{
			dir:  dir,
			st:   st,
			subs: map[chan struct{}]bool{},
			workerRuntime: workerRuntime{
				workerBlockedAt: map[string]time.Time{"wk-confirm": now},
			},
		}
		srv := &Server{herdr: h, home: dir, sup: sp}
		sp.s = srv

		sv := srv.superStateWithLive(map[string]liveAgent{})
		if len(sv.Workers) != 1 || sv.Workers[0].AskSilenced {
			t.Fatalf("AskPermissions=true must not set AskSilenced on superView: %+v", sv.Workers)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w5:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w5:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		ev := waitLive(t, rec, func(d map[string]any) bool {
			return d["status"] == "blocked" && d["asking"] == true && d["approval"] != nil
		})
		if ev["ask_silenced"] == true || ev["blocked_kind"] != "" {
			t.Fatalf("AskPermissions=true live event must not set ask_silenced and must say it waits on the human: %+v", ev)
		}

		cancel()
		<-done
	})
}

func TestAskSilencedFrontendDisplayAndBlockedClearRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cacheSrc = fs.readFileSync("web/cache.js", "utf8");
const webAppSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();

// Verify cache.js preserves ask_silenced on both workers and agents.
{
  const cacheSandbox = { window: {}, console };
  cacheSandbox.globalThis = cacheSandbox;
  vm.runInNewContext(cacheSrc, cacheSandbox);
  const compact = cacheSandbox.window.__calicoCache.compactPayload(
    {
      router: { alive: true, status: "idle", kind: "codex" },
      entries: [],
      workers: [{ name: "wk-codex", pane_id: "w2:p1", kind: "codex", status: "blocked", ask_silenced: true }],
    },
    {
      ok: true,
      agents: [{ pane_id: "w2:p1", name: "wk-codex", kind: "codex", status: "blocked", ask_silenced: true, is_agent: true }],
      shells: [],
      machines: [],
    }
  );
  assert.equal(compact.sup.workers[0].ask_silenced, true, "cache.js must preserve worker.ask_silenced");
  assert.equal(compact.state.agents[0].ask_silenced, true, "cache.js must preserve agent.ask_silenced");
}

async function runSuite(dir, appSrc) {
  const label = dir + "/app.js";
  const i18nSrc = fs.readFileSync(dir + "/i18n.js", "utf8");
  let fakeNow = 1700000000000;
  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id,
      tagName: tag.toUpperCase(),
      hidden: false,
      disabled: false,
      open: true,
      value: "",
      title: "",
      _textContent: "",
      _innerHTML: "",
      _className: "",
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      dataset: {},
      children: [],
      selectedOptions: [],
      options: [],
      scrollTop: 0,
      scrollHeight: 200,
      clientHeight: 200,
      clientWidth: 400,
      scrollWidth: 400,
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentNode;
        if (!p || !Array.isArray(p.children)) return null;
        const i = p.children.indexOf(el);
        return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      get textContent() { return el._textContent; },
      set textContent(v) { el._textContent = String(v ?? ""); },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); el.children = []; },
      setAttribute(k, v) {
        const s = String(v);
        attrs.set(k, s);
        if (k === "class") el.className = s;
        if (k === "title") el.title = s;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = s;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(c) {
        if (!c) return c;
        if (c.tagName === "FRAGMENT") {
          for (const x of [...c.children]) el.appendChild(x);
          c.children = [];
          return c;
        }
        if (c.parentNode && c.parentNode !== el && Array.isArray(c.parentNode.children)) {
          const idx = c.parentNode.children.indexOf(c);
          if (idx >= 0) c.parentNode.children.splice(idx, 1);
        }
        c.parentNode = el;
        c.parentElement = el;
        if (!el.children.includes(c)) el.children.push(c);
        return c;
      },
      insertBefore(c, ref) {
        if (!ref) return el.appendChild(c);
        if (c.parentNode && Array.isArray(c.parentNode.children)) {
          const old = c.parentNode.children.indexOf(c);
          if (old >= 0) c.parentNode.children.splice(old, 1);
        }
        c.parentNode = el;
        c.parentElement = el;
        const idx = el.children.indexOf(ref);
        if (idx >= 0) el.children.splice(idx, 0, c);
        else el.children.push(c);
        return c;
      },
      append(...nodes) { for (const n of nodes) el.appendChild(n); },
      prepend(...nodes) { for (let i = nodes.length - 1; i >= 0; i--) el.insertBefore(nodes[i], el.firstChild); },
      removeChild(c) {
        const idx = el.children.indexOf(c);
        if (idx >= 0) el.children.splice(idx, 1);
        if (c) { c.parentNode = null; c.parentElement = null; }
        return c;
      },
      remove() { el.parentNode?.removeChild?.(el); },
      replaceChildren(...nodes) {
        for (const c of el.children) { c.parentNode = null; c.parentElement = null; }
        el.children = [];
        for (const n of nodes) el.appendChild(n);
      },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      focus() {},
      blur() {},
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el || el.children.some((c) => c.contains?.(x)); },
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        if (sel.startsWith("#")) return getEl(sel);
        return null;
      },
      querySelectorAll() { return []; },
      getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 400, width: 400, height: 40 }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel.replace(/^#/, "")));
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;
  getEl("#worker-drawer").hidden = false;

  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };

  const sandbox = {
    console,
    setTimeout: () => 1,
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; },
    cancelAnimationFrame() {},
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
      clipboard: { writeText: async () => {} },
      setAppBadge: () => Promise.resolve(),
      clearAppBadge: () => Promise.resolve(),
    },
    localStorage,
    sessionStorage: localStorage,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => "{}" }),
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      hidden: false,
      title: "Calico",
      activeElement: null,
      head: makeEl("head", "HEAD"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener() {},
      removeEventListener() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, width: 1440, offsetTop: 0, scale: 1, addEventListener() {} },
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);

  const marker = "boot();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": boot() marker found");
  const patched = appSrc.slice(0, idx) +
    "window.__T = {" +
    "  setSup: (s) => { sup = s; }," +
    "  setState: (s) => { state = s; localState = s; }," +
    "  setView: (v, cur) => { view = v; current = cur || null; }," +
    "  setActiveWorker: (key, name, paneId) => { activeWorkerKey = key; wdWorkerName = name; wdPaneId = paneId; wdWasLive = !!paneId; }," +
    "  resolveEffectiveWorkerStatus, effectiveAgentStatus, workerStatus, workerBusy, hasActiveWork," +
    "  workerStateFingerprint, itemSpec, herdStateOf, renderHead, drawLive," +
    "  syncWorkerDrawerMeta, renderWdPeekNote, drawWdLive, resolveThreadLiveContext," +
    "  blockedAskPendingItems, toast," +
    "};\n" +
    appSrc.slice(idx + marker.length);
  vm.runInContext(patched, ctx);
  const T = sandbox.__T;
  const toastsEl = getEl("#toasts");
  const wdStatusEl = getEl("#wd-status");
  const wdPeekNoteEl = getEl("#wd-peek-note");
  const wdLiveEl = getEl("#wd-live");
  const wdThreadEl = getEl("#wd-thread");
  const liveEl = getEl("#live");
  const threadEl = getEl("#thread");
  const dStatusEl = getEl("#d-status");

  // ── 1) Bypass silenced startup: neutral processing state everywhere, zero orange ──
  // The Hub projects display_status; raw status/ask_silenced stay for business conditions.
  const silencedWorkerStarting = { name: "wk-codex", label: "代码排查", pane_id: "w2:p1", kind: "codex", status: "starting", display_status: "starting", cwd: "/tmp/repo" };
  const silencedWorkerBlocked = { name: "wk-codex", label: "代码排查", pane_id: "w2:p1", kind: "codex", status: "blocked", ask_silenced: true, display_status: "working", cwd: "/tmp/repo" };
  const silencedAgent = { pane_id: "w2:p1", name: "wk-codex", label: "代码排查", kind: "codex", status: "blocked", ask_silenced: true, display_status: "working", is_agent: true, cwd: "/tmp/repo" };

  // 1a) Worker still "starting" in /api/super while /api/state already shows blocked + ask_silenced=true.
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [silencedWorkerStarting], pending: [], pinned: [] });
  T.setState({ ok: true, agents: [silencedAgent], shells: [], machines: [] });
  assert.equal(T.resolveEffectiveWorkerStatus(silencedWorkerStarting, silencedAgent), "starting", label + ": starting worker + silenced blocked agent stays starting");
  assert.equal(T.effectiveAgentStatus(silencedAgent), "starting", label + ": effectiveAgentStatus stays starting");
  assert.equal(T.workerStatus(silencedWorkerStarting), "starting", label + ": workerStatus stays starting");
  assert.equal(T.workerBusy(silencedWorkerStarting), true, label + ": silenced worker counts as busy");
  assert.equal(T.hasActiveWork(), true, label + ": hasActiveWork stays true while silenced");

  // 1b) Both /api/super and /api/state show blocked + ask_silenced=true, and /api/super-only (liveAgent=null).
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [silencedWorkerBlocked], pending: [], pinned: [] });
  T.setState({ ok: true, agents: [], shells: [], machines: [] });
  assert.equal(T.resolveEffectiveWorkerStatus(silencedWorkerBlocked, null), "working", label + ": /api/super-only silenced blocked worker normalizes to working");
  assert.equal(T.workerStatus(silencedWorkerBlocked), "working", label + ": workerStatus without liveAgent respects w.ask_silenced");

  T.setState({ ok: true, agents: [silencedAgent], shells: [], machines: [] });
  assert.equal(T.resolveEffectiveWorkerStatus(silencedWorkerBlocked, silencedAgent), "working", label + ": silenced blocked worker+agent normalizes to working");
  assert.equal(T.effectiveAgentStatus(silencedAgent), "working", label + ": effectiveAgentStatus normalizes to working");
  assert.equal(T.herdStateOf(silencedAgent), "running", label + ": sidebar herdStateOf is running (not blocked)");

  const specSilenced = T.itemSpec(silencedAgent);
  assert.equal(specSilenced.html.includes("is-blocked"), false, label + ": sidebar item must NOT have is-blocked during silence");
  assert.equal(specSilenced.html.includes("等你确认"), false, label + ": sidebar item must NOT show 等你确认 during silence");
  assert.equal(specSilenced.html.includes("dot working"), true, label + ": sidebar item uses neutral working dot during silence");

  // Worker drawer & pane header during silence
  T.setView("calico", null);
  T.setActiveWorker("w:wk-codex", "wk-codex", "w2:p1");
  T.syncWorkerDrawerMeta();
  assert.equal(wdStatusEl.className, "status working", label + ": worker drawer header stays neutral working during silence");
  assert.equal(wdStatusEl.innerHTML.includes("等你确认"), false, label + ": worker drawer header must NOT say 等你确认 during silence");
  assert.equal(wdPeekNoteEl.textContent.includes("等待你确认"), false, label + ": worker drawer peek note must NOT say 等待你确认 during silence");
  T.drawWdLive({ status: "blocked", ask_silenced: true, display_status: "working", asking: false });
  assert.equal(wdLiveEl.hidden, true, label + ": silenced live SSE keeps #wd-live hidden");
  assert.equal(wdThreadEl.classList.contains("asking"), false, label + ": silenced live SSE keeps #wd-thread without .asking");

  // Full pane view during silence
  T.setView("pane", "w2:p1");
  T.renderHead();
  assert.equal(dStatusEl.className, "status working", label + ": pane header stays neutral working during silence");
  T.drawLive({ status: "blocked", ask_silenced: true, display_status: "working", asking: false });
  assert.equal(liveEl.hidden, true, label + ": silenced live SSE keeps #live hidden");
  assert.equal(threadEl.classList.contains("asking"), false, label + ": silenced live SSE keeps #thread without .asking");

  const fpSilenced = T.workerStateFingerprint();

  // ── 2) Real confirmation / 28s escalation: ask_silenced=false upgrades cleanly to orange ──
  const escalatedWorker = { name: "wk-codex", label: "代码排查", pane_id: "w2:p1", kind: "codex", status: "blocked", display_status: "blocked", cwd: "/tmp/repo" };
  const escalatedAgent = { pane_id: "w2:p1", name: "wk-codex", label: "代码排查", kind: "codex", status: "blocked", ask_silenced: false, display_status: "blocked", is_agent: true, cwd: "/tmp/repo" };
  const sampleApproval = { id: "dlg-trust", question: "Do you trust this directory?", choices: [{ text: "1", label: "Yes, continue", current: true, keys: ["1", "enter"] }] };
  const escalatedAsk = { id: "ask:w2:p1", kind: "ask", pane_id: "w2:p1", name: "wk-codex", ask: sampleApproval };
  // The Hub's state snapshot: herdr still says blocked; state.todo says whether a dialog waits.
  const hubSnap = (todo) => T.setState({ ok: true, agents: [escalatedAgent], shells: [], machines: [], todo });
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [escalatedWorker], pending: [], pinned: [] });
  hubSnap([escalatedAsk]);

  assert.notEqual(T.workerStateFingerprint(), fpSilenced, label + ": workerStateFingerprint must invalidate when ask_silenced flips");
  assert.equal(T.effectiveAgentStatus(escalatedAgent), "blocked", label + ": escalated agent status becomes blocked");
  assert.equal(T.workerStatus(escalatedWorker), "blocked", label + ": escalated workerStatus becomes blocked");
  assert.equal(T.herdStateOf(escalatedAgent), "blocked", label + ": sidebar herdStateOf upgrades to blocked");

  const specEsc = T.itemSpec(escalatedAgent);
  assert.equal(specEsc.html.includes("is-blocked"), true, label + ": escalated sidebar item shows is-blocked");
  assert.equal(specEsc.html.includes("等你确认"), true, label + ": escalated sidebar item shows 等你确认");

  T.setView("calico", null);
  T.setActiveWorker("w:wk-codex", "wk-codex", "w2:p1");
  T.drawWdLive({ status: "blocked", display_status: "blocked", asking: true, approval: sampleApproval });
  T.syncWorkerDrawerMeta();
  assert.equal(wdStatusEl.className, "status blocked", label + ": escalated drawer header shows status blocked");
  assert.equal(wdLiveEl.hidden, false, label + ": escalated drawer shows approval card");
  assert.equal(wdThreadEl.classList.contains("asking"), true, label + ": escalated drawer adds .asking class");
  assert.equal(wdPeekNoteEl.textContent.includes("等待你确认"), true, label + ": escalated drawer peek note says 等待你确认");

  // What it waits for besides you: the header, the footer and the card say one thing, and so when it changes under an open card.
  const waits = (kind) => {
    T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [{ ...escalatedWorker, blocked_kind: kind }], pending: [], pinned: [] });
    T.setState({ ok: true, agents: [{ ...escalatedAgent, blocked_kind: kind }], shells: [], machines: [], todo: [escalatedAsk] });
    T.drawWdLive({ status: "blocked", display_status: "blocked", asking: true, approval: sampleApproval, blocked_kind: kind || undefined });
    T.syncWorkerDrawerMeta();
    return [wdStatusEl.className, wdPeekNoteEl.textContent.split(" · ")[0], wdLiveEl.innerHTML.match(/class="(dot[^"]*)"/)[1]];
  };
  assert.deepEqual(waits("router"), ["status blocked is-router", "等 Calico 处理", "dot blocked is-router"], label);
  assert.deepEqual(waits("quota"), ["status blocked is-quota", "额度已满", "dot blocked is-quota"], label);
  assert.deepEqual(waits(""), ["status blocked", "等待你确认", "dot blocked"], label);
  // The live event's word goes first; a node's has none, and the Hub's state tells.
  const cardDot = (box, blocked_kind) => {
    const live = { status: "blocked", display_status: "blocked", asking: true, approval: sampleApproval, blocked_kind };
    if (box === liveEl) T.drawLive(live); else T.drawWdLive(live);
    return box.innerHTML.match(/class="(dot[^"]*)"/)[1];
  };
  waits("router");
  T.setView("pane", "w2:p1");
  for (const box of [liveEl, wdLiveEl]) {
    assert.equal(cardDot(box, undefined), "dot blocked is-router", label);
    assert.equal(cardDot(box, ""), "dot blocked", label);
    assert.equal(cardDot(box, "quota"), "dot blocked is-quota", label);
  }
  T.setView("calico", null);
  const spent = { status: "error", display_status: "error", error_kind: "quota", last_error: "Quota limit reached" };
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [{ ...escalatedWorker, ...spent }], pending: [], pinned: [] });
  T.setState({ ok: true, agents: [{ ...escalatedAgent, ...spent }], shells: [], machines: [], todo: [] });
  T.drawWdLive({ status: "error", display_status: "error" });
  T.syncWorkerDrawerMeta();
  assert.equal(wdStatusEl.className, "status error is-quota", label);
  assert.equal(wdPeekNoteEl.textContent, "额度已满 · 可换个模型继续，或等额度重置", label + ": not watched on: it can't go on");
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [escalatedWorker], pending: [], pinned: [] });
  hubSnap([escalatedAsk]);
  T.drawWdLive({ status: "blocked", display_status: "blocked", asking: true, approval: sampleApproval });

  // The Hub can drop the dialog before the next live event arrives.
  hubSnap([]);
  T.syncWorkerDrawerMeta();
  assert.ok(wdStatusEl.innerHTML.includes("待查看"), label + ": the Hub's queue updates the drawer header");
  assert.equal(wdPeekNoteEl.textContent, sandbox.CalicoI18n.t("worker.peekMonitoring"), label + ": the Hub's queue clears the confirmation footer");
  hubSnap([escalatedAsk]);
  T.drawWdLive({ status: "blocked", asking: true, approval: sampleApproval });
  assert.equal(wdPeekNoteEl.textContent, sandbox.CalicoI18n.t("worker.peekBlocked"), label + ": a new prompt restores the footer");

  // ── 3) Menu disappears while raw status is STILL blocked -> the live card and the Hub's queue clear everything ──
  toastsEl.replaceChildren();
  T.toast("代码排查 需要你确认", "attn", { key: "blocked:w2:p1", tag: "blocked", paneId: "w2:p1", worker: "wk-codex" });
  assert.equal(T.blockedAskPendingItems().length, 1, label + ": escalated pane appears in pending asks");
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w2:p1"), true, label + ": blocked toast mounted before clear");

  // 3a) Worker drawer drawWdLive receives { status: "blocked", asking: false }, then the Hub drops the dialog
  T.drawWdLive({ status: "blocked", asking: false });
  assert.equal(wdLiveEl.hidden, true, label + ": drawWdLive hides #wd-live on blocked+asking:false");
  assert.equal(wdThreadEl.classList.contains("asking"), false, label + ": drawWdLive clears .asking on blocked+asking:false");
  assert.equal(wdPeekNoteEl.textContent.includes("等待你确认"), false, label + ": peek note retracts 等待你确认 on blocked+asking:false");
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w2:p1"), false, label + ": drawWdLive(blocked+asking:false) dismisses blocked toast");
  hubSnap([]);
  T.syncWorkerDrawerMeta();
  assert.equal(T.blockedAskPendingItems().length, 0, label + ": the Hub's empty queue retracts pending ask item");
  const viewStatus = sandbox.CalicoI18n.t("worker.viewStatus");
  assert.equal(T.itemSpec(escalatedAgent).patch.statusTitle, viewStatus);
  assert.ok(wdStatusEl.innerHTML.includes(viewStatus), label + ": the drawer no longer requests confirmation");
  sandbox.CalicoI18n.setLang("en", { notify: false });
  assert.equal(T.itemSpec(escalatedAgent).patch.statusTitle, "View status");
  sandbox.CalicoI18n.setLang("zh", { notify: false });

  // 3b) The menu returns and the Hub queues it again; then the full pane's drawLive(blocked+asking:false) and the Hub clear it.
  hubSnap([escalatedAsk]);
  T.drawWdLive({ status: "blocked", asking: true, approval: sampleApproval });
  assert.equal(T.itemSpec(escalatedAgent).patch.statusTitle, sandbox.CalicoI18n.t("side.herdBlockedCue"));
  assert.equal(T.blockedAskPendingItems().length, 1, label + ": a re-queued dialog restores pending ask item");
  T.toast("代码排查 需要你确认", "attn", { key: "blocked:w2:p1", tag: "blocked", paneId: "w2:p1", worker: "wk-codex" });
  T.setView("pane", "w2:p1");
  T.drawLive({ status: "blocked", asking: true, approval: sampleApproval });
  assert.equal(liveEl.hidden, false, label + ": drawLive shows approval when asking:true");
  assert.equal(threadEl.classList.contains("asking"), true, label + ": drawLive sets .asking");
  T.drawLive({ status: "blocked", asking: false });
  assert.equal(liveEl.hidden, true, label + ": drawLive hides #live on blocked+asking:false");
  assert.equal(threadEl.classList.contains("asking"), false, label + ": drawLive clears .asking on blocked+asking:false");
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w2:p1"), false, label + ": drawLive(blocked+asking:false) dismisses blocked toast");
  hubSnap([]);
  T.renderHead();
  assert.equal(T.blockedAskPendingItems().length, 0, label + ": the Hub's empty queue retracts pending ask item");
  assert.ok(dStatusEl.innerHTML.includes(viewStatus), label + ": the pane header follows the Hub's queue");

  // ── 4) Grey background waiting preserved end-to-end ──
  const waitWorker = { name: "wk-wait", label: "后台构建", pane_id: "w3:p1", kind: "codex", status: "waiting", cwd: "/tmp/repo" };
  const waitAgent = { pane_id: "w3:p1", name: "wk-wait", label: "后台构建", kind: "codex", status: "waiting", is_agent: true, cwd: "/tmp/repo" };
  T.setSup({ router: { alive: true, status: "idle" }, entries: [], workers: [waitWorker], pending: [], pinned: [] });
  T.setState({ ok: true, agents: [waitAgent], shells: [], machines: [] });

  assert.equal(T.resolveEffectiveWorkerStatus(waitWorker, waitAgent), "waiting", label + ": waiting preserved in resolveEffectiveWorkerStatus");
  assert.equal(T.effectiveAgentStatus(waitAgent), "waiting", label + ": waiting preserved in effectiveAgentStatus");
  assert.equal(T.workerStatus(waitWorker), "waiting", label + ": waiting preserved in workerStatus");
  assert.equal(T.workerBusy(waitWorker), true, label + ": waiting stays active/busy");

  const specWait = T.itemSpec(waitAgent);
  assert.equal(specWait.html.includes("dot waiting"), true, label + ": sidebar renders grey waiting dot");
  assert.equal(specWait.html.includes("is-blocked"), false, label + ": waiting sidebar row is never is-blocked");

  T.setView("calico", null);
  T.setActiveWorker("w:wk-wait", "wk-wait", "w3:p1");
  T.drawWdLive({ status: "waiting" });
  T.syncWorkerDrawerMeta();
  assert.equal(wdStatusEl.className, "status waiting", label + ": drawer header preserves grey status waiting");
  assert.equal(wdStatusEl.innerHTML.includes("在等后台任务"), true, label + ": drawer header shows 在等后台任务");
  assert.equal(wdPeekNoteEl.textContent, "由 Calico 持续盯控", label + ": waiting drawer peek note stays 由 Calico 持续盯控");
  const tlCtx = T.resolveThreadLiveContext(wdThreadEl);
  assert.equal(tlCtx.isWaiting, true, label + ": resolveThreadLiveContext preserves isWaiting=true");
  assert.equal(tlCtx.isWorking, false, label + ": resolveThreadLiveContext keeps isWorking=false while waiting");
}

(async () => {
  await runSuite("web", webAppSrc);
  console.log("ALL ASK SILENCED DISPLAY & LIVE SSE JS TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("ask silenced display & live SSE JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL ASK SILENCED DISPLAY & LIVE SSE JS TESTS PASSED") {
		t.Fatalf("JS test exited without completion marker:\n%s", string(out))
	}
}
