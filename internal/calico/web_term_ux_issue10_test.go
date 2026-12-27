package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebTermUXIssue10JS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs")).readWebInlinedAppJS(process.argv[1]);

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = 1;
    this.tagName = String(tag).toUpperCase();
    this.id = id;
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this.dataset = {};
    this.hidden = false;
    this.value = "";
    this.textContent = "";
    this.innerHTML = "";
    this.clientWidth = 960;
    this.clientHeight = 640;
    this.scrollTop = 0;
    this.scrollLeft = 0;
    this.scrollHeight = 640;
    this.scrollWidth = 960;
    this.style = {
      _map: new Map(),
      cssText: "",
      setProperty(k, v) { this._map.set(k, String(v)); },
      getPropertyValue(k) { return this._map.get(k) || ""; },
      removeProperty(k) { this._map.delete(k); },
    };
    const self = this;
    this.classList = {
      add(...cs) { cs.forEach((c) => self._classes.add(c)); },
      remove(...cs) { cs.forEach((c) => self._classes.delete(c)); },
      toggle(c, f) {
        if (f === undefined) { if (self._classes.has(c)) { self._classes.delete(c); return false; } self._classes.add(c); return true; }
        if (f) self._classes.add(c); else self._classes.delete(c);
        return !!f;
      },
      contains(c) { return self._classes.has(c); },
    };
  }
  get children() { return this.childNodes; }
  get firstElementChild() { return this.childNodes[0] || null; }
  get parentElement() { return this.parentNode; }
  get offsetWidth() { return this._offsetWidth ?? 120; }
  get offsetHeight() { return this._offsetHeight ?? 44; }
  contains(node) {
    for (let cur = node; cur; cur = cur.parentNode) if (cur === this) return true;
    return false;
  }
  appendChild(c) { c.parentNode = this; this.childNodes.push(c); return c; }
  append(...cs) { cs.forEach((c) => { if (c && typeof c === "object") this.appendChild(c); }); }
  remove() {
    if (!this.parentNode) return;
    const i = this.parentNode.childNodes.indexOf(this);
    if (i >= 0) this.parentNode.childNodes.splice(i, 1);
    this.parentNode = null;
  }
  setAttribute(k, v) { this._attrs.set(k, String(v)); if (k === "id") this.id = String(v); }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(k) { return this._attrs.has(k); }
  removeAttribute(k) { this._attrs.delete(k); }
  addEventListener(type, fn, opts) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    const arr = this._listeners.get(type);
    arr.push(fn);
    if (opts && typeof opts === "object" && opts.signal) {
      opts.signal.addEventListener("abort", () => this.removeEventListener(type, fn), { once: true });
    }
  }
  removeEventListener(type, fn) {
    const arr = this._listeners.get(type);
    if (!arr) return;
    const i = arr.indexOf(fn);
    if (i >= 0) arr.splice(i, 1);
  }
  dispatch(type, ev = {}) {
    const e = { type, target: this, currentTarget: this, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this._stopped = true; }, ...ev };
    for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
    return e;
  }
  querySelector(sel) {
    if (sel === ".xterm-viewport") return this._vp || null;
    if (sel === ".xterm-screen") return this._screen || null;
    if (!this._qs) this._qs = {};
    if (!this._qs[sel]) this._qs[sel] = new DomNode(sel.includes("input") ? "INPUT" : "DIV");
    return this._qs[sel];
  }
  querySelectorAll() { return []; }
  closest(sel) {
    if (sel === ".xterm" && this._classes.has("xterm")) return this;
    return this.parentNode ? this.parentNode.closest?.(sel) || null : null;
  }
  focus() { doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = null; }
  select() { this._selected = true; }
  setSelectionRange() {}
  getBoundingClientRect() { return { top: 0, left: 0, bottom: this.clientHeight, right: this.clientWidth, width: this.clientWidth, height: this.clientHeight }; }
}

const els = new Map();
function getEl(sel) {
  const key = sel.startsWith("#") ? sel.slice(1) : sel;
  if (!els.has(key)) {
    const tag = key.includes("input") ? "TEXTAREA" : "DIV";
    els.set(key, new DomNode(tag, key));
  }
  return els.get(key);
}
getEl("#v-calico").appendChild(getEl("#super-thread"));
getEl("#viewer").appendChild(getEl("#screen"));
getEl("#worker-drawer").appendChild(getEl("#wd-screen"));

const body = new DomNode("BODY");
const head = new DomNode("HEAD");
const docEl = new DomNode("HTML");
const docListeners = new Map();
const winListeners = new Map();
let execCopiedText = "";
let execCopyEnabled = true;

