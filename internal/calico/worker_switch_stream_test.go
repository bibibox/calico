package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestStreamChatSwitchInitialAttachNoResetAndStartingFastCadence(t *testing.T) {
	dir := t.TempDir()
	paneID := "w9:p1"
	log1 := filepath.Join(dir, "sess-acp-1.jsonl")
	log2 := filepath.Join(dir, "sess-acp-2.jsonl")

	appendLine := func(path string, entry acpLogEntry) {
		t.Helper()
		b, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	appendLine(log1, acpLogEntry{Type: "user", Text: "排查切换流式加载"})
	appendLine(log1, acpLogEntry{Type: "assistant_chunk", ID: "m1", Text: "先看第一段"})

	mock := &streamChatMockHerdr{
		kind:   "acp-demo",
		status: "starting",
		cwd:    dir,
		screen: "Starting…",
	}
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"acp-demo"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{
		herdr: h,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
	}
	td := srv.bridgeTranscriptDir("acp-demo")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(td, acpPaneMeta{PaneID: paneID, SessionID: "s-acp-1", Path: log1}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/panes/{id}/chat", srv.streamChat)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/panes/"+paneID+"/chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	type sseEv struct {
		event string
		data  string
		at    time.Time
	}
	evCh := make(chan sseEv, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var evName string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				evCh <- sseEv{event: evName, data: strings.TrimPrefix(line, "data: "), at: time.Now()}
				evName = ""
			}
		}
	}()

	// 1. Initial attach MUST NOT emit event: reset before the initial patch, so a
	// client that primed cached DOM on worker switch diffs & streams in-place.
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	var sawInitialPatch bool
	for !sawInitialPatch {
		select {
		case ev := <-evCh:
			if ev.event == "reset" {
				t.Fatalf("unexpected initial event: reset before first patch on fresh stream attach")
			}
			if ev.event == "patch" && strings.Contains(ev.data, "先看第一段") {
				sawInitialPatch = true
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for initial patch")
		}
	}

	// 2. While status is "starting" with a live transcript, new chunks MUST stream at
	// ~100ms fast cadence (not stall behind the 700ms slow poll).
	appendAt := time.Now()
	appendLine(log1, acpLogEntry{Type: "assistant_chunk", ID: "m1", Text: "\n\n第二段立刻流式出现"})
	waitPatch := func(substr string, timeout time.Duration) sseEv {
		t.Helper()
		tm := time.NewTimer(timeout)
		defer tm.Stop()
		for {
			select {
			case ev := <-evCh:
				if ev.event == "patch" && strings.Contains(ev.data, substr) {
					return ev
				}
			case <-tm.C:
				t.Fatalf("timed out after %v waiting for patch containing %q", timeout, substr)
			}
		}
	}
	ev2 := waitPatch("第二段立刻流式出现", 450*time.Millisecond)
	if lat := ev2.at.Sub(appendAt); lat >= 450*time.Millisecond {
		t.Fatalf("starting worker chunk latency = %v, want < 450ms (~100ms fast cadence)", lat)
	}

	// 3. Genuine mid-stream transcript file replacement (e.g. /clear -> new session)
	// MUST still emit event: reset before the new session's patch.
	mock.setStatus("working")
	appendLine(log2, acpLogEntry{Type: "user", Text: "新会话开始"})
	appendLine(log2, acpLogEntry{Type: "assistant_chunk", ID: "m2", Text: "已切换到新会话"})
	if err := writeACPPaneMeta(td, acpPaneMeta{PaneID: paneID, SessionID: "s-acp-2", Path: log2}); err != nil {
		t.Fatal(err)
	}
	// Resetting startedAt advances epoch in transcriptFor's cache key so the same pane
	// switches cleanly to the new transcript file mid-stream.
	srv.startMu.Lock()
	if srv.started == nil {
		srv.started = map[string]time.Time{}
	}
	srv.started[paneID] = time.Now().Add(time.Second)
	srv.startMu.Unlock()

	resetDeadline := time.NewTimer(2 * time.Second)
	defer resetDeadline.Stop()
	sawReset := false
	sawNewPatch := false
	for !sawNewPatch {
		select {
		case ev := <-evCh:
			if ev.event == "reset" {
				sawReset = true
			}
			if ev.event == "patch" && strings.Contains(ev.data, "已切换到新会话") {
				sawNewPatch = true
			}
		case <-resetDeadline.C:
			t.Fatalf("timed out waiting for mid-stream reset + new session patch (sawReset=%v)", sawReset)
		}
	}
	if !sawReset {
		t.Fatal("expected event: reset when pane switched to a different transcript mid-stream")
	}
}

func TestWebWorkerSwitchImmediateStreamContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static contracts ───
{
  const name = "web/app.js", src = appSrc;
  for (const sym of ["function alignForwardTurnOverlap(", "function appendStreamTurns(", "hasMountedSame", "prevChunkState"]) {
    assert.ok(src.includes(sym), name + " must include " + sym);
  }
}

// ─── 2. High-fidelity Mini-DOM Harness (supports text nodes, template, outerHTML, dataset, timers, rAF, ES) ───
function createHarness({ desktop = true } = {}) {
  const width = desktop ? 1440 : 390;
  const height = desktop ? 900 : 844;
  let nowMs = 1000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const microtasks = [];
  const openedES = [];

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
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }

  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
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

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "", _innerHTMLWrites: 0,
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: desktop ? 760 : 620, scrollWidth: desktop ? 480 : 390, clientWidth: desktop ? 480 : 390, offsetWidth: desktop ? 480 : 390,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return el.clientHeight || 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 140); },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) {
        el._innerHTMLWrites++;
        parseHtmlInto(el, String(v ?? ""));
      },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        const seenData = new Set();
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          if (k.startsWith("data-")) seenData.add(k);
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const attrName = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!seenData.has(attrName)) parts.push(attrName + '="' + escAttr(dv) + '"');
        }
        const attrOut = parts.length ? " " + parts.join(" ") : "";
        return "<" + tag + attrOut + ">" + el.innerHTML + "</" + tag + ">";
      },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "class") el.classList._setFromString(v);
        else if (k === "id") el.id = String(v);
        else if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[ck] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          if (ck in el.dataset && el.dataset[ck] !== undefined) return String(el.dataset[ck]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) {
        if (attrs.has(k)) return true;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          return ck in el.dataset && el.dataset[ck] !== undefined;
        }
        return false;
      },
      removeAttribute(k) {
        attrs.delete(k);
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          delete el.dataset[ck];
        }
      },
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
        if (idx >= 0) el.children.splice(idx, 0, child); else el.children.push(child);
        return child;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "TEMPLATE");
        parseHtmlInto(tmp, html);
        const nodes = [...tmp.children];
        if (pos === "afterbegin") {
          const first = el.children[0] || null;
          for (const n of nodes) el.insertBefore(n, first);
        } else {
          for (const n of nodes) el.appendChild(n);
        }
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) { el.children.splice(i, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      replaceWith(next) {
        const p = el.parentElement; if (!p) return;
        const i = p.children.indexOf(el);
        if (i >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          p.children[i] = next; next.parentElement = p; next.parentNode = p;
          el.parentElement = null; el.parentNode = null;
        }
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn); },
      removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
      dispatch(type, extra = {}) {
        const ev = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra };
        for (const fn of [...(listeners.get(type) || [])]) fn(ev);
      },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          if (sub.includes(" ")) {
            const sp = sub.indexOf(" ");
            const direct = sub.slice(0, sp), rest = sub.slice(sp + 1).trim();
            for (const c of el.children) if (matchesSimple(c, direct)) { const h = c.querySelector(rest); if (h) return h; }
            return null;
          }
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      getBoundingClientRect() { return { top: 60, bottom: 700, height: 640, left: 0, right: width, width }; },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() {}, blur() {}, scrollTo() {},
    };
    el.classList = makeClassList(el);
    if (tagName === "TEMPLATE") {
      el.content = { get children() { return el.children; } };
    }
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  function getEl(sel) {
    if (!els.has(sel)) {
      const e = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      e.parentElement = makeEl(e.id + ":parent");
      els.set(sel, e);
    }
    return els.get(sel);
  }
  const body = getEl("#body"); body.id = "body";
  const htmlEl = getEl("#html"); htmlEl.id = "html";
  const wdEl = getEl("#worker-drawer"); wdEl.hidden = true;
  const wdChat = getEl("#wd-chat");
  const wdThread = getEl("#wd-thread");
  wdChat.appendChild(wdThread);
  wdEl.appendChild(wdChat);
  const viewerEl = getEl("#viewer");
  viewerEl.classList.add("viewer", "chatbg");
  const detailThread = getEl("#thread");
  viewerEl.appendChild(detailThread);
  const detailLive = getEl("#live"); detailLive.hidden = true;
  const wdLive = getEl("#wd-live"); wdLive.hidden = true;

  class FakeES {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.listeners = new Map();
      openedES.push(this);
    }
    addEventListener(type, fn) { if (!this.listeners.has(type)) this.listeners.set(type, new Set()); this.listeners.get(type).add(fn); }
    removeEventListener(type, fn) { this.listeners.get(type)?.delete(fn); }
    emit(type, payload) {
      const ev = { data: typeof payload === "string" ? payload : JSON.stringify(payload) };
      for (const fn of [...(this.listeners.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;

  const noop = () => {};
  const ctx = {
    console,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => microtasks.push(fn),
    performance: { now: () => nowMs },
    innerWidth: width, innerHeight: height, devicePixelRatio: 2,
    visualViewport: { height, width, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: desktop ? "Mozilla/5.0" : "Mobile Safari", platform: desktop ? "MacIntel" : "iPhone", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: (q) => ({
      matches: q.includes("prefers-reduced-motion: reduce") ? false
        : q.includes("max-width: 760px") ? !desktop
        : q.includes("pointer: coarse") ? !desktop
        : false,
      addEventListener: noop,
    }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: FakeES,
    getComputedStyle: () => ({ opacity: "0.62", marginTop: "0px", marginBottom: "0px", paddingLeft: "12px", paddingRight: "12px", getPropertyValue: () => "" }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [] }), text: async () => "{}" }),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: htmlEl,
      head: makeEl("head", "HEAD"),
      body,
      activeElement: null, hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
      querySelectorAll: () => [],
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      addEventListener: noop, removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__sw = {",
    "    openWorkerDrawer, closeWorkerDrawer, openChat, drawThread, tlTurnDataSig, groupThreadMsgs,",
    "    getThreadTurnNodes, threadCache, wdHistoryEarlier,",
    "    setView: (v, cur = null) => { view = v; current = cur; },",
    "    setState: (s) => { state = { ok: true, machines: [], agents: [], shells: [], ...s }; },",
    "    setSup: (s) => { sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [], ...s }; },",
    "    fireDesktopGlideSettled: () => {},",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  const flushMicrotasks = () => { while (microtasks.length) microtasks.shift()(); };
  const flushRAF = (n = 1) => {
    for (let i = 0; i < n; i++) {
      nowMs += 16;
      const batch = rafQueue.splice(0);
      for (const r of batch) r.fn(nowMs);
      flushMicrotasks();
    }
  };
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
      flushMicrotasks();
    }
    nowMs = target;
  };

  return { T: ctx.__sw, getEl, openedES, advance, flushRAF, flushMicrotasks };
}

// ─── Case 1: Worker Drawer A -> B warm switch across engines (ACP plugin / Antigravity / Codex) + spurious initial reset + list swap ───
for (const engine of ["cursor", "agy", "codex"]) {
  const H = createHarness({ desktop: true });
  H.T.setView("calico");
  H.T.setState({
    agents: [
      { pane_id: "w1:p1", name: "wk-a", kind: engine, status: "working", is_agent: true, cwd: "/tmp/a" },
      { pane_id: "w1:p2", name: "wk-b", kind: engine, status: "working", is_agent: true, cwd: "/tmp/b" },
    ],
  });
  H.T.setSup({
    workers: [
      { name: "wk-a", pane_id: "w1:p1", kind: engine, status: "working", task: "Task A", cwd: "/tmp/a", ended: false },
      { name: "wk-b", pane_id: "w1:p2", kind: engine, status: "working", task: "Task B", cwd: "/tmp/b", ended: false },
    ],
  });

  // Prime cache for wk-b with an existing assistant paragraph + bullet list
  H.T.threadCache.set("p:w1:p2", [
    { kind: "user", turn_id: "t-1", text: "请排查流式问题" },
    { kind: "assistant", turn_id: "t-1", text: "已开始排查。\n\n- 已定位要点 1" },
  ]);

  // Open wk-a first, then switch A -> B (triggers is-worker-swap + data-wd-reveal on <li>!)
  H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
  H.T.openWorkerDrawer({ worker: "wk-b", immediate: true });
  const th = H.getEl("#wd-thread");
  const esB = H.openedES[H.openedES.length - 1];
  const cachedTurnNode = H.T.getThreadTurnNodes(th)[0];
  const cachedAsst = cachedTurnNode.querySelector(".msg.assistant");
  const cachedUl = cachedAsst.children[1];
  const cachedLi0 = cachedUl.children[0];
  assert.ok(cachedTurnNode && cachedUl && cachedLi0, engine + ": cached turn & list mounted");
  const writesBeforeLive = th._innerHTMLWrites;

  // Even if an older peer hub sends spurious initial reset right before first patch:
  esB.emit("reset", {});
  esB.emit("meta", { kind: engine, status: "working", structured: true });
  esB.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "t-1", text: "请排查流式问题" },
      { kind: "assistant", turn_id: "t-1", text: "已开始排查。\n\n- 已定位要点 1\n- 新增要点 2\n\n马上给出修复方案。" },
    ],
  });
  H.flushRAF(1);

  // Must stream IN PLACE with ZERO full innerHTML teardown!
  // Active working prefix-growing assistant text flows through the 60fps Streaming Pacer
  // and suppresses 210ms block bounce (data-wd-stream-in) while pacing.
  assert.equal(cachedAsst.classList.contains("is-stream-pacing"), true, engine + ": streaming pacer activates on live working prefix growth");
  H.flushRAF(40);
  assert.equal(th._innerHTMLWrites, writesBeforeLive, engine + ": first patch with new output MUST NOT rewrite #wd-thread.innerHTML");
  assert.equal(H.T.getThreadTurnNodes(th)[0], cachedTurnNode, engine + ": existing turn DOM node stays alive");
  assert.equal(cachedAsst.children[1], cachedUl, engine + ": existing UL stays alive despite is-worker-swap data-wd-reveal");
  assert.equal(cachedUl.children[0], cachedLi0, engine + ": existing LI[0] stays alive without replay");
  assert.equal(cachedUl.children[0].getAttribute("data-wd-stream-in"), null, engine + ": existing LI[0] does not replay stream-in");
  assert.ok(cachedUl.children[1], engine + ": newly streamed LI[1] converges in-place via pacer");
  assert.equal(cachedUl.children[1].getAttribute("data-wd-stream-in"), null, engine + ": pacer suppresses 210ms block bounce on paced LI[1]");
  assert.ok(cachedAsst.children[2], engine + ": newly streamed trailing <p> converges in-place via pacer");
  assert.equal(cachedAsst.children[2].getAttribute("data-wd-stream-in"), null, engine + ": pacer suppresses 210ms block bounce on paced <p>");

  // Subsequent incremental chunk continues streaming cleanly in place
  esB.emit("patch", {
    base: 0, from: 1,
    msgs: [
      { kind: "assistant", turn_id: "t-1", text: "已开始排查。\n\n- 已定位要点 1\n- 新增要点 2\n\n马上给出修复方案。\n\n第四块增量输出。" },
    ],
  });
  H.flushRAF(30);
  assert.equal(th._innerHTMLWrites, writesBeforeLive, engine + ": subsequent incremental chunk keeps zero innerHTML teardown");
  assert.ok(cachedAsst.children[3], engine + ": 4th streamed block converges in-place via pacer");
  assert.equal(cachedAsst.children[3].getAttribute("data-wd-stream-in"), null, engine + ": 4th paced block suppresses 210ms block bounce");

  // Genuine mid-stream reset (after receivedPatch === true) still resets cleanly!
  esB.emit("reset", {});
  assert.equal(th._blocks, null, engine + ": mid-stream reset still clears _blocks for new session");
  H.T.closeWorkerDrawer({ immediate: true });
}

