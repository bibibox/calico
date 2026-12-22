package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebTopicRenameUIAndReconcile(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	appCSS := string(AppCSS())
	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read i18n.js: %v", err)
	}
	i18nSrc := string(i18nBytes)
	htmlBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	htmlSrc := string(htmlBytes)

	// Static DOM, CSS, and i18n guards
	for _, marker := range []string{
		`id="td-rename-btn"`,
		`id="td-rename-form"`,
		`id="td-title-input"`,
		`id="td-locate-root"`,
		`id="td-widen"`,
		`id="td-close"`,
	} {
		if !strings.Contains(htmlSrc, marker) {
			t.Fatalf("web/index.html missing expected marker %q", marker)
		}
	}
	for _, forbiddenHTML := range []string{
		`id="td-rename-count"`,
		`id="td-rename-save"`,
		`id="td-rename-cancel"`,
		`id="td-merge-bar"`,
		`id="np-merge-bar"`,
		`class="topic-merge-bar`,
	} {
		if strings.Contains(htmlSrc, forbiddenHTML) {
			t.Fatalf("web/index.html must not retain removed heavy rename/merge markup %q", forbiddenHTML)
		}
	}
	for _, cssMarker := range []string{
		".td-rename-btn",
		".td-title-input",
		"border-bottom: 1px solid var(--line-2)",
		".td-rename-form",
		".topic-merge-hint",
		".tmh-act.is-confirm",
		".tmh-act.is-cancel",
		".th-rename-btn",
		".th-inline-input",
		"@media (hover: none), (pointer: coarse)",
		"@media (prefers-reduced-motion: reduce)",
		"@media (forced-colors: active)",
	} {
		if !strings.Contains(appCSS, cssMarker) {
			t.Fatalf("AppCSS missing expected topic rename rule %q", cssMarker)
		}
	}
	for _, forbiddenCSS := range []string{
		".td-rename-count",
		".td-rename-save",
		".td-rename-cancel",
		".td-head.is-renaming .td-head-acts",
		".td-head.is-renaming .sd-back",
		".topic-merge-bar",
		".tmb-btn",
		".th-row-wrap.is-renaming > .th-pop-item,",
		"border: 1px solid var(--fg)",
	} {
		if strings.Contains(appCSS, forbiddenCSS) {
			t.Fatalf("AppCSS must not retain removed heavy rename/merge rule %q", forbiddenCSS)
		}
	}
	for _, key := range []string{
		`"topic.renameAria"`,
		`"topic.nameAria"`,
		`"topic.mergeHintInline"`,
		`"topic.mergeConfirm"`,
		`"topic.errEmpty"`,
		`"topic.errTooLong"`,
		`"topic.renamedToast"`,
		`"topic.namedToast"`,
		`"topic.mergedToast"`,
	} {
		if strings.Count(i18nSrc, key) < 2 {
			t.Fatalf("web/i18n.js must define zh and en translations for %s", key)
		}
	}
	for _, forbiddenKey := range []string{
		`"topic.renameHint"`,
		`"topic.lengthHintWarn"`,
		`"topic.mergeEdit"`,
		`"topic.mergeIrreversible"`,
	} {
		if strings.Contains(i18nSrc, forbiddenKey) {
			t.Fatalf("web/i18n.js must not retain removed preachy/verbose rename key %s", forbiddenKey)
		}
	}
	if strings.Contains(i18nSrc, "主 Agent") || strings.Contains(appJS, "主 Agent") {
		t.Fatal("shipped topic rename copy must never contain hardcoded \"主 Agent\"")
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const subBySel = new Map();
  const el = {
    id, tagName: tag, hidden: false, _className: "", _html: "", textContent: "", value: "", placeholder: "", checked: false, disabled: false, open: false,
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, parentNode: null,
    dataset: {}, style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } }, attrs: {}, children: [],
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === "class") this.classList._setFromString(v);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        this.dataset[dk] = String(v);
      }
    },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    removeAttribute(k) { delete this.attrs[k]; },
    addEventListener(t, fn) {
      if (!listeners.has(t)) listeners.set(t, []);
      listeners.get(t).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, target: this, currentTarget: this, ...ev };
      for (const fn of listeners.get(e.type) || []) fn(e);
      return e;
    },
    append(...cs) { for (const c of cs) this.appendChild(c); },
    prepend() {},
    appendChild(c) { if (c && typeof c === "object") { c.parentNode = this; this.children.push(c); } return c; },
    removeChild(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); if (c) c.parentNode = null; return c; },
    insertBefore(c, ref) {
      if (!c || typeof c !== "object") return c;
      c.parentNode = this;
      const idx = ref ? this.children.indexOf(ref) : -1;
      if (idx >= 0) this.children.splice(idx, 0, c);
      else this.children.push(c);
      return c;
    },
    get nextSibling() {
      const p = this.parentNode;
      if (!p || !Array.isArray(p.children)) return null;
      const i = p.children.indexOf(this);
      return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
    },
    remove() { this.parentNode?.removeChild?.(this); },
    replaceWith() {}, replaceChildren() { this.children = []; },
    focus() { doc.activeElement = this; }, blur() {}, select() {}, scrollTo() {}, scrollIntoView() {},
    querySelector(sel) {
      if (sel && sel.startsWith("#")) return getEl(sel.slice(1));
      if (sel && sel.startsWith(".")) {
        const cls = sel.slice(1);
        const found = this.children.find((c) => c.classList?.contains?.(cls));
        if (found) return found;
      }
      if (!subBySel.has(sel)) subBySel.set(sel, makeEl("", "DIV"));
      return subBySel.get(sel);
    },
    querySelectorAll() { return []; },
    closest(sel) {
      let cur = this;
      while (cur) {
        if (sel && sel.split(",").some((part) => {
          const s = part.trim();
          if (s.startsWith("#")) return cur.id === s.slice(1);
          if (s.startsWith(".")) return cur.classList?.contains?.(s.slice(1));
          return false;
        })) return cur;
        cur = cur.parentNode;
      }
      return null;
    },
    contains(node) { return node === this || this.children.includes(node); },
    matches() { return false; },
    getBoundingClientRect() { return { top: 0, bottom: 400, left: 0, right: 320, width: 320, height: 400 }; },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v || ""); },
    get parentElement() { return this.parentNode; },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    get lastChild() { return this.children[this.children.length - 1] || null; },
  };
  el.classList = makeClassList(el);
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
};
const tdDrawer = getEl("thread-drawer", "ASIDE");
const wdDrawer = getEl("worker-drawer", "ASIDE");
wdDrawer.hidden = true;
const tdTitleEl = getEl("td-title", "H2");
const tdRenameBtn = getEl("td-rename-btn", "BUTTON");
const tdRenameForm = getEl("td-rename-form", "FORM");
const tdTitleInput = getEl("td-title-input", "INPUT");
const tdMetaEl = getEl("td-meta", "DIV");
const thPopList = getEl("calico-threads-list", "DIV");
const superScroller = makeEl("super-scroller", "DIV");
superScroller.appendChild(getEl("super-thread", "DIV"));
tdRenameForm.hidden = true;
const pendingTimers = [];

