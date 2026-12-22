package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSidebarPlanAContract locks the #t16992 Plan A (restrained sidebar
// refinement) contracts:
//   - static markup/CSS/i18n anchors for the five mandated changes;
//   - the unified 工作中 three-state herd (blocked pinned + amber cue,
//     fresh done = unread-done, viewed done = read-done) with persisted
//     per-pane signatures;
//   - Recent default 3 rows + expand/collapse + extAll localStorage persistence
//     across a fresh VM context (simulating reload);
//   - the noun-led footer device label in zh/en with structured spans;
//   - zh/en runtime parity for every new copy key.
func TestSidebarPlanAContract(t *testing.T) {
	requireNode(t)
	root := filepath.Join("..", "..")
	readRepo := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	indexHTML := readRepo(filepath.Join("web", "index.html"))
	appCSS := readRepo(filepath.Join("web", "app.css"))
	i18nJS := readRepo(filepath.Join("web", "i18n.js"))

	mustContain := func(haystack, needle, what string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("Plan A static contract: %s missing %q", what, needle)
		}
	}
	mustNotContain := func(haystack, needle, what string) {
		t.Helper()
		if strings.Contains(haystack, needle) {
			t.Errorf("Plan A static contract: %s must not contain %q", what, needle)
		}
	}

	// ── (a) Top hierarchy + slim 自动化 entry: functional ids/href preserved ──
	mustContain(indexHTML, `class="side is-plan-a"`, "aside carries is-plan-a scope")
	mustContain(indexHTML, `class="nav-item nav-calico" id="nav-calico"`, "C-position Calico entry keeps id AND the nav-calico class hook the 600-weight rule matches")
	mustContain(indexHTML, `id="nav-calico"`, "C-position Calico entry id preserved")
	mustContain(indexHTML, `class="nav-item nav-auto-slim" id="nav-auto" href="#/auto"`, "自动化 keeps original slot/id/href with slim class")
	mustContain(indexHTML, `class="nav-ico-lite"`, "slim auto icon box")
	mustContain(indexHTML, `class="auto-meta" id="nav-auto-sub"`, "compact auto meta slot keeps #nav-auto-sub")
	mustContain(indexHTML, `id="nav-int-err"`, "integration error pill id preserved")
	mustContain(indexHTML, `id="nav-queue"`, "queue pill id preserved")
	mustContain(indexHTML, `id="rail-auto"`, "collapsed rail auto entry preserved")
	mustContain(indexHTML, `id="rail-auto-dot"`, "rail auto error dot preserved")
	mustContain(appCSS, `.side.is-plan-a .nav-calico .name`, "Calico name weight rule scoped")
	mustContain(appCSS, `font-weight: 600`, "Calico name strengthened to 600")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim`, "slim auto entry CSS")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .nav-ico-lite`, "lite icon box CSS")
	mustContain(appCSS, `.side.is-plan-a .nav-auto-slim .auto-meta`, "compact auto meta CSS")

	// ── (b) Herd three-state markup/CSS; legacy attention section removed ──
	mustContain(indexHTML, `id="live-list"`, "unified live list")
	mustNotContain(indexHTML, `id="attention"`, "legacy #attention element removed")
	mustNotContain(indexHTML, `attention-group`, "legacy #attention-group section removed")
	mustContain(appCSS, `.side.is-plan-a .item.is-blocked::before`, "blocked amber micro-bar")
	mustContain(appCSS, `var(--attn-soft)`, "blocked soft amber background token")
	mustContain(appCSS, `.side.is-plan-a .sub-attn`, "blocked cue style")
	mustContain(appCSS, `.side.is-plan-a .item.is-unread`, "done-unread row style")
	mustContain(appCSS, `.dot.unread-done`, "unread-done solid halo dot")
	mustContain(appCSS, `.side.is-plan-a .sub-done-cue`, "done-unread cue style")
	mustContain(appCSS, `.side.is-plan-a .item.is-read-done`, "read-done row style")
	mustContain(appCSS, `.dot.read-done`, "read-done hollow ring dot")

	// ── (c) Recent 3-limit + expand button contract ──
	mustContain(indexHTML, `id="recent-list"`, "recent list")
	mustContain(scriptAppSource(t, root), `RECENT_PLAN_A_N = 3`, "Recent default page size pinned to 3")
	mustContain(scriptAppSource(t, root), `data-act="recent-expand"`, "recent expand action rendered")
	mustContain(scriptAppSource(t, root), `"extAll"`, "expand choice reuses persisted extAll key")
	mustContain(scriptAppSource(t, root), `markPaneSeen`, "server-backed pane seen helper")
	mustContain(scriptAppSource(t, root), `/api/seen`, "server pane seen endpoint")
	mustNotContain(scriptAppSource(t, root), `planAHerdSeen`, "legacy localStorage herd seen store removed")

	// ── (d) Footer device entry: structured noun-led label + 0-height guards ──
	mustContain(indexHTML, `id="nav-devices"`, "footer device link id kept")
	mustContain(indexHTML, `id="herdr-status"`, "herdr-status id kept for hooks/tests")
	mustContain(indexHTML, `<span class="foot-dev-noun" data-i18n="side.devNoun">设备</span>`, "structured device noun span")
	mustContain(indexHTML, `<span class="foot-dev-sep" aria-hidden="true">·</span>`, "structured separator span")
	mustContain(indexHTML, `<span class="foot-dev-cnt" id="herdr-dev-cnt">本机在线</span>`, "structured device count span with id")
	mustContain(indexHTML, `id="rail-devices"`, "collapsed rail device entry kept")
	mustContain(appCSS, `.side.is-plan-a .foot-status-lbl`, "footer label compact style")
	mustContain(appCSS, `.side.is-plan-a .foot-dev-noun`, "footer noun style")
	mustContain(appCSS, `.side.is-plan-a .foot-dev-sep`, "footer separator style")
	mustContain(appCSS, `.side.is-plan-a .foot-dev-cnt`, "footer count style")
	// Height budget: the base footer row guards (32px desktop / 44px mobile)
	// must remain untouched; the Plan A footer rules only tune typography/gaps.
	mustContain(appCSS, `min-block-size: 32px`, "desktop foot-status 32px min-height guard retained")
	mustContain(appCSS, `min-block-size: 44px`, "mobile foot-status 44px min-height guard retained")
	planAMarker := "Plan A — restrained sidebar refinement"
	if idx := strings.LastIndex(appCSS, planAMarker); idx >= 0 {
		// The Plan A block must not introduce a fixed height on footer rules:
		// the 32px/44px base min-block guards carry the zero-height-gain budget.
		for _, line := range strings.Split(appCSS[idx:], "\n") {
			if strings.Contains(line, "foot-status") && strings.Contains(line, "height:") {
				t.Errorf("Plan A CSS must not add fixed height to footer rules: %s", strings.TrimSpace(line))
			}
		}
	} else {
		t.Errorf("Plan A static contract: CSS block marker %q not found", planAMarker)
	}

	// ── (e) All 11 new copy keys exist in BOTH dictionaries ──
	planAKeys := []string{
		"side.devNoun", "side.devLocalOnline", "side.devNOnline", "side.devOffline",
		"side.liveBlockedCount", "side.recentExpandMore", "side.recentCollapseExtra",
		"side.herdBlockedCue", "side.herdDoneUnreadCue", "side.herdDoneUnreadTip",
		"side.herdReadDoneTip",
	}
	for _, k := range planAKeys {
		if n := strings.Count(i18nJS, `"`+k+`":`); n < 2 {
			t.Errorf("i18n key %s must be defined in both D.zh and D.en (found %d)", k, n)
		}
	}

	// ── (f) Runtime VM behavioral contract ──
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps the boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeEl(id) {
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev) {
      ev = ev || {};
      const e = { type, target: el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath() { return [el]; } };
      for (const k of Object.keys(ev)) e[k] = ev[k];
      for (const fn of (listeners.get(type) || []).slice()) fn(e);
      return e;
    },
    requestSubmit() { el.dispatch("submit", {}); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

function buildEnv(sharedStorage) {
  const storage = sharedStorage || new Map();
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) { const el = makeEl(sel); el.parentElement = makeEl(sel + ":parent"); bySel.set(sel, el); }
    return bySel.get(sel);
  }
  const doc = {
    documentElement: makeEl("html"), body: makeEl("body"),
    hidden: false, hasFocus() { return true; },
    createElement(tag) { return makeEl(tag); },
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) { return sel === "dialog[open]" ? null : getEl(sel); },
    querySelectorAll() { return []; },
    addEventListener() {}, removeEventListener() {},
  };
  const seenCalls = [];
  const ctx = {
    console: { log() { console.log.apply(console, arguments); }, info() {}, warn() { console.warn.apply(console, arguments); }, error() { console.error.apply(console, arguments); } },
    document: doc, window: null, globalThis: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
    localStorage: {
      getItem(k) { return storage.has(k) ? storage.get(k) : null; },
      setItem(k, v) { storage.set(k, String(v)); },
      removeItem(k) { storage.delete(k); },
    },
    matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    CSS: { escape(s) { return String(s); }, supports() { return true; } },
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID() { return "plan-a-uuid-" + storage.size; } },
    performance: { now() { return 1000; } },
    requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
    cancelAnimationFrame() {},
    setTimeout() { return 0; }, clearTimeout() {},
    setInterval() { return 0; }, clearInterval() {},
    queueMicrotask,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event, CustomEvent,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle() { return { getPropertyValue() { return ""; } }; },
    getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
    fetch: async (url, init) => {
      seenCalls.push({ url: String(url || ""), body: init?.body ? JSON.parse(init.body) : null });
      return { ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const expose = "  globalThis.__planA = { setState: (s) => { state = s; }, setSup: (s) => { sup = normSup(s); }, setExt: (e) => { ext = e; }, setHist: (h) => { hist = h || []; }, setView: (v) => { view = v; }, route, renderSide, herdStateOf, markPaneSeen, RECENT_PLAN_A_N };\n})();";
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  return { ctx, getEl, storage, seenCalls, T: ctx.__planA };
}

const env = buildEnv();
const T = env.T, getEl = env.getEl, storage = env.storage;

const hrefIds = (html) => Array.from(String(html || "").matchAll(/href="#\/[pxh]\/([^"]+)"/g)).map((m) => decodeURIComponent(m[1]));
function rowOf(html, id) {
  const enc = encodeURIComponent(id);
  const re = new RegExp("<li[^>]*>(?:(?!</li>)[\\s\\S])*" + enc + "(?:(?!</li>)[\\s\\S])*</li>");
  return String(html || "").match(re)?.[0] || "";
}
// The card anchor carries the full token class list (e.g. "item has-sum is-blocked"),
// so state classes must be matched as whitespace-delimited tokens, not substrings.
function rowHasClass(row, cls) {
  const m = String(row || "").match(/<a class="([^"]*)"/);
  return !!m && m[1].split(/\s+/).includes(cls);
}
const base = Date.parse("2026-11-30T12:00:00Z");
const ts = (min) => new Date(base - min * 60000).toISOString();
const oneMachine = [{ id: "", name: "devbox", local: true, online: true }];
const twoMachines = [
  { id: "", name: "devbox", local: true, online: true },
  { id: "m2", name: "macbook", local: false, online: true },
  { id: "m3", name: "offline-box", local: false, online: false },
];