// ─── Case 2: Reopen SAME worker (sameRendered === true) with immediate new output ───
{
  const H = createHarness({ desktop: true });
  H.T.setView("calico");
  H.T.setState({ agents: [{ pane_id: "w2:p1", name: "wk-same", kind: "cursor", status: "working", is_agent: true, cwd: "/tmp/s" }] });
  H.T.setSup({ workers: [{ name: "wk-same", pane_id: "w2:p1", kind: "cursor", status: "working", task: "Same", cwd: "/tmp/s", ended: false }] });
  H.T.openWorkerDrawer({ worker: "wk-same", immediate: true });
  const th = H.getEl("#wd-thread");
  const es1 = H.openedES[H.openedES.length - 1];
  es1.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "t-1", text: "Hi" },
      { kind: "assistant", turn_id: "t-1", text: "第一段输出。" },
    ],
  });
  H.flushRAF(1);
  const turnNode = H.T.getThreadTurnNodes(th)[0];
  H.T.closeWorkerDrawer({ immediate: true });

  // Reopen same worker while new output arrived
  H.T.openWorkerDrawer({ worker: "wk-same", immediate: true });
  const es2 = H.openedES[H.openedES.length - 1];
  const writesBefore = th._innerHTMLWrites;
  es2.emit("reset", {});
  es2.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "t-1", text: "Hi" },
      { kind: "assistant", turn_id: "t-1", text: "第一段输出。\n\n切回后的新输出段落。" },
    ],
  });
  H.flushRAF(30);
  assert.equal(th._innerHTMLWrites, writesBefore, "sameRendered reopen MUST NOT wipe innerHTML");
  assert.equal(H.T.getThreadTurnNodes(th)[0], turnNode, "sameRendered reopen preserves DOM node");
  const asst = turnNode.querySelector(".msg.assistant");
  assert.ok(asst.children[1], "sameRendered reopen streams new paragraph in-place via pacer");
  assert.equal(asst.children[1].getAttribute("data-wd-stream-in"), null, "sameRendered paced paragraph suppresses 210ms block bounce");
  H.T.closeWorkerDrawer({ immediate: true });
}

