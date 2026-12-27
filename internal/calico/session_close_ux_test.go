package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSessionCloseAndIdleHerdContract verifies the three v0.3.36 session-close
// fixes in web/:
//  1. Sidebar "工作中" hover/focus close action, #worker-drawer header & more-menu
//     close/stop actions, intuitive #detail close copy (zh/en), and synchronous
//     optimistic localState + renderSide() cleanup.
//  2. done -> idle visual & herdStateOf() alignment (read-done, never running).
//  3. Failed close API responses leave localState/sidebar intact for retry.
func TestSessionCloseAndIdleHerdContract(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	readRepo := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	htmlSrc := readRepo(filepath.Join("web", "index.html"))
	cssSrc := readRepo(filepath.Join("web", "app.css"))
	i18nSrc := readRepo(filepath.Join("web", "i18n.js"))
	allJS, err := readWebAllAppJS(filepath.Join(root, "web"))
	if err != nil {
		t.Fatal(err)
	}
	appSrc := string(allJS)

	for _, sym := range []string{"async function closeLiveSession(", "function syncWdStopUI(", `if (st === "idle" || st === "gone") return "read-done";`} {
		if !strings.Contains(appSrc, sym) {
			t.Errorf("web/app.js missing %q", sym)
		}
	}

	{
		name, src := "web/index.html", htmlSrc
		for _, want := range []string{
			`data-act="close" class="danger" data-i18n="detail.closeWs">关闭会话（结束后台进程）</button>`,
			`id="wd-mp-stop"`,
			`id="wd-mp-stop-label"`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
		if strings.Contains(src, `id="wd-stop-session"`) {
			t.Errorf("%s must keep worker stop action inside #wd-more-menu (#wd-mp-stop), not top bar", name)
		}
		if strings.Contains(src, `>关闭工作区</button>`) {
			t.Errorf("%s still contains legacy 关闭工作区 button label", name)
		}
	}

	{
		name, src := "web/app.css", cssSrc
		for _, want := range []string{
			`.item-close-btn {`,
			`opacity: 0; pointer-events: none;`,
			`@media (any-hover: hover)`,
			`.item-close-btn:focus-visible`,
			`.sd-act-btn.is-end:hover`,
			`#wd-stop-session { display: none !important; }`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
	}

	bilingualKeys := []string{
		"side.stopWorkerTip", "side.stopWorkerAria",
		"side.closeSessionTip", "side.closeSessionAria",
		"worker.stopSessionAria", "worker.stopSessionTitle",
		"worker.closeSessionAria", "worker.closeSessionTitle",
		"worker.moreStop", "worker.moreClose",
		"worker.stopSessionConfirm", "worker.stoppedToast",
		"detail.closeWs", "detail.closeWsConfirm", "detail.closedToast",
	}
	for _, k := range bilingualKeys {
		if n := strings.Count(i18nSrc, `"`+k+`":`); n < 2 {
			t.Errorf("web/i18n.js key %s must appear in both D.zh and D.en (found %d)", k, n)
		}
	}
	if strings.Contains(i18nSrc, `"detail.closeWs": "关闭工作区"`) || strings.Contains(i18nSrc, `"detail.closeWs": "Close workspace"`) {
		t.Errorf("web/i18n.js detail.closeWs must use intuitive session-close wording")
	}

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps boot marker");

function makeClassList() {
  const set = new Set();
  return {
    add(...cs) { for (const c of cs) if (c) set.add(c); },
    remove(...cs) { for (const c of cs) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return [...set].join(" "); },
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "", _popOpen = false;
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", top: "", right: "", left: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 300, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    matches(sel) { return sel === ":popover-open" ? _popOpen : false; },
    showPopover() { if (_popOpen) return; _popOpen = true; el.dispatch("toggle", { newState: "open", oldState: "closed" }); },
    hidePopover() { if (!_popOpen) return; _popOpen = false; el.dispatch("toggle", { newState: "closed", oldState: "open" }); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { if (k === "href" && !attrs.has(k)) return el.href; return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(n) { return n === el || el.children.includes(n); },
    append() {}, appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {}, focus() {}, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#file-view").hidden = true;
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;

const docListeners = new Map();
const storage = new Map();
const fetchCalls = [];
const confirmCalls = [];
let confirmNext = true;
let nextFetchFail = null;
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = { type, target: doc.body, currentTarget: doc, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

const ctx = {
  console, document: doc, window: null, globalThis: null,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: { calicoIdx: 0 }, replaceState(_s, _t, u) { if (u) ctx.location.hash = u; }, pushState(_s, _t, u) { if (u) ctx.location.hash = u; }, back() {} },
  navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
  localStorage: {
    getItem(k) { return storage.has(k) ? storage.get(k) : null; },
    setItem(k, v) { storage.set(k, String(v)); },
    removeItem(k) { storage.delete(k); },
  },
  confirm(msg) { confirmCalls.push(String(msg)); return confirmNext; },
  matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape(s) { return String(s); }, supports() { return true; } },
  URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID() { return "sc-uuid-" + fetchCalls.length; } },
  performance: { now() { return 1000; } },
  requestAnimationFrame(fn) { try { fn(1000); } catch {} return 0; },
  cancelAnimationFrame() {},
  setTimeout() { return 0; }, clearTimeout() {},
  setInterval() { return 0; }, clearInterval() {},
  queueMicrotask,
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event, CustomEvent,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle() { return { getPropertyValue() { return ""; } }; },
  getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
  fetch: async (url, init = {}) => {
    fetchCalls.push({ url: String(url), method: init.method || "GET", body: init.body || "" });
    if (nextFetchFail) {
      const f = nextFetchFail;
      nextFetchFail = null;
      return {
        ok: false, status: f.status || 409, statusText: "Conflict",
        headers: { get() { return ""; } },
        text: async () => JSON.stringify({ error: f.error || "close workspace failed" }),
        json: async () => ({ error: f.error || "close workspace failed" }),
      };
    }
    return {
      ok: true, status: 200, statusText: "OK",
      headers: { get() { return ""; } },
      text: async () => JSON.stringify({ ok: true }),
      json: async () => ({ ok: true }),
    };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const expose = "  askUser = async (q) => confirm(q.title); globalThis.__T = { setLocalState, getLocalState: () => localState, getState: () => state, setSup: (s) => { sup = normSup(s); }, getSup: () => sup, setView: (v, cur) => { view = v; if (cur !== undefined) current = cur; }, getView: () => view, getCurrent: () => current, getActiveWorkerKey: () => activeWorkerKey, route, renderSide, herdStateOf, openWorkerDrawer, closeWorkerDrawer, closeLiveSession };\n})();";
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__T;

function rowOf(html, id) {
  const enc = encodeURIComponent(id);
  const re = new RegExp("<li[^>]*>(?:(?!</li>)[\\s\\S])*" + enc + "(?:(?!</li>)[\\s\\S])*</li>");
  return String(html || "").match(re)?.[0] || "";
}
function rowHasClass(row, cls) {
  const m = String(row || "").match(/<a class="([^"]*)"/);
  return !!m && m[1].split(/\s+/).includes(cls);
}
async function flush() {
  for (let i = 0; i < 12; i++) await Promise.resolve();
}

(async () => {
  const oneMachine = [{ id: "", name: "devbox", local: true, online: true }];
  const ts = "2026-12-03T08:00:00Z";

  // ── 1) done -> idle visual & herdStateOf() alignment (P1) ──
  // A close names the pane's run (POST /api/session/close: sid, binding, machine, pane, workspace, terminal); a
  // stop the worker's run (POST /api/session/stop: id, worker_run, machine, pane, workspace), never its name.
  const closeCalls = () => fetchCalls.filter((c) => c.url === "/api/session/stop" || c.url === "/api/session/close");
  const cmdOf = (c) => [c.url, JSON.parse(c.body)];
  const closeOf = (p) => ["/api/session/close", { target: { sid: p.sid, binding: p.binding, machine: "", pane_id: p.pane_id, workspace_id: p.workspace_id, terminal_id: p.terminal_id }, input: {} }];
  const stopOf = (w) => ["/api/session/stop", { target: { worker_id: w.id, worker_run: w.worker_run, machine: "", pane_id: w.pane_id, workspace_id: w.workspace_id }, input: {} }];
  const codexIdle = { pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", sid: "s1", binding: "b1", name: "codex-done-seen", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/codex", created_at: ts };
  const codexFreshDone = { pane_id: "w2:p1", workspace_id: "w2", name: "codex-fresh", kind: "codex", status: "done", is_agent: true, cwd: "/tmp/codex2", created_at: ts };
  const claudeRun = { pane_id: "w3:p1", workspace_id: "w3", terminal_id: "t3", sid: "s3", binding: "b3", name: "wk-run", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/run", created_at: ts };
  const runWorker = { id: "wid-run", worker_run: "4.1.1764748800000000", name: "wk-run", kind: "claude", pane_id: "w3:p1", workspace_id: "w3", status: "working", created_at: ts, ended: false };
  T.setLocalState({ ok: true, agents: [codexIdle, codexFreshDone, claudeRun], shells: [], machines: oneMachine });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: [runWorker],
  });
  T.setView("calico", null);
  T.renderSide();

  assert.equal(T.herdStateOf(codexIdle), "read-done", "seen.go idle rewrite must classify read-done, NOT running");
  assert.equal(T.herdStateOf(codexFreshDone), "unread", "unviewed done still classifies unread");
  assert.equal(T.herdStateOf(claudeRun), "running", "working agent still classifies running");

  const html1 = getEl("#live-list").innerHTML;
  const idleRow = rowOf(html1, "w1:p1");
  assert.ok(rowHasClass(idleRow, "is-read-done"), "idle standalone row carries is-read-done class: " + idleRow);
  assert.ok(!rowHasClass(idleRow, "is-running"), "idle row must NOT carry is-running: " + idleRow);
  assert.ok(idleRow.includes("dot read-done"), "idle row uses hollow read-done dot");
  assert.ok(!idleRow.includes("sub-done-cue"), "idle row does not show unread 刚完工 cue");
  assert.ok(!idleRow.includes('class="item-close-btn"'), "sidebar rows omit hover close button (stop lives in drawer More menu)");

  const runRow = rowOf(html1, "w3:p1");
  assert.ok(!runRow.includes('class="item-close-btn"') && !runRow.includes('class="item-th-btn"'),
    "managed worker sidebar row omits hover close and thread mini-buttons");

  // ── 2) closeLiveSession: cancel confirm -> 0 API calls; confirm -> routes correctly + optimistic cleanup ──
  confirmNext = false;
  fetchCalls.length = 0;
  confirmCalls.length = 0;
  const closeBtnCancel = {
    dataset: { sideClosePane: "w1:p1", sideCloseWs: "w1" },
    closest(sel) { return sel === ".item-close-btn" ? this : null; },
  };
  getEl("#live-list").dispatch("click", { target: closeBtnCancel, button: 0 });
  await flush();
  assert.equal(confirmCalls.length, 1, "close prompts confirmation");
  assert.equal(closeCalls().length, 0, "cancelling confirm makes 0 close/stop API calls");
  assert.equal(T.getLocalState().agents.length, 3, "cancelled close keeps localState untouched");

  // Confirm closing regular pane w1:p1 -> POST /api/session/close on its run + localState & sidebar updated immediately
  confirmNext = true;
  getEl("#live-list").dispatch("click", { target: closeBtnCancel, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), closeOf(codexIdle));
  assert.equal(closeCalls()[0].method, "POST");
  assert.equal(T.getLocalState().agents.some((a) => a.workspace_id === "w1"), false, "localState cleaned synchronously");
  assert.equal(T.getState().agents.some((a) => a.workspace_id === "w1"), false, "state cleaned synchronously");
  assert.equal(getEl("#live-list").innerHTML.includes("w1%3Ap1"), false, "renderSide removed closed pane immediately");

  // Confirm stopping managed worker wk-run -> POST /api/session/stop on its run + error keeps state intact
  fetchCalls.length = 0;
  nextFetchFail = { status: 409, error: "close workspace failed (w3: busy)" };
  const closeBtnWorker = {
    dataset: { sideClosePane: "w3:p1", sideCloseWorker: "wk-run", sideCloseWs: "w3" },
    closest(sel) { return sel === ".item-close-btn" ? this : null; },
  };
  getEl("#live-list").dispatch("click", { target: closeBtnWorker, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), stopOf(runWorker), "managed worker stops by its id and worker_run, not a pane close");
  assert.equal(T.getLocalState().agents.some((a) => a.name === "wk-run"), true, "failed stop must NOT drop localState row");
  assert.equal(T.getSup().workers.find((w) => w.name === "wk-run").ended, false, "failed stop must NOT mark worker ended");

  // Retry succeeds -> cleans localState, sup.workers, and sidebar immediately
  fetchCalls.length = 0;
  getEl("#live-list").dispatch("click", { target: closeBtnWorker, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), stopOf(runWorker), "the retry names the same run");
  assert.equal(T.getLocalState().agents.some((a) => a.name === "wk-run"), false, "successful stop cleans localState");
  assert.equal(T.getSup().workers.find((w) => w.name === "wk-run").ended, true, "successful stop marks sup.workers ended");
  assert.equal(getEl("#live-list").innerHTML.includes("w3%3Ap1"), false, "successful stop removes sidebar item immediately");

  // ── 3) #worker-drawer More menu #wd-mp-stop (desktop & mobile) ──
  const wManaged = { pane_id: "w4:p1", workspace_id: "w4", terminal_id: "t4", sid: "s4", binding: "b4", name: "wk-drawer", kind: "codex", status: "done", is_agent: true, cwd: "/tmp/wd", created_at: ts };
  const wManual = { pane_id: "w5:p1", workspace_id: "w5", terminal_id: "t5", sid: "s5", binding: "b5", name: "manual-codex", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/m", created_at: ts };
  const drawerWorker = { id: "wid-drawer", worker_run: "2.0.1764748800000000", name: "wk-drawer", kind: "codex", pane_id: "w4:p1", workspace_id: "w4", status: "done", created_at: ts, ended: false };
  T.setLocalState({ ok: true, agents: [wManaged, wManual], shells: [], machines: oneMachine });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: [
      drawerWorker,
      { id: "wid-ended", worker_run: "1.1.1764748800000000", name: "wk-ended", kind: "codex", pane_id: "", workspace_id: "", status: "gone", created_at: ts, ended: true },
    ],
  });
  T.setView("calico", null);
  T.renderSide();

  T.openWorkerDrawer({ worker: "wk-drawer", paneId: "w4:p1" });
  assert.equal(getEl("#wd-mp-stop").hidden, false, "More menu #wd-mp-stop visible for live managed worker");
  assert.equal(getEl("#wd-mp-stop-label").textContent, "停止任务并关闭会话");

  fetchCalls.length = 0;
  getEl("#wd-mp-stop").dispatch("click");
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), stopOf(drawerWorker));
  assert.equal(T.getActiveWorkerKey(), null, "stopping live worker closes #worker-drawer");
  assert.equal(T.getLocalState().agents.some((a) => a.pane_id === "w4:p1"), false, "localState cleaned after drawer stop");
  assert.equal(getEl("#live-list").innerHTML.includes("w4%3Ap1"), false, "sidebar updated after drawer stop");

  // Regular pane opened in worker drawer -> closes its run via #wd-mp-stop
  T.openWorkerDrawer({ paneId: "w5:p1" });
  assert.equal(getEl("#wd-mp-stop").hidden, false, "More menu #wd-mp-stop visible for live regular pane");
  assert.equal(getEl("#wd-mp-stop-label").textContent, "关闭会话（结束后台进程）");
  fetchCalls.length = 0;
  getEl("#wd-mp-stop").dispatch("click");
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), closeOf(wManual));
  assert.equal(T.getActiveWorkerKey(), null, "closing regular pane from #wd-mp-stop closes #worker-drawer");
  assert.equal(T.getLocalState().agents.some((a) => a.workspace_id === "w5"), false);

  // Historical ended worker -> stop/close controls stay hidden
  T.openWorkerDrawer({ worker: "wk-ended" });
  assert.equal(getEl("#wd-mp-stop").hidden, true, "ended worker hides #wd-mp-stop");
  T.closeWorkerDrawer({ immediate: true });

  // ── 4) Fullscreen #detail [data-act="close"] updates localState & calls renderSide() synchronously ──
  const detailPane = { pane_id: "w6:p1", workspace_id: "w6", terminal_id: "t6", sid: "s6", binding: "b6", workspace_label: "codex-demo", name: "codex-demo", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/d6", created_at: ts };
  T.setLocalState({ ok: true, agents: [detailPane], shells: [], machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
  ctx.location.hash = "#/p/w6%3Ap1";
  T.setView("pane", "w6:p1");
  T.renderSide();
  assert.equal(getEl("#live-list").innerHTML.includes("w6%3Ap1"), true, "pane present in sidebar before detail close");

  fetchCalls.length = 0;
  confirmCalls.length = 0;
  const detailCloseBtn = {
    dataset: { act: "close" },
    closest(sel) { return sel === "[data-act]" ? this : null; },
  };
  doc.dispatch("click", { target: detailCloseBtn, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), closeOf(detailPane));
  assert.ok(confirmCalls[0].includes("关闭会话"), "detail close confirmation uses intuitive zh copy: " + confirmCalls[0]);
  assert.equal(T.getLocalState().agents.length, 0, "#detail close must clean localState (no phantom leftover)");
  assert.equal(T.getState().agents.length, 0, "#detail close must clean state");
  assert.equal(getEl("#live-list").innerHTML.includes("w6%3Ap1"), false, "#detail close must call renderSide() immediately");
  assert.equal(ctx.location.hash, "#/calico", "#detail close navigates back to #/calico");

  // [data-act="archive"] closes a personal session's pane and archives it, in one command.
  T.setLocalState({ ok: true, agents: [{ ...detailPane, session: "native-6" }], shells: [], machines: oneMachine });
  ctx.location.hash = "#/p/w6%3Ap1";
  T.setView("pane", "w6:p1");
  T.renderSide();
  fetchCalls.length = confirmCalls.length = 0;
  doc.dispatch("click", { target: { dataset: { act: "archive" }, closest(sel) { return sel === "[data-act]" ? this : null; } }, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), [closeOf(detailPane)[0], { ...closeOf(detailPane)[1], input: { archive: true } }]);
  assert.ok(confirmCalls[0].includes("关闭并归档会话"), confirmCalls[0]);
  assert.equal(T.getLocalState().agents.length, 0);

  // Fullscreen #detail [data-act="close"] on a managed worker stops its run
  const detailWorker = { pane_id: "w8:p1", workspace_id: "w8", terminal_id: "t8", sid: "s8", binding: "b8", name: "wk-detail", kind: "codex", status: "done", is_agent: true, cwd: "/tmp/d8", created_at: ts };
  const detailRun = { id: "wid-detail", worker_run: "6.2.1764748800000000", name: "wk-detail", kind: "codex", pane_id: "w8:p1", workspace_id: "w8", status: "done", created_at: ts, ended: false };
  T.setLocalState({ ok: true, agents: [detailWorker], shells: [], machines: oneMachine });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: [detailRun],
  });
  ctx.location.hash = "#/p/w8%3Ap1";
  T.setView("pane", "w8:p1");
  T.renderSide();
  fetchCalls.length = 0;
  doc.dispatch("click", { target: detailCloseBtn, button: 0 });
  await flush();
  assert.equal(closeCalls().length, 1);
  assert.deepEqual(cmdOf(closeCalls()[0]), stopOf(detailRun), "fullscreen #detail close on managed worker stops its run");
  assert.equal(T.getLocalState().agents.length, 0, "localState cleaned for detail managed worker close");
  assert.equal(T.getSup().workers[0].ended, true, "sup.workers updated for detail managed worker close");
  assert.equal(getEl("#live-list").innerHTML.includes("w8%3Ap1"), false, "sidebar updated immediately");

  // ── 5) English i18n parity ──
  ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
  const enPane = { pane_id: "w7:p1", workspace_id: "w7", name: "codex-en", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/e", created_at: ts };
  T.setLocalState({ ok: true, agents: [enPane], shells: [], machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
  T.setView("calico", null);
  T.renderSide();
  const enRow = rowOf(getEl("#live-list").innerHTML, "w7:p1");
  assert.ok(!enRow.includes("item-close-btn"), "EN sidebar row omits inline close button: " + enRow);
  T.openWorkerDrawer({ paneId: "w7:p1" });
  assert.equal(getEl("#wd-mp-stop").hidden, false, "EN worker drawer overflow menu exposes stop/close action");
  assert.equal(getEl("#wd-mp-stop-label").textContent, "Close session");
  T.closeWorkerDrawer({ immediate: true });

  console.log("ALL_SESSION_CLOSE_AND_IDLE_HERD_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("session close & idle herd VM contract failed: %v\n%s", err, string(out))
	}
	t.Logf("session close contract output:\n%s", string(out))
}
