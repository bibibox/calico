package calico

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeClaudeLongTurnLog(t *testing.T, lines []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "long-turn.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func claudeUserLine(ts, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "user",
		"timestamp": ts,
		"message": map[string]any{
			"role":    "user",
			"content": text,
		},
	})
	return string(b)
}

func claudeToolLine(idx int, ts, cmd string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "assistant",
		"timestamp": ts,
		"message": map[string]any{
			"id":   fmt.Sprintf("asst-%d", idx),
			"role": "assistant",
			"content": []map[string]any{
				{
					"type": "tool_use",
					"id":   fmt.Sprintf("tu-%d", idx),
					"name": "Bash",
					"input": map[string]any{
						"command": cmd,
					},
				},
			},
		},
	})
	return string(b)
}

func TestTranscriptOpenTailLongSingleTurnIncludesStartingUser(t *testing.T) {
	lines := make([]string, 0, 105)
	lines = append(lines, claudeUserLine("2026-12-05T10:00:00Z", "Implement full parser refactor"))
	for i := 0; i < 100; i++ {
		lines = append(lines, claudeToolLine(i, fmt.Sprintf("2026-12-05T10:%02d:%02dZ", (i+1)/60, (i+1)%60), fmt.Sprintf("echo step-%d", i)))
	}
	path := writeClaudeLongTurnLog(t, lines)

	tr := newTranscript(path, "claude")
	tr.openTail()
	view := tr.view()
	if len(view) != 101 {
		t.Fatalf("len(view) = %d, want 101 (starting user + 100 steps)", len(view))
	}
	if view[0].Kind != "user" || !strings.Contains(view[0].Text, "Implement full parser refactor") {
		t.Fatalf("view[0] = (%q, %q), want starting user task brief", view[0].Kind, view[0].Text)
	}
	wantStart := time.Date(2026, 12, 5, 10, 0, 1, 0, time.UTC).UnixMilli()
	if view[1].StartedAt != wantStart {
		t.Fatalf("view[1].StartedAt = %d, want first step timestamp %d", view[1].StartedAt, wantStart)
	}
	if cur := tr.earlierCursor(); cur != 0 {
		t.Fatalf("earlierCursor() = %d, want 0 when entire single long turn fits in lookback", cur)
	}
}

func TestTranscriptOpenTailLongSingleTurnGrowsByteWindowWithinCap(t *testing.T) {
	lines := make([]string, 0, 56)
	lines = append(lines, claudeUserLine("2026-12-05T10:00:00Z", "Audit huge transcript"))
	pad := strings.Repeat("x", 28*1024) // 50 * ~28 KiB ~= 1.4 MiB (> 1 MiB initial window, < 4 MiB cap)
	for i := 0; i < 50; i++ {
		lines = append(lines, claudeToolLine(i, fmt.Sprintf("2026-12-05T10:01:%02dZ", i%60), fmt.Sprintf("cmd-%d %s", i, pad)))
	}
	path := writeClaudeLongTurnLog(t, lines)

	tr := newTranscript(path, "claude")
	tr.openTail()
	view := tr.view()
	if len(view) != 51 {
		t.Fatalf("len(view) = %d, want 51 after growing tail byte window within maxTailTurnBytes", len(view))
	}
	if view[0].Kind != "user" || !strings.Contains(view[0].Text, "Audit huge transcript") {
		t.Fatalf("view[0] = (%q, %q), want starting user brief", view[0].Kind, view[0].Text)
	}
	if cur := tr.earlierCursor(); cur != 0 {
		t.Fatalf("earlierCursor() = %d, want 0", cur)
	}
}