// ─── Case 3: Desktop open glide (desktopGlideSlice >16 msgs) + Mobile tail-window (_chunking) immediate streaming ───
for (const desktop of [true, false]) {
  const label = desktop ? "desktop-glide" : "mobile-chunk";
  const H = createHarness({ desktop });
  H.T.setView("calico");
  H.T.setState({ agents: [{ pane_id: "w3:p1", name: "wk-long", kind: "cursor", status: "working", is_agent: true, cwd: "/tmp/l" }] });
  H.T.setSup({ workers: [{ name: "wk-long", pane_id: "w3:p1", kind: "cursor", status: "working", task: "Long", cwd: "/tmp/l", ended: false }] });

  const makeLongMsgs = (tailText) => {
    const out = [];
    for (let i = 0; i < 12; i++) {
      out.push({ kind: "user", turn_id: "lt-" + i, text: "Q" + i });
      out.push({ kind: "assistant", turn_id: "lt-" + i, text: i === 11 ? tailText : ("Answer " + i) });
    }
    return out;
  };
  H.T.threadCache.set("p:w3:p1", makeLongMsgs("最后一条已有段落。"));

  H.T.openWorkerDrawer({ worker: "wk-long", immediate: !desktop });
  const th = H.getEl("#wd-thread");
  const es = H.openedES[H.openedES.length - 1];
  assert.equal(th._chunking, true, label + ": long worker opens in chunked tail window");
  const tailTurns0 = H.T.getThreadTurnNodes(th);
  // wdDesktopTailGroups()=2 + wdStep=2 viewport fill mounts 6 turns for clientHeight=760/620 (6*140=840 > clientHeight+24).
  assert.equal(tailTurns0.length, 6, label + ": only 6 tail turns mounted initially");
  const lastTurnNode = tailTurns0[tailTurns0.length - 1];
  const writesDuringChunk = th._innerHTMLWrites;

  // Initial live working event must NOT spuriously redraw or abort chunking!
  es.emit("live", { status: "working", tail: "Streaming…" });
  H.flushMicrotasks();
  assert.equal(th._chunking, true, label + ": initial live working event must not abort chunking");
  assert.equal(th._innerHTMLWrites, writesDuringChunk, label + ": initial live event causes zero innerHTML rewrite");

  // Streaming patch #1 arrives IMMEDIATELY while chunking/glide is still active!
  es.emit("patch", { base: 0, from: 0, msgs: makeLongMsgs("最后一条已有段落。\n\n刚切入就收到的流式新段落。") });
  H.flushRAF(30);
  assert.equal(th._innerHTMLWrites, writesDuringChunk, label + ": streaming patch during chunking MUST NOT rewrite innerHTML");
  assert.equal(th._chunking, true, label + ": chunking stays intact (zero mid-glide 60-turn stall)");
  const tailTurns1 = H.T.getThreadTurnNodes(th);
  assert.equal(tailTurns1[tailTurns1.length - 1], lastTurnNode, label + ": last turn DOM node stays alive during chunked stream patch");
  const lastAsst = lastTurnNode.querySelector(".msg.assistant");
  assert.ok(lastAsst.children[1], label + ": new paragraph during chunking streams in-place via pacer");
  assert.equal(lastAsst.children[1].getAttribute("data-wd-stream-in"), null, label + ": paced paragraph during chunking suppresses 210ms bounce");

  // Streaming patch #2 adds a brand-new turn while chunking is still active!
  const withNewTurn = makeLongMsgs("最后一条已有段落。\n\n刚切入就收到的流式新段落。");
  withNewTurn.push({ kind: "user", turn_id: "lt-12", text: "Follow-up" });
  withNewTurn.push({ kind: "assistant", turn_id: "lt-12", text: "全新回合输出。" });
  es.emit("patch", { base: 0, from: withNewTurn.length - 2, msgs: withNewTurn.slice(-2) });
  H.flushRAF(1);
  assert.equal(th._innerHTMLWrites, writesDuringChunk, label + ": new turn during chunking appends without innerHTML teardown");
  assert.equal(H.T.getThreadTurnNodes(th).length, tailTurns0.length + 1, label + ": tail grew from 6 -> 7 mounted turns");
  assert.equal(th.lastElementChild.classList.contains("is-entering"), true, label + ": newly appended turn during chunking animates .is-entering");

  // Settle glide and let backfill finish -> all 13 turns present cleanly!
  if (desktop) { H.T.fireDesktopGlideSettled(); H.flushRAF(2); }
  H.advance(600);
  assert.equal(th._chunking, false, label + ": backfill finishes cleanly");
  assert.equal(H.T.getThreadTurnNodes(th).length, 13, label + ": all 13 turns (earlier + newly streamed) present after backfill");
  H.T.closeWorkerDrawer({ immediate: true });
}