const store = new Map();
const docListeners = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  activeElement: null,
  hidden: false,
  visibilityState: "visible",
  title: "Calico",
  hasFocus: () => true,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (!sel) return null;
    if (sel === "dialog[open]") return null;
    if (sel.startsWith("#")) return getEl(sel.slice(1));
    return null;
  },
  querySelectorAll: () => [],
  addEventListener(t, fn) {
    if (!docListeners.has(t)) docListeners.set(t, []);
    docListeners.get(t).push(fn);
  },
  removeEventListener() {},
  dispatchEvent(ev) {
    const e = { defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
    for (const fn of docListeners.get(e.type) || []) fn(e);
    return e;
  },
  createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
  createDocumentFragment: () => makeEl("", "#FRAG"),
};

const apiCalls = [];
let nextOrganizeResp = null;
let nextTopicViewResp = null;
const win = {
  document: doc,
  location: { hash: "#/calico", href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  navigator: { userAgent: "node", language: "zh-CN", languages: ["zh-CN"] },
  localStorage: {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: (k) => { store.delete(k); },
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  setTimeout: (fn, ms) => { const entry = { fn, ms: Number(ms) || 0, active: true }; pendingTimers.push(entry); return entry; },
  clearTimeout: (entry) => { if (entry && typeof entry === "object") entry.active = false; },
  setInterval: () => 1, clearInterval() {},
  queueMicrotask,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: class {},
  EventSource: class { close() {} addEventListener() {} },
  CSS: { escape: (s) => String(s) },
  fetch: (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    apiCalls.push({ url: String(url), method: init.method || "GET", body });
    if (String(url).includes("/api/super/topics/organize")) {
      const resp = typeof nextOrganizeResp === "function" ? nextOrganizeResp(body) : nextOrganizeResp;
      if (resp && typeof resp.then === "function") return resp;
      const status = resp?.status || 200;
      const payload = resp?.body ?? resp ?? {};
      return Promise.resolve({
        ok: status >= 200 && status < 300,
        status,
        statusText: status === 409 ? "Conflict" : "OK",
        headers: { get: () => "" },
        text: async () => JSON.stringify(payload),
      });
    }
    if (String(url).includes("/api/super/topics/view")) {
      const resp = typeof nextTopicViewResp === "function" ? nextTopicViewResp(String(url)) : nextTopicViewResp;
      if (resp && typeof resp.then === "function") return resp;
      const status = resp?.status || 200;
      const payload = resp?.body ?? resp ?? {};
      return Promise.resolve({
        ok: status >= 200 && status < 300,
        status,
        statusText: status >= 400 ? "Error" : "OK",
        headers: { get: () => "" },
        text: async () => JSON.stringify(payload),
      });
    }
    return new Promise(() => {});
  },
  Date, URL, URLSearchParams, Map, Set, WeakMap, WeakSet, Promise, Error, RegExp, JSON, Math, Number, String, Boolean, Array, Object, Symbol, Intl,
  console,
  innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1,
  performance: { now: () => 0 },
};
win.window = win;
win.self = win;
win.globalThis = win;

const ctx = vm.createContext(win);
vm.runInContext(i18nSrc, ctx);
win.CalicoI18n.setLang("zh", { persist: false, notify: false });
vm.runInContext(cacheSrc, ctx);

const injected = appSrc.replace(
  /\n\}\)\(\);\s*$/,
  "\n  globalThis.__TR = {\n" +
  "    setSup(next) {\n" +
  "      sup = { chat_revision: 1, entries: [], pending: [], pinned: [], pinned_topics: [], workers: [], topics: [], threads: [], msg_states: {}, router: {}, ...next };\n" +
  "      liveSuperSynced = true;\n" +
  "      hydratedFromCache = false;\n" +
  "      view = \"calico\";\n" +
  "      if (typeof _topicInfoCache !== \"undefined\") _topicInfoCache = null;\n" +
  "      if (typeof _topicRenderKeyCache !== \"undefined\") _topicRenderKeyCache = null;\n" +
  "    },\n" +
  "    applySnap(raw) { sup = normSup(raw); },\n" +
  "    getSup: () => sup,\n" +
  "    openDrawer(rootId) { openThreadDrawer(rootId, rootId, rootId, { immediate: true, _loaded: true }); },\n" +
  "    openColdDrawer(rootId) { openThreadDrawer(rootId, rootId, rootId, { immediate: true }); },\n" +
  "    closeDrawer() { closeThreadDrawer({ immediate: true, dismissAll: true }); },\n" +
  "    getActiveRoot: () => activeThreadRoot,\n" +
  "    getTopicDetail: () => activeThreadTopic(),\n" +
  "    getPendingAnchor: () => pendingTopicRenameAnchor,\n" +
  "    setPendingAnchor(v) { pendingTopicRenameAnchor = v; },\n" +
  "    syncDrawer: () => syncThreadDrawer(),\n" +
  "    renderDrawer: () => renderThreadDrawer(),\n" +
  "    renderSuper: () => renderSuper(),\n" +
  "    setWorkerOpen(on) { activeWorkerKey = on ? \"wk-1\" : \"\"; wdDrawer.hidden = !on; },\n" +
  "    setNotesState(open, expanded) { notesOpen = open; notesExpanded = expanded; sidePaneActiveMode = \"threads\"; },\n" +
  "    getNotesBase: () => ({ notesOpen, notesExpanded, nbRename: !!nbRenameState }),\n" +
  "    getNbRename: () => nbRenameState,\n" +
  "    switchNotesTab: (tab) => switchNotebookTab(tab),\n" +
  "    startNotesRename: (btn) => startNotesTopicRename(btn),\n" +
  "    renderMenu: () => renderCalicoThreadsMenu(),\n" +
  "    reconcile: (nextSnap) => reconcileChatDeletion(nextSnap),\n" +
  "    setReplyTo(e) { setReply(e, { focus: false }); },\n" +
  "    getReplyTo: () => replyTo,\n" +
  "    mountThread: () => mountAppThreadIfRegistered(),\n" +
  "  };\n})();\n"
);
vm.runInContext(injected, ctx);
const injectedThread = threadSrc.replace(
  "  return __threadExport;\n};",
  "  Object.assign(globalThis.__TR, {\n" +
  "    getNotesState: () => ({ ...globalThis.__TR.getNotesBase(), mergePending: !!topicMergePending, mergeHint: topicMergeHintEl, mergeState: topicMergePending }),\n" +
  "    validate: (raw, from) => validateTopicRenameValue(raw, from),\n" +
  "    startDrawerRename: () => startThreadTitleRename(),\n" +
  "    isEditing: () => isThreadTitleEditing(),\n" +
  "    submit: (surface, ctx, raw, opts) => submitTopicRename(surface, ctx, raw, opts),\n" +
  "  });\n  return __threadExport;\n};"
);
vm.runInContext(injectedThread, ctx, { filename: "app-thread.js" });
win.__TR.mountThread();
const H = win.__TR;
assert.ok(H, "test harness must attach");