// ── Scenario 1: three-state herd — blocked pin + cues, fresh done unread ──
const herdAgents = [
  { pane_id: "w10:p1", name: "blk-new", kind: "claude", status: "blocked", is_agent: true, cwd: "/tmp/a", created_at: ts(5) },
  { pane_id: "w11:p1", name: "blk-old", kind: "codex", status: "blocked", is_agent: true, cwd: "/tmp/b", created_at: ts(30) },
  { pane_id: "w12:p1", name: "done-fresh", kind: "claude", status: "done", is_agent: true, cwd: "/tmp/c", created_at: ts(1) },
  { pane_id: "w13:p1", name: "run-now", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/d", created_at: ts(2) },
];
const herdWorkers = herdAgents.map((a) => ({
  name: a.name, kind: a.kind, pane_id: a.pane_id, status: a.status,
  created_at: a.created_at, ended: a.status === "done",
  task: a.status === "blocked" ? "任务目标（#t16992）：处理 " + a.name + " 的确认项" : a.name + " task",
}));
T.setState({ ok: true, agents: herdAgents, shells: [], machines: oneMachine, todo: [
  { id: "ask:w10:p1", kind: "ask", pane_id: "w10:p1" },
  { id: "ask:w11:p1", kind: "ask", pane_id: "w11:p1" },
] });
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: herdWorkers });
T.setExt([]);
T.setHist([]);
T.renderSide();