func TestTranscriptOpenTailMultiTurnWithLongLatestTurnStopsAtLatestUser(t *testing.T) {
	lines := make([]string, 0, 140)
	lines = append(lines, claudeUserLine("2026-12-05T09:00:00Z", "Earlier turn 1"))
	for i := 0; i < 30; i++ {
		lines = append(lines, claudeToolLine(i, fmt.Sprintf("2026-12-05T09:01:%02dZ", i%60), fmt.Sprintf("old-%d", i)))
	}
	lines = append(lines, claudeUserLine("2026-12-05T10:00:00Z", "Latest long turn 2"))
	for i := 0; i < 90; i++ {
		lines = append(lines, claudeToolLine(100+i, fmt.Sprintf("2026-12-05T10:%02d:%02dZ", (i+1)/60, (i+1)%60), fmt.Sprintf("new-%d", i)))
	}
	path := writeClaudeLongTurnLog(t, lines)

	tr := newTranscript(path, "claude")
	tr.openTail()
	view := tr.view()
	if len(view) != 91 {
		t.Fatalf("len(view) = %d, want 91 (turn 2 user + 90 steps)", len(view))
	}
	if view[0].Kind != "user" || !strings.Contains(view[0].Text, "Latest long turn 2") {
		t.Fatalf("view[0] = (%q, %q), want turn 2 user boundary", view[0].Kind, view[0].Text)
	}
	if cur := tr.earlierCursor(); cur <= 0 {
		t.Fatalf("earlierCursor() = %d, want > 0 because turn 1 remains earlier", cur)
	}
}

func TestTranscriptOpenTailUltraLongTurnStaysBounded(t *testing.T) {
	lines := make([]string, 0, maxTailTurnMessages+30)
	lines = append(lines, claudeUserLine("2026-12-05T10:00:00Z", "Ultra long turn"))
	for i := 0; i < maxTailTurnMessages+20; i++ {
		lines = append(lines, claudeToolLine(i, fmt.Sprintf("2026-12-05T10:%02d:%02dZ", (i+1)/60, (i+1)%60), fmt.Sprintf("step-%d", i)))
	}
	path := writeClaudeLongTurnLog(t, lines)

	tr := newTranscript(path, "claude")
	tr.openTail()
	view := tr.view()
	if len(view) != maxMessages {
		t.Fatalf("len(view) = %d, want bounded %d when turn exceeds maxTailTurnMessages", len(view), maxMessages)
	}
	if cur := tr.earlierCursor(); cur <= 0 {
		t.Fatalf("earlierCursor() = %d, want > 0 when ultra long turn is truncated", cur)
	}
}

func TestTranscriptUpdatePreservesSingleLongTurnWithinLookbackCap(t *testing.T) {
	lines := make([]string, 0, 140)
	lines = append(lines, claudeUserLine("2026-12-05T10:00:00Z", "Streaming long turn"))
	for i := 0; i < 130; i++ { // > maxMessages*2 (120), < maxTailTurnMessages (240)
		lines = append(lines, claudeToolLine(i, fmt.Sprintf("2026-12-05T10:%02d:%02dZ", (i+1)/60, (i+1)%60), fmt.Sprintf("step-%d", i)))
	}
	path := writeClaudeLongTurnLog(t, lines)

	tr := newTranscript(path, "claude")
	tr.update()
	view := tr.view()
	if len(view) != 131 {
		t.Fatalf("len(view) = %d, want 131 (no premature drop at 2*maxMessages)", len(view))
	}
	if view[0].Kind != "user" {
		t.Fatalf("view[0].Kind = %q, want user", view[0].Kind)
	}
}

