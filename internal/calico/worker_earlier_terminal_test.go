package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPaneEarlierDeadPaneCodeAndPluginDetectAsTranscript(t *testing.T) {
	t.Run("paneEarlier says pane_agent_gone only when herdr says no agent is there", func(t *testing.T) {
		dir := t.TempDir()
		answer := func(result any, herr *HerdrError) func(context.Context) (net.Conn, error) {
			sock := filepath.Join(t.TempDir(), "h.sock")
			startFakeHerdrSocket(t, sock, func(string, map[string]any) (any, *HerdrError, bool) { return result, herr, false })
			return func(context.Context) (net.Conn, error) { return net.Dial("unix", sock) }
		}
		for _, c := range []struct {
			name string
			dial func(context.Context) (net.Conn, error)
			want int
			code string
		}{
			{"no such agent", answer(nil, &HerdrError{Code: "agent_not_found", Message: "agent target w9:p1 not found"}), 404, "pane_agent_gone"},
			{"a plain shell", answer(map[string]any{"agent": map[string]any{"pane_id": "w9:p1"}}, nil), 404, "pane_agent_gone"},
			{"herdr out of reach", func(context.Context) (net.Conn, error) { return nil, errors.New("connection refused") }, 503, ""},
			{"herdr failing", answer(nil, &HerdrError{Code: "internal", Message: "busy"}), 503, ""},
		} {
			herdr := newHerdr(filepath.Join(dir, "missing.sock"), "devbox", dir)
			herdr.local.conn.dial = c.dial
			srv := &Server{herdr: herdr, token: "test-tok", home: dir, web: fstest.MapFS{}}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/panes/{id}/earlier", srv.paneEarlier)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panes/w9:p1/earlier?before=4096", nil))
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: decode body: %v", c.name, err)
			}
			if rec.Code != c.want || body.Code != c.code {
				t.Errorf("%s: got %d %s, want %d with code %q", c.name, rec.Code, rec.Body, c.want, c.code)
			}
		}
	})

	t.Run("getTranscript maps standalone TUI plugin with detect_as=claude to native claude log", func(t *testing.T) {
		home := t.TempDir()
		cwd := filepath.Join(home, "proj")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		calicoDir := filepath.Join(home, ".calico")
		agentsDir := filepath.Join(calicoDir, "agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := `{"id":"custom-tui-cli","name":"Custom TUI CLI","protocol":"tui","command":"claude","detect_as":"claude"}`
		if err := os.WriteFile(filepath.Join(agentsDir, "custom-tui-cli.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
		projDir := filepath.Join(home, ".claude", "projects", claudeProjectSlug(cwd))
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sessID := "sess-plugin-claude-1"
		logFile := filepath.Join(projDir, sessID+".jsonl")
		lines := claudeUserLine("2026-12-05T10:00:00Z", "Inspect plugin history") + "\n" +
			claudeToolLine(1, "2026-12-05T10:00:02Z", "echo ok") + "\n"
		if err := os.WriteFile(logFile, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}

		srv := &Server{home: home, dataDir: calicoDir, web: fstest.MapFS{}}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/transcript", srv.getTranscript)

		req := httptest.NewRequest(http.MethodGet, "/api/transcript?kind=custom-tui-cli&session="+url.QueryEscape(sessID)+"&cwd="+url.QueryEscape(cwd), nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/transcript = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Messages []*Message `json:"messages"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode transcript response: %v", err)
		}
		if len(resp.Messages) != 2 || resp.Messages[0].Kind != "user" {
			t.Fatalf("messages = %+v, want 2 messages starting with user", resp.Messages)
		}
	})
}

func TestWebEarlier404TerminalAndEndedWorkerHistoryRouting(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

function createEnv() {
  let nowMs = 10000;
  let timerSeq = 1;
  const timers = new Map();
  const scrollListeners = [];
  let fetchHandler = async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"messages":[],"earlier":0}' });

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH";
      if (isClose) { if (stack.length > 1) stack.pop(); continue; }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      let ok = true, rest = part;
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  class FakeElement {}
  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, open: false, title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 600, scrollHeight: 1600, clientWidth: 480, offsetWidth: 480,
      style: {
        overflowAnchor: "", opacity: "", transform: "", transition: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() { return el.children.length ? el.children.map((c) => c.textContent).join("") : (el._textOnly || ""); },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : (el._textOnly || ""); },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) { attrs.delete(k); },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) { let cur = el; while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; } return null; },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.slice(":scope >".length).trim();
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.slice(":scope >".length).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener() {}, removeEventListener() {},
      getBoundingClientRect() { return { top: 0, bottom: 60, left: 0, right: 480, width: 480, height: 60 }; },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() {}, close() {},
    };
    Object.setPrototypeOf(el, FakeElement.prototype);
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      els.set(sel, makeEl(id, "DIV"));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const wdBody = getEl("#wd-body");
  const wdThread = getEl("#wd-thread");
  wdThread.classList.add("thread");
  wdBody.appendChild(wdThread);
  body.appendChild(wdBody);
  body.appendChild(getEl("#toasts"));

  const noop = () => {};
  const ctx = {
    console, Math, Date, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, Symbol,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame: noop,
    queueMicrotask: (fn) => fn(),
    performance: { now: () => nowMs },
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
    visualViewport: { height: 900, width: 1440, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams, AbortController, Element: FakeElement,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    getComputedStyle: () => ({ opacity: "1", getPropertyValue: () => "" }),
    fetch: (url, opts) => fetchHandler(url, opts),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body,
      hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      addEventListener: (type, fn) => { if (type === "scroll") scrollListeners.push(fn); },
      removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__et = {",
    "    resetEarlier, loadEarlier, scheduleAutoLoadEarlier, earlierCursor, findEarlierRow, jumpToSessTurn, resolveWorkerContextFor,",
    "    setState: (s) => { state = { ok: true, machines: [], agents: [], shells: [], ...s }; },",
    "    setSup: (s) => { sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [], ...s }; },",
    "    setHist: (h) => { hist = h; },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  const advance = (ms) => {
    const target = nowMs + ms;
    while (true) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (item.due <= target && (!nextItem || item.due < nextItem.due)) { nextId = id; nextItem = item; }
      }
      if (!nextItem) break;
      nowMs = nextItem.due;
      timers.delete(nextId);
      nextItem.fn();
    }
    nowMs = target;
  };
  const fireScroll = (target) => { for (const fn of scrollListeners) fn({ target }); };
  const flushAsync = () => new Promise((r) => setImmediate(r));
  return { T: ctx.__et, getEl, setFetch: (fn) => { fetchHandler = fn; }, advance, fireScroll, flushAsync };
}

async function run() {
  // A personal pane and a history page read on the way up. The drawer waits for the top.
  for (const id of ["thread", "x-thread", "wd-thread"]) {
    const E = createEnv(), th = E.getEl("#" + id), sc = E.getEl("#viewer");
    sc.classList.add("viewer", "chatbg");
    sc.appendChild(th);
    let wheel;
    sc.addEventListener = (type, fn) => { if (type === "wheel") wheel = fn; };
    const scroll = (y) => { sc.scrollTop = y; E.fireScroll(sc); };
    const reads = [];
    E.setFetch(async (url, { signal }) => {
      const body = new Promise((resolve, reject) => {
        signal?.addEventListener("abort", () => reject(signal.reason));
        reads.push({ url, signal, answer: (text) => resolve(JSON.stringify({ messages: [{ kind: "user", text }], earlier: 100 })) });
      });
      if (id === "thread") await body; // cancel before headers here, during the body on the history page
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: () => body };
    });
    E.T.resetEarlier(th, (c) => "/api/transcript?before=" + c);
    th._msgs = [{ kind: "user", text: "latest" }];
    th._liveEarlier = 400;
    th._redraw = () => { sc.scrollHeight += 500; };
    sc.scrollHeight = sc.clientHeight;
    E.T.scheduleAutoLoadEarlier(th);
    sc.scrollHeight = sc.clientHeight = 0;
    E.advance(10);
    assert.equal(reads.length, 0, "a page hidden before the short-page check does not keep loading");
    sc.clientHeight = 600; sc.scrollHeight = 1600;
    scroll(1000); scroll(960);
    assert.equal(reads.length, 0, "no eager read at the bottom of a short page");
    if (id === "thread") {
      sc.scrollHeight = 4600;
      scroll(3800);
      E.advance(16); scroll(2700);
      E.advance(120); scroll(1820);
      E.advance(20); scroll(1800);
      assert.equal(reads.length, 0, "no read over four screens away, after a pause or when reading slowly");
      E.advance(20); scroll(1720);
      assert.equal(reads.length, 1, "a fast flick starts the page earlier");
    } else {
      scroll(580);
    }
    scroll(430);
    if (id === "wd-thread") {
      assert.equal(reads.length, 0, "the drawer keeps its own threshold");
      continue;
    }
    assert.equal(reads.length, 1, "one in-flight page before reaching the top");
    E.advance(240);
    if (id === "thread") {
      th._liveEarlier = 420;
      scroll(0);
      reads[0].answer("stale");
      await E.flushAsync();
      assert.equal(reads.length, 2, "a shifted live cursor needs no second gesture");
      assert.match(reads[1].url, /before=420$/);
      E.advance(240);
    }
    const count = reads.length, top = sc.scrollTop;
    reads.at(-1).answer("earlier");
    await E.flushAsync();
    assert.equal(th._older?.[0].text, "earlier", "the current page lands without a minimum spinner time");
    assert.equal(sc.scrollTop, top + 500, "stay on the line being read");
    scroll(sc.scrollTop);
    if (id === "thread") wheel({ type: "wheel", deltaY: -450 }); // still inside the compensation guard
    else E.advance(200);
    scroll(sc.scrollTop + 8);
    assert.equal(reads.length, count, "neither compensation nor scrolling down reads another page");
    scroll(360);
    assert.equal(reads.length, count + 1, "a new gesture can immediately reach the next page");
    await E.flushAsync();
    th.offsetParent = sc;
    const jump = E.T.jumpToSessTurn({ thread: th, jumpSeq: 0 }, "turn-20", 20);
    await E.flushAsync();
    assert.ok(reads[count].signal.aborted, "a direct jump cancels the read ahead");
    assert.match(reads[count + 1].url, /before=100&from=20$/);
    assert.equal(th._earlierFailed, false);
    assert.equal(E.getEl("#toasts").children.length, 0, "cancellation is not a network error");
    th.offsetParent = null;
    reads[count + 1].answer("jump");
    await jump;

    // An empty page can remove the row well above the viewport. A 404 leaves it: the next try may land.
    th.offsetParent = sc;
    E.advance(200);
    Object.defineProperty(sc, "scrollHeight", { get: () => 3000 + (E.T.findEarlierRow(th) ? 28 : 0) });
    let gone = id === "thread";
    E.setFetch(async () => ({ ok: !gone, status: gone ? 404 : 200, headers: { get: () => "application/json" },
      text: async () => '{"messages":[],"earlier":0}' }));
    scroll(250);
    await E.flushAsync();
    E.advance(400);
    if (gone) {
      assert.ok(E.T.findEarlierRow(th) && E.T.earlierCursor(th) === 100);
      assert.equal(sc.scrollTop, 250);
      gone = false;
      th._loadMore();
      await E.flushAsync();
      E.advance(400);
    }
    assert.equal(E.T.findEarlierRow(th), null);
    assert.equal(sc.scrollTop, 250 - 28, "removing the row does not move the line being read");
  }

  // A wheel tick can arrive before the scroll event for the prepend itself.
  // Do not fetch in reverse. A slow read should give the next flick a head start.
  {
    const E = createEnv(), th = E.getEl("#thread"), sc = E.getEl("#viewer"), reads = [];
    sc.classList.add("viewer", "chatbg");
    sc.appendChild(th);
    let wheel, answer;
    sc.addEventListener = (type, fn) => { if (type === "wheel") wheel = fn; };
    const scroll = y => { sc.scrollTop = y; E.fireScroll(sc); };
    E.setFetch(url => new Promise(resolve => {
      reads.push(url);
      answer = () => resolve({ ok: true, status: 200, headers: { get: () => "application/json" },
        text: async () => JSON.stringify({ window: true, earlier: 100, messages: [{ kind: "user", text: "older" }] }) });
    }));
    E.T.resetEarlier(th, c => "/api/earlier?before=" + c, "p", { url: "/api/earlier?", log: "one" });
    th.offsetParent = sc;
    th._msgs = [{ kind: "user", text: "latest" }];
    th._liveEarlier = 400;
    th._reading = { earlier: 200, later: 300, base: -1, messages: [{ kind: "user", text: "middle" }] };
    th._redraw = () => { sc.scrollHeight += 5000; };
    sc.clientHeight = 600; sc.scrollHeight = 1600;
    scroll(520);
    E.advance(635); scroll(500);
    E.advance(15); answer();
    await E.flushAsync();
    assert.equal(sc.scrollTop, 5500);
    wheel({ type: "wheel", deltaY: -40 });
    E.advance(16); scroll(5460);
    assert.equal(reads.length, 1, "an upward wheel during compensation cannot fetch a later page");
    E.advance(30); scroll(4880);
    assert.equal(reads.length, 1, "even a slow connection never reads over eight screens ahead");
    E.advance(30); scroll(3150);
    assert.equal(reads.length, 2, "after a slow page, a fast flick can read more than four screens ahead");
    assert.match(reads[1], /before=100/);
  }

  // ─── Case 1: Repeated scroll events + 404 (pane_agent_gone) -> /earlier requested ONCE, 0 toasts, top row removed, sameIdentity preserves terminal ───
  {
    const E = createEnv();
    const sc = E.getEl("#wd-body");
    const th = E.getEl("#wd-thread");
    const toasts = E.getEl("#toasts");
    sc.scrollTop = 10;
    sc.scrollHeight = 1600;
    sc.clientHeight = 600;

    let fetchCount = 0;
    E.setFetch(async () => {
      fetchCount++;
      return {
        ok: false,
        status: 404,
        statusText: "Not Found",
        headers: { get: () => "application/json" },
        text: async () => JSON.stringify({ error: "这个窗格里没有 agent", code: "pane_agent_gone" }),
      };
    });

    E.T.resetEarlier(th, (c) => "/api/panes/w9:p1/earlier?before=" + c, "p:w9:p1");
    th._msgs = []; // a live view, which paging joins
    th._liveEarlier = 4096;

    // Fire rapid scroll events near top
    E.fireScroll(sc);
    await E.flushAsync();
    E.fireScroll(sc);
    E.fireScroll(sc);
    E.fireScroll(sc);
    await E.flushAsync();

    assert.equal(fetchCount, 1, "404 terminal error MUST fetch /earlier at most once despite repeated scrolls");
    assert.equal(toasts.children.length, 0, "404 terminal error MUST emit 0 toasts");
    assert.equal(th._earlierTerminal, true, "terminal flag set on 404");
    assert.equal(E.T.earlierCursor(th), 0, "cursor cleared to 0 on terminal 404");

    // Advance leave timer -> top earlier row removed cleanly even at scrollTop=10
    E.advance(400);
    assert.equal(E.T.findEarlierRow(th), null, "top earlier row removed after terminal leave timer");

    // sameIdentity reset preserves terminal state so re-scrolling does NOT refetch
    E.T.resetEarlier(th, (c) => "/api/panes/w9:p1/earlier?before=" + c, "p:w9:p1");
    th._liveEarlier = 4096;
    E.fireScroll(sc);
    await E.flushAsync();
    assert.equal(fetchCount, 1, "sameIdentity reset preserves _earlierTerminal and prevents refetch");

    // Switching to a NEW identity clears _earlierTerminal
    E.T.resetEarlier(th, (c) => "/api/panes/w9:p2/earlier?before=" + c, "p:w9:p2");
    assert.equal(th._earlierTerminal, false, "new identity clears _earlierTerminal");
  }

  // ─── Case 2: Transient 500 error stays retryable on scroll AND dedupes toast with same key (never stacks) ───
  {
    const E = createEnv();
    const sc = E.getEl("#wd-body");
    const th = E.getEl("#wd-thread");
    const toasts = E.getEl("#toasts");
    sc.scrollTop = 10;
    sc.scrollHeight = 1600;
    sc.clientHeight = 600;

    let fetchCount = 0;
    E.setFetch(async () => {
      fetchCount++;
      return {
        ok: false,
        status: 500,
        statusText: "Internal Server Error",
        headers: { get: () => "application/json" },
        text: async () => JSON.stringify({ error: "temporary server error" }),
      };
    });

    E.T.resetEarlier(th, (c) => "/api/panes/w8:p1/earlier?before=" + c, "p:w8:p1");
    th._msgs = []; // a live view, which paging joins
    th._liveEarlier = 2048;

    E.fireScroll(sc);
    await E.flushAsync();
    assert.equal(fetchCount, 1, "first 500 attempt fires");
    assert.equal(th._earlierTerminal, false, "500 must NOT set terminal flag");
    assert.equal(toasts.children.length, 1, "first 500 shows 1 deduped toast");
    assert.equal(toasts.children[0].dataset.toastKey, "earlier-load:p:w8:p1", "toast uses earlier-load:<identity> key");

    // Scroll again -> retries cleanly, and toast replaces in-place instead of stacking
    E.fireScroll(sc);
    await E.flushAsync();
    assert.equal(fetchCount, 2, "500 remains retryable on subsequent scroll");
    assert.equal(toasts.children.length, 1, "repeated 500 with same toastKey MUST NOT stack duplicate toasts");

    // A chat left while its page was on the way: still retryable, but nothing on the page shown now.
    const shown = toasts.children.slice();
    th.offsetParent = null;
    E.fireScroll(sc);
    await E.flushAsync();
    assert.equal(fetchCount, 3, "still retried");
    assert.ok(toasts.children.length === shown.length && toasts.children.every((t, i) => t === shown[i]), "a chat no longer shown adds no toast");
  }

  // ─── Case 3: Ended worker ignores stale paneOf snapshot and routes straight to history transcriptTarget ───
  {
    const E = createEnv();
    E.T.setState({
      agents: [{ pane_id: "w7:p1", name: "wk-done", kind: "claude", status: "done", is_agent: true, cwd: "/repo" }],
    });
    E.T.setSup({
      workers: [{ name: "wk-done", pane_id: "w7:p1", kind: "claude", session: "sess-done-1", cwd: "/repo", status: "done", ended: true }],
    });
    E.T.setHist([
      { id: "h1", name: "wk-done", kind: "claude", session: "sess-done-1", cwd: "/repo" },
    ]);

    const ctx = E.T.resolveWorkerContextFor("wk-done", "w7:p1", "");
    assert.equal(ctx.livePaneId, "", "ended worker MUST NOT trust stale paneOf/paneHint");
    assert.equal(ctx.liveAgent, null, "ended worker liveAgent must be null");
    assert.ok(ctx.transcriptTarget && ctx.transcriptTarget.session === "sess-done-1", "ended worker routes directly to history transcriptTarget");
  }
}

run().then(() => {
  console.log("ALL_EARLIER_TERMINAL_VM_TESTS_OK");
}).catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil || !strings.Contains(string(out), "ALL_EARLIER_TERMINAL_VM_TESTS_OK") {
		t.Fatalf("earlier terminal VM test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
