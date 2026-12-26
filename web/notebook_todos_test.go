package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNotebookTodosSectionContractsAndRuntime verifies the notebook's "To do"
// section (#np-sec-todos): hidden while empty, 3 rows plus "+N" when compact, a
// ring that marks a todo done, a row that jumps to its message, and no repeats
// of a todo among the threads.
func TestNotebookTodosSectionContractsAndRuntime(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	appCSS := string(AppCSS())
	htmlBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	htmlSrc := string(htmlBytes)

	// 1. Static HTML contracts.
	refIdx := strings.Index(htmlSrc, `id="np-ref"`)
	todoIdx := strings.Index(htmlSrc, `id="np-sec-todos"`)
	planIdx := strings.Index(htmlSrc, `id="np-sec-plans"`)
	if refIdx < 0 || todoIdx <= refIdx || planIdx <= todoIdx {
		t.Fatal("index.html must place #np-sec-todos first inside #np-ref, before #np-sec-plans")
	}
	secSlice := htmlSrc[todoIdx:planIdx]
	for _, want := range []string{
		`data-np-ref="todos"`,
		`id="np-h-todos"`,
		`data-i18n="calico.todoCue"`,
		`id="np-todos-more"`,
		`data-np-ref-more="todos"`,
		`id="np-todos-list"`,
		`hidden`,
	} {
		if !strings.Contains(secSlice, want) {
			t.Fatalf("#np-sec-todos missing %q:\n%s", want, secSlice)
		}
	}
	if strings.Contains(secSlice, `data-np-fold="todos"`) {
		t.Fatal("#np-sec-todos must not expose a collapse toggle")
	}

	// 2. Static CSS contracts .
	for _, pair := range [][2]string{{"web/app.css", appCSS}} {
		label, src := pair[0], pair[1]
		idx := strings.Index(src, ".np-todo {")
		if idx < 0 {
			t.Fatalf("%s missing .np-todo CSS rules", label)
		}
		endIdx := strings.Index(src[idx:], ".np-plan-tree {")
		if endIdx < 0 {
			t.Fatalf("%s missing .np-plan-tree anchor after .np-todo rules", label)
		}
		block := src[idx : idx+endIdx]
		for _, want := range []string{
			".np-todo-ck",
			".np-todo-tick",
			"var(--fg-3)",
			"var(--fg)",
			".np-plan-cue.is-at",
			"var(--fg-2)",
			"@media (hover: none), (pointer: coarse)",
		} {
			if !strings.Contains(block, want) {
				t.Fatalf("%s .np-todo CSS block missing %q:\n%s", label, want, block)
			}
		}
		for _, bad := range []string{"box-shadow", ":has("} {
			if strings.Contains(block, bad) {
				t.Fatalf("%s .np-todo CSS block must not use %q:\n%s", label, bad, block)
			}
		}
	}

	// 3. Runtime JS contracts.
	tmpDir := t.TempDir()
	webJSPath := filepath.Join(tmpDir, "web-app.js")
	if err := os.WriteFile(webJSPath, []byte(appJS), 0o600); err != nil {
		t.Fatal(err)
	}

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

function makeClassList(el) {
  const set = new Set();
  return {
    add(...cs) { cs.forEach((c) => c && set.add(c)); el.className = [...set].join(" "); },
    remove(...cs) { cs.forEach((c) => set.delete(c)); el.className = [...set].join(" "); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; on ? set.add(c) : set.delete(c); el.className = [...set].join(" "); return on; },
    contains(c) { return set.has(c); },
  };
}

function makeEl(id, tag = "DIV") {
  const listeners = new Map();
  const attrs = {};
  const el = {
    id, tagName: tag, className: "", hidden: false, disabled: false, tabIndex: 0,
    style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } },
    dataset: {}, children: [], parentNode: null,
    _html: "", _text: "",
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v); },
    get textContent() { return this._text; },
    set textContent(v) { this._text = String(v); },
    setAttribute(k, v) { attrs[k] = String(v); if (k.startsWith("data-")) { const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()); this.dataset[dk] = String(v); } },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null; },
    removeAttribute(k) { delete attrs[k]; },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) { const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); } },
    dispatchEvent(ev) {
      const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, target: this, currentTarget: this, ...ev };
      for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
      return e;
    },
    _subs: new Map(),
    querySelector(sel) {
      if (!this._subs.has(sel)) this._subs.set(sel, makeEl("", "DIV"));
      return this._subs.get(sel);
    },
    querySelectorAll() { return []; },
    closest(sel) { return sel === "#" + this.id ? this : null; },
    contains(n) { return n === this; },
    append(...cs) { for (const c of cs) this.appendChild(c); },
    appendChild(c) { if (c && typeof c === "object") { c.parentNode = this; this.children.push(c); } return c; },
    removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); return c; },
    insertBefore(c) { return this.appendChild(c); },
    remove() { if (this.parentNode) this.parentNode.removeChild(this); },
    matches() { return false; },
    focus() {}, blur() {},
    getBoundingClientRect() { return { top: 0, left: 0, width: 280, height: 120, bottom: 120, right: 280 }; },
  };
  el.classList = makeClassList(el);
  return el;
}