// ─── Case 4: Forward sliding-window (>60 msgs / keepThread(120) -> maxMessages=60) reconciles & streams tail in-place ───
{
  const H = createHarness({ desktop: true });
  H.T.setView("calico");
  H.T.setState({ agents: [{ pane_id: "w4:p1", name: "wk-slide", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/sl" }] });
  H.T.setSup({ workers: [{ name: "wk-slide", pane_id: "w4:p1", kind: "codex", status: "working", task: "Slide", cwd: "/tmp/sl", ended: false }] });

  const cachedMsgs = [];
  for (let i = 0; i < 6; i++) {
    cachedMsgs.push({ kind: "user", turn_id: "st-" + i, text: "U" + i });
    cachedMsgs.push({ kind: "assistant", turn_id: "st-" + i, text: "A" + i });
  }
  H.T.threadCache.set("p:w4:p1", cachedMsgs);

  H.T.openWorkerDrawer({ worker: "wk-slide", immediate: true });
  const th = H.getEl("#wd-thread");
  const es = H.openedES[H.openedES.length - 1];
  const oldNodes = H.T.getThreadTurnNodes(th);
  const survivingNode4 = oldNodes[4];
  const survivingNode5 = oldNodes[5];
  const writesBefore = th._innerHTMLWrites;

  // Live snapshot slid forward: dropped st-0..st-1, kept st-2..st-5 (with new paragraph in st-5), appended st-6!
  const slidMsgs = [];
  for (let i = 2; i < 6; i++) {
    slidMsgs.push({ kind: "user", turn_id: "st-" + i, text: "U" + i });
    slidMsgs.push({ kind: "assistant", turn_id: "st-" + i, text: i === 5 ? "A5\n\n滑动窗口后新增流式段落。" : ("A" + i) });
  }
  slidMsgs.push({ kind: "user", turn_id: "st-6", text: "U6" });
  slidMsgs.push({ kind: "assistant", turn_id: "st-6", text: "全新第 6 轮输出。" });
  es.emit("patch", { base: 4, from: 4, earlier: 2048, msgs: slidMsgs });
  H.flushRAF(1);

  assert.equal(th._innerHTMLWrites, writesBefore, "forward window slide MUST NOT wipe innerHTML");
  const afterNodes = H.T.getThreadTurnNodes(th);
  assert.equal(afterNodes.length, 5, "dropped 2 old turns and appended 1 new turn (6 - 2 + 1 = 5)");
  assert.equal(afterNodes[2], survivingNode4, "surviving turn st-4 keeps exact DOM node");
  assert.equal(afterNodes[3], survivingNode5, "surviving turn st-5 keeps exact DOM node");
  assert.equal(survivingNode5.querySelector(".msg.assistant").children[1].getAttribute("data-wd-stream-in"), "1", "new paragraph in surviving turn st-5 streams with data-wd-stream-in=1");
  assert.equal(afterNodes[4].classList.contains("is-entering"), true, "new turn st-6 enters smoothly with .is-entering");
  H.T.closeWorkerDrawer({ immediate: true });
}

// ─── Case 5: Standalone Worker Detail View (#/p/<id>, openChat) preserves primeThread & streams new output ───
{
  const H = createHarness({ desktop: true });
  H.T.setView("pane", "w5:p1");
  H.T.setState({ agents: [{ pane_id: "w5:p1", name: "wk-detail", kind: "agy", status: "working", is_agent: true, cwd: "/tmp/d" }] });
  H.T.threadCache.set("p:w5:p1", [
    { kind: "user", turn_id: "dt-1", text: "分析构建日志" },
    { kind: "assistant", turn_id: "dt-1", text: "第一段分析结果。" },
  ]);

  const th = H.getEl("#thread");
  H.T.openChat("w5:p1");
  const es = H.openedES[H.openedES.length - 1];
  const primedTurn = H.T.getThreadTurnNodes(th)[0];
  assert.ok(primedTurn, "openChat primes cached turn into #thread");
  const writesBefore = th._innerHTMLWrites;

  // Spurious initial reset from older peer hub MUST NOT blank #thread
  es.emit("reset", {});
  assert.equal(H.T.getThreadTurnNodes(th)[0], primedTurn, "openChat ignores spurious initial reset over primed cache");
  es.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "dt-1", text: "分析构建日志" },
      { kind: "assistant", turn_id: "dt-1", text: "第一段分析结果。\n\n详情页即时流式新增段落。" },
    ],
  });
  H.flushRAF(30);
  assert.equal(th._innerHTMLWrites, writesBefore, "openChat streams new output in-place without innerHTML rewrite");
  assert.equal(H.T.getThreadTurnNodes(th)[0], primedTurn, "openChat keeps primed turn node alive");
  assert.ok(primedTurn.querySelector(".msg.assistant").children[1], "openChat streams new paragraph in-place via pacer");
  assert.equal(primedTurn.querySelector(".msg.assistant").children[1].getAttribute("data-wd-stream-in"), null, "openChat paced paragraph suppresses 210ms bounce");
}

// ─── Case 6: tlTurnDataSig detects streaming tool input/detail/summary updates ───
{
  const H = createHarness({ desktop: true });
  const g1 = H.T.groupThreadMsgs([
    { kind: "user", turn_id: "t1", text: "run" },
    { kind: "tool", turn_id: "t1", step_id: "s1", name: "Run", status: "running", input: "", detail: "" },
  ], { isLiveWorking: true });
  const g2 = H.T.groupThreadMsgs([
    { kind: "user", turn_id: "t1", text: "run" },
    { kind: "tool", turn_id: "t1", step_id: "s1", name: "Run", status: "running", input: "go test ./...", detail: "go test -race ./..." },
  ], { isLiveWorking: true });
  assert.notEqual(H.T.tlTurnDataSig(g1[0]), H.T.tlTurnDataSig(g2[0]), "tlTurnDataSig must reflect tool input/detail updates");
}

console.log("ALL_WORKER_SWITCH_IMMEDIATE_STREAM_TESTS_OK");
`

	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker switch immediate stream regression test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
