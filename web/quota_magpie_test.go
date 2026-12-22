package web

import (
	"strings"
	"testing"
)

func TestQuotaMagpieSourcesDisplayRefreshAndMerge(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const jsSrc = fs.readFileSync("quota.js", "utf8");
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => x && s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, f) => { const on = f === undefined ? !s.has(x) : !!f; if (on) s.add(x); else s.delete(x); return on; },
    contains: (x) => s.has(x),
  };
}
function makeEl(id = "") {
  const attrs = new Map(), styles = new Map();
  let popOpen = false;
  return {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
    classList: makeClassList(),
    style: { setProperty(k, v) { styles.set(k, String(v)); }, getPropertyValue(k) { return styles.get(k) || ""; } },
    addEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; },
    hidePopover() { popOpen = false; },
    getBoundingClientRect() { return { left: 12, right: 44, top: 700, bottom: 732, width: 32, height: 32 }; },
    focus() {},
    contains() { return false; },
  };
}

const T0 = Date.parse("2026-12-16T08:00:00Z");
let nowMs = T0;
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}
const iso = (minAgo) => new Date(T0 - minAgo * 60000).toISOString();
const flush = () => new Promise((resolve) => setImmediate(resolve));

function createHarness(lang = "zh") {
  const els = new Map();
  const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
  const requests = [], toasts = [], intervals = [];
  const ctx = {
    console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise, encodeURIComponent,
    setInterval: (fn) => { intervals.push(fn); return intervals.length; }, clearInterval() {},
    setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: () => false },
    matchMedia: () => ({ matches: false }),
    localStorage: { getItem: () => lang, setItem() {} },
    navigator: { language: lang === "en" ? "en-US" : "zh-CN" },
    document: {
      documentElement: { lang: "", dataset: {}, setAttribute() {} },
      querySelector: getEl, querySelectorAll: () => [], createElement: makeEl,
      body: { append() {} }, addEventListener() {},
    },
  };
  ctx.window = { innerWidth: 1280, innerHeight: 800, localStorage: ctx.localStorage, navigator: ctx.navigator, addEventListener() {} };
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(jsSrc, ctx);
  const Q = ctx.window.__calicoQuota;
  const api = (path, opts) => new Promise((resolve, reject) => requests.push({ path, opts, resolve, reject }));
  Q.init({ api, toast: (msg) => toasts.push(msg) });
  const body = () => getEl("#qp-body").innerHTML;
  const group = (id) => {
    const html = body();
    const i = html.indexOf('data-quota-magpie="' + id + '"');
    assert.ok(i > 0, "missing magpie group " + id);
    const next = html.indexOf('data-quota-magpie="', i + 1);
    return html.slice(i, next > 0 ? next : html.length);
  };
  const tick = () => intervals.forEach((fn) => fn());
  return { Q, getEl, requests, toasts, body, group, tick };
}

const win = (pct, extra = {}) => ({ id: "5h", label: "5 小时", remaining_pct: pct, ...extra });
const claudeGw = { kind: "claude", name: "Claude Code", plan: "API / 网关模式", status: "degraded", note: "当前走 API 通道，无订阅周期窗口" };
const codex = { kind: "codex", name: "Codex", status: "ok", updated_at: iso(0), pools: [{ windows: [win(70)] }] };
const magpie = (over = {}) => ({
  source_id: "mp-local", instance_id: "inst-1", view_id: "view-a", name: "Magpie", fetched_at: iso(1), claude_gateway: true,
  accounts: [
    { kind: "mp-a1", name: "Claude · Ultra", status: "ok", updated_at: iso(2), pools: [{ windows: [win(0, { over: true, enforcing: true })] }] },
    { kind: "mp-a2", name: "Claude · Max", status: "ok", pools: [{ windows: [win(55)] }] },
  ],
  ...over,
});
const viewA = "i:inst-1|view-a";
const viewB = "i:inst-1|view-b";