async function runBundle(label, jsPath) {
  const raw = fs.readFileSync(jsPath, "utf8");
  const marker = "\n})();";
  const cut = raw.lastIndexOf(marker);
  assert.ok(cut > 0, label + ": expected IIFE ending");
  const hook = "\n  globalThis.__todoTest = {\n" +
    "    setSup: (s) => { sup = normSup(s); },\n" +
    "    setView: (v) => { view = v; },\n" +
    "    setNotesOpen: (v) => { notesOpen = !!v; },\n" +
    "    resetDismissed: () => { dismissedLocal.clear(); },\n" +
    "    setExpanded: (v) => { setNotesExpanded(!!v); },\n" +
    "    toggleTodosMore: () => { toggleNotebookRefExpand('todos'); },\n" +
    "    renderPendingBar: () => renderPendingBar({ skipJump: true }),\n" +
    "    renderNbTodos: () => renderNbTodos(),\n" +
    "    renderCalicoThreadsMenu: () => renderCalicoThreadsMenu(),\n" +
    "    setPendingOpen: (v) => { pendingOpen = !!v; },\n" +
    "    activeCardPendingIdSet: () => activeCardPendingIdSet(),\n" +
    "    getState: () => ({ sup, notesExpanded, activeThreadRoot, dismissedLocal: [...dismissedLocal] }),\n" +
    "    setJumpSpy: (fn) => { jumpToEntry = fn; },\n" +
    "    setRenderSuperSpy: (fn) => { renderSuper = fn; },\n" +
    "    setRenderSideSpy: (fn) => { renderSide = fn; },\n" +
    "    setOverlaySpy: (fn) => { DrawerShell.clearNotesOverlay = fn; },\n" +
    "  };\n";
  const instrumented = raw.slice(0, cut) + hook + raw.slice(cut);

  const byId = new Map();
  const getEl = (id, tag = "DIV") => {
    if (!byId.has(id)) byId.set(id, makeEl(id, tag));
    return byId.get(id);
  };
  const todosSec = getEl("np-sec-todos", "SECTION");
  todosSec.hidden = true;
  const todosList = getEl("np-todos-list", "UL");
  const todosMore = getEl("np-todos-more", "BUTTON");
  todosMore.hidden = true;
  const npRef = getEl("np-ref", "DIV");
  const npPlansSec = getEl("np-sec-plans", "SECTION");
  npPlansSec.hidden = true;
  const notesPane = getEl("notes-pane", "ASIDE");
  const pendWrap = getEl("pending-wrap", "DIV");
  const pendBar = getEl("pending-bar", "DIV");
  const pendList = getEl("pending-list", "DIV");
  const thList = getEl("calico-threads-list", "DIV");

  const apiCalls = [];
  const jumped = [];
  let overlayCleared = 0;
  let mockWide = true;

  const ls = new Map();
  const ctx = {
    console, setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
    Promise, Map, Set, URL, URLSearchParams, Date, Math, JSON, RegExp, Object, Array, Number, String, Boolean, Error,
    performance: { now: () => 1000 },
    innerWidth: 1440, innerHeight: 900,
    get devicePixelRatio() { return 1; },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { replaceState() {}, pushState() {} },
    navigator: { userAgent: "Mozilla/5.0", clipboard: { writeText: async () => {} } },
    localStorage: {
      getItem: (k) => (ls.has(k) ? ls.get(k) : null),
      setItem: (k, v) => ls.set(k, String(v)),
      removeItem: (k) => ls.delete(k),
    },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({
      matches: q.includes("min-width: 1180") ? mockWide : false,
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } }, addListener() {}, removeListener() {},
    }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    requestAnimationFrame: (fn) => { fn(16); return 1; },
    cancelAnimationFrame() {},
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    HTMLElement: function HTMLElement() {},
    Document: function Document() {},
    HTMLDialogElement: { prototype: { closedBy: "any" } },
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      apiCalls.push({ url: u, method: init.method || "GET", body });
      if (u !== "/api/super/dismiss") return new Promise(() => {});
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }), text: async () => "{\"ok\":true}" };
    },
    document: {
      hidden: false,
      visibilityState: "visible",
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      querySelector(sel) {
        if (sel.startsWith("#")) return getEl(sel.slice(1));
        return null;
      },
      querySelectorAll() { return []; },
      getElementById(id) { return getEl(id); },
      createElement: (tag) => makeEl("", tag.toUpperCase()),
      createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
      createDocumentFragment: () => makeEl("", "FRAGMENT"),
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      head: makeEl("head", "HEAD"),
    },
    CalicoI18n: {
      getLang: () => "zh",
      locale: () => "zh-CN",
      t: (k, fb, vars) => {
        let s = { "calico.todoCue": "待处理", "calico.markHandled": "标为已处理", "notes.shrink": "收起", "common.tomorrowShort": "明天 {hm}", "calico.needsDecision": "待拍板" }[k] || fb || k;
        if (vars && typeof vars === "object") {
          for (const [vk, vv] of Object.entries(vars)) s = s.replaceAll("{" + vk + "}", String(vv));
        }
        return s;
      },
      apply() {},
      onChange() {},
    },
    Intl,
  };
  ctx.window = ctx;
  ctx.self = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(instrumented, ctx, { filename: label });
  const T = ctx.__todoTest;
  assert.ok(T, label + ": __todoTest hook missing");
  T.setView("calico");
  T.setNotesOpen(true);
  T.setJumpSpy((id) => jumped.push(id));
  T.setRenderSideSpy(() => {});
  T.setRenderSuperSpy(() => T.renderPendingBar());
  T.setOverlaySpy(() => { overlayCleared++; });

  // A) 0 todos -> section stays hidden, list empty, pill hidden.
  T.setSup({ router: { status: "idle" }, entries: [], workers: [], pending: [], todos: [], pinned: [] });
  T.renderPendingBar();
  assert.equal(todosSec.hidden, true, label + ": 0 todos must keep #np-sec-todos hidden");
  assert.equal(todosList.innerHTML, "", label + ": 0 todos must render empty list");
  assert.equal(todosMore.hidden, true, label + ": 0 todos must hide +N pill");

  // B) 5 todos + 1 --opt in pending -> mutual exclusion; compact renders 3 li.np-todo & "+2" pill.
  const futureIso = new Date(Date.now() + 3 * 86400e3).toISOString();
  const pastIso = new Date(Date.now() - 3 * 86400e3).toISOString();
  const fiveTodos = [
    { id: "e101", at: pastIso, summary: "Wire rent to landlord", kind: "check", check: true, topic: "Home" },
    { id: "e102", at: pastIso, summary: "Renew passport", kind: "check", check: true, topic: "Travel" },
    { id: "e103", at: pastIso, summary: "Submit expense report", kind: "check", check: true, topic: "Finance", remind_at: futureIso },
    { id: "e104", at: pastIso, summary: "Wait on Alice contract", kind: "check", check: true, topic: "Vendor", remind_at: futureIso },
    { id: "e105", at: pastIso, summary: "Check backup status", kind: "check", check: true, topic: "Ops" },
  ];
  T.setSup({
    router: { status: "idle" },
    entries: [],
    workers: [],
    pending: [{ id: "e200", at: new Date().toISOString(), summary: "Ship release now?", kind: "opt", options: ["Ship", "Hold"] }],
    todos: fiveTodos,
    pinned: [],
  });
  T.renderPendingBar();

  assert.equal(todosSec.hidden, false, label + ": 5 todos must unhide #np-sec-todos");
  const countRows = (html) => (html.match(/<li class="np-todo">/g) || []).length;
  assert.equal(countRows(todosList.innerHTML), 3, label + ": compact mode must render exactly 3 li.np-todo");
  assert.equal(todosMore.hidden, false, label + ": 5 todos must show +2 pill");
  assert.equal(todosMore.textContent, "+2", label + ": pill text must be +2");
  assert.ok(todosList.innerHTML.includes('class="np-ring"') && todosList.innerHTML.includes('class="np-todo-tick"'), label + ": must use monochrome SVG hollow ring");
  assert.ok(todosList.innerHTML.includes('np-plan-cue is-at'), label + ": scheduled todo must style remind time with is-at");
  assert.ok(!todosList.innerHTML.includes("e200"), label + ": --opt card must never appear in #np-todos-list");
  assert.ok(!pendBar.innerHTML.includes("e101") && !pendBar.innerHTML.includes("e103"), label + ": todos must never leak into #pending-bar");

  // C) Click +2 pill -> expands in-place to all 5 items.
  T.toggleTodosMore();
  assert.equal(countRows(todosList.innerHTML), 5, label + ": clicking +2 must render all 5 li.np-todo");
  assert.equal(todosMore.textContent, "收起", label + ": expanded pill must switch to shrink label");

  // Collapse back, then global expand -> renders all 5 and hides pill.
  T.toggleTodosMore();
  assert.equal(countRows(todosList.innerHTML), 3, label + ": collapsing pill returns to 3 rows");
  T.setExpanded(true);
  assert.equal(countRows(todosList.innerHTML), 5, label + ": global expand must show all 5 li.np-todo");
  assert.equal(todosMore.hidden, true, label + ": global expand must hide +N pill");
  T.setExpanded(false);

  // D) Clicking .np-plan-row jumps to original message.
  const fakeRowBtn = { dataset: { gotoPending: "e103" }, closest(sel) { return sel === "[data-goto-pending]" ? this : null; } };
  todosList.dispatchEvent({ type: "click", target: fakeRowBtn });
  assert.deepEqual(jumped, ["e103"], label + ": clicking todo row must call jumpToEntry(e103)");

  // E) Mobile drawer tap on row closes overlay before jumping.
  mockWide = false;
  ctx.innerWidth = 390;
  ctx.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} });
  todosList.dispatchEvent({ type: "click", target: fakeRowBtn });
  assert.equal(overlayCleared, 1, label + ": mobile tap on todo row must close notes drawer overlay");
  mockWide = true;
  ctx.innerWidth = 1440;

  // F) Clicking .np-todo-ck calls /api/super/dismiss and optimistically removes row.
  const fakeCkBtn = { dataset: { dismiss: "e101" }, closest(sel) { return sel === "[data-dismiss]" ? this : null; } };
  todosList.dispatchEvent({ type: "click", target: fakeCkBtn });
  await new Promise((r) => setImmediate(r));
  assert.ok(apiCalls.some((c) => c.url === "/api/super/dismiss" && c.body?.id === "e101"), label + ": clicking ring must POST /api/super/dismiss");
  assert.ok(!todosList.innerHTML.includes("e101"), label + ": dismissed todo must vanish optimistically");
  assert.equal(todosMore.textContent, "+1", label + ": 4 remaining todos must update pill to +1");

  // Marking one done from the keyboard leaves focus on the ring that takes its place.
  let focusedRing = "";
  const rings = () => [...todosList.innerHTML.matchAll(/class="np-todo-ck" data-dismiss="([^"]+)"/g)].map((m) => m[1]);
  todosList.querySelectorAll = (sel) => (sel === ".np-todo-ck" ? rings().map((id) => (id === "e102" ? ckKey : { id, focus() { focusedRing = id; } })) : []);
  const ckKey = { dataset: { dismiss: "e102" }, closest(sel) { return sel === "[data-dismiss]" || sel === ".np-todo-ck" ? this : null; } };
  const nextRing = rings()[1];
  todosList.dispatchEvent({ type: "click", target: ckKey, detail: 0 });
  await new Promise((r) => setImmediate(r));
  assert.ok(nextRing && focusedRing === nextRing, label + ": focus moves to the next ring, got " + focusedRing + " want " + nextRing);
  T.resetDismissed();

  // G) Dismissing the last todo hides the section.
  T.setSup({ router: { status: "idle" }, entries: [], workers: [], pending: [], todos: [fiveTodos[1]], pinned: [] });
  T.renderPendingBar();
  assert.equal(todosSec.hidden, false);
  const ckLast = { dataset: { dismiss: "e102" }, closest(sel) { return sel === "[data-dismiss]" ? this : null; } };
  todosList.dispatchEvent({ type: "click", target: ckLast });
  await new Promise((r) => setImmediate(r));
  assert.equal(todosSec.hidden, true, label + ": dismissing last todo must hide #np-sec-todos");

  // H) Unified monochrome hollow circle SVG in #pending-bar & #pending-list (no rounded-square <rect>).
  const nowIso = new Date().toISOString();
  T.setSup({
    router: { status: "idle" },
    hasPending: true,
    entries: [
      { id: "e301", role: "calico", text: "Send draft reply to customer", at: nowIso, topic: "Release Check", check: true },
    ],
    workers: [],
    pending: [
      { id: "e301", at: nowIso, summary: "Send draft reply to customer", kind: "check", check: true, topic: "Release Check" },
    ],
    todos: [],
    pinned: [],
    topics: [],
  });
  T.setPendingOpen(false);
  T.renderPendingBar();
  assert.ok(pendBar.innerHTML.includes('class="pending-done" data-dismiss="e301"'), label + ": single hot todo bar renders .pending-done");
  assert.ok(pendBar.innerHTML.includes('<circle cx="12" cy="12" r="8"/>') && !pendBar.innerHTML.includes("<rect"),
    label + ": hot todo bar .pending-done must use hollow circle SVG, not <rect>: " + pendBar.innerHTML);

  T.setSup({
    router: { status: "idle" },
    hasPending: true,
    entries: [
      { id: "e301", role: "calico", text: "Send draft reply to customer", at: nowIso, topic: "Release Check", check: true },
      { id: "e302", role: "calico", text: "Check staging logs", at: nowIso, check: true },
    ],
    workers: [],
    pending: [
      { id: "e301", at: nowIso, summary: "Send draft reply to customer", kind: "check", check: true, topic: "Release Check" },
      { id: "e302", at: nowIso, summary: "Check staging logs", kind: "check", check: true },
    ],
    todos: [],
    pinned: [],
    topics: [],
  });
  T.setPendingOpen(true);
  T.renderPendingBar();
  assert.ok(pendList.innerHTML.includes('<circle cx="12" cy="12" r="8"/>') && !pendList.innerHTML.includes("<rect"),
    label + ": expanded pending list .pending-done must use hollow circle SVG, not <rect>: " + pendList.innerHTML);
  T.setPendingOpen(false);

  // I) Threads vs To do deduplication (desktop compact + mobile expanded drawer) & activeCardPendingIdSet coverage.
  const recentIso = new Date(Date.now() - 5 * 60e3).toISOString();
  T.setSup({
    router: { status: "idle" },
    hasPending: true,
    entries: [
      { id: "e400", role: "calico", text: "Drafted rollout timeline", at: pastIso, topic: "Release Check" },
      { id: "e401", role: "calico", text: "Wire monthly rent to landlord", at: pastIso, check: true },
      { id: "e402", role: "calico", text: "Renew office domain registration", at: recentIso, check: true },
      { id: "e403", role: "calico", text: "Wait on Alice contract reply", at: recentIso, topic: "Vendor Contract", check: true },
      { id: "e404", role: "user", text: "Let's wrap Q4 expenses", at: recentIso, topic: "Expenses" },
      { id: "e405", role: "calico", text: "Collected receipts", at: recentIso, topic: "Expenses" },
      { id: "e406", role: "calico", text: "Submit Q4 expense report", at: recentIso, topic: "Expenses", check: true },
      { id: "e407", role: "calico", text: "Send draft reply to customer", at: recentIso, topic: "Release Check", check: true },
      { id: "e408", role: "calico", text: "Pick up parcel downstairs", at: recentIso, check: true },
      { id: "e409", role: "calico", text: "Ship release today?", at: recentIso, topic: "Launch Gate", options: ["Ship", "Hold"] },
      { id: "e410", role: "calico", text: "Send launch announcement email", at: recentIso, topic: "Launch Gate", check: true },
    ],
    workers: [],
    pending: [
      { id: "e407", at: recentIso, summary: "Send draft reply to customer", kind: "check", check: true, topic: "Release Check" },
      { id: "e408", at: recentIso, summary: "Pick up parcel downstairs", kind: "check", check: true },
      { id: "e409", at: recentIso, summary: "Ship release today?", kind: "opt", options: ["Ship", "Hold"], topic: "Launch Gate" },
    ],
    todos: [
      { id: "e401", at: pastIso, summary: "Wire monthly rent to landlord", kind: "check", check: true },
      { id: "e402", at: recentIso, summary: "Renew office domain registration", kind: "check", check: true, remind_at: futureIso },
      { id: "e403", at: recentIso, summary: "Wait on Alice contract reply", kind: "check", check: true, topic: "Vendor Contract", remind_at: futureIso },
      { id: "e406", at: recentIso, summary: "Submit Q4 expense report", kind: "check", check: true, topic: "Expenses", remind_at: futureIso },
      { id: "e410", at: recentIso, summary: "Send launch announcement email", kind: "check", check: true, topic: "Launch Gate", remind_at: futureIso },
    ],
    pinned: [],
    topics: [
      // Even if a legacy/synthetic payload includes standalone untagged check rows, frontend must drop them.
      { root_id: "e401", latest_id: "e401", latest_at: pastIso, latest_role: "calico", title: "Wire monthly rent to landlord", total_count: 1, entry_ids: ["e401"], pending_ids: ["e401"], pending_kind: "check", focus_id: "e401" },
      { root_id: "e402", latest_id: "e402", latest_at: recentIso, latest_role: "calico", title: "Renew office domain registration", total_count: 1, entry_ids: ["e402"], pending_ids: ["e402"], pending_kind: "check", focus_id: "e402" },
      { root_id: "e408", latest_id: "e408", latest_at: recentIso, latest_role: "calico", title: "Pick up parcel downstairs", total_count: 1, entry_ids: ["e408"], pending_ids: ["e408"], pending_kind: "check", focus_id: "e408" },
      // Single-entry topic-backed todo wrapper -> must NOT duplicate into Threads.
      { root_id: "e403", latest_id: "e403", latest_at: recentIso, latest_role: "calico", topic: "Vendor Contract", title: "Vendor Contract", preview: "Wait on Alice contract reply", total_count: 1, entry_ids: ["e403"], pending_ids: ["e403"], pending_kind: "check", focus_id: "e403" },
      // Multi-turn active discussion topic whose only pending item is in To do -> stays in Threads WITHOUT redundant To do cue/preview.
      { root_id: "e404", latest_id: "e406", latest_at: recentIso, latest_role: "calico", topic: "Expenses", title: "Expenses", preview: "Submit Q4 expense report", total_count: 3, entry_ids: ["e404", "e405", "e406"], pending_ids: ["e406"], pending_kind: "check", focus_id: "e406" },
      // Named topic with hot <24h --check (NOT in To do) -> keeps To do cue in Threads.
      { root_id: "e400", latest_id: "e407", latest_at: recentIso, latest_role: "calico", topic: "Release Check", title: "Release Check", preview: "Send draft reply to customer", total_count: 2, entry_ids: ["e400", "e407"], pending_ids: ["e407"], pending_kind: "check", focus_id: "e407" },
      // Named topic with BOTH --opt decision AND a todo in To do -> keeps Needs decision cue (not To do).
      { root_id: "e409", latest_id: "e410", latest_at: recentIso, latest_role: "calico", topic: "Launch Gate", title: "Launch Gate", preview: "Ship release today?", total_count: 2, entry_ids: ["e409", "e410"], pending_ids: ["e409", "e410"], pending_kind: "opt", focus_id: "e409" },
    ],
  });

  // Verify activeCardPendingIdSet covers standalone todos so chat bubbles keep Mark as done even outside sup.topics.
  const cardPend = T.activeCardPendingIdSet();
  for (const id of ["e401", "e402", "e403", "e406", "e407", "e408", "e409", "e410"]) {
    assert.equal(cardPend.has(id), true, label + ": activeCardPendingIdSet must include " + id);
  }

  for (const mode of [{ name: "desktop", wide: true, w: 1440 }, { name: "mobile-drawer", wide: false, w: 390 }]) {
    mockWide = mode.wide;
    ctx.innerWidth = mode.w;
    ctx.matchMedia = (q) => ({
      matches: q.includes("min-width: 1180") ? mockWide : false,
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {}, addListener() {}, removeListener() {},
    });
    T.renderPendingBar();
    T.renderCalicoThreadsMenu();
    const thHtml = thList.innerHTML;
    // Standalone untagged todos (e401, e402, e408) & solo todo topic wrapper (e403) MUST NOT appear in Threads.
    for (const badId of ["e401", "e402", "e403", "e408"]) {
      assert.ok(!thHtml.includes('data-th-pick="' + badId + '"'),
        label + " (" + mode.name + "): standalone/solo todo " + badId + " must not appear in Threads: " + thHtml);
    }
    // Multi-turn Expenses (e404) stays in Threads as a calm topic with NO redundant To do cue or duplicate preview.
    const expCard = thHtml.split('<div class="th-card').find((c) => c.includes('data-th-pick="e404"')) || "";
    assert.ok(expCard.includes(">Expenses<"), label + " (" + mode.name + "): multi-turn Expenses stays in Threads");
    assert.ok(!expCard.includes('data-th-pending="1"') && !expCard.includes("待处理") && !expCard.includes("Submit Q4 expense report"),
      label + " (" + mode.name + "): Expenses must not repeat To do badge or todo preview: " + expCard);
    // Launch Gate (e409) keeps --opt decision cue.
    const gateCard = thHtml.split('<div class="th-card').find((c) => c.includes('data-th-pick="e409"')) || "";
    assert.ok(gateCard.includes('data-th-pending-kind="opt"') && gateCard.includes("待拍板"),
      label + " (" + mode.name + "): Launch Gate keeps --opt decision cue: " + gateCard);
    // Release Check (e400) with hot <24h check (not in To do) keeps its cue in Threads.
    const rcCard = thHtml.split('<div class="th-card').find((c) => c.includes('data-th-pick="e400"')) || "";
    assert.ok(rcCard.includes('data-th-pending-kind="check"') && rcCard.includes("待处理"),
      label + " (" + mode.name + "): Release Check (hot pending, not in To do) keeps cue in Threads: " + rcCard);
  }
  mockWide = true;
  ctx.innerWidth = 1440;
}

(async () => {
  await runBundle("web/app.js", process.argv[1]);
  console.log("OK: notebook todos tests passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, webJSPath)
	if err != nil {
		t.Fatalf("notebook todos runtime test failed: %v\n%s", err, string(out))
	}
}