const liveHtml1 = getEl("#live-list").innerHTML;
assert.deepEqual(hrefIds(liveHtml1), ["w10:p1", "w11:p1", "w12:p1", "w13:p1"],
  "blocked rows pinned top in created_at DESC order, stream keeps stable order");
const blkNewRow = rowOf(liveHtml1, "w10:p1");
assert.ok(rowHasClass(blkNewRow, "is-blocked"), "new blocked row carries is-blocked: " + blkNewRow);
assert.ok(blkNewRow.includes('class="sub-attn"'), "blocked row has sub-attn cue span");
assert.ok(blkNewRow.includes("等你确认"), "blocked cue copy is zh 等你确认");
assert.ok(blkNewRow.includes('<span class="dot blocked"'), "blocked row keeps blocked dot");
assert.ok(blkNewRow.includes("处理 blk-new 的确认项"), "blocked row surfaces extracted task goal: " + blkNewRow);
const blkOldRow = rowOf(liveHtml1, "w11:p1");
assert.ok(rowHasClass(blkOldRow, "is-blocked") && blkOldRow.includes("等你确认"), "older blocked row also amber-cued");
const doneRow1 = rowOf(liveHtml1, "w12:p1");
assert.ok(rowHasClass(doneRow1, "is-unread"), "fresh done row is is-unread: " + doneRow1);
assert.ok(doneRow1.includes("dot unread-done"), "fresh done row uses unread-done dot");
assert.ok(doneRow1.includes('class="sub-done-cue"') && doneRow1.includes("刚完工"), "fresh done row has 刚完工 cue");
assert.ok(doneRow1.includes('title="刚完工未读"'), "unread dot carries 刚完工未读 tooltip");
const runRow1 = rowOf(liveHtml1, "w13:p1");
assert.ok(runRow1.includes('class="dot working"'), "running row keeps existing working dot");
assert.ok(!rowHasClass(runRow1, "is-blocked") && !rowHasClass(runRow1, "is-unread") && !rowHasClass(runRow1, "is-read-done"),
  "running row carries no herd state class");