(async () => {
  const baseEntries = [
    { id: "e1", role: "user", thread: "chat:main", topic: "Release", text: "Old release notes", at: "2026-12-16T10:00:00Z" },
    { id: "e10", role: "user", thread: "chat:main", topic: "Old Topic", text: "Pagination bug", at: "2026-12-16T11:00:00Z" },
    { id: "e11", role: "calico", thread: "chat:main", topic: "Old Topic", text: "Investigating", re: { entry: "e10" }, at: "2026-12-16T11:01:00Z" },
    { id: "e20", role: "user", thread: "chat:main", text: "帮我看看昨天的构建日志为什么失败了", at: "2026-12-16T12:00:00Z" },
    { id: "e21", role: "calico", thread: "chat:main", text: "正在查看构建日志", re: { entry: "e20" }, at: "2026-12-16T12:01:00Z" },
  ];
  H.setSup({
    chat_revision: 5,
    entries: baseEntries,
    pinned_topics: ["Old Topic"],
    workers: [
      { name: "build-agent", thread: "chat:main", origin_entry: "e20", status: "working", created_at: "2026-12-16T12:00:30Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Release", title: "Release", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-16T11:01:00Z", topic: "Old Topic", title: "Old Topic", total_count: 2, entry_ids: ["e10", "e11"], pinned: true },
      { root_id: "e20", latest_id: "e21", latest_role: "calico", latest_at: "2026-12-16T12:01:00Z", topic: "", title: "帮我看看昨天的构建日志为什么失败了", total_count: 3, entry_ids: ["e20", "e21"], active_workers: ["build-agent"], workers: ["build-agent"], worker_links: { "build-agent": { entry_id: "e21", owns: true } } },
    ],
    threads: [],
  });

  const organizeCalls = () => apiCalls.filter((c) => c.url.includes("/api/super/topics/organize"));
  const viewCalls = () => apiCalls.filter((c) => c.url.includes("/api/super/topics/view"));

  // 1) Notes sidebar renders hover dual-action pair on named rows and pencil-only on unnamed rows
  H.renderMenu();
  assert.ok(thPopList.innerHTML.includes('data-th-rename-root="e10"') && thPopList.innerHTML.includes('data-th-pin-root="e10"'), "named topic row must render both rename and pin hover actions");
  assert.ok(thPopList.innerHTML.includes('data-th-rename-root="e20"') && !thPopList.innerHTML.includes('data-th-pin-root="e20"'), "unnamed thread row must render rename (name) action without pin button");

  // 2) Client validation (KISS): empty, 40-rune cap, space-normalized no-op, local collision
  assert.equal(H.validate("   ", "Old Topic").reason, "empty");
  assert.equal(H.validate("a".repeat(41), "Old Topic").reason, "too_long");
  assert.equal(H.validate("  Old   Topic  ", "Old Topic").noop, true, "whitespace-only normalization matching fromTopic must be a no-op");
  const prevOrganizeCount = organizeCalls().length;
  await H.submit("drawer", { rootId: "e10", fromTopic: "Old Topic" }, "  Old   Topic  ");
  assert.equal(organizeCalls().length, prevOrganizeCount, "space-normalized no-op must not issue HTTP request");
  const caseOnly = H.validate("old topic", "Old Topic");
  assert.equal(caseOnly.ok, true);
  assert.equal(caseOnly.localConflict, "", "case-only rename of own topic must not report local collision");
  assert.equal(H.validate("release", "Old Topic").localConflict, "Release", "case-insensitive collision with another topic must be detected");

  // 3) Drawer inline rename: single-click #td-title works directly, #td-meta is NOT hijacked with preachy hints, and Escape exits without closing drawer
  H.openDrawer("e10");
  assert.equal(H.getActiveRoot(), "e10");
  assert.equal(tdDrawer.hidden, false);
  const origMeta = tdMetaEl.textContent;
  assert.ok(origMeta.length > 0, "drawer meta must show message count before editing");
  tdTitleEl.dispatchEvent({ type: "click" });
  assert.equal(H.isEditing(), true, "single-clicking renameable #td-title must enter inline rename mode");
  assert.equal(tdTitleInput.value, "Old Topic");
  assert.equal(tdMetaEl.textContent, origMeta, "entering rename must NOT hijack #td-meta with preachy guidance text");
  // Typing a 15-char title or locally colliding title must stay calm (zero #td-meta warning/hijack)
  tdTitleInput.value = "一个比较长但完全合法的话题标题";
  tdTitleInput.dispatchEvent({ type: "input" });
  assert.equal(tdMetaEl.textContent, origMeta, "normal/long valid edit must keep #td-meta untouched");
  assert.equal(tdMetaEl.classList.contains("is-rename-err"), false);
  // Real error (>40 runes) lights up #td-meta.is-rename-err and restores origMeta when fixed
  tdTitleInput.value = "a".repeat(41);
  tdTitleInput.dispatchEvent({ type: "input" });
  assert.equal(tdMetaEl.classList.contains("is-rename-err"), true, "over-limit error must show light error in #td-meta");
  tdTitleInput.value = "Old Topic";
  tdTitleInput.dispatchEvent({ type: "input" });
  assert.equal(tdMetaEl.classList.contains("is-rename-err"), false);
  assert.equal(tdMetaEl.textContent, origMeta, "valid input must restore original #td-meta");
  // IME Enter must NOT prematurely submit
  const callsBeforeIME = organizeCalls().length;
  tdTitleInput.value = "新名字";
  tdTitleInput.dispatchEvent({ type: "keydown", key: "Enter", isComposing: true });
  tdTitleInput.dispatchEvent({ type: "keydown", key: "Enter", keyCode: 229 });
  assert.equal(organizeCalls().length, callsBeforeIME, "IME confirming Enter must NOT trigger rename submission");
  doc.dispatchEvent({ type: "keydown", key: "Escape" });
  assert.equal(H.isEditing(), false, "Escape must exit inline edit mode");
  assert.equal(H.getActiveRoot(), "e10", "Escape during inline edit must NOT close the thread drawer");
  tdTitleEl.dispatchEvent({ type: "dblclick" });
  assert.equal(H.isEditing(), true, "double-clicking #td-title still enters inline rename mode");

  // 3b) Drawer blur auto-save & silent exit (no deadlock!)
  const flushZeroTimers = async () => {
    const batch = pendingTimers.splice(0, pendingTimers.length);
    for (const t of batch) {
      if (t.active && t.ms === 0) t.fn();
    }
    await new Promise((r) => setImmediate(r));
  };
  // Blur with unchanged text -> silently exits without HTTP call
  doc.activeElement = doc.body;
  tdTitleInput.value = "Old Topic";
  const callsBeforeNoopBlur = organizeCalls().length;
  tdTitleInput.dispatchEvent({ type: "blur" });
  await flushZeroTimers();
  assert.equal(H.isEditing(), false, "blur with unchanged title must silently exit");
  assert.equal(organizeCalls().length, callsBeforeNoopBlur);
  // Blur with empty text -> silently exits without HTTP call
  tdTitleEl.dispatchEvent({ type: "click" });
  tdTitleInput.value = "   ";
  tdTitleInput.dispatchEvent({ type: "blur" });
  await flushZeroTimers();
  assert.equal(H.isEditing(), false, "blur with empty title must silently exit");
  assert.equal(organizeCalls().length, callsBeforeNoopBlur);
  // Blur with edited text -> auto-saves instead of getting stuck!
  tdTitleEl.dispatchEvent({ type: "click" });
  tdTitleInput.value = "Renamed On Blur";
  nextOrganizeResp = { status: 200, body: { from: "Old Topic", to: "Renamed On Blur", entries: 2, root_id: "e10" } };
  tdTitleInput.dispatchEvent({ type: "blur" });
  await flushZeroTimers();
  assert.equal(H.isEditing(), false, "blur with edited title must auto-save and exit edit mode");
  assert.equal(organizeCalls()[organizeCalls().length - 1].body.to, "Renamed On Blur");
  // Restore "Old Topic" state for subsequent tests
  H.setSup({
    chat_revision: 5,
    entries: baseEntries,
    pinned_topics: ["Old Topic"],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Release", title: "Release", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-16T11:01:00Z", topic: "Old Topic", title: "Old Topic", total_count: 2, entry_ids: ["e10", "e11"], pinned: true },
    ],
    threads: [],
  });
  H.openDrawer("e10");

  // 4) Must-fix #1: Case-variant 409 merge shows single-line dynamic .topic-merge-hint (2 frameless links) and submits canonical merge_target ("Release")
  nextOrganizeResp = {
    status: 409,
    body: {
      error: "target topic already exists",
      code: "merge_conflict",
      from: "Old Topic",
      to: "release",
      entries: 2,
      workers: 1,
      timers: 1,
      pinned: true,
      dry_run: true,
      merge_target: "Release",
      target_entries: 14,
      root_id: "e1",
    },
  };
  await H.submit("drawer", { rootId: "e10", fromTopic: "Old Topic" }, "release");
  assert.equal(organizeCalls()[organizeCalls().length - 1].body.reject_merge, true);
  const hint1 = H.getNotesState().mergeHint;
  assert.ok(hint1, "409 merge conflict must mount lightweight dynamic .topic-merge-hint");
  assert.equal(hint1.classList.contains("topic-merge-hint"), true);
  assert.ok(hint1.children[0].textContent.includes("Release"), "merge hint must display canonical target name");
  assert.equal(hint1.children[0].textContent.includes("1 个 Agent"), false, "merge hint must drop verbose migration ledger copy");
  assert.ok(H.getNotesState().mergeState.confirmBtn && H.getNotesState().mergeState.cancelBtn, "merge hint must expose confirm and cancel links only");

  // Escape dismisses merge hint without closing drawer
  doc.dispatchEvent({ type: "keydown", key: "Escape" });
  assert.equal(H.getNotesState().mergePending, false);
  assert.equal(H.getNotesState().mergeHint, null);
  assert.equal(H.getActiveRoot(), "e10");

  // Confirm merge submits canonical Title Case merge_target "Release"
  await H.submit("drawer", { rootId: "e10", fromTopic: "Old Topic" }, "release");
  nextOrganizeResp = {
    status: 200,
    body: { from: "Old Topic", to: "Release", entries: 2, workers: 1, timers: 1, pinned: true, merge_target: "Release", target_entries: 14, root_id: "e1" },
  };
  H.getNotesState().mergeState.confirmBtn.dispatchEvent({ type: "click" });
  await new Promise((r) => setImmediate(r));
  const mergeCall = organizeCalls()[organizeCalls().length - 1];
  assert.equal(mergeCall.body.from, "Old Topic");
  assert.equal(mergeCall.body.to, "Release", "confirmed merge MUST submit canonical merge_target, not lowercase input");
  assert.equal(mergeCall.body.reject_merge, undefined);
  assert.equal(H.getActiveRoot(), "e1");

  // 5) Must-fix #6: Renaming the open topic from Notes when ctx.rootId !== activeThreadRoot still re-anchors
  H.setSup({
    chat_revision: 5,
    entries: baseEntries,
    topics: [
      { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-16T11:01:00Z", topic: "Old Topic", title: "Old Topic", total_count: 2, entry_ids: ["e10", "e11"] },
    ],
    threads: [],
  });
  H.openDrawer("e10");
  nextOrganizeResp = { status: 200, body: { from: "Old Topic", to: "Merged Target", entries: 2, root_id: "e2" } };
  await H.submit("notes", { rootId: "", fromTopic: "Old Topic" }, "Merged Target");
  assert.equal(H.getActiveRoot(), "e2", "renaming open topic from Notes with empty ctx.rootId must still re-anchor drawer to res.root_id");

  // 6) Must-fix #2: Cold-topic rename SSE arriving BEFORE HTTP 200 + deferred fetchThreadTopic uses NEW chat_revision
  H.setSup({
    chat_revision: 10,
    entries: [
      { id: "e900", role: "user", thread: "chat:main", topic: "Other Warm", text: "Warm", at: "2026-12-16T15:00:00Z" },
    ],
    topics: [
      { root_id: "e900", latest_id: "e900", latest_role: "user", latest_at: "2026-12-16T15:00:00Z", topic: "Other Warm", title: "Other Warm", total_count: 1, entry_ids: ["e900"] },
    ],
    threads: [],
  });
  // Simulate cold topic e50 already loaded in drawer
  nextTopicViewResp = {
    status: 200,
    body: {
      topic: { root_id: "e50", latest_id: "e51", latest_role: "calico", latest_at: "2026-12-10T10:01:00Z", topic: "Cold Old", title: "Cold Old", total_count: 2, entry_ids: ["e50", "e51"] },
      entries: [
        { id: "e50", role: "user", thread: "chat:main", topic: "Cold Old", text: "Cold msg", at: "2026-12-10T10:00:00Z" },
        { id: "e51", role: "calico", thread: "chat:main", topic: "Cold Old", text: "Cold reply", re: { entry: "e50" }, at: "2026-12-10T10:01:00Z" },
      ],
    },
  };
  H.openColdDrawer("e50");
  await new Promise((r) => setImmediate(r));
  assert.equal(H.getActiveRoot(), "e50");

  // Start rename whose HTTP 200 resolves AFTER SSE snapshot (chat_revision 11) arrives
  let resolveHttp;
  nextOrganizeResp = () => new Promise((r) => { resolveHttp = r; });
  nextTopicViewResp = {
    status: 200,
    body: {
      topic: { root_id: "e50", latest_id: "e51", latest_role: "calico", latest_at: "2026-12-10T10:01:00Z", topic: "Cold New", title: "Cold New", total_count: 2, entry_ids: ["e50", "e51"] },
      entries: [
        { id: "e50", role: "user", thread: "chat:main", topic: "Cold New", text: "Cold msg", at: "2026-12-10T10:00:00Z" },
        { id: "e51", role: "calico", thread: "chat:main", topic: "Cold New", text: "Cold reply", re: { entry: "e50" }, at: "2026-12-10T10:01:00Z" },
      ],
    },
  };
  const renamePromise = H.submit("drawer", { rootId: "e50", fromTopic: "Cold Old" }, "Cold New");
  // SSE snapshot with chat_revision 11 arrives BEFORE HTTP 200 resolves, and does NOT include cold topic e50!
  H.applySnap({
    chat_revision: 11,
    deleted_entries: [],
    entries: [{ id: "e900", role: "user", thread: "chat:main", topic: "Other Warm", text: "Warm", at: "2026-12-16T15:00:00Z" }],
    topics: [{ root_id: "e900", latest_id: "e900", latest_role: "user", latest_at: "2026-12-16T15:00:00Z", topic: "Other Warm", title: "Other Warm", total_count: 1, entry_ids: ["e900"] }],
    threads: [],
  });
  // Let microtask reload run AFTER sup = normSup(...) assigned sup.chat_revision = 11
  await new Promise((r) => setImmediate(r));
  assert.equal(H.getActiveRoot(), "e50", "cold topic drawer MUST remain open when SSE arrives before HTTP 200");
  assert.equal(H.getTopicDetail()?.topic, "Cold New", "deferred cold reload must capture new chat_revision 11 and populate updated detail");
  resolveHttp({ ok: true, status: 200, headers: { get: () => "" }, text: async () => JSON.stringify({ from: "Cold Old", to: "Cold New", entries: 2, root_id: "e50" }) });
  await renamePromise;

  // 7) Non-deletion chat_revision bump preserves drawer & syncs replyTo; real deletion still closes drawer
  H.setSup({ chat_revision: 5, entries: baseEntries, topics: [
    { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-16T11:01:00Z", topic: "Old Topic", title: "Old Topic", total_count: 2, entry_ids: ["e10", "e11"] },
  ], threads: [] });
  H.setReplyTo(baseEntries[1]);
  H.openDrawer("e10");
  H.reconcile({
    chat_revision: 6,
    deleted_entries: [],
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Release", text: "Old release notes", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Release", text: "Pagination bug", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [{ root_id: "e1", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Release", title: "Release", total_count: 2, entry_ids: ["e1", "e10"] }],
    threads: [],
  });
  assert.equal(H.getActiveRoot(), "e1");
  assert.equal(H.getReplyTo()?.topic, "Release");
  H.reconcile({ chat_revision: 7, deleted_entries: ["e1"], entries: [], topics: [], threads: [] });
  assert.equal(H.getActiveRoot(), null, "actual deletion of activeThreadRoot must still close drawer");

  // 8) Must-fix #3: Unnamed thread starts EMPTY and submits thread_root atomically (zero /api/super/topics/view side-effect fetches!)
  H.setSup({
    chat_revision: 8,
    entries: baseEntries,
    topics: [
      { root_id: "e20", latest_id: "e21", latest_role: "calico", latest_at: "2026-12-16T12:01:00Z", topic: "", title: "帮我看看昨天的构建日志为什么失败了", total_count: 3, entry_ids: ["e20", "e21"] },
    ],
    threads: [],
  });
  H.openDrawer("e20");
  tdRenameBtn.dispatchEvent({ type: "click" });
  assert.equal(tdTitleInput.value, "", "unnamed thread rename input MUST start empty");
  const viewsBeforeUnnamed = viewCalls().length;
  nextOrganizeResp = { status: 200, body: { to: "构建排查", entries: 3, workers: 1, timers: 0, pinned: false, root_id: "e20" } };
  await H.submit("drawer", { rootId: "e20", fromTopic: "" }, "构建排查");
  const threadRootCall = organizeCalls()[organizeCalls().length - 1].body;
  assert.equal(threadRootCall.thread_root, "e20", "unnamed thread upgrade must send thread_root for atomic server-side resolution");
  assert.equal(threadRootCall.from, undefined);
  assert.equal(threadRootCall.entries, undefined);
  assert.equal(threadRootCall.to, "构建排查");
  assert.equal(threadRootCall.reject_merge, true);
  assert.equal(viewCalls().length, viewsBeforeUnnamed, "unnamed thread rename must NOT call /api/super/topics/view");

  // 9) Must-fix #4: Escape in Notes inline edit does NOT collapse Notes; switching Notes tab cancels nbRenameState;
  //    Notes blur auto-saves & unblocks SSE; Notes 409 mounts hint next to edited row and outside pointerdown dismisses;
  //    worker drawer yields Escape.
  H.reconcile({ chat_revision: 9, deleted_entries: ["e20"], entries: [], topics: [], threads: [] }); // close drawer
  H.setNotesState(true, true);
  const fakeCard = makeEl("", "DIV");
  fakeCard.classList.add("th-card");
  const fakeWrap = makeEl("", "DIV");
  fakeWrap.classList.add("th-row-wrap");
  const fakeItem = makeEl("", "BUTTON");
  fakeItem.classList.add("th-pop-item");
  const fakeBtn = makeEl("", "BUTTON");
  fakeBtn.dataset.thRenameRoot = "e10";
  fakeBtn.dataset.thRenameTopic = "Old Topic";
  fakeWrap.appendChild(fakeItem);
  fakeWrap.appendChild(fakeBtn);
  fakeCard.appendChild(fakeWrap);
  H.startNotesRename(fakeBtn);
  assert.equal(H.getNotesState().nbRename, true);
  assert.equal(fakeItem.getAttribute("tabindex"), "-1", "Notes inline rename must keep .th-pop-item in layout (no height collapse) while neutralizing keyboard tab");
  assert.equal(fakeItem.getAttribute("aria-hidden"), "true");

  // Escape cancels nbRenameState WITHOUT collapsing expanded Notes, and restores item attributes!
  doc.dispatchEvent({ type: "keydown", key: "Escape" });
  assert.equal(H.getNotesState().nbRename, false, "Escape must cancel Notes inline rename");
  assert.equal(H.getNotesState().notesExpanded, true, "Escape during Notes inline rename must NOT collapse Notes");
  assert.equal(fakeItem.getAttribute("tabindex"), null);
  assert.equal(fakeItem.getAttribute("aria-hidden"), null);

  // Notes blur after editing auto-saves and NEVER freezes SSE menu updates!
  H.setSup({
    chat_revision: 12,
    entries: baseEntries,
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Release", title: "Release", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-16T11:01:00Z", topic: "Old Topic", title: "Old Topic", total_count: 2, entry_ids: ["e10", "e11"] },
    ],
    threads: [],
  });
  H.startNotesRename(fakeBtn);
  const nbInput1 = H.getNbRename().input;
  nbInput1.value = "Blur Saved Topic";
  doc.activeElement = doc.body;
  nextOrganizeResp = { status: 200, body: { from: "Old Topic", to: "Blur Saved Topic", entries: 2, root_id: "e10" } };
  nbInput1.dispatchEvent({ type: "blur" });
  await flushZeroTimers();
  assert.equal(H.getNotesState().nbRename, false, "Notes blur after editing must auto-save and exit rename so SSE never freezes");
  assert.ok(thPopList.innerHTML.includes("Blur Saved Topic"), "Notes menu must re-render immediately after blur auto-save");

  // Notes blur hitting 409 mounts .topic-merge-hint.is-notes right inside .th-card next to .th-row-wrap; outside pointerdown cancels cleanly
  H.startNotesRename(fakeBtn);
  const nbInput2 = H.getNbRename().input;
  nbInput2.value = "release";
  doc.activeElement = doc.body;
  nextOrganizeResp = { status: 409, body: { code: "merge_conflict", from: "Old Topic", to: "release", merge_target: "Release", root_id: "e1" } };
  nbInput2.dispatchEvent({ type: "blur" });
  await flushZeroTimers();
  const notesHint = H.getNotesState().mergeHint;
  assert.ok(notesHint && notesHint.classList.contains("is-notes"), "Notes 409 conflict must mount .topic-merge-hint.is-notes");
  assert.equal(notesHint.parentNode, fakeCard, "Notes 409 hint must mount right next to the edited row inside .th-card");
  doc.dispatchEvent({ type: "pointerdown", target: doc.body });
  assert.equal(H.getNotesState().mergePending, false, "outside pointerdown must dismiss Notes merge hint");
  assert.equal(H.getNotesState().nbRename, false, "outside pointerdown must exit Notes rename and unblock SSE");

  // Switching Notes tab cancels nbRenameState so renderCalicoThreadsMenu never freezes
  H.startNotesRename(fakeBtn);
  assert.equal(H.getNotesState().nbRename, true);
  H.switchNotesTab("pins");
  assert.equal(H.getNotesState().nbRename, false, "switching Notes tab must cancel nbRenameState");

  // Worker drawer open on top -> 17-thread-drawer.js Escape yields instead of dismissing thread rename
  H.openDrawer("e20");
  tdRenameBtn.dispatchEvent({ type: "click" });
  assert.equal(H.isEditing(), true);
  H.setWorkerOpen(true);
  doc.dispatchEvent({ type: "keydown", key: "Escape" });
  assert.equal(H.isEditing(), true, "thread drawer Escape listener must yield when topmost worker drawer is open");
  H.setWorkerOpen(false);
  H.closeDrawer();

  // 10) Race #1: Cold-topic reload survives renderSuper()/syncThreadDrawer()/renderThreadDrawer() while fetchThreadTopic is in flight,
  //     and submitTopicRename starts reconcileThreadDrawerAfterTopicRevision BEFORE rerenderSuperKeepPos() when needColdDrawerReload is true
  const flushAsync = () => new Promise((r) => setImmediate(r));
  H.setSup({
    chat_revision: 20,
    entries: [
      { id: "e900", role: "user", thread: "chat:main", topic: "Other Warm", text: "Warm", at: "2026-12-16T15:00:00Z" },
    ],
    topics: [
      { root_id: "e900", latest_id: "e900", latest_role: "user", latest_at: "2026-12-16T15:00:00Z", topic: "Other Warm", title: "Other Warm", total_count: 1, entry_ids: ["e900"] },
    ],
    threads: [],
  });
  nextTopicViewResp = {
    status: 200,
    body: {
      topic: { root_id: "e50", latest_id: "e51", latest_role: "calico", latest_at: "2026-12-10T10:01:00Z", topic: "Cold Old", title: "Cold Old", total_count: 2, entry_ids: ["e50", "e51"] },
      entries: [
        { id: "e50", role: "user", thread: "chat:main", topic: "Cold Old", text: "Cold msg", at: "2026-12-10T10:00:00Z" },
        { id: "e51", role: "calico", thread: "chat:main", topic: "Cold Old", text: "Cold reply", re: { entry: "e50" }, at: "2026-12-10T10:01:00Z" },
      ],
    },
  };
  H.openColdDrawer("e50");
  await flushAsync();
  assert.equal(H.getActiveRoot(), "e50");

  // 10a: SSE arrives while fetchThreadTopic is in flight, and renderSuper/syncThreadDrawer/renderThreadDrawer fire mid-flight
  let resolveSlowHttp;
  nextOrganizeResp = () => new Promise((r) => { resolveSlowHttp = r; });
  let resolveInFlightView;
  nextTopicViewResp = () => new Promise((r) => { resolveInFlightView = r; });
  const coldRenameP = H.submit("drawer", { rootId: "e50", fromTopic: "Cold Old" }, "Cold InFlight");
  H.applySnap({
    chat_revision: 21,
    deleted_entries: [],
    entries: [{ id: "e900", role: "user", thread: "chat:main", topic: "Other Warm", text: "Warm", at: "2026-12-16T15:00:00Z" }],
    topics: [{ root_id: "e900", latest_id: "e900", latest_role: "user", latest_at: "2026-12-16T15:00:00Z", topic: "Other Warm", title: "Other Warm", total_count: 1, entry_ids: ["e900"] }],
    threads: [],
  });
  // Fire render immediately after applySnap (before microtask) AND again once fetchThreadTopic is in flight
  H.renderSuper();
  H.syncDrawer();
  H.renderDrawer();
  assert.equal(H.getActiveRoot(), "e50", "drawer must NOT close when render fires before cold reload microtask starts");
  assert.equal(tdDrawer.hidden, false);
  await flushAsync();
  assert.equal(typeof resolveInFlightView, "function", "fetchThreadTopic must now be in flight");
  H.renderSuper();
  H.syncDrawer();
  H.renderDrawer();
  assert.equal(H.getActiveRoot(), "e50", "drawer must NOT close when render fires while fetchThreadTopic is in flight");
  assert.equal(tdDrawer.hidden, false);
  resolveInFlightView({
    ok: true,
    status: 200,
    headers: { get: () => "" },
    text: async () => JSON.stringify({
      topic: { root_id: "e50", latest_id: "e51", latest_role: "calico", latest_at: "2026-12-10T10:01:00Z", topic: "Cold InFlight", title: "Cold InFlight", total_count: 2, entry_ids: ["e50", "e51"] },
      entries: [
        { id: "e50", role: "user", thread: "chat:main", topic: "Cold InFlight", text: "Cold msg", at: "2026-12-10T10:00:00Z" },
        { id: "e51", role: "calico", thread: "chat:main", topic: "Cold InFlight", text: "Cold reply", re: { entry: "e50" }, at: "2026-12-10T10:01:00Z" },
      ],
    }),
  });
  await flushAsync();
  assert.equal(H.getActiveRoot(), "e50");
  assert.equal(H.getTopicDetail()?.topic, "Cold InFlight", "in-flight cold reload must complete and populate drawer");
  resolveSlowHttp({ ok: true, status: 200, headers: { get: () => "" }, text: async () => JSON.stringify({ from: "Cold Old", to: "Cold InFlight", entries: 2, root_id: "e50" }) });
  await coldRenameP;

  // 10b: submitTopicRename with needColdDrawerReload=true merges into cold root e60 while rerenderSuperKeepPos() runs synchronously
  let resolveColdMergeView;
  nextTopicViewResp = () => new Promise((r) => { resolveColdMergeView = r; });
  nextOrganizeResp = { status: 200, body: { from: "Cold InFlight", to: "Cold Merged", entries: 2, merge_target: "Cold Merged", root_id: "e60" } };
  await H.submit("drawer", { rootId: "e50", fromTopic: "Cold InFlight" }, "Cold Merged", { allowMerge: true });
  // At this point rerenderSuperKeepPos() already ran inside submitTopicRename while fetchThreadTopic is still pending!
  assert.equal(H.getActiveRoot(), "e60", "needColdDrawerReload must start reconcileThreadDrawerAfterTopicRevision BEFORE rerenderSuperKeepPos()");
  assert.equal(tdDrawer.hidden, false);
  await flushAsync();
  assert.equal(typeof resolveColdMergeView, "function", "cold merge reload must be in flight");
  H.renderSuper();
  assert.equal(H.getActiveRoot(), "e60", "renderSuper while cold merge reload is in flight must keep drawer open");
  resolveColdMergeView({
    ok: true,
    status: 200,
    headers: { get: () => "" },
    text: async () => JSON.stringify({
      topic: { root_id: "e60", latest_id: "e61", latest_role: "calico", latest_at: "2026-12-10T11:01:00Z", topic: "Cold Merged", title: "Cold Merged", total_count: 2, entry_ids: ["e60", "e61"] },
      entries: [
        { id: "e60", role: "user", thread: "chat:main", topic: "Cold Merged", text: "Merged root", at: "2026-12-10T11:00:00Z" },
        { id: "e61", role: "calico", thread: "chat:main", topic: "Cold Merged", text: "Merged reply", re: { entry: "e60" }, at: "2026-12-10T11:01:00Z" },
      ],
    }),
  });
  await flushAsync();
  assert.equal(H.getActiveRoot(), "e60");
  assert.equal(H.getTopicDetail()?.topic, "Cold Merged");

  // 10c: When cold reload returns null (missing root_id) or errors, drawer MUST close cleanly
  nextTopicViewResp = { status: 200, body: {} };
  nextOrganizeResp = { status: 200, body: { from: "Cold Merged", to: "Cold Vanished", entries: 2, root_id: "e62" } };
  await H.submit("drawer", { rootId: "e60", fromTopic: "Cold Merged" }, "Cold Vanished");
  await flushAsync();
  assert.equal(H.getActiveRoot(), null, "drawer must close when cold reload returns null");

  nextTopicViewResp = {
    status: 200,
    body: {
      topic: { root_id: "e50", latest_id: "e51", latest_role: "calico", latest_at: "2026-12-10T10:01:00Z", topic: "Cold ErrSrc", title: "Cold ErrSrc", total_count: 2, entry_ids: ["e50", "e51"] },
      entries: [
        { id: "e50", role: "user", thread: "chat:main", topic: "Cold ErrSrc", text: "Cold msg", at: "2026-12-10T10:00:00Z" },
      ],
    },
  };
  H.openColdDrawer("e50");
  await flushAsync();
  assert.equal(H.getActiveRoot(), "e50");
  nextTopicViewResp = { status: 500, body: { error: "boom" } };
  nextOrganizeResp = { status: 200, body: { from: "Cold ErrSrc", to: "Cold ErrDst", entries: 1, root_id: "e63" } };
  await H.submit("drawer", { rootId: "e50", fromTopic: "Cold ErrSrc" }, "Cold ErrDst");
  await flushAsync();
  assert.equal(H.getActiveRoot(), null, "drawer must close when cold reload errors");

  // 11) Race #2: Unscoped pendingTopicRenameAnchor must NEVER hijack an unrelated open drawer
  H.setSup({
    chat_revision: 30,
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Topic A", text: "Msg A", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Topic B", text: "Msg B", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Topic A", title: "Topic A", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Topic B", title: "Topic B", total_count: 1, entry_ids: ["e10"] },
    ],
    threads: [],
  });

  // 11a: Rename Topic B from Notes with NO drawer open, then open Topic A before SSE arrives
  H.closeDrawer();
  nextOrganizeResp = { status: 200, body: { from: "Topic B", to: "Topic B2", entries: 1, root_id: "e10" } };
  await H.submit("notes", { rootId: "e10", fromTopic: "Topic B" }, "Topic B2");
  assert.equal(H.getPendingAnchor(), null, "renaming in Notes when no drawer matches must NOT arm pendingTopicRenameAnchor");
  H.openDrawer("e1");
  assert.equal(H.getActiveRoot(), "e1");
  H.applySnap({
    chat_revision: 31,
    deleted_entries: [],
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Topic A", text: "Msg A", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Topic B2", text: "Msg B", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Topic A", title: "Topic A", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Topic B2", title: "Topic B2", total_count: 1, entry_ids: ["e10"] },
    ],
    threads: [],
  });
  assert.equal(H.getActiveRoot(), "e1", "opening Topic A after renaming Topic B in Notes must NOT be hijacked to Topic B2");

  // 11b: Rename Topic B from Notes WHILE unrelated Topic A is open
  nextOrganizeResp = { status: 200, body: { from: "Topic B2", to: "Topic B3", entries: 1, root_id: "e10" } };
  await H.submit("notes", { rootId: "e10", fromTopic: "Topic B2" }, "Topic B3");
  assert.equal(H.getPendingAnchor(), null, "renaming unrelated Topic B while Topic A is open must NOT arm pendingTopicRenameAnchor");
  H.applySnap({
    chat_revision: 32,
    deleted_entries: [],
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Topic A", text: "Msg A", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Topic B3", text: "Msg B", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Topic A", title: "Topic A", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Topic B3", title: "Topic B3", total_count: 1, entry_ids: ["e10"] },
    ],
    threads: [],
  });
  assert.equal(H.getActiveRoot(), "e1", "SSE after renaming unrelated Topic B must keep Topic A open");

  // 11c: Rename Topic A in drawer, close Topic A and open Topic B within 15s before SSE arrives
  nextOrganizeResp = { status: 200, body: { from: "Topic A", to: "Topic A2", entries: 1, root_id: "e1" } };
  await H.submit("drawer", { rootId: "e1", fromTopic: "Topic A" }, "Topic A2");
  assert.ok(H.getPendingAnchor(), "renaming the active drawer topic arms pendingTopicRenameAnchor");
  H.closeDrawer();
  assert.equal(H.getPendingAnchor(), null, "closeThreadDrawer must clear pendingTopicRenameAnchor");
  H.openDrawer("e10");
  H.applySnap({
    chat_revision: 33,
    deleted_entries: [],
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Topic A2", text: "Msg A", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Topic B3", text: "Msg B", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Topic A2", title: "Topic A2", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Topic B3", title: "Topic B3", total_count: 1, entry_ids: ["e10"] },
    ],
    threads: [],
  });
  assert.equal(H.getActiveRoot(), "e10", "switching to Topic B after closing renamed Topic A must NOT jump back to Topic A2");

  // 11d: Defense-in-depth in reconcileChatDeletion: mismatched oldRootId must NOT hijack active drawer
  H.setPendingAnchor({ oldRootId: "e1", to: "Topic A2", newRootId: "e1", at: Date.now() });
  H.applySnap({
    chat_revision: 34,
    deleted_entries: [],
    entries: [
      { id: "e1", role: "user", thread: "chat:main", topic: "Topic A2", text: "Msg A", at: "2026-12-16T10:00:00Z" },
      { id: "e10", role: "user", thread: "chat:main", topic: "Topic B3", text: "Msg B", at: "2026-12-16T11:00:00Z" },
    ],
    topics: [
      { root_id: "e1", latest_id: "e1", latest_role: "user", latest_at: "2026-12-16T10:00:00Z", topic: "Topic A2", title: "Topic A2", total_count: 1, entry_ids: ["e1"] },
      { root_id: "e10", latest_id: "e10", latest_role: "user", latest_at: "2026-12-16T11:00:00Z", topic: "Topic B3", title: "Topic B3", total_count: 1, entry_ids: ["e10"] },
    ],
    threads: [],
  });
  assert.equal(H.getActiveRoot(), "e10", "reconcileChatDeletion must ignore renameHint whose oldRootId/newRootId does not match activeThreadRoot");

  console.log("web topic rename UI and reconcile tests passed!");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, appJSPath, threadJSPath)
	if err != nil {
		t.Fatalf("web topic rename UI test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "web topic rename UI and reconcile tests passed!") {
		t.Fatalf("expected Node VM completion marker in output, got:\n%s", out)
	}
}
