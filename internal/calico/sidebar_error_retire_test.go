package calico

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestSidebarErrorWorkerRetire locks the sidebar retry/error behavior for Hub workers:
//   - auto-retrying workers ("retrying") stay in 喵小弟 with a retrying dot,
//     never leaking raw English errors, and stay calm in
//     the collapsed icon rail — while clicking into the Worker drawer exposes
//     full retry count & unclipped error diagnostics;
//   - terminal failed workers ("error", e.g. retries exhausted or non-retryable)
//     stay surfaced in 喵小弟 (red dot, full error in the tooltip) and the icon
//     rail while the Hub keeps worker_group "active";
//   - once the Hub moves them to "recent" (seen or superseded), or markPaneSeen
//     does so optimistically, terminal error workers retire into 下班喵 as full
//     rows (danger badge, concise localized prompt carrying the retry count)
//     where scoped CSS calms them; an open drawer/pane keeps the row in 喵小弟
//     until it closes.
func TestSidebarErrorWorkerRetire(t *testing.T) {
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();

function makeClassList() {
  const set = new Set();
  return {
    add(...cs) { cs.forEach((c) => { if (c) set.add(c); }); },
    remove(...cs) { cs.forEach((c) => set.delete(c)); },
    toggle(c, force) {
      const on = force === undefined ? !set.has(c) : !!force;
      if (on) set.add(c); else set.delete(c);
      return on;
    },
    contains(c) { return set.has(c); },
    toString() { return [...set].join(" "); },
  };
}
function makeEl(id, tag = "DIV") {
  const attrs = new Map();
  const styles = new Map();
  let _html = "";
  let _text = "";
  const cl = makeClassList();
  const el = {
    id, tagName: tag, localName: tag.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, checked: false, open: true, inert: false, tabIndex: 0,
    value: "", title: "", href: "",
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get className() { return cl.toString(); },
    set className(v) {
      for (const c of cl.toString().split(/\s+/).filter(Boolean)) cl.remove(c);
      for (const c of String(v || "").split(/\s+/).filter(Boolean)) cl.add(c);
    },
    style: {
      transform: "", opacity: "", transition: "", top: "", left: "", right: "", width: "", height: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: cl, children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener() {}, removeEventListener() {},
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, force) { const on = force === undefined ? !attrs.has(k) : !!force; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains(n) { return n === el || el.children.includes(n); },
    append(...ns) { for (const n of ns) if (n) { n.parentNode = el; el.children.push(n); } },
    appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() { if (el.parentNode) el.parentNode.children = el.parentNode.children.filter((x) => x !== el); },
    after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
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
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
for (const hid of ["#super-search", "#file-view", "#thread-drawer", "#worker-drawer", "#worker-scrim", "#calico-head-pop"]) getEl(hid).hidden = true;

const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  activeElement: null,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState(_, __, u) { if (typeof u === "string" && u.startsWith("#")) ctx.location.hash = u; }, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "err-retire-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, settings: {}, hooks: [], plugins: [], entries: [] }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__T = {",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setExt: (e) => { ext = e; },",
  "    setView: (v, cur) => { view = v; current = cur === undefined ? null : cur; },",
  "    renderSide,",
  "    markPaneSeen,",
  "    openWorkerDrawer,",
  "    closeWorkerDrawer,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__T;
const I = ctx.CalicoI18n;

const hrefIds = (html) => [...String(html || "").matchAll(/href="#\/[pxh]\/([^"]+)"/g)].map((m) => decodeURIComponent(m[1]));
const rowOf = (html, pane) => String(html || "").match(new RegExp("<li[^>]*>(?:(?!</li>)[\\s\\S])*" + pane.replace(":", "%3A") + "(?:(?!</li>)[\\s\\S])*</li>"))?.[0] || "";

const base = Date.parse("2026-12-05T10:00:00Z");
const ts = (min) => new Date(base + min * 60000).toISOString();
const ERR = "exceeded retry limit, last status: 429 Too Many Requests";

// Deliberate mixed snapshot: /api/state still has the idle pane the Hub hid, /api/super already reports the error.
const errAgent = { pane_id: "w2:p1", name: "wk-err", kind: "codex", status: "idle", display_status: "idle", is_agent: true, cwd: "/tmp/api", created_at: ts(10), topic: "issue token", worker_group: "hidden" };
const errWorker = { name: "wk-err", kind: "codex", pane_id: "w2:p1", status: "error", ended: false, created_at: ts(10), topic: "issue token", last_error: ERR, retry_count: 3, task: "issue write token" };
const errNoRetryAgent = { pane_id: "w4:p1", name: "wk-err-0", kind: "claude", status: "error", is_agent: true, cwd: "/tmp/api", created_at: ts(9), topic: "check auth", worker_group: "active" };
const errNoRetryWorker = { name: "wk-err-0", kind: "claude", pane_id: "w4:p1", status: "error", ended: false, created_at: ts(9), topic: "check auth", last_error: "401 Unauthorized", retry_count: 0, task: "verify account" };
const routerAgent = { pane_id: "w1:p1", name: "calico", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/router" };
const machines = [{ id: "", name: "devbox", local: true, online: true }];

const render = (agents, workers) => {
  T.setState({ ok: true, agents, shells: [], machines });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers });
  T.setExt([]);
  T.renderSide();
  return { workers: getEl("#worker-list").innerHTML, live: getEl("#live-list").innerHTML, recent: getEl("#recent-list").innerHTML, rail: getEl("#rail-live").innerHTML };
};

// ── 1) Unread terminal error workers stay surfaced in 喵小弟 & icon rail ──
let r = render([routerAgent, errAgent, errNoRetryAgent], [errWorker, errNoRetryWorker]);
assert.deepEqual(hrefIds(r.workers), ["w2:p1", "w4:p1"], "unread terminal error workers surface in 喵小弟");
assert.deepEqual(hrefIds(r.live), [], "Hub workers are not listed under 上班喵");
assert.deepEqual(hrefIds(r.rail), ["w2:p1", "w4:p1"], "unread terminal error workers surface in collapsed icon rail");
assert.deepEqual(hrefIds(r.recent), [], "unread terminal error workers are not buried under 下班喵");

const workerErrRow = rowOf(r.workers, "w2:p1");
assert.ok(workerErrRow.includes('data-worker-status="error"') && workerErrRow.includes('class="dot error"'), "terminal error row keeps the red status dot: " + workerErrRow);
assert.ok(workerErrRow.includes('>issue token</span>') && workerErrRow.includes('data-open-worker="wk-err"'), "the task title opens the original worker: " + workerErrRow);
assert.ok(workerErrRow.includes('title="issue token (wk-err) · 出错：' + ERR + '"'), "row tooltip preserves full name, status and last_error: " + workerErrRow);
assert.ok(r.rail.includes("sr-agent is-error") && r.rail.includes("sr-dot error"), "collapsed icon rail highlights unread terminal error");

// ── 2) Auto-retrying worker: chat-link retrying cue in 喵小弟, calm in the icon rail, never a raw English error ──
const retryAgent = { ...errAgent, pane_id: "w3:p1", name: "wk-retry", status: "retrying", display_status: "retrying", created_at: ts(11), topic: "issue token", worker_group: "active" };
const retryWorker = { ...errWorker, name: "wk-retry", pane_id: "w3:p1", status: "retrying", retry_count: 1, created_at: ts(11), task: "issue write token" };
r = render([routerAgent, retryAgent], [retryWorker]);
T.markPaneSeen("w3:p1");
T.renderSide();
assert.deepEqual(hrefIds(getEl("#worker-list").innerHTML), ["w3:p1"], "retrying worker stays in 喵小弟");
assert.deepEqual(hrefIds(getEl("#rail-live").innerHTML), ["w3:p1"], "retrying worker stays in icon rail");

const retryRow = rowOf(getEl("#worker-list").innerHTML, "w3:p1");
assert.ok(retryRow.includes('data-worker-status="retrying"') && retryRow.includes('class="dot retrying"'), "retrying row keeps the retrying cue: " + retryRow);
assert.ok(!retryRow.includes(ERR), "retrying row must not leak raw English error in its tooltip: " + retryRow);

const retryRail = getEl("#rail-live").innerHTML;
assert.ok(!retryRail.includes("is-retrying") && !retryRail.includes("sr-dot retrying") && !retryRail.includes(ERR), "collapsed icon rail keeps retrying worker completely calm: " + retryRail);
assert.ok(retryRail.includes('class="sr-dot working"'), "collapsed icon rail uses monochrome running dot for retrying worker: " + retryRail);

// Opening Worker drawer on retrying worker reveals full retry count & unclipped error diagnostics
T.openWorkerDrawer({ worker: "wk-retry", immediate: true });
assert.ok(getEl("#wd-status").innerHTML.includes("重试中（第 1 次）"), "worker drawer header shows retrying status & attempt count: " + getEl("#wd-status").innerHTML);
assert.equal(getEl("#wd-err-banner").hidden, false, "worker drawer diagnostic banner opens for retrying worker");
assert.ok(getEl("#wd-err-banner").classList.contains("is-retrying"), "diagnostic banner uses retrying tone");
assert.ok(getEl("#wd-err-banner").innerHTML.includes("第 1 次尝试") && getEl("#wd-err-banner").innerHTML.includes(ERR), "diagnostic banner preserves full retry count & unclipped error: " + getEl("#wd-err-banner").innerHTML);
T.closeWorkerDrawer({ immediate: true });
assert.equal(getEl("#wd-err-banner").hidden, true, "diagnostic banner hides on drawer close");

// ── 3) Read / superseded terminal error retires cleanly to 下班喵 (stays in 喵小弟 while open) ──
r = render([routerAgent, errAgent], [errWorker]);
assert.deepEqual(hrefIds(r.workers), ["w2:p1"], "unread error stays in 喵小弟");
T.openWorkerDrawer({ worker: "wk-err", immediate: true });
assert.ok(getEl("#wd-status").innerHTML.includes("出错（已重试 3 次）"), "worker drawer header shows error status & retry count: " + getEl("#wd-status").innerHTML);
assert.equal(getEl("#wd-err-banner").hidden, false, "worker drawer diagnostic banner opens for terminal error worker");
assert.ok(getEl("#wd-err-banner").classList.contains("is-error") && getEl("#wd-err-banner").innerHTML.includes("共重试 3 次") && getEl("#wd-err-banner").innerHTML.includes(ERR), "error diagnostic banner shows exhausted retry count & full error: " + getEl("#wd-err-banner").innerHTML);
T.renderSide();
assert.ok(hrefIds(getEl("#worker-list").innerHTML).includes("w2:p1"), "error worker stays in 喵小弟 while its drawer is open");
T.closeWorkerDrawer({ immediate: true });
T.renderSide();
assert.ok(!hrefIds(getEl("#worker-list").innerHTML).includes("w2:p1"), "read error worker retires cleanly out of 喵小弟 after drawer closes");
assert.equal(getEl("#worker-group").hidden, true, "喵小弟 hides entirely once its last worker retires");
assert.ok(hrefIds(getEl("#recent-list").innerHTML).includes("w2:p1"), "read error worker remains reviewable under 下班喵 after drawer closes");

const errRow = rowOf(getEl("#recent-list").innerHTML, "w2:p1");
assert.ok(errRow.includes("is-error"), "retired error row carries is-error class: " + errRow);
assert.ok(errRow.includes("item-st-badge is-error"), "retired error row shows error status badge: " + errRow);
assert.ok(errRow.includes('class="dot error"'), "retired error row keeps red dot indicator: " + errRow);
assert.ok(errRow.includes('<span class="sub-danger">已重试 3 次仍失败，点开查看</span>'), "exhausted error shows concise retry-exhausted cue without dumping raw English stack in subline: " + errRow);
assert.ok(errRow.includes('title="' + ERR + '"'), "subline tooltip preserves full last_error: " + errRow);

// Open pane also keeps a read error worker visible in 喵小弟 until navigated away
T.setView("pane", "w2:p1");
T.renderSide();
assert.ok(hrefIds(getEl("#worker-list").innerHTML).includes("w2:p1"), "currently open error pane stays in 喵小弟");
assert.equal(getEl("#worker-group").hidden, false, "喵小弟 reappears for the open pane");
assert.ok(!hrefIds(getEl("#recent-list").innerHTML).includes("w2:p1"), "currently open error pane is not duplicated under 下班喵");
T.setView("calico", null);
T.renderSide();

// Retired zero-retry error keeps the concise interrupted cue (ZH + EN), and EN keeps the retry count.
const retiredNoRetry = { ...errNoRetryAgent, worker_group: "recent" };
r = render([routerAgent, retiredNoRetry], [errNoRetryWorker]);
assert.ok(rowOf(r.recent, "w4:p1").includes('<span class="sub-danger">已中断，点开查看</span>'), "zero-retry fatal error uses concise interrupted cue: " + r.recent);
I.setLang("en");
r = render([routerAgent, { ...errAgent, worker_group: "recent" }, retiredNoRetry], [errWorker, errNoRetryWorker]);
assert.ok(rowOf(r.recent, "w2:p1").includes(">Failed after 3 retries · click to view</span>"), "EN exhausted error subline shows retry count");
assert.ok(rowOf(r.recent, "w4:p1").includes(">Interrupted · click to view</span>"), "EN zero-retry error subline shows interrupted prompt");
I.setLang("zh");

// Unread error the Hub marked superseded ("recent") retires immediately once the relay takes over
const freshErrAgent = { pane_id: "w5:p1", name: "wk-err-old", kind: "codex", status: "error", is_agent: true, cwd: "/tmp/api", created_at: ts(10), topic: "relay task", worker_group: "recent" };
const freshErrWorker = { name: "wk-err-old", kind: "codex", pane_id: "w5:p1", status: "error", ended: false, created_at: ts(10), topic: "relay task", last_error: ERR, retry_count: 2 };
const relayAgent = { pane_id: "w6:p1", name: "wk-relay-new", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/api", created_at: ts(12), topic: "relay task", worker_group: "active" };
const relayWorker = { name: "wk-relay-new", kind: "claude", pane_id: "w6:p1", status: "working", ended: false, created_at: ts(12), topic: "relay task" };
r = render([routerAgent, freshErrAgent, relayAgent], [freshErrWorker, relayWorker]);
assert.deepEqual(hrefIds(r.workers), ["w6:p1"], "superseded same-topic error retires immediately when relay worker takes over");
assert.ok(hrefIds(r.recent).includes("w5:p1"), "superseded error stays reviewable under 下班喵");

// ── 4) CSS contracts ──
{
  const name = "web/app.css", css = cssSrc;
  assert.ok(!/\.item\.is-retrying\s*\{/.test(css), name + ": .item.is-retrying amber row wash must be removed");
  assert.ok(!/\.item \.name \.item-st-badge\.is-retrying\s*\{/.test(css), name + ": .item-st-badge.is-retrying amber badge must be removed");
  assert.ok(!/\.sr-agent\.is-retrying\s*\{/.test(css), name + ": .sr-agent.is-retrying amber rail wash must be removed");
  const errPlanA = css.match(/\.side\.is-plan-a \.item\.is-error\s*\{([^}]*)\}/);
  const errPlanARecent = css.match(/\.side\.is-plan-a #recent-list \.item\.is-error\s*\{([^}]*)\}/);
  const errBadge = css.match(/\.item \.name \.item-st-badge\.is-error\s*\{([^}]*)\}/);
  assert.ok(errPlanA && errPlanA[1].includes("var(--danger-soft)"), name + ": active .side.is-plan-a .item.is-error must highlight with --danger-soft");
  assert.ok(errPlanARecent && errPlanARecent[1].includes("background: transparent"), name + ": retired #recent-list .item.is-error must calm back to transparent");
  assert.ok(errBadge && errBadge[1].includes("var(--danger)"), name + ": active .item-st-badge.is-error must use --danger");
  assert.ok(css.includes(".wd-err-banner.is-retrying") && css.includes(".wd-err-banner.is-error"), name + ": worker drawer diagnostic banner must style retrying and error states");
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("side.errExhaustedSub") && src.includes("syncWdErrBanner"), name + ": calm retrying & prominent error handling");
  assert.ok(src.includes("worker_group") && !/\b(addTopicTakeoverCandidate|shouldRetireReadDoneWorker|shouldRetireErrorWorker|ERR_TAKEOVER_STATUS)\b/.test(src), name + ": sidebar trusts the Hub worker_group instead of client-side retire/takeover helpers");
}

console.log("OK: auto-retrying stays calm in sidebar while terminal errors escalate until read/superseded, with full drawer diagnostics");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("sidebar error worker retire test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}

// TestSuperSpawnAutoStopsSameTopicErrorWorkers verifies that when the router
// spawns a new relay worker on the same normalized topic, lingering terminal
// "error" workers on that topic are deterministically auto-stopped while
// unrelated topics, non-error workers, untagged spawns, non-router spawns, and
// failed spawns are left untouched.
func TestSuperSpawnAutoStopsSameTopicErrorWorkers(t *testing.T) {
	t.Parallel()
	now := time.Now()

	t.Run("stops_same_normalized_topic_error_workers_only", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{
				{name: "wk-err-1", paneID: "ws-err-1:p1", wsID: "ws-err-1", kind: "codex", status: "idle", cwd: "/tmp/repo"},
				{name: "wk-err-2", paneID: "ws-err-2:p1", wsID: "ws-err-2", kind: "codex", status: "idle", cwd: "/tmp/repo"},
				{name: "wk-other-topic", paneID: "ws-other:p1", wsID: "ws-other", kind: "codex", status: "idle", cwd: "/tmp/repo"},
				{name: "wk-retrying", paneID: "ws-retry:p1", wsID: "ws-retry", kind: "codex", status: "idle", cwd: "/tmp/repo"},
				{name: "wk-working", paneID: "ws-work:p1", wsID: "ws-work", kind: "claude", status: "working", cwd: "/tmp/repo"},
			},
		}
		srv, sp := newLivenessTestEnv(t, mock)
		sp.mu.Lock()
		sp.st.Workers["wk-err-1"] = &Worker{
			Name: "wk-err-1", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-err-1:p1", WorkspaceID: "ws-err-1", Topic: "Write Token",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute),
			Status: "error", LastError: "exceeded retry limit, last status: 429 Too Many Requests",
		}
		sp.st.Workers["wk-err-2"] = &Worker{
			Name: "wk-err-2", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-err-2:p1", WorkspaceID: "ws-err-2", Topic: "  write   token ",
			CreatedBy: routerName, CreatedAt: now.Add(-3 * time.Minute),
			Status: "error", LastError: "API Error: 503",
		}
		sp.st.Workers["wk-other-topic"] = &Worker{
			Name: "wk-other-topic", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-other:p1", WorkspaceID: "ws-other", Topic: "Other Topic",
			CreatedBy: routerName, CreatedAt: now.Add(-4 * time.Minute),
			Status: "error", LastError: "API Error: 503",
		}
		sp.st.Workers["wk-retrying"] = &Worker{
			Name: "wk-retrying", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-retry:p1", WorkspaceID: "ws-retry", Topic: "write token",
			CreatedBy: routerName, CreatedAt: now.Add(-2 * time.Minute),
			Status: "retrying", LastError: "429 Too Many Requests",
		}
		sp.st.Workers["wk-working"] = &Worker{
			Name: "wk-working", Kind: "claude", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-work:p1", WorkspaceID: "ws-work", Topic: "write token",
			CreatedBy: routerName, CreatedAt: now.Add(-1 * time.Minute),
			Status: "working",
		}
		sp.mu.Unlock()

		rec := callSuperSpawn(t, srv, map[string]any{
			"name":  "wk-relay",
			"kind":  "claude",
			"cwd":   srv.home,
			"task":  "take over write token implementation",
			"topic": "  WRITE   token  ",
		})
		if rec.Code != 202 {
			t.Fatalf("relay superSpawn status=%d body=%s, want 202", rec.Code, rec.Body.String())
		}

		// Cleanup now runs asynchronously after the spawn is acknowledged and its
		// brief delivered, so wait for it instead of assuming it finished inline.
		waitUntil(t, 5*time.Second, "superseded same-topic error workers auto-stopped", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			for _, name := range []string{"wk-err-1", "wk-err-2"} {
				w := sp.st.Workers[name]
				if w == nil || !w.Stopped || !w.Ended || w.Status != "gone" || w.PaneID != "" || w.WorkspaceID != "" {
					return false
				}
			}
			return true
		})

		sp.mu.Lock()
		for _, stoppedName := range []string{"wk-err-1", "wk-err-2"} {
			w := sp.st.Workers[stoppedName]
			if !w.Stopped || !w.Ended || w.Status != "gone" || w.PaneID != "" || w.WorkspaceID != "" {
				sp.mu.Unlock()
				t.Fatalf("old same-topic error worker %s must be auto-stopped, got %+v", stoppedName, w)
			}
		}
		for _, keptName := range []string{"wk-other-topic", "wk-retrying", "wk-working", "wk-relay"} {
			w := sp.st.Workers[keptName]
			if w == nil || w.Stopped || w.Ended {
				sp.mu.Unlock()
				t.Fatalf("worker %s must remain untouched, got %+v", keptName, w)
			}
		}
		sp.mu.Unlock()

		mock.mu.Lock()
		closed := append([]string(nil), mock.closedWS...)
		mock.mu.Unlock()
		if !slices.Contains(closed, "ws-err-1") || !slices.Contains(closed, "ws-err-2") {
			t.Fatalf("expected ws-err-1 and ws-err-2 closed via workspace.close, got %v", closed)
		}
		for _, keptWS := range []string{"ws-other", "ws-retry", "ws-work"} {
			if slices.Contains(closed, keptWS) {
				t.Fatalf("unexpected workspace.close for %s: %v", keptWS, closed)
			}
		}
	})

	t.Run("guards_untagged_failed_and_non_router_spawns", func(t *testing.T) {
		t.Parallel()
		failStart := false
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{
				{name: "wk-untagged-err", paneID: "ws-u:p1", wsID: "ws-u", kind: "codex", status: "idle", cwd: "/tmp/repo"},
				{name: "wk-topic-err", paneID: "ws-t:p1", wsID: "ws-t", kind: "codex", status: "idle", cwd: "/tmp/repo"},
			},
			onAgentStart: func(m *livenessMockHerdr, params map[string]any) (any, error) {
				if failStart {
					// Non-HerdrError breaks out of startAgentWithAnchor's retry loop
					// immediately, so the spawn handler can report the 502 within its
					// wait window (a retryable HerdrError would keep retrying past it).
					return nil, fmt.Errorf("boom")
				}
				pid, _ := params["pane_id"].(string)
				name, _ := params["name"].(string)
				kind, _ := params["kind"].(string)
				m.mu.Lock()
				for i := range m.panes {
					if m.panes[i].paneID == pid {
						m.panes[i].name = name
						m.panes[i].kind = kind
						m.panes[i].status = "idle"
					}
				}
				m.mu.Unlock()
				return map[string]any{"ok": true}, nil
			},
		}
		srv, sp := newLivenessTestEnv(t, mock)
		sp.mu.Lock()
		sp.st.Workers["wk-untagged-err"] = &Worker{
			Name: "wk-untagged-err", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-u:p1", WorkspaceID: "ws-u", Topic: "",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "error", LastError: "boom",
		}
		sp.st.Workers["wk-topic-err"] = &Worker{
			Name: "wk-topic-err", Kind: "codex", Cwd: srv.home, Thread: mainThread,
			PaneID: "ws-t:p1", WorkspaceID: "ws-t", Topic: "deploy fix",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "error", LastError: "boom",
		}
		sp.mu.Unlock()

		// 1) Untagged spawn must NOT stop untagged error worker.
		rec1 := callSuperSpawn(t, srv, map[string]any{
			"name": "wk-untagged-new", "kind": "claude", "cwd": srv.home, "task": "unrelated task",
		})
		if rec1.Code != 202 {
			t.Fatalf("untagged spawn status=%d body=%s", rec1.Code, rec1.Body.String())
		}

		// 2) Non-router spawn on same topic must NOT stop router's error worker.
		rec2 := callSuperSpawn(t, srv, map[string]any{
			"name": "wk-sub", "kind": "claude", "cwd": srv.home, "task": "helper", "topic": "deploy fix", "by": "helper-owner",
		})
		if rec2.Code != 202 {
			t.Fatalf("non-router spawn status=%d body=%s", rec2.Code, rec2.Body.String())
		}

		// 3) Failed router spawn on same topic must NOT stop the old error worker.
		failStart = true
		rec3 := callSuperSpawn(t, srv, map[string]any{
			"name": "wk-relay-fail", "kind": "claude", "cwd": srv.home, "task": "retry deploy fix", "topic": "deploy fix",
		})
		if rec3.Code != 502 {
			t.Fatalf("failed relay spawn status=%d body=%s, want 502", rec3.Code, rec3.Body.String())
		}

		sp.mu.Lock()
		for _, name := range []string{"wk-untagged-err", "wk-topic-err"} {
			w := sp.st.Workers[name]
			if w.Stopped || w.Ended || w.Status != "error" {
				sp.mu.Unlock()
				t.Fatalf("guard violated: worker %s should still be untouched error, got %+v", name, w)
			}
		}
		sp.mu.Unlock()
	})
}