(async () => {
  // 1. Local-only: Magpie renders without any usable agent, hides only the
  //    Claude gateway placeholder, keeps each account's own sample time, and
  //    never feeds the ring, alerts, or bottleneck.
  const h = createHarness("zh");
  const localSnap = { updated_at: iso(0), agents: [claudeGw], magpies: [magpie()] };
  assert.equal(h.requests[0].path, "/api/quota", "first paint reads only this Hub");
  h.requests[0].resolve(localSnap);
  await flush();
  h.Q.open(h.getEl("#nav-quota"));
  assert.equal(h.requests.length, 2, "the first open reads every machine once");
  assert.equal(h.requests[1].path, "/api/quota?machine=all");
  h.requests[1].resolve(localSnap);
  await flush();
  h.Q.close?.();
  h.Q.open(h.getEl("#nav-quota"));
  assert.equal(h.requests.length, 2, "opening a fresh panel must not re-query");
  let html = h.body();
  assert.ok(html.includes("<b>Claude Ultra</b>") && html.includes("<b>Claude Max</b>"));
  assert.ok(!html.includes('data-quota-kind="claude"'), "claude_gateway hides the native Claude placeholder");
  assert.ok(html.includes('<time class="cq-ago" datetime="' + iso(2) + '"'), "the source shows its newest account sample time");
  assert.ok(!html.includes('datetime="' + iso(0) + '"'), "unknown sample time must not borrow the snapshot time");
  assert.ok(html.includes("<b>Claude Max</b><small>采样时间未知</small>") && !html.includes("<b>Claude Ultra</b><small>"),
    "only the account without a sample time says so");
  assert.ok(!html.includes("data-quota-over-alert") && !html.includes("is-bottleneck"), "Magpie accounts never raise alerts or bottlenecks");
  assert.equal(h.Q.collectOverAlerts(h.Q.getSnapshot()).length, 0);
  assert.equal(h.getEl("#nav-quota").hidden, true, "Magpie never makes the quota ring appear");
  assert.ok(h.group(viewA).includes(">刷新 Magpie</span>"));
  assert.ok(h.group(viewA).includes("上游"), "button explains it queries upstream");
  const foot = h.getEl('.qp-foot-meta [data-i18n^="quota.foot"]');
  assert.equal(foot.textContent, "普通刷新只同步 Magpie 已有读数，不消耗模型额度");
  assert.equal(foot.getAttribute("data-i18n"), "quota.footMagpie", "language switch keeps the Magpie footer");
  assert.equal(h.getEl("#qp-refresh-btn").title, foot.textContent);

  h.Q.onEvent({ updated_at: iso(0), agents: [claudeGw], magpies: [magpie({ accounts: [magpie().accounts[1]] })] });
  assert.ok(h.body().includes('<span class="cq-ago">采样时间未知</span>') && h.body().includes("<b>Claude Max</b></span>"),
    "no account sample time reads as unknown once, on the source");
  h.Q.onEvent({ updated_at: iso(0), agents: [claudeGw, codex], magpies: [magpie({ claude_gateway: false })] });
  html = h.body();
  assert.ok(html.includes('data-quota-kind="claude"') && html.includes('data-quota-kind="codex"'), "without claude_gateway nothing is hidden");
  h.Q.onEvent({ updated_at: iso(0), agents: [claudeGw, codex] });
  assert.equal(h.Q.getSnapshot().magpies.length, 0, "SSE carries the full local set, so omission clears it");
  assert.ok(!h.body().includes("data-quota-magpie"));
  assert.equal(foot.textContent, "仅读取本机官方状态，不消耗模型额度");
  assert.equal(h.getEl("#qp-refresh-btn").title, "手动刷新（不消耗模型额度）");

  // 1b. Local SSE without machines dedupes one view behind several local
  //     entries like machine=all: a stale copy loses even when newer.
  const localB = magpie({ source_id: "mp-b", fetched_at: iso(1) });
  const localC = magpie({ source_id: "mp-c", view_id: "view-b", fetched_at: iso(1) });
  const localSet = (b) => ({ updated_at: iso(0), agents: [claudeGw], magpies: [magpie({ source_id: "mp-a", fetched_at: iso(0), stale: true }), b, localC] });
  h.Q.onEvent(localSet(localB));
  assert.equal(JSON.stringify(h.Q.getSnapshot().magpies.map((x) => x.source_id)), '["mp-b","mp-c"]');

  // 1c. Calico re-read Magpie (fetched_at advanced) but no account sample moved:
  //     neutral announcement plus a visible "no new sample" note, kept until a
  //     newer upstream sample arrives.
  h.Q.refreshMagpie(viewA);
  assert.equal(h.requests[2].path, "/api/quota/magpie/refresh?source=mp-b");
  h.requests[2].resolve({ ...localB, fetched_at: iso(0), refresh_cooldown_sec: 30 });
  await flush();
  const noSample = "已读取 Magpie 的额度，未取得新采样";
  assert.equal(h.getEl("#quota-live-status").textContent, noSample);
  assert.ok(h.group(viewA).includes('data-magpie-no-sample="true"') && h.group(viewA).includes(noSample));
  assert.ok(!h.body().includes("等待"), "no waiting copy when nothing will re-query");
  const advanced = { ...localB, fetched_at: iso(0), accounts: localB.accounts.map((a, i) => (i ? a : { ...a, updated_at: iso(0) })) };
  h.Q.onEvent(localSet(advanced));
  assert.ok(!h.group(viewA).includes("data-magpie-no-sample"), "a newer upstream sample clears the note");

  // 1d. A failed upstream refresh answers 200 with error+stale and the old
  //     fetched_at; the kept reading still replaces the shown copy.
  h.Q.refreshMagpie(viewB);
  h.requests[3].resolve({ ...localC, error: "upstream 502", stale: true, refresh_cooldown_sec: 30 });
  await flush();
  assert.equal(h.getEl("#quota-live-status").textContent, "刷新 Magpie 失败");
  let g = h.group(viewB);
  assert.ok(g.includes("Magpie 刷新失败，显示上次结果") && g.includes("upstream 502") && g.includes("<b>Claude Ultra</b>"));
  assert.ok(!g.includes("cq-tick"), "an errored refresh shows no success tick");

  // 2. machine=all: views merge only on equal instance_id+view_id, newest wins;
  //    a machine served only by Magpie folds into its Magpie group.
  const m = createHarness("zh");
  const allSnap = (localMp, remoteMps) => ({
    updated_at: iso(0), agents: [claudeGw, codex],
    machines: [
      { machine: "", name: "Hub", local: true, online: true, updated_at: iso(0), agents: [claudeGw, codex], magpies: localMp },
      { machine: "node-b", name: "Workstation", online: true, updated_at: iso(0), agents: [claudeGw], magpies: remoteMps },
    ],
  });
  const remoteA = magpie({ source_id: "mp-remote", fetched_at: iso(1) });
  const remoteB = magpie({ source_id: "mp-remote-2", view_id: "view-b", name: "Magpie B", claude_gateway: false,
    accounts: [{ kind: "mp-b1", name: "Claude · Pro", status: "ok", updated_at: iso(1), pools: [{ windows: [win(55)] }] }] });
  const firstAll = allSnap([magpie({ fetched_at: iso(3) })], [remoteA, remoteB]);
  m.requests[0].resolve(firstAll);
  await flush();
  m.Q.open(m.getEl("#nav-quota"));
  assert.equal(m.requests[1].path, "/api/quota?machine=all", "the first open reads every machine once");
  m.requests[1].resolve(firstAll);
  await flush();
  let snap = m.Q.getSnapshot();
  assert.equal(JSON.stringify(snap.magpies.map((x) => [x.source_id, x.machine])), '[["mp-remote","node-b"],["mp-remote-2","node-b"]]');
  html = m.body();
  assert.ok(!html.includes('data-quota-machine-group="node-b"'), "Magpie-only machine has no empty agent group");
  assert.ok(html.includes('data-quota-machine-group="local"') && !html.includes('data-quota-kind="claude"'));
  assert.ok(m.group(viewA).includes("</svg>Magpie</button>") && !m.group(viewA).includes("cq-origin") && !m.group(viewA).includes("Workstation"),
    "a name already reading Magpie gets no repeated source tag; magpieLabels adds the machine only on a collision");

  // 3. Local SSE merges into the multi-machine view and re-dedupes; an errored
  //    copy loses to a healthy one even when newer.
  m.Q.onEvent({ updated_at: iso(0), agents: [claudeGw, codex], magpies: [magpie({ fetched_at: iso(0.5) })] });
  snap = m.Q.getSnapshot();
  assert.equal(snap.magpies[0].machine, "", "newer local copy wins the shared view");
  assert.equal(snap.machines[1].magpies.length, 2, "remote raw list untouched by local SSE");
  m.Q.onEvent({ updated_at: iso(0), agents: [claudeGw, codex], magpies: [magpie({ fetched_at: iso(0.5), error: "upstream timeout" })] });
  assert.equal(m.Q.getSnapshot().magpies[0].machine, "node-b", "healthy copy beats errored copy");

  // 4. Explicit refresh targets the shown copy's machine and has its own 30s
  //    cooldown, independent of normal refresh.
  m.Q.refreshMagpie(viewA);
  assert.equal(m.requests[2].path, "/api/quota/magpie/refresh?source=mp-remote&machine=node-b");
  assert.equal(m.requests[2].opts.method, "POST");
  m.requests[2].resolve({ ...remoteA, refresh_cooldown_sec: 30 });
  await flush();
  assert.equal(m.getEl("#quota-live-status").textContent, noSample);
  g = m.group(viewA);
  assert.ok(g.includes('data-magpie-refresh="' + viewA + '" disabled') && g.includes("30s 后可再刷"));
  assert.ok(g.includes('data-magpie-no-sample="true"'));
  assert.ok(!g.includes("cq-tick") && g.includes('class="cq-arrow"'), "no new sample keeps the plain cloud");
  assert.equal(m.getEl("#qp-refresh-btn").disabled, false, "Magpie cooldown leaves normal refresh alone");
  assert.equal(m.getEl("#qp-cooldown").textContent, "");
  m.Q.refreshMagpie(viewA);
  assert.equal(m.requests.length, 3, "cooldown blocks a second upstream query");
  nowMs = T0 + 31000;
  m.tick();
  m.Q.onLangChange(); // re-render: the stub DOM cannot repaint buttons in place
  g = m.group(viewA);
  assert.ok(!g.includes(" disabled") && g.includes(">刷新 Magpie</span>"));
  assert.ok(g.includes("data-magpie-no-sample"), "the note lasts until a newer sample, not until the cooldown ends");

  // 5. A slow normal refresh finishing after an explicit Magpie refresh must not
  //    roll the newer Magpie sample back.
  m.Q.refreshMagpie(viewB);
  m.Q.refresh();
  assert.equal(m.requests[3].path, "/api/quota/magpie/refresh?source=mp-remote-2&machine=node-b");
  assert.equal(m.requests[4].path, "/api/quota/refresh?machine=all");
  const freshB = { ...remoteB, fetched_at: "2026-12-16T08:00:20.123456789Z",
    accounts: [{ kind: "mp-b1", name: "Claude · Pro", status: "ok", updated_at: "2026-12-16T08:00:20.123456789Z", pools: [{ windows: [win(33)] }] }] };
  m.requests[3].resolve(freshB);
  await flush();
  assert.equal(m.getEl("#quota-live-status").textContent, "已读取 Magpie B 的额度");
  assert.ok(m.group(viewB).includes('class="is-ok" style="--okt:-0ms"') && m.group(viewB).includes('class="cq-tick"'), "a newer upstream sample shows the success tick");
  assert.ok(!m.group(viewA).includes("cq-tick"), "the tick stays on the refreshed source");
  m.requests[4].resolve({ ...allSnap([magpie({ fetched_at: iso(0.5), error: "upstream timeout" })], [remoteA, remoteB]), refresh_cooldown_sec: 30 });
  await flush();
  const shownB = m.Q.getSnapshot().magpies.find((x) => x.view_id === "view-b");
  assert.equal(shownB.accounts[0].pools[0].windows[0].remaining_pct, 33, "older normal read must not regress Magpie");
  assert.equal(m.getEl("#quota-live-status").textContent, "已同步订阅额度；Magpie 只同步已有读数", "normal refresh never claims an upstream update");
  assert.ok(m.getEl("#qp-cooldown").textContent.includes("30s"), "normal refresh keeps its own cooldown");
  assert.ok(!m.group(viewA).includes(" disabled"), "normal refresh does not put Magpie into cooldown");
  assert.equal(m.requests.length, 5, "normal refresh never calls the Magpie refresh endpoint");
  assert.ok(m.group(viewB).includes("--okt:-0ms"), "a normal refresh redraw keeps the tick");
  nowMs += 600;
  m.Q.onLangChange();
  assert.ok(m.group(viewB).includes('style="--okt:-600ms"'), "a redraw resumes the tick at its elapsed time instead of replaying it");
  nowMs += 1050;
  m.Q.onLangChange();
  g = m.group(viewB);
  assert.ok(!g.includes("cq-tick") && !g.includes("--okt") && g.includes('class="cq-arrow"'), "after the crossfade only the cloud remains");

  // 6. HTTP failure keeps the last accounts, shows the error, and skips cooldown.
  m.Q.refreshMagpie(viewA);
  m.requests[5].reject(new Error("Magpie 上游不可达"));
  await flush();
  g = m.group(viewA);
  assert.ok(g.includes("<b>Claude Ultra</b>") && g.includes("Magpie 刷新失败，显示上次结果") && g.includes("Magpie 上游不可达"));
  assert.ok(!g.includes(" disabled"), "failed request does not start the cooldown");
  assert.deepEqual(m.toasts, ["Magpie 上游不可达"]);

  // 6b. A stale reply is no confirmed upstream refresh, even with a newer sample.
  m.Q.refreshMagpie(viewA);
  m.requests[6].resolve({ ...remoteA, stale: true, refresh_cooldown_sec: 30,
    accounts: remoteA.accounts.map((a, i) => (i ? a : { ...a, updated_at: new Date(nowMs).toISOString() })) });
  await flush();
  assert.ok(!m.group(viewA).includes("cq-tick"), "a stale reply shows no success tick");

  // 7. English copy.
  const en = createHarness("en");
  const enSnap = { updated_at: iso(0), agents: [], magpies: [magpie({ accounts: [] })] };
  en.requests[0].resolve(enSnap);
  await flush();
  en.Q.open(en.getEl("#nav-quota"));
  en.requests[1].resolve(enSnap);
  await flush();
  assert.ok(en.group(viewA).includes(">Refresh Magpie</span>") && en.group(viewA).includes("No visible Magpie accounts"));
})().then(() => console.log("web quota magpie tests ok")).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
`
	// The ok line proves no awaited request was left hanging.
	if out, err := runNodeScript(t, "", script); err != nil || !strings.Contains(string(out), "web quota magpie tests ok") {
		t.Fatalf("web quota magpie test failed: %v\n%s", err, string(out))
	}
}

// magpieLabels keeps distinct names bare and qualifies only colliding ones:
// machine, then origin, then :port, then a short stable id, never an address.
func TestQuotaMagpieLabelsDisambiguateDuplicates(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const ctx = vm.createContext({ window: {}, document: { querySelector: () => null } });
vm.runInContext(fs.readFileSync("i18n.js", "utf8"), ctx);
vm.runInContext(fs.readFileSync("quota.js", "utf8"), ctx);
const { magpieLabels } = ctx.window.__calicoQuota;
const shown = (mps, groups) => magpieLabels(mps, groups).map((l) => (l.qualifier ? l.name + " · " + l.qualifier : l.name));
const mp = (o) => ({ name: "Magpie", machine: "", source_id: "s", ...o });
const groups = [{ machine: "", name: "Hub" }, { machine: "n1", name: "Mac" }, { machine: "n2", name: "Mac" }];
const withID = (prefix) => new RegExp("^" + prefix + " · #[0-9a-f]{4,8}$");

// Distinct names stay bare, in order.
assert.equal(JSON.stringify(magpieLabels([mp({ name: " VPS " }), mp({ source_id: "t" })], groups)),
  '[{"name":"VPS","qualifier":""},{"name":"Magpie","qualifier":""}]');

// Other machines add the machine name, the same machine adds the origin, and
// machines sharing a name, origin and port fall back to distinct short ids.
let got = shown([
  mp({ origin: "claude", port: "3425", source_id: "claude-1" }),
  mp({ origin: "codex", port: "3425", source_id: "codex-1" }),
  mp({ machine: "n1", origin: "claude", port: "3425", source_id: "claude-1" }),
  mp({ machine: "n2", origin: "claude", port: "3425", source_id: "claude-1" }),
], groups);
assert.deepEqual(got.slice(0, 2), ["Magpie · Hub · Claude Code", "Magpie · Hub · Codex"]);
assert.match(got[2], withID("Magpie · Mac"));
assert.match(got[3], withID("Magpie · Mac"));
assert.notEqual(got[2], got[3]);

// One machine: the port tells same-named sources apart, a bogus port is never
// shown, and a generated label never equals another source's own name.
got = shown([
  mp({ name: "VPS", port: "3425", source_id: "a" }),
  mp({ name: "VPS", port: "13425", source_id: "b" }),
  mp({ origin: "codex", source_id: "c" }),
  mp({ origin: "claude", port: "http://127.0.0.1:1", source_id: "d" }),
  mp({ name: "Magpie · Codex", source_id: "e" }),
]);
assert.deepEqual(got.slice(0, 2), ["VPS · :3425", "VPS · :13425"]);
assert.equal(got[3], "Magpie · Claude Code");
assert.equal(new Set(got).size, got.length, got.join(" | "));

// Keys with the same full hash are numbered in key order: the same label per
// source whatever the list order, and no raw source id.
const pair = [mp({ name: "VPS", source_id: "src-00e77b52d3" }), mp({ name: "VPS", source_id: "src-00a40c4fcb" })];
const fwd = shown(pair), rev = shown([...pair].reverse());
assert.deepEqual(fwd.map((l) => /^VPS · #[0-9a-f]{4,8}-([12])$/.exec(l)?.[1]).sort(), ["1", "2"]);
assert.deepEqual(rev, [fwd[1], fwd[0]]);
assert.ok(!fwd.join("").includes("src-"));

// A backend-qualified name never gets the same origin again, even beside an
// older node's identical name on a same-named machine.
got = shown([
  mp({ name: "Magpie · Codex", machine: "n1", origin: "codex", source_id: "x" }),
  mp({ name: "Magpie · Codex", machine: "n2", source_id: "x" }),
], groups);
assert.match(got[0], withID("Magpie · Codex"));
assert.notEqual(got[0], got[1]);

// Short ids grow until unique, even when source id tails collide.
const many = Array.from({ length: 2000 }, (_, i) => mp({ source_id: "magpie-" + i + "-0000" }));
assert.equal(new Set(shown(many)).size, many.length);
console.log("magpie labels ok");
`
	if out, err := runNodeScript(t, "", script); err != nil || !strings.Contains(string(out), "magpie labels ok") {
		t.Fatalf("magpie labels test failed: %v\n%s", err, string(out))
	}
}