assert.equal(getEl("#live-count").textContent, "1/4 在跑", "A1: live-count drops duplicate 等你 suffix and keeps working ratio");
assert.equal(getEl("#nav-pending").textContent, "2", "A1: sidebar Calico capsule shows unified blocked count");

// Viewing the fresh done pane notifies server /api/seen and settles row to read-done.
const doneAgent = herdAgents.find((a) => a.pane_id === "w12:p1");
assert.equal(T.herdStateOf(doneAgent), "unread", "fresh done classifies unread before seen");
T.markPaneSeen("w12:p1");
assert.equal(T.herdStateOf(doneAgent), "read-done", "after markPaneSeen the done row classifies read-done");
assert.ok(env.seenCalls.some((c) => c.url === "/api/seen" && c.body?.pane === "w12:p1"), "markPaneSeen posts /api/seen for cross-device sync");
assert.equal(storage.get("calico.planAHerdSeen"), undefined, "legacy calico.planAHerdSeen is no longer written");
T.renderSide();
const liveHtml2 = getEl("#live-list").innerHTML;
const doneRow2 = rowOf(liveHtml2, "w12:p1");
assert.ok(rowHasClass(doneRow2, "is-read-done"), "viewed done row re-renders is-read-done: " + doneRow2);
assert.ok(doneRow2.includes("dot read-done"), "viewed done row uses hollow read-done dot");
assert.ok(doneRow2.includes('title="已完成 · 已读"'), "read-done dot tooltip");
assert.ok(!doneRow2.includes("sub-done-cue"), "read-done row drops the 刚完工 cue");
// A new completion episode reported by server as status=done re-arms the unread cue.
const rearmed = Object.assign({}, doneAgent, { status: "done", created_at: ts(0.5) });
assert.equal(T.herdStateOf(rearmed), "unread", "fresh server status=done re-arms unread");
// Blocked state is independent of the seen map.
assert.equal(T.herdStateOf(herdAgents[0]), "blocked", "blocked always classifies blocked");