const doc = {
  documentElement: docEl,
  head,
  body,
  activeElement: null,
  visibilityState: "visible",
  hidden: false,
  title: "Calico",
  createElement: (tag) => new DomNode(tag),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
  createDocumentFragment: () => new DomNode("#fragment"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener: (type, fn, opts) => {
    if (!docListeners.has(type)) docListeners.set(type, []);
    docListeners.get(type).push(fn);
    if (opts && typeof opts === "object" && opts.signal) {
      opts.signal.addEventListener("abort", () => {
        const arr = docListeners.get(type);
        const i = arr ? arr.indexOf(fn) : -1;
        if (i >= 0) arr.splice(i, 1);
      }, { once: true });
    }
  },
  removeEventListener: (type, fn) => {
    const arr = docListeners.get(type);
    const i = arr ? arr.indexOf(fn) : -1;
    if (i >= 0) arr.splice(i, 1);
  },
  execCommand: (cmd) => {
    if (cmd !== "copy" || !execCopyEnabled) return false;
    const ta = body.childNodes.find((n) => n.tagName === "TEXTAREA");
    if (!ta) return false;
    execCopiedText = ta.value;
    return true;
  },
  dispatchDoc(type, ev = {}) {
    const e = { type, target: body, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this._stopped = true; }, ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

function makeBufferLine(text, cols = 120) {
  const cells = [];
  for (const ch of text) {
    const cp = ch.codePointAt(0);
    const wide = cp >= 0x1100 && (
      (cp >= 0x2e80 && cp <= 0xa4cf) ||
      (cp >= 0xac00 && cp <= 0xd7a3) ||
      (cp >= 0xff00 && cp <= 0xff60) ||
      (cp >= 0x1f300 && cp <= 0x1faff)
    );
    cells.push({ getChars: () => ch, getWidth: () => (wide ? 2 : 1) });
    if (wide) cells.push({ getChars: () => "", getWidth: () => 0 });
  }
  while (cells.length < cols) cells.push({ getChars: () => "", getWidth: () => 1 });
  return {
    length: cells.length,
    getCell: (i) => cells[i] || null,
    translateToString: (trim, start = 0, end = cells.length) => {
      const value = cells.slice(start, end).map((cell) => cell.getChars() || (cell.getWidth() ? " " : "")).join("");
      return trim ? value.trimEnd() : value;
    },
  };
}

const createdTerms = [];
class MockTerminal {
  constructor(opts) {
    this.opts = opts;
    this.options = { ...opts };
    this.cols = opts.cols;
    this.rows = opts.rows;
    this.scrollback = opts.scrollback || 0;
    this.writes = [];
    this.resets = 0;
    this._selectionText = "";
    this._keyHandler = null;
    this._linkProviders = [];
    this._onSelCbs = [];
    this._onDataCbs = [];
    this._lines = [];
    this.textarea = new DomNode("TEXTAREA");
    this.buffer = {
      active: {
        baseY: 0,
        viewportY: 0,
        getLine: (idx) => this._lines[idx] || null,
      },
    };
    this._core = {
      _renderService: { dimensions: { css: { cell: { height: 18 } } } },
      _charSizeService: { measure() {} },
    };
    createdTerms.push(this);
  }
  attachCustomWheelEventHandler(fn) { this._wheelHandler = fn; }
  attachCustomKeyEventHandler(fn) { this._keyHandler = fn; }
  registerLinkProvider(p) { this._linkProviders.push(p); return { dispose() {} }; }
  open(el) {
    const vp = new DomNode("DIV");
    el._vp = vp;
    el.appendChild(vp);
    const root = new DomNode("DIV");
    root.classList.add("xterm");
    const scr = new DomNode("DIV");
    scr.clientWidth = this.cols * 8;
    scr.clientHeight = this.rows * 18;
    root._screen = scr;
    root.appendChild(scr);
    el.appendChild(root);
    this.element = root;
    this._screenEl = scr;
  }
  onData(cb) { this._onDataCbs.push(cb); }
  onScroll() {}
  onSelectionChange(cb) { this._onSelCbs.push(cb); }
  hasSelection() { return this._selectionText.length > 0; }
  getSelection() { return this._selectionText; }
  getSelectionPosition() { return this.selectionPosition; }
  setSelectionText(txt) {
    this._selectionText = String(txt || "");
    for (const cb of this._onSelCbs) cb();
  }
  setBufferLines(arr) {
    this._lines = arr.map((s) => makeBufferLine(s, this.cols));
  }
  reset() { this.resets++; this.buffer.active.baseY = 0; this.buffer.active.viewportY = 0; }
  resize(c, r) { this.cols = c; this.rows = r; }
  write(out, cb) { this.writes.push(out); if (cb) cb(); }
  scrollToBottom() { this.buffer.active.viewportY = this.buffer.active.baseY; }
  scrollToLine(l) { this.buffer.active.viewportY = l; }
  focus() { this.textarea.focus(); }
  blur() { this.textarea.blur(); }
}

let reducedMotion = false;
const rmListeners = [];
let clipboardWritten = "";
let clipboardShouldFail = false;
const openedWins = [];
let openReturnsNull = false;

let fakeTimers = null;
let fakeTimerSeq = 1;
function vmSetTimeout(fn, ms) {
  if (fakeTimers) {
    const id = fakeTimerSeq++;
    fakeTimers.set(id, { fn, ms });
    return id;
  }
  return setTimeout(fn, ms);
}
function vmClearTimeout(id) {
  if (fakeTimers) {
    fakeTimers.delete(id);
    return;
  }
  clearTimeout(id);
}

const storage = new Map();
const ctx = vm.createContext({
  console, setTimeout: vmSetTimeout, clearTimeout: vmClearTimeout, setInterval: () => 0, clearInterval() {}, queueMicrotask,
  URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController, Event,
  Map, Set, Date, Math, JSON, RegExp, Array, Object, Promise, Error, Number, String, Boolean,
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Terminal: MockTerminal,
  isSecureContext: true,
  innerWidth: 1440,
  innerHeight: 900,
  performance: { now: () => Date.now() },
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame: () => {},
  getComputedStyle: () => ({
    paddingTop: "14px", paddingBottom: "14px", paddingLeft: "16px", paddingRight: "16px",
    getPropertyValue: (k) => (k === "--mono" ? "monospace" : k === "--term-fg" ? "#1b1b1b" : k === "--term-bg" ? "#fbfbfa" : ""),
  }),
  crypto: { randomUUID: () => "u1" },
  navigator: {
    userAgent: "Linux Chrome",
    platform: "Linux",
    standalone: false,
    clipboard: {
      writeText: async (txt) => {
        if (clipboardShouldFail) throw new Error("NotAllowedError");
        clipboardWritten = txt;
      },
    },
  },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico", hostname: "127.0.0.1" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  document: doc,
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  matchMedia: (q) => {
    if (q.includes("prefers-reduced-motion: reduce")) {
      return {
        get matches() { return reducedMotion; },
        addEventListener(type, fn) { if (type === "change") rmListeners.push(fn); },
      };
    }
    return { matches: false, addEventListener() {} };
  },
  addEventListener(type, fn, opts) {
    if (!winListeners.has(type)) winListeners.set(type, []);
    winListeners.get(type).push(fn);
    if (opts && typeof opts === "object" && opts.signal) {
      opts.signal.addEventListener("abort", () => {
        const arr = winListeners.get(type);
        const i = arr ? arr.indexOf(fn) : -1;
        if (i >= 0) arr.splice(i, 1);
      }, { once: true });
    }
  },
  removeEventListener(type, fn) {
    const arr = winListeners.get(type);
    const i = arr ? arr.indexOf(fn) : -1;
    if (i >= 0) arr.splice(i, 1);
  },
  dispatchEvent() {},
  dispatchWin(type, ev = {}) {
    for (const fn of [...(winListeners.get(type) || [])]) fn({ type, ...ev });
  },
  focus() {},
  getSelection: () => ({ toString: () => "" }),
  open(url, target, features) {
    const win = openReturnsNull ? null : { url, target, features, opener: "self", focused: false, focus() { this.focused = true; } };
    openedWins.push({ url, target, features, win });
    return win;
  },
  fetch: async (url) => {
    const u = String(url);
    const ok = (d) => ({ ok: true, status: 200, headers: { get: () => null }, json: async () => d, text: async () => JSON.stringify(d) });
    if (u === "/api/session") return ok({ ok: true });
    if (u === "/api/super") return ok({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [] });
    if (u === "/api/state") return ok({ ok: true, stream: "st-a", revision: 1, agents: [], shells: [{ pane_id: "pane-wd-1", title: "shell" }], machines: [{ id: "", name: "hub", local: true, online: true }] });
    if (u === "/api/hubs") return ok({ hubs: [] });
    if (u === "/api/external") return ok({ stream: "ext-a", revision: 1, sessions: [] });
    if (u === "/api/history") return ok({ stream: "hist-a", revision: 1, sessions: [] });
    if (u === "/api/super/settings") return ok({ settings: { worker_kind: "claude" } });
    if (u.startsWith("/api/models")) return ok({ models: [], efforts: [] });
    return ok({});
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__T = {",
  "    setView: (v) => { view = v; },",
  "    setMode: (m) => { mode = m; },",
  "    setWdActive: (k, m) => { activeWorkerKey = k; wdPaneId = k ? 'pane-wd-1' : ''; wdMode = m; },",
  "    ensureTerm: () => ensureTerm(),",
  "    ensureWdTerm: (c, r) => ensureWdTerm(c, r),",
  "    drawScreen: (f, r) => drawScreen(f, r),",
  "    drawWdScreen: (f, r) => drawWdScreen(f, r),",
  "    resetScreen: () => resetScreen(),",
  "    resetWdScreen: () => resetWdScreen(),",
  "    wrappedTermLinkAt: (t, x, y) => wrappedTermLinkAt(t, x, y),",
  "    computeScreenDelta: (...a) => computeScreenDelta(...a),",
  "    trimTermUrlTail: (u) => trimTermUrlTail(u),",
  "    openSafeExternalUrl: (u) => openSafeExternalUrl(u),",
  "    termTheme: () => termTheme(),",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);

(async () => {
  await new Promise((r) => setTimeout(r, 20));
  const T = ctx.__T;
  ctx.localStorage.setItem("calico.devMode", "true");
  T.setView("pane");
  T.setMode("screen");

  // ── 1) Cursor blink, theme contrast, and \x1b[?25h restoration ──
  T.ensureTerm();
  T.ensureWdTerm(120, 32);
  assert.equal(createdTerms.length, 2, "both main #screen and drawer #wd-screen terminals created");
  const [mainTerm, wdTerm] = createdTerms;
  assert.equal(mainTerm.options.cursorBlink, true, "main term enables cursorBlink by default");
  assert.equal(wdTerm.options.cursorBlink, true, "drawer term enables cursorBlink by default");
  assert.equal(T.termTheme().cursor, "#1b1b1b");
  assert.equal(T.termTheme().cursorAccent, "#fbfbfa");

  // prefers-reduced-motion dynamically toggles cursorBlink
  reducedMotion = true;
  rmListeners.forEach((fn) => fn());
  assert.equal(mainTerm.options.cursorBlink, false, "main term respects prefers-reduced-motion: reduce");
  assert.equal(wdTerm.options.cursorBlink, false, "drawer term respects prefers-reduced-motion: reduce");
  reducedMotion = false;
  rmListeners.forEach((fn) => fn());
  assert.equal(mainTerm.options.cursorBlink, true, "main term restores cursorBlink when reduced motion off");
  assert.equal(wdTerm.options.cursorBlink, true, "drawer term restores cursorBlink when reduced motion off");

  // Frame 1 (full): hides during paint (\x1b[?25l) and restores visibility (\x1b[?25h)
  const sample3 = "第一行示例文本\n第二行示例文本\nhttps://example.com";
  T.drawScreen({ text: sample3, cols: 120, rows: 40 });
  const wFull = mainTerm.writes[mainTerm.writes.length - 1];
  assert.ok(wFull.startsWith("\x1b[?25l\x1b[?7l"), "full frame hides cursor at frame start");
  assert.ok(wFull.endsWith("\x1b[?25h"), "full frame restores cursor visibility with \\x1b[?25h");

  // Drawer frame 1 (full): also restores cursor visibility
  T.setWdActive("worker-1", "screen");
  T.drawWdScreen({ text: sample3, cols: 120, rows: 32 });
  const wdFull = wdTerm.writes[wdTerm.writes.length - 1];
  assert.ok(wdFull.startsWith("\x1b[?25l\x1b[?7l") && wdFull.endsWith("\x1b[?25h"), "drawer full frame restores cursor visibility");

  // Patch frame where an earlier line changes while bottom CJK line stays unchanged:
  // places cursor at bottom line's exact display width + 1 (7 CJK chars = 14 cols -> col 15) + \x1b[?25h
  const dPatchCjk = T.computeScreenDelta(
    ["line A", "第一行示例文本"],
    ["line A updated", "第一行示例文本"],
    20,
    120
  );
  assert.equal(dPatchCjk.kind, "patch");
  assert.ok(dPatchCjk.out.endsWith("\x1b[2;15H\x1b[?25h"), "patch positions cursor after wide CJK bottom line (col 15), got: " + JSON.stringify(dPatchCjk.out));

  // Patch frame where the bottom line itself changes: does not yank cursor back to col 1
  const dPatchBottom = T.computeScreenDelta(
    ["line A", "$ "],
    ["line A", "$ echo hi"],
    20,
    120
  );
  assert.ok(dPatchBottom.out.endsWith("\x1b[?25h"), "bottom line update restores cursor visibility");
  assert.ok(!dPatchBottom.out.includes(";1H\x1b[?25h"), "bottom line update keeps cursor at typed text end, not col 1");

  // Append frame: ends with \x1b[?25h
  const dAppend = T.computeScreenDelta(["line 1", "line 2"], ["line 1", "line 2", "line 3"], 20, 120);
  assert.equal(dAppend.kind, "append");
  assert.ok(dAppend.out.endsWith("\x1b[?25h"), "append frame restores cursor visibility");

  // Explicit backend cursor support + off-bottom re-anchor safety
  const dExplicit = T.computeScreenDelta(["a", "b", "c"], ["a", "b", "c"], 20, 120, { row: 2, col: 4, visible: true });
  assert.ok(dExplicit.out.endsWith("\x1b[2;4H\x1b[?25h"), "explicit cursor coordinate respected");
  assert.equal(dExplicit.cursorOffBottom, true);
  const dAfterOffBottom = T.computeScreenDelta(["a", "b", "c"], ["a", "b", "c", "d"], 20, 120, null, true);
  assert.ok(dAfterOffBottom.out.includes("\x1b[3;1H") && dAfterOffBottom.out.endsWith("\x1b[?25h"), "append re-anchors to previous bottom line after off-bottom cursor");

  const dHiddenCur = T.computeScreenDelta(null, ["a", "b"], 20, 120, { visible: false });
  assert.ok(!dHiddenCur.out.includes("\x1b[?25h"), "explicit cursor.visible=false keeps cursor hidden");

  // ── 2) Multi-line selection copy & refresh stability on BOTH terminals ──
  const multiLine = "第一行示例文本\n第二行示例文本";
  for (const [label, tObj] of [["main #screen", mainTerm], ["drawer #wd-screen", wdTerm]]) {
    assert.equal(typeof tObj._keyHandler, "function", label + " attaches custom key event handler");

    // Without selection: Ctrl+C passes through to xterm (returns true -> SIGINT)
    tObj.setSelectionText("");
    const evSigint = { type: "keydown", key: "c", ctrlKey: true, shiftKey: false, metaKey: false, altKey: false, preventDefault() { this.dp = true; }, stopPropagation() {} };
    assert.equal(tObj._keyHandler(evSigint), true, label + " allows Ctrl+C SIGINT when no selection");

    // Without selection: Ctrl+Shift+C never sends SIGINT
    const evCtrlShiftEmpty = { type: "keydown", key: "C", ctrlKey: true, shiftKey: true, metaKey: false, altKey: false, preventDefault() {}, stopPropagation() {} };
    assert.equal(tObj._keyHandler(evCtrlShiftEmpty), false, label + " swallows Ctrl+Shift+C when no selection");

    // With multi-line selection: Ctrl+C copies preserving newline and blocks SIGINT
    tObj.setSelectionText(multiLine);
    clipboardWritten = "";
    const evCtrlC = { type: "keydown", key: "c", ctrlKey: true, shiftKey: false, metaKey: false, altKey: false, preventDefault() { this.dp = true; }, stopPropagation() { this.sp = true; } };
    assert.equal(tObj._keyHandler(evCtrlC), false, label + " intercepts Ctrl+C with selection");
    assert.equal(evCtrlC.dp, true);
    await new Promise((r) => queueMicrotask(r));
    assert.equal(clipboardWritten, multiLine, label + " Ctrl+C preserves multiline newline");

    // With multi-line selection: macOS Cmd+C copies preserving newline
    clipboardWritten = "";
    const evCmdC = { type: "keydown", key: "c", ctrlKey: false, shiftKey: false, metaKey: true, altKey: false, preventDefault() { this.dp = true; }, stopPropagation() { this.sp = true; } };
    assert.equal(tObj._keyHandler(evCmdC), false, label + " intercepts Cmd+C with selection");
    await new Promise((r) => queueMicrotask(r));
    assert.equal(clipboardWritten, multiLine, label + " Cmd+C preserves multiline newline");

    // With multi-line selection: Ctrl+Shift+C copies preserving newline
    clipboardWritten = "";
    const evCtrlShiftC = { type: "keydown", key: "C", ctrlKey: true, shiftKey: true, metaKey: false, altKey: false, preventDefault() { this.dp = true; }, stopPropagation() { this.sp = true; } };
    assert.equal(tObj._keyHandler(evCtrlShiftC), false, label + " intercepts Ctrl+Shift+C with selection");
    await new Promise((r) => queueMicrotask(r));
    assert.equal(clipboardWritten, multiLine, label + " Ctrl+Shift+C preserves multiline newline");
    tObj.setSelectionText("");
  }

  // Fallback to execCommand("copy") when navigator.clipboard.writeText rejects (preserves newline)
  clipboardShouldFail = true;
  execCopiedText = "";
  mainTerm.setSelectionText(multiLine);
  mainTerm._keyHandler({ type: "keydown", key: "c", ctrlKey: true, shiftKey: false, metaKey: false, altKey: false, preventDefault() {}, stopPropagation() {} });
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(execCopiedText, multiLine, "execCommand fallback preserves multiline newline");
  clipboardShouldFail = false;

  // Unfocused drag-select + document keydown Cmd+C copies from active visible terminal
  doc.activeElement = null;
  clipboardWritten = "";
  wdTerm.setSelectionText("");
  mainTerm.setSelectionText(multiLine);
  T.setWdActive(null, "chat");
  T.setView("pane");
  T.setMode("screen");
  const docCopyEv = doc.dispatchDoc("keydown", { key: "c", metaKey: true, ctrlKey: false, shiftKey: false, altKey: false });
  assert.equal(docCopyEv.defaultPrevented, true, "document keydown fallback copies unfocused terminal selection");
  await new Promise((r) => queueMicrotask(r));
  assert.equal(clipboardWritten, multiLine);
  mainTerm.setSelectionText("");

  // Active mouse drag (mousedown..mouseup) defers periodic frames BEFORE hasSelection() is true on BOTH terminals
  const mainWritesBeforeDrag = mainTerm.writes.length;
  getEl("#screen").dispatch("mousedown", { button: 0 });
  T.drawScreen({ text: sample3 + "\nduring-drag", cols: 120, rows: 40 });
  assert.equal(mainTerm.writes.length, mainWritesBeforeDrag, "#screen defers frame during active drag before selection exists");
  ctx.dispatchWin("mouseup");
  await new Promise((r) => queueMicrotask(r));
  assert.equal(mainTerm.writes.length, mainWritesBeforeDrag + 1, "#screen flushes deferred frame after mouseup with no selection");

  // Drawer terminal selection pause AND flush on clear (previously missing onSelectionChange!)
  T.setWdActive("worker-1", "screen");
  const wdWritesBeforeSel = wdTerm.writes.length;
  wdTerm.setSelectionText(multiLine);
  T.drawWdScreen({ text: sample3 + "\nwd-deferred", cols: 120, rows: 32 });
  assert.equal(wdTerm.writes.length, wdWritesBeforeSel, "#wd-screen defers frame while text selected");
  wdTerm.setSelectionText("");
  assert.equal(wdTerm.writes.length, wdWritesBeforeSel + 1, "#wd-screen flushes deferred frame when selection clears");

  // ── 3) Zero-dep native registerLinkProvider + safe external open on BOTH terminals ──
  for (const [label, tObj] of [["main #screen", mainTerm], ["drawer #wd-screen", wdTerm]]) {
    assert.equal(tObj._linkProviders.length, 1, label + " registers native xterm link provider");
    const provider = tObj._linkProviders[0];
    tObj.setBufferLines([
      "https://example.com",
      "访问 (https://example.com/a), [https://en.wikipedia.org/wiki/Terminal_(electronics)].",
      "javascript:alert(1) data:text/html,hi file:///etc/passwd",
    ]);

    let links1 = null;
    provider.provideLinks(1, (res) => { links1 = res; });
    assert.equal(links1.length, 1, label + " detects plain https URL");
    assert.equal(links1[0].text, "https://example.com");
    assert.deepEqual(JSON.parse(JSON.stringify(links1[0].range)), { start: { x: 1, y: 1 }, end: { x: 19, y: 1 } });
    assert.deepEqual(JSON.parse(JSON.stringify(links1[0].decorations)), { pointerCursor: true, underline: true });

    // CJK prefix + trailing punctuation trimming + balanced parentheses preservation
    let links2 = null;
    provider.provideLinks(2, (res) => { links2 = res; });
    assert.equal(links2.length, 2, label + " detects two URLs on CJK line");
    assert.equal(links2[0].text, "https://example.com/a");
    // "访问 (" = 2+2+1+1 = 6 cells -> 'h' at 1-based col 7, len 21 -> end col 27
    assert.deepEqual(JSON.parse(JSON.stringify(links2[0].range)), { start: { x: 7, y: 2 }, end: { x: 27, y: 2 } }, label + " CJK-adjusted cell range exact");
    assert.equal(links2[1].text, "https://en.wikipedia.org/wiki/Terminal_(electronics)", label + " preserves balanced parens while trimming ].");

    // Dangerous protocols NEVER matched
    let links3 = "unset";
    provider.provideLinks(3, (res) => { links3 = res; });
    assert.equal(links3, undefined, label + " ignores javascript:/data:/file: URLs");

    // Click activates safe window.open(..., "_blank", "noopener,noreferrer")
    const beforeOpen = openedWins.length;
    links1[0].activate({ button: 0 }, links1[0].text);
    assert.equal(openedWins.length, beforeOpen + 1, label + " opens clicked URL");
    assert.equal(openedWins[beforeOpen].url, "https://example.com/");
    assert.equal(openedWins[beforeOpen].target, "_blank");
    assert.equal(openedWins[beforeOpen].features, "noopener,noreferrer");
    assert.equal(openedWins[beforeOpen].win.opener, null);
    // OSC 8 links may have a different display label. Open only explicit HTTP(S) targets.
    const oscTarget = "https://links.example.invalid/oauth?state=synthetic";
    tObj.options.linkHandler.activate({ button: 0 }, oscTarget);
    assert.equal(openedWins.at(-1).url, oscTarget);
    for (const badOsc of ["javascript:alert(1)", "file:///etc/passwd", "data:text/html,hi", "vscode://file/tmp/a"]) {
      tObj.options.linkHandler.activate({ button: 0 }, badOsc);
    }
    assert.equal(openedWins.length, beforeOpen + 2, label + " rejects non-HTTP(S) OSC 8 targets");

    // Click during active selection or right-click does NOT open link
    tObj.setSelectionText("https://example.com");
    links1[0].activate({ button: 0 }, links1[0].text);
    assert.equal(openedWins.length, beforeOpen + 2, label + " suppresses link open when selection active");
    tObj.setSelectionText("");
    links1[0].activate({ button: 2 }, links1[0].text);
    assert.equal(openedWins.length, beforeOpen + 2, label + " ignores non-left button link click");
  }

  // Both panes receive physical rows plus the logical breaks from the SSE frame.
  const wrappedRows = [
    "  https://login.example.invalid/oauth?",
    "client_id=synthetic&scope=openid",
    "&state=synthetic",
    "https://example.invalid/hard",
    "  &state=separate",
  ];
  const wrappedUrl = wrappedRows.slice(0, 3).join("").trimStart();
  const wrappedFrame = { text: wrappedRows.join("\n"), cols: 42, rows: 32, soft_wraps: [1, 2] };
  for (const [tObj, draw] of [[mainTerm, T.drawScreen], [wdTerm, T.drawWdScreen]]) {
    draw(wrappedFrame, { atBottom: true });
    tObj.setBufferLines(wrappedRows);
    const rowLinks = (row) => {
      let result;
      tObj._linkProviders[0].provideLinks(row, (links) => { result = links; });
      return result;
    };
    assert.equal(rowLinks(1)[0].range.start.x, 3, "prompt indentation is outside the link");
    for (const row of [1, 2, 3]) {
      const [link] = rowLinks(row);
      assert.equal(link.text, wrappedUrl);
      assert.equal(link.range.start.y, row);
      assert.equal(link.range.end.y, row);
      link.activate({ button: 0 }, link.text);
      assert.equal(openedWins.at(-1).url, wrappedUrl);
    }
    assert.equal(rowLinks(4)[0].text, wrappedRows[3]);
    assert.equal(rowLinks(5), undefined, "a hard line break must not extend a URL");

    const copy = async (native, start, end) => {
      tObj.selectionPosition = { start, end };
      tObj.setSelectionText(native);
      tObj._keyHandler({ type: "keydown", key: "c", ctrlKey: true });
      await new Promise((r) => queueMicrotask(r));
      return clipboardWritten;
    };
    assert.equal(await copy(wrappedRows.slice(0, 3).join("\n").trimStart(),
      { x: 2, y: 0 }, { x: wrappedRows[2].length, y: 2 }), wrappedUrl);
    assert.equal(await copy(wrappedRows.slice(3).join("\n"),
      { x: 0, y: 3 }, { x: wrappedRows[4].length, y: 4 }), wrappedRows.slice(3).join("\n"));
    tObj.setSelectionText("");
    tObj.selectionPosition = undefined;

    draw({ ...wrappedFrame, soft_wraps: [] }, { atBottom: true });
    assert.equal(rowLinks(2), undefined, "changed logical breaks apply even when physical text is unchanged");
  }

  // ── 4) Wrapped-link context menu, touch-hold, zero-rect guard, copy event, Alt column selection, and scrollback offset ──
  const findTermLinkMenu = () => body.childNodes.find((n) => String(n.className || "").includes("term-link-menu"));
  for (const [label, tObj, el, draw, resetFn] of [
    ["main #screen", mainTerm, getEl("#screen"), T.drawScreen, T.resetScreen],
    ["drawer #wd-screen", wdTerm, getEl("#wd-screen"), T.drawWdScreen, T.resetWdScreen],
  ]) {
    draw(wrappedFrame, { atBottom: true });
    tObj.setBufferLines(wrappedRows);
    tObj.buffer.active.viewportY = 0;
    tObj._screenEl.clientWidth = tObj.cols * 8;
    tObj._screenEl.clientHeight = tObj.rows * 18;
    const hitX = 5 * 8 + 2; // col 6 -> inside wrapped URL on row 0/1
    const hitY = 1 * 18 + 4; // row 1 -> second wrapped segment

    // Zero-size rect must NOT produce NaN hit or open menu
    tObj._screenEl.clientWidth = 0;
    assert.equal(T.wrappedTermLinkAt(tObj, hitX, hitY), undefined, label + " guards rect.width === 0");
    tObj._screenEl.clientWidth = tObj.cols * 8;
    tObj._screenEl.clientHeight = 0;
    assert.equal(T.wrappedTermLinkAt(tObj, hitX, hitY), undefined, label + " guards rect.height === 0");
    tObj._screenEl.clientHeight = tObj.rows * 18;

    // Right-click on unwrapped link (row 3) must NOT open term-link-menu
    const hardCtxEv = el.dispatch("contextmenu", { clientX: 5 * 8 + 2, clientY: 3 * 18 + 4 });
    assert.equal(hardCtxEv.defaultPrevented, false, label + " ignores contextmenu on unwrapped link");
    assert.equal(findTermLinkMenu(), undefined, label + " does not open menu for unwrapped link");

    // Right-click on wrapped segment opens menu; clicking button copies full URL and closes menu
    const ctxEv = el.dispatch("contextmenu", { clientX: hitX, clientY: hitY });
    assert.equal(ctxEv.defaultPrevented, true, label + " contextmenu intercepts wrapped link");
    const menu = findTermLinkMenu();
    assert.ok(menu, label + " opens .term-link-menu on wrapped link");
    clipboardWritten = "";
    menu.firstElementChild.dispatch("click");
    await new Promise((r) => queueMicrotask(r));
    assert.equal(clipboardWritten, wrappedUrl, label + " menu button copies full wrapped URL");
    assert.equal(findTermLinkMenu(), undefined, label + " menu closes after clicking copy");

    // Auto-dismiss on wheel / scroll / resize / blur / Escape / outside pointerdown / reset
    for (const [evName, dismissFn] of [
      ["wheel", () => doc.dispatchDoc("wheel")],
      ["scroll", () => doc.dispatchDoc("scroll")],
      ["resize", () => ctx.dispatchWin("resize")],
      ["blur", () => ctx.dispatchWin("blur")],
      ["Escape", () => doc.dispatchDoc("keydown", { key: "Escape" })],
      ["outside pointerdown", () => doc.dispatchDoc("pointerdown", { target: body })],
      ["reset", () => resetFn()],
    ]) {
      draw(wrappedFrame, { atBottom: true });
      tObj.setBufferLines(wrappedRows);
      el.dispatch("contextmenu", { clientX: hitX, clientY: hitY });
      assert.ok(findTermLinkMenu(), label + " opens menu before " + evName);
      dismissFn();
      assert.equal(findTermLinkMenu(), undefined, label + " dismisses menu on " + evName);
    }

    // Re-draw after resetFn for touch-hold, native copy, Alt column selection, and offset tests
    draw(wrappedFrame, { atBottom: true });
    tObj.setBufferLines(wrappedRows);

    // Touch long-press opens menu after 500ms and suppresses touchend synthetic click; >10px move cancels hold
    fakeTimers = new Map();
    el.dispatch("touchstart", { touches: [{ clientX: hitX, clientY: hitY }] });
    assert.equal(fakeTimers.size, 1, label + " touchstart schedules hold timer");
    el.dispatch("touchmove", { touches: [{ clientX: hitX + 20, clientY: hitY }] });
    assert.equal(fakeTimers.size, 0, label + " touchmove >10px cancels hold timer");
    assert.equal(findTermLinkMenu(), undefined);

    el.dispatch("touchstart", { touches: [{ clientX: hitX, clientY: hitY }] });
    assert.equal(fakeTimers.size, 1);
    const [entry] = fakeTimers.values();
    assert.equal(entry.ms, 500);
    entry.fn();
    assert.ok(findTermLinkMenu(), label + " 500ms touch hold opens menu");
    const touchEndEv = el.dispatch("touchend", { touches: [] });
    assert.equal(touchEndEv.defaultPrevented, true, label + " touchend prevents default after hold opened menu");
    doc.dispatchDoc("keydown", { key: "Escape" });
    assert.equal(findTermLinkMenu(), undefined);
    fakeTimers = null;

    // Native DOM copy event rewrites clipboardData for wrapped selection and ignores hard breaks
    const wrappedSel = wrappedRows.slice(0, 3).join("\n").trimStart();
    tObj.selectionPosition = { start: { x: 2, y: 0 }, end: { x: wrappedRows[2].length, y: 2 } };
    tObj.setSelectionText(wrappedSel);
    let copiedMime = "", copiedData = "";
    const copyEv = el.dispatch("copy", {
      clipboardData: { setData(mime, val) { copiedMime = mime; copiedData = val; } },
    });
    assert.equal(copyEv.defaultPrevented, true, label + " native copy event intercepts wrapped selection");
    assert.equal(copiedMime, "text/plain");
    assert.equal(copiedData, wrappedUrl, label + " native copy event joins wrapped URL");

    const hardSel = wrappedRows.slice(3).join("\n");
    tObj.selectionPosition = { start: { x: 0, y: 3 }, end: { x: wrappedRows[4].length, y: 4 } };
    tObj.setSelectionText(hardSel);
    copiedData = "";
    const hardCopyEv = el.dispatch("copy", {
      clipboardData: { setData(mime, val) { copiedData = val; } },
    });
    assert.equal(hardCopyEv.defaultPrevented, false, label + " native copy leaves hard break untouched");
    assert.equal(copiedData, "");

    // Alt rectangular/column selection must NOT join wrapped rows on Ctrl+C or native copy
    el.dispatch("mousedown", { button: 0, altKey: true });
    tObj.selectionPosition = { start: { x: 2, y: 0 }, end: { x: wrappedRows[2].length, y: 2 } };
    tObj.setSelectionText(wrappedSel);
    ctx.dispatchWin("mouseup");
    await new Promise((r) => queueMicrotask(r));
    clipboardWritten = "";
    tObj._keyHandler({ type: "keydown", key: "c", ctrlKey: true });
    await new Promise((r) => queueMicrotask(r));
    assert.equal(clipboardWritten, wrappedSel, label + " Alt column Ctrl+C preserves raw newlines");
    copiedData = "";
    const altCopyEv = el.dispatch("copy", {
      clipboardData: { setData(mime, val) { copiedData = val; } },
    });
    assert.equal(altCopyEv.defaultPrevented, false, label + " Alt column native copy preserves raw selection");
    assert.equal(copiedData, "");
    tObj.setSelectionText("");
    tObj.selectionPosition = undefined;

    // Non-zero scrollback offset (offset > 0 via sliding append when N > visRows) maps soft_wraps to shifted buffer rows
    resetFn();
    const baseLines = Array.from({ length: 40 }, (_, i) => "older-line-" + i);
    draw({ text: baseLines.join("\n"), cols: 42, rows: 10 }, { atBottom: true });
    const shiftedFrameLines = [...baseLines.slice(3), ...wrappedRows.slice(0, 3)]; // N=40 > visRows, overlap=37, append 3 -> bufLines=43, offset=3
    draw({ text: shiftedFrameLines.join("\n"), cols: 42, rows: 10, soft_wraps: [38, 39] }, { atBottom: true });
    const fullBufferLines = [...baseLines.slice(0, 3), ...shiftedFrameLines]; // length 43; wrapped URL at buffer rows 40,41,42
    tObj.setBufferLines(fullBufferLines);
    const vpY = Math.max(1, fullBufferLines.length - tObj.rows);
    tObj.buffer.active.baseY = vpY;
    tObj.buffer.active.viewportY = vpY;
    tObj._screenEl.clientWidth = tObj.cols * 8;
    tObj._screenEl.clientHeight = tObj.rows * 18;
    const offsetLinks = (bufRow1Based) => {
      let res;
      tObj._linkProviders[0].provideLinks(bufRow1Based, (l) => { res = l; });
      return res;
    };
    for (const row1 of [41, 42, 43]) {
      const [lnk] = offsetLinks(row1);
      assert.equal(lnk.text, wrappedUrl, label + " offset>0 provideLinks row " + row1);
      assert.equal(lnk.wrapped, true);
    }
    // Viewport row corresponding to buffer row 41 (1-based line 42, middle wrapped segment)
    const hitOffset = T.wrappedTermLinkAt(tObj, 5 * 8 + 2, (41 - vpY) * 18 + 4);
    assert.ok(hitOffset && hitOffset.text === wrappedUrl, label + " offset>0 wrappedTermLinkAt hits shifted viewport row");
    tObj.selectionPosition = { start: { x: 2, y: 40 }, end: { x: wrappedRows[2].length, y: 42 } };
    tObj.setSelectionText(wrappedSel);
    copiedData = "";
    const offsetCopyEv = el.dispatch("copy", {
      clipboardData: { setData(mime, val) { copiedData = val; } },
    });
    assert.equal(offsetCopyEv.defaultPrevented, true, label + " offset>0 copy joins shifted wrapped rows");
    assert.equal(copiedData, wrappedUrl);
    tObj.setSelectionText("");
    tObj.selectionPosition = undefined;
  }

  // Direct defense-in-depth check on openSafeExternalUrl
  const beforeDanger = openedWins.length;
  assert.equal(T.openSafeExternalUrl("javascript:alert(1)"), false);
  assert.equal(T.openSafeExternalUrl("data:text/html,<script>alert(1)</script>"), false);
  assert.equal(T.openSafeExternalUrl("vbscript:msgbox(1)"), false);
  assert.equal(T.openSafeExternalUrl("file:///etc/passwd"), false);
  assert.equal(openedWins.length, beforeDanger, "dangerous schemes never reach window.open");

  // Standalone PWA mode fallback copies URL if popup blocked
  ctx.navigator.standalone = true;
  openReturnsNull = true;
  clipboardWritten = "";
  assert.equal(T.openSafeExternalUrl("https://example.com/pwa"), true);
  await new Promise((r) => queueMicrotask(r));
  assert.equal(clipboardWritten, "https://example.com/pwa", "standalone blocked popup falls back to copying URL");
  ctx.navigator.standalone = false;
  openReturnsNull = false;

  console.log("WEB_TERM_UX_ISSUE10_OK");
  process.exit(0);
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "WEB_TERM_UX_ISSUE10_OK") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