func TestWebLongTurnEarlierPrependAndSwitchCacheNoFlicker(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

function createHarness() {
  let nowMs = 1764928860000; // 2025-12-05T10:01:00Z
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const microtasks = [];
  const openedES = [];
  let fetchHandler = async () => ({
    ok: true,
    status: 200,
    headers: { get: () => "application/json" },
    json: async () => ({ ok: true, msgs: [], earlier: 0 }),
    text: async () => "{}",
  });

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
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "ELLIPSE" || tag === "LINE" || tag === "RECT" || tag === "POLYLINE";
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
      scrollTop: 0, clientHeight: 760, scrollWidth: 480, clientWidth: 480, offsetWidth: 480,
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
          cur = cur.parentElement;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get previousElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx > 0 ? (p.children[idx - 1] || null) : null;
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
      set innerHTML(v) { el._innerHTMLWrites++; parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        const openTag = parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">";
        return openTag + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children };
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
      replaceWith(next) {
        const p = el.parentElement;
        if (!p || !next) return;
        const idx = p.children.indexOf(el);
        if (idx < 0) return;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = p; next.parentNode = p;
        p.children[idx] = next;
        el.parentElement = null; el.parentNode = null;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "DIV");
        parseHtmlInto(tmp, html);
        const nodes = [...tmp.children];
        if (pos === "beforeend") {
          for (const n of nodes) el.appendChild(n);
        } else if (pos === "afterbegin") {
          const ref = el.firstElementChild;
          for (const n of nodes) el.insertBefore(n, ref);
        }
      },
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
      removeAttribute(k) {
        attrs.delete(k);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.slice(":scope >".length).trim();
          const parts = sub.split(/\s+/);
          if (parts.length === 1) return el.children.find((c) => matchesSimple(c, sub)) || null;
          const first = el.children.find((c) => matchesSimple(c, parts[0]));
          return first ? first.querySelector(parts.slice(1).join(" ")) : null;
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
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      dispatchEvent(ev) { for (const fn of (listeners.get(ev.type) || [])) fn(ev); },
      getBoundingClientRect() {
        const idx = el.parentElement ? el.parentElement.children.indexOf(el) : 0;
        const top = idx * 80;
        return { top, bottom: top + 60, left: 0, right: 480, width: 480, height: 60 };
      },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      prepend(...ns) { const ref = el.firstElementChild; for (const n of ns) if (n && typeof n === "object") el.insertBefore(n, ref); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      showModal() { el.open = true; }, close() { el.open = false; },
      focus() {}, blur() {}, scrollIntoView() {},
      scrollTo(o) { if (typeof o === "object" && o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const tag = sel.includes("input") || sel.includes("composer") || sel.includes("text") ? "TEXTAREA" : "DIV";
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const wdDrawer = getEl("#worker-drawer");
  const wdBody = getEl("#wd-body");
  const wdThread = getEl("#wd-thread");
  wdDrawer.appendChild(wdBody);
  wdBody.appendChild(wdThread);
  body.appendChild(wdDrawer);
  const vChat = getEl("#v-chat");
  const mainThread = getEl("#thread");
  vChat.appendChild(mainThread);
  body.appendChild(vChat);

  class FakeES {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.closed = false;
      this._ls = new Map();
      openedES.push(this);
    }
    addEventListener(type, fn) { if (!this._ls.has(type)) this._ls.set(type, []); this._ls.get(type).push(fn); }
    close() { this.closed = true; this.readyState = 2; }
    emit(type, payload) {
      if (this.closed) return;
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of (this._ls.get(type) || [])) fn({ data });
    }
  }

  const noop = () => {};
  const ctx = {
    console, Math, Date, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, Symbol,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => microtasks.push(fn),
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
    URL, URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: FakeES,
    getComputedStyle: () => ({ opacity: "0.62", marginTop: "0px", marginBottom: "0px", paddingLeft: "12px", paddingRight: "12px", getPropertyValue: () => "" }),
    fetch: (url, opts) => fetchHandler(url, opts),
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
    "  globalThis.__lt = {",
    "    openWorkerDrawer, closeWorkerDrawer, loadEarlier, drawThread, threadMsgs, earlierCursor,",
    "    getThreadTurnNodes, threadCache, threadEarlierCache, wdHistoryEarlier,",
    "    setView: (v, cur = null) => { view = v; current = cur; },",
    "    setState: (s) => { state = { ok: true, machines: [], agents: [], shells: [], ...s }; },",
    "    setSup: (s) => { sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [], ...s }; },",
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
  const setFetch = (fn) => { fetchHandler = fn; };
  return { T: ctx.__lt, getEl, openedES, flushRAF, flushMicrotasks, setFetch };
}

const BASE_TS = 1764928800000; // 2025-12-05T10:00:00Z in Unix ms
function makeStep(i, baseSec = 0) {
  const sec = baseSec + i;
  return {
    kind: "tool",
    step_id: "tool:" + (1000 + i * 64) + ":" + i,
    name: "Bash",
    input: "echo step-" + i,
    output: "ok-" + i,
    started_at: BASE_TS + sec * 1000,
  };
}

async function run() {
  // ─── Case 1a: Single-turn /earlier prepend reuses active .tl-capsule.is-live in-place (no destroy/rebuild, no earlierNodes animation) ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w1:p1", name: "wk-long", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/a" }] });
    H.T.setSup({ workers: [{ name: "wk-long", pane_id: "w1:p1", kind: "codex", status: "working", task: "Long task", cwd: "/tmp/a", ended: false }] });

    const earlierMsgs = [
      { kind: "user", text: "Fix the long-turn render flicker", started_at: BASE_TS },
    ];
    for (let i = 1; i <= 25; i++) earlierMsgs.push(makeStep(i, 0));

    const tailMsgs = [];
    for (let i = 26; i <= 40; i++) tailMsgs.push(makeStep(i, 0));
    tailMsgs[tailMsgs.length - 1].output = ""; // running tool keeps capsule is-live

    H.setFetch(async (url) => ({
      ok: true,
      status: 200,
      headers: { get: () => "application/json" },
      json: async () => ({ messages: earlierMsgs, earlier: 0 }),
    }));

    H.T.openWorkerDrawer({ worker: "wk-long", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("patch", { base: 0, from: 0, earlier: 4096, msgs: tailMsgs });
    H.flushRAF(2);

    const turn0 = H.T.getThreadTurnNodes(th)[0];
    assert.ok(turn0, "initial truncated turn rendered");
    const cap0 = turn0.querySelector(".tl-capsule.is-live");
    assert.ok(cap0, "initial active .tl-capsule.is-live exists");
    const dur0 = cap0.querySelector(".tl-cap-dur");
    assert.equal(dur0.dataset.startedAt, String(BASE_TS + 26 * 1000), "initial timer reflects truncated first step");

    // Load earlier prefix -> turn.id changes (user added) & first step changes (step 26 -> step 1)
    await H.T.loadEarlier(th, { auto: true });
    H.flushRAF(2);

    const turnAfter = H.T.getThreadTurnNodes(th)[0];
    assert.equal(turnAfter, turn0, "single-turn prepend reuses exact .turn DOM node");
    const capAfter = turnAfter.querySelector(".tl-capsule.is-live");
    assert.equal(capAfter, cap0, "active .tl-capsule.is-live MUST be reused in place (never destroyed/rebuilt)");
    assert.equal(capAfter.classList.contains("is-earlier-entering"), false, "reused live capsule MUST NOT receive is-earlier-entering (wd-enter-down 440ms)");
    const durAfter = capAfter.querySelector(".tl-cap-dur");
    assert.equal(durAfter.dataset.startedAt, String(BASE_TS + 1 * 1000), "timer startedAt updated cleanly to earliest step");
    assert.ok(turnAfter.querySelector(".msg.user"), "prepended starting user brief is mounted");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 1b: Earlier prepend adds a completed capsule + intermediate assistant before the live capsule (ordinal shifts cap:0 -> cap:2) ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.setState({ agents: [{ pane_id: "w1:p2", name: "wk-shift", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/b" }] });
    H.T.setSup({ workers: [{ name: "wk-shift", pane_id: "w1:p2", kind: "codex", status: "working", task: "Shift task", cwd: "/tmp/b", ended: false }] });

    const earlierMsgs = [
      { kind: "user", text: "Multi-stage long turn", started_at: BASE_TS },
      makeStep(1, 0),
      makeStep(2, 0),
      { kind: "assistant", text: "Intermediate summary before continuing.", started_at: BASE_TS + 5000 },
      makeStep(10, 0),
    ];
    const tailMsgs = [makeStep(20, 0), makeStep(21, 0)];
    tailMsgs[1].output = "";

    H.setFetch(async () => ({
      ok: true,
      status: 200,
      headers: { get: () => "application/json" },
      json: async () => ({ messages: earlierMsgs, earlier: 0 }),
    }));

    H.T.openWorkerDrawer({ worker: "wk-shift", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("patch", { base: 0, from: 0, earlier: 2048, msgs: tailMsgs });
    H.flushRAF(2);

    const turn0 = H.T.getThreadTurnNodes(th)[0];
    const liveCap0 = turn0.querySelector(".tl-capsule.is-live");
    assert.ok(liveCap0, "initial live capsule present");

    await H.T.loadEarlier(th, { auto: true });
    H.flushRAF(2);

    const turnAfter = H.T.getThreadTurnNodes(th)[0];
    const allCaps = turnAfter.querySelectorAll(".tl-capsule");
    assert.equal(allCaps.length, 2, "prepended done capsule + shifted live capsule both exist");
    assert.equal(allCaps[0].classList.contains("is-live"), false, "earlier capsule is completed");
    assert.equal(allCaps[1], liveCap0, "shifted live capsule (cap:0 -> cap:2) MUST reuse exact DOM node in place");
    assert.equal(allCaps[1].classList.contains("is-earlier-entering"), false, "shifted live capsule MUST NOT animate wd-enter-down");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 2: Switch away & back preserves loadEarlier prefix via threadEarlierCache even when reconnect tail advances ───
  {
    const H = createHarness();
    H.T.setView("calico");
    H.T.setState({
      agents: [
        { pane_id: "w2:p1", name: "wk-a", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/a" },
        { pane_id: "w2:p2", name: "wk-b", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/b" },
      ],
    });
    H.T.setSup({
      workers: [
        { name: "wk-a", pane_id: "w2:p1", kind: "codex", status: "working", task: "Worker A", cwd: "/tmp/a", ended: false },
        { name: "wk-b", pane_id: "w2:p2", kind: "codex", status: "working", task: "Worker B", cwd: "/tmp/b", ended: false },
      ],
    });

    const fullA = [{ kind: "user", text: "Original A task brief", started_at: BASE_TS }];
    for (let i = 1; i <= 80; i++) fullA.push(makeStep(i, 0));
    const tailA1 = fullA.slice(21); // 60 tail msgs (steps 21..80)
    const earlierA = fullA.slice(0, 21); // user + steps 1..20

    let earlierFetches = 0;
    H.setFetch(async () => {
      earlierFetches++;
      return {
        ok: true,
        status: 200,
        headers: { get: () => "application/json" },
        json: async () => ({ messages: earlierA, earlier: 0 }),
      };
    });

    // Open A, get truncated tail, load earlier -> 81 msgs cached in threadEarlierCache
    H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
    const th = H.getEl("#wd-thread");
    const esA1 = H.openedES[H.openedES.length - 1];
    esA1.emit("patch", { base: 0, from: 0, earlier: 8192, msgs: tailA1 });
    H.flushRAF(2);
    await H.T.loadEarlier(th, { auto: true });
    H.flushRAF(2);
    assert.equal(H.T.threadMsgs(th).length, 81, "worker A has full 81 msgs after loadEarlier");
    assert.equal(H.T.earlierCursor(th), 0, "worker A earlier cursor reached 0");
    assert.equal(earlierFetches, 1, "one /earlier fetch performed initially");

    // Switch to worker B
    H.T.openWorkerDrawer({ worker: "wk-b", immediate: true });
    const esB = H.openedES[H.openedES.length - 1];
    esB.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", text: "Worker B task" }, makeStep(1, 0)] });
    H.flushRAF(2);

    // Switch back to worker A: prime MUST restore full 81 msgs (not truncated 60)
    H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
    assert.equal(H.T.earlierCursor(th), 0, "switch back preserves earlier cursor = 0");
    const turnPrimed = H.T.getThreadTurnNodes(th)[0];
    assert.ok(turnPrimed && turnPrimed.querySelector(".msg.user"), "primed DOM keeps starting user brief");
    const capPrimed = turnPrimed.querySelector(".tl-capsule");
    assert.ok(capPrimed, "primed DOM renders capsule immediately");
    assert.equal(capPrimed.querySelector(".tl-cap-dur")?.dataset?.startedAt, String(BASE_TS + 1000), "primed DOM keeps step 1 start timestamp (no timer jump)");

    // Reconnect SSE delivers a slid 60-msg tail (steps 23..82, with 2 brand-new steps!)
    const esA2 = H.openedES[H.openedES.length - 1];
    const tailA2 = fullA.slice(23).concat([makeStep(81, 0), makeStep(82, 0)]);
    esA2.emit("patch", { base: 0, from: 0, earlier: 9000, msgs: tailA2 });
    H.flushRAF(2);

    assert.equal(H.T.threadMsgs(th).length, 83, "reconnect patch stitches cached prefix [0..22] + new tail [23..82] = 83 msgs (no revert to 60)");
    assert.equal(H.T.earlierCursor(th), 0, "stitched reconnect keeps earlier cursor = 0 without re-fetching /earlier");
    assert.equal(H.T.threadMsgs(th)[0].kind, "user", "stitched thread keeps original starting user brief");
    assert.equal(H.T.getThreadTurnNodes(th)[0].querySelector(".tl-capsule"), capPrimed, "reconnect after switch-back keeps exact capsule DOM node without white flash");
    assert.equal(earlierFetches, 1, "no redundant /earlier fetch after switch-back");
    H.T.closeWorkerDrawer({ immediate: true });
  }
}

run().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("node long-turn flicker VM test failed: %v\n%s", err, string(out))
	}
}