// ── Scenario 2: Recent defaults to 3, expand/collapse + persistence ──
const hist = Array.from({ length: 7 }, (_, i) => ({
  id: "h" + (i + 1), name: "历史任务 " + (i + 1), kind: "claude", cwd: "/tmp/h" + i, ended: ts(i + 1),
}));
T.setHist(hist);
T.setExt([]);
T.renderSide();
const recentHtml0 = getEl("#recent-list").innerHTML;
assert.equal(T.RECENT_PLAN_A_N, 3, "RECENT_PLAN_A_N is 3");
assert.deepEqual(hrefIds(recentHtml0), ["h1", "h2", "h3"], "default Recent shows exactly the 3 newest rows");
assert.equal((recentHtml0.match(/href="#\/h\//g) || []).length, 3, "exactly 3 history anchors rendered");
assert.ok(recentHtml0.includes('data-act="recent-expand"'), "expand button present when more rows exist");
assert.ok(recentHtml0.includes('aria-expanded="false"'), "expand button starts aria-expanded=false");
assert.ok(recentHtml0.includes("展开更多（4）"), "expand label carries remaining count 4: " + recentHtml0);

const recentListEl = getEl("#recent-list");
const expandTarget = { closest: (sel) => (sel === "[data-act=recent-expand]" ? {} : null) };
const clickExpand = () => recentListEl.dispatch("click", { target: expandTarget, button: 0 });
const evOpen = clickExpand();
assert.equal(evOpen.defaultPrevented, true, "recent expand click prevents default");
const recentHtml1 = getEl("#recent-list").innerHTML;
assert.equal((recentHtml1.match(/href="#\/h\//g) || []).length, 7, "expanded Recent shows all 7 rows");
assert.deepEqual(hrefIds(recentHtml1), ["h1", "h2", "h3", "h4", "h5", "h6", "h7"], "expanded order stays newest-first");
assert.ok(recentHtml1.includes("收起多余历史"), "expanded label is 收起多余历史");
assert.ok(recentHtml1.includes('aria-expanded="true"'), "expanded button aria-expanded=true");
assert.equal(JSON.parse(storage.get("calico.extAll")), true, "expand choice persisted to calico.extAll");

clickExpand();
const recentHtml2 = getEl("#recent-list").innerHTML;
assert.equal((recentHtml2.match(/href="#\/h\//g) || []).length, 3, "collapse restores 3 rows");
assert.ok(recentHtml2.includes("展开更多（4）") && recentHtml2.includes('aria-expanded="false"'), "collapse restores compact label/aria");
assert.equal(JSON.parse(storage.get("calico.extAll")), false, "collapse choice persisted as false");

// Re-expand so the reload-persistence check starts from the expanded state.
clickExpand();
assert.equal(JSON.parse(storage.get("calico.extAll")), true);

// ── Scenario 3: footer device label structured copy (zh) ──
T.setState({ ok: true, agents: [{ pane_id: "w20:p1", name: "ag", is_agent: true, status: "working" }], shells: [], machines: oneMachine });
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
T.renderSide();
assert.equal(getEl("#herdr-dev-noun").textContent, "设备", "zh footer noun");
assert.equal(getEl("#herdr-dev-cnt").textContent, "本机在线", "zh single-local label");
assert.ok(getEl("#nav-devices").title.includes("设备与连接"), "nav-devices tooltip is noun-led long text: " + getEl("#nav-devices").title);
assert.ok(getEl("#rail-devices").title.includes("设备与连接"), "rail-devices tooltip synced");

T.setState({ ok: true, agents: [], shells: [], machines: twoMachines });
T.renderSide();
assert.equal(getEl("#herdr-dev-noun").textContent, "设备", "multi footer noun stays 设备");
assert.equal(getEl("#herdr-dev-cnt").textContent, "2 在线", "multi footer label uses online count (offline box excluded)");

T.setState({ ok: false, error: "连接中断", agents: [], shells: [], machines: oneMachine });
T.renderSide();
assert.equal(getEl("#herdr-dev-cnt").textContent, "离线", "all-offline label");
assert.equal(getEl("#herdr-status").title, "连接中断", "herdr-status carries error title");

// ── Scenario 4: English runtime parity for the new copy ──
env.ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
T.setState({ ok: true, agents: [], shells: [], machines: twoMachines });
T.renderSide();
assert.equal(getEl("#herdr-dev-noun").textContent, "Devices", "en footer noun");
assert.equal(getEl("#herdr-dev-cnt").textContent, "2 online", "en multi label");
T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
T.renderSide();
assert.equal(getEl("#herdr-dev-cnt").textContent, "Local online", "en single-local label");

T.setHist(hist);
T.setExt([]);
T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
T.renderSide();
// Scenario 2 left the extAll closure expanded; one synthetic click collapses it
// (the handler re-renders synchronously) so the compact EN button is asserted.
clickExpand();
const enRecentHtml = getEl("#recent-list").innerHTML;
assert.equal((enRecentHtml.match(/href="#\/h\//g) || []).length, 3, "EN compact Recent still shows 3 rows");
assert.ok(enRecentHtml.includes("Show 4 more"), "en recent expand label with count: " + enRecentHtml);
assert.ok(enRecentHtml.includes('aria-expanded="false"'));

T.setState({ ok: true, agents: [{ pane_id: "w99:p1", name: "en-blk", kind: "claude", status: "blocked", is_agent: true, cwd: "/tmp/e", created_at: ts(3) }], shells: [], machines: oneMachine, todo: [{ id: "ask:w99:p1", kind: "ask", pane_id: "w99:p1" }] });
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "en-blk", kind: "claude", pane_id: "w99:p1", status: "blocked", created_at: ts(3), task: "needs review" }] });
T.renderSide();
const enBlockedRow = rowOf(getEl("#live-list").innerHTML, "w99:p1");
assert.ok(rowHasClass(enBlockedRow, "is-blocked") && enBlockedRow.includes("Needs you"), "en blocked cue renders: " + enBlockedRow);
assert.ok(!getEl("#live-count").textContent.includes("need you"), "A1: en live-count drops duplicate need you suffix");
assert.equal(getEl("#nav-pending").textContent, "1", "A1: en sidebar Calico capsule reflects unified blocked count");

// Re-expand in env A so the shared localStorage carries extAll=true again
// (the EN compact-label click above persisted false), then simulate a reload
// with a brand-new VM context sharing the same storage Map.
clickExpand();
assert.equal(JSON.parse(storage.get("calico.extAll")), true, "re-expand persists true before reload simulation");

// ── Scenario 5: persistence across a fresh VM context (simulated reload) ──
const env2 = buildEnv(storage);
const T2 = env2.T;
T2.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
T2.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
T2.setExt([]);
T2.setHist(hist);
T2.renderSide();
const reloadHtml = env2.getEl("#recent-list").innerHTML;
assert.equal((reloadHtml.match(/href="#\/h\//g) || []).length, 7, "reloaded context honors persisted extAll=true and shows all rows");
assert.ok(reloadHtml.includes("收起多余历史"), "reloaded context renders zh collapse label (shared storage has no lang pref)");
assert.equal(env2.ctx.CalicoI18n.getLang(), "zh", "second context defaults to zh via navigator");

console.log("OK: sidebar Plan A contract (three-state herd, recent paging/persistence, footer copy, zh/en parity) passed");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("sidebar Plan A VM contract failed: %v\n%s", err, string(out))
	}
	t.Logf("sidebar Plan A contract output:\n%s", string(out))
}

// scriptAppSource reads web/app.js for static source assertions shared by the
// Plan A contract (kept as a tiny helper so the test body stays declarative).
func scriptAppSource(t *testing.T, root string) string {
	t.Helper()
	b, err := readWebBundleFile(filepath.Join(root, "web", "app.js"))
	if err != nil {
		t.Fatalf("read web/app.js: %v", err)
	}
	return string(b)
}
