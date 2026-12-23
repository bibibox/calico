package web

import (
	"strings"
	"testing"
)

// The grouped overview: block order and default folds, one row per
// window in shared columns, status rows for agents without a reading, the
// Magpie secondary fold, and view state that survives SSE, renames and
// reloads without ever fetching.
func TestQuotaOverviewGroupsFoldsAndRows(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const jsSrc = fs.readFileSync("quota.js", "utf8");
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

const T0 = Date.parse("2026-12-16T08:00:00Z");
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [T0])); }
  static now() { return T0; }
}
const at = (min) => new Date(T0 + min * 60000).toISOString();
const flush = () => new Promise((resolve) => setImmediate(resolve));

function makeEl(id = "") {
  const attrs = new Map(), listeners = new Map(), classes = new Set();
  let popOpen = false;
  return {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false, scrollTop: 0,
    classList: {
      add: (...xs) => xs.forEach((x) => classes.add(x)),
      remove: (...xs) => xs.forEach((x) => classes.delete(x)),
      toggle: (x, f) => { const on = f === undefined ? !classes.has(x) : !!f; if (on) classes.add(x); else classes.delete(x); return on; },
      contains: (x) => classes.has(x),
    },
    style: { setProperty() {}, getPropertyValue: () => "" },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    dispatch(t, e) { for (const fn of listeners.get(t) || []) fn(e); },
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

// #qp-body answers lookups from its own HTML, so clicks, focus and the
// scroll reveal run through the real handlers.
function createHarness({ lang = "zh", store = new Map(), narrow = false } = {}) {
  store.set("calico.lang", lang);
  const els = new Map();
  const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
  const body = getEl("#qp-body");
  const tagAt = (html, i) => html.slice(html.lastIndexOf("<", i), html.indexOf(">", i) + 1);
  const box = (top, bottom) => ({ getBoundingClientRect: () => ({ top, bottom }) });
  const nodeOf = (tag) => {
    const attrs = new Map([...tag.matchAll(/([\w-]+)="([^"]*)"/g)].map((m) => [m[1], m[2]]));
    const node = {
      attrs,
      getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
      closest: (sel) => (sel === ".cq-block" ? box(0, body.blockBottom || 0)
        : [...sel.matchAll(/\[([\w-]+)/g)].some((m) => attrs.has(m[1])) ? node : null),
      focus() { body.focused = node; },
      getBoundingClientRect: () => ({ top: body.controlTop || 0, bottom: (body.controlTop || 0) + 30 }),
    };
    return node;
  };
  const node = (frag) => {
    const i = body.innerHTML.indexOf(frag);
    assert.ok(i >= 0, "missing " + frag);
    return nodeOf(tagAt(body.innerHTML, i));
  };
  body.querySelector = (sel) => {
    const m = /^\[data-qo="(.*)"\]$/.exec(sel);
    const i = m ? body.innerHTML.indexOf('data-qo="' + m[1] + '"') : -1;
    return i < 0 ? null : nodeOf(tagAt(body.innerHTML, i));
  };
  body.getBoundingClientRect = () => ({ top: 0, bottom: 300 });
  body.contains = () => true;
  const requests = [];
  const localStorage = { getItem: (k) => (store.has(k) ? store.get(k) : null), setItem: (k, v) => store.set(k, String(v)) };
  const doc = {
    documentElement: { lang: "", dataset: {}, setAttribute() {} },
    querySelector: getEl, querySelectorAll: () => [], createElement: makeEl,
    getElementById: () => box(0, body.blockBottom || 0),
    body: { append() {} }, addEventListener() {}, activeElement: null,
  };
  const ctx = {
    console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise, encodeURIComponent,
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: () => false },
    matchMedia: () => ({ matches: narrow }),
    localStorage,
    navigator: { language: lang === "en" ? "en-US" : "zh-CN" },
    document: doc,
  };
  ctx.window = { innerWidth: 1280, innerHeight: 800, localStorage, navigator: ctx.navigator, addEventListener() {} };
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(jsSrc, ctx);
  const Q = ctx.window.__calicoQuota;
  Q.init({ api: (path, opts) => new Promise((resolve) => requests.push({ path, opts, resolve })), toast() {} });
  const load = async (snap) => {
    requests[0].resolve(snap);
    await flush();
    assert.equal(requests[0].path, "/api/quota", "first paint reads only this Hub");
    Q.open(getEl("#nav-quota"));
    // The first open reads every machine once; a fresh panel never re-queries after that.
    assert.equal(requests.length, 2, "first open reads every machine once");
    assert.equal(requests[1].path, "/api/quota?machine=all");
    requests[1].resolve(snap);
    await flush();
  };
  const click = (frag) => body.dispatch("click", { target: node(frag) });
  return { Q, getEl, body, doc, requests, store, load, node, click, html: () => body.innerHTML };
}

const block = (html, attr) => {
  const i = html.indexOf(attr);
  assert.ok(i >= 0, "missing block " + attr);
  const end = html.indexOf('<section class="cq-block', i);
  return html.slice(html.lastIndexOf('<section class="cq-block', i), end < 0 ? html.length : end);
};
const ents = (html) => html.match(/<div class="cq-ent[ "][\s\S]*?(?=<div class="cq-ent[ "]|<button type="button" class="cq-others"|<\/section>)/g) || [];
const bars = (ent) => ent.match(/<span class="cq-bar[^"]*"[^>]*>/g) || [];

const w = (id, pct, mins, extra = {}) => ({ id, label: id === "5h" ? "5 小时" : "周额度", remaining_pct: pct, resets_at: at(mins), ...extra });
const local = [
  { kind: "codex", name: "Codex", plan: "Plus", status: "ok", updated_at: at(0), pools: [{ windows: [w("weekly", 50, 6 * 1440 + 660)] }] },
  { kind: "agy", name: "Antigravity", plan: "Pro", status: "ok", updated_at: at(0), pools: [
    { group: "Gemini", windows: [w("5h", 84, 188), w("weekly", 30, 7260)] },
    { group: "Claude / GPT", compact_full: true, windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] },
  ] },
  { kind: "cursor", name: "Cursor", status: "external", note: "CLI 未开放实时额度接口", link_url: "https://cursor.com/settings" },
];
const vps = { source_id: "vps", name: "VPS", fetched_at: at(0), accounts: [
  { kind: "claude", name: "Claude Code · Ultra", status: "ok", updated_at: at(-1), pools: [
    { windows: [w("5h", 93, 235), w("weekly", 15, 6000)] },
    { group: "Fable", windows: [w("weekly", 82, 6000)] },
  ] },
  { kind: "claude-2", name: "Claude Code · Max", status: "ok", updated_at: at(-1), pools: [{ windows: [w("5h", 98, 255), w("weekly", 100, 6060)] }] },
] };
const devbox = { source_id: "devbox", name: "Devbox", fetched_at: at(0), accounts: [
  { kind: "custom", name: "Custom East", status: "ok", updated_at: at(-240), pools: [{ windows: [
    { id: "w1", label: "每周额度包", remaining_pct: 100, resets_at: at(6720) },
    { id: "daily", label: "每日 · gpt_56_sol", remaining_pct: 100, resets_at: at(955) },
  ] }] },
  { kind: "account", name: "Example Plan", status: "error", note: "没有席位" },
  { kind: "account-2", name: "Basic", status: "error", note: "Magpie 暂未读到该账号额度" },
  { kind: "account-3", name: "Cloud Service", status: "degraded", note: "暂无周期额度数据" },
  { kind: "account-4", name: "Standard", status: "degraded", note: "暂无周期额度数据" },
  { kind: "account-5", name: "Plus", status: "degraded", note: "暂无周期额度数据" },
  { kind: "account-6", name: "Custom West", status: "ok", pools: [{ windows: [w("weekly", 100, -30)] }] },
] };
const snap = (magpies = [devbox, vps]) => ({ updated_at: at(0), agents: local, magpies });
const LOCAL = 'data-quota-machine-group="local"';
const VPS = 'data-quota-magpie="s:|vps"';
const DEV = 'data-quota-magpie="s:|devbox"';

(async () => {
  // 1. Local first, then the readable Magpie, then the mostly-empty one even
  //    though it was listed first; that one starts folded with its counts.
  const store = new Map();
  const h = createHarness({ store });
  await h.load(snap());
  let html = h.html();
  assert.ok(html.indexOf(LOCAL) < html.indexOf(VPS) && html.indexOf(VPS) < html.indexOf(DEV), "local, VPS, then Devbox");
  let dev = block(html, DEV);
  assert.ok(dev.includes('<button type="button" class="cq-closed" data-quota-fold="s||devbox" data-qo="g:s||devbox" aria-expanded="false">7 个账号 <span class="cq-issue">2 个异常</span></button>'));
  assert.ok(!dev.includes("Custom East"), "a folded block renders no accounts");

  // 2. Entries: one per agy pool (no unscoped pool), one per account with its
  //    scoped pools as extra rows, one row per window with its reset, and
  //    agents without a reading saying why. No column heads, no details.
  const loc = block(html, LOCAL);
  assert.ok(!loc.includes("cq-colheads") && !html.includes("cq-reveal") && !html.includes("data-quota-detail"));
  const le = ents(loc);
  assert.equal(le.length, 4);
  assert.ok(le[0].includes("<b>Codex</b><small>Plus</small>") && bars(le[0]).length === 1 &&
    le[0].includes('<span class="cq-lbl" title="周额度">周额度</span>') && le[0].includes('style="--pct:50%"') &&
    le[0].includes('<span class="cq-time" aria-hidden="true">6d 11h 后重置</span>'));
  assert.ok(le[1].includes("<small>Gemini · 最低</small>") && le[1].includes('style="grid-row:span 2"'), "the bottleneck entry keeps its tag");
  assert.deepEqual(bars(le[1]).map((b) => /--pct:(\d+)%/.exec(b)[1]), ["84", "30"]);
  assert.ok(le[2].includes("<small>Claude / GPT</small>") && le[2].includes('style="--pct:100%"') && le[2].includes(">尚未消耗</span>"),
    "a compact full pool still reads as rows");
  assert.ok(le[3].includes('data-quota-kind="cursor"') && le[3].includes('class="cq-status"') &&
    le[3].includes("CLI 未开放实时额度接口") && le[3].includes('href="https://cursor.com/settings"'), "agents without readings say why");
  const vpsBlock = block(html, VPS);
  assert.ok(vpsBlock.includes('<time class="cq-ago" datetime="' + at(-1) + '"') && vpsBlock.includes(">1 分钟前</time>"), "a Magpie block dates its newest sample");
  const vr = ents(vpsBlock);
  assert.ok(vr[0].includes("<b>Claude Ultra</b></span>") && vr[0].includes('style="grid-row:span 3"'));
  assert.deepEqual([...vr[0].matchAll(/class="cq-lbl" title="([^"]+)"/g)].map((m) => m[1]), ["5 小时", "周额度", "Fable · 周额度"]);
  assert.ok(vr[0].includes('<span class="cq-bar is-low" style="--pct:15%"') && vr[0].includes('<span class="cq-pct is-low" aria-hidden="true">15%</span>'));
  assert.ok(vr[1].includes("<b>Claude Max</b></span>"), "no plan, no subtitle");

  // 3. The upstream refresh hits only its source and leaves the fold alone.
  h.click('data-magpie-refresh="s:|devbox"');
  assert.equal(h.requests.length, 3);
  assert.equal(h.requests[2].path, "/api/quota/magpie/refresh?source=devbox");
  h.requests[2].resolve({ ...devbox, refresh_cooldown_sec: 30 });
  await flush();
  assert.ok(block(h.html(), DEV).includes('class="cq-closed" data-quota-fold'), "refresh never toggles the fold");

  // 4. Opening from the summary: focus lands on the disclosure, the block
  //    scrolls into view only as far as its heading, and the choice is saved.
  h.body.controlTop = 200;
  h.body.blockBottom = 700;
  h.click('class="cq-closed" data-quota-fold="s||devbox"');
  assert.equal(h.body.focused.attrs.get("class"), "cq-disclose");
  assert.equal(h.body.scrollTop, 200, "reveal stops at the heading");
  assert.deepEqual(JSON.parse(h.store.get("calico.quotaFolds")), { "s||devbox": true });
  dev = block(h.html(), DEV);
  assert.ok(dev.includes(">4 小时前</time>") && !dev.includes("cq-closed"), "an open block shows its sample time, not its counts");
  assert.deepEqual([...ents(dev)[0].matchAll(/class="cq-lbl" title="([^"]+)"/g)].map((m) => m[1]), ["每周额度包", "每日 · gpt_56_sol"],
    "any window gets a row, not only 5h and weekly");
  assert.ok(dev.includes('data-qo="o:s||devbox" aria-expanded="false">') && dev.includes("其他 6 个账号 <span class=\"cq-issue\">2 个异常</span></button>") && !dev.includes("cq-mutedrow"));
  h.click('data-quota-others="s||devbox"');
  dev = block(h.html(), DEV);
  assert.equal((dev.match(/class="cq-mutedrow"/g) || []).length, 6);
  assert.ok(dev.includes('<span>Example Plan</span><small class="cq-bad" title="没有席位">没有席位</small>'));
  assert.ok(dev.includes("<span>Custom West</span><small title=\"已到重置点\">") && !dev.includes('data-quota-kind="account-6"'),
    "an expired window never reads as 100%");
  assert.equal(h.requests.length, 3, "folding never fetches");

  // 5. An expired window keeps its row without a reading; over and 0% read as exhausted.
  h.Q.onEvent(snap([devbox, { ...vps, accounts: [{ ...vps.accounts[0], pools: [{ windows: [w("5h", 0, 30, { over: true }), w("weekly", 60, -5)] }] }] }]));
  const ex = ents(block(h.html(), VPS))[0];
  assert.ok(ex.includes('<span class="cq-bar is-exhausted" style="--pct:0%"') && ex.includes('<span class="cq-pct is-exhausted" aria-hidden="true">0%</span>'));
  assert.ok(ex.includes('<span class="cq-bar" role="img" aria-label="周额度 已到重置点，待刷新"></span><span class="cq-pct" aria-hidden="true">—</span>') &&
    ex.includes('title="已到重置点，待刷新" aria-hidden="true">待刷新</span>'));

  // A machine agent whose only window passed its reset keeps the row and its note.
  h.Q.onEvent({ updated_at: at(0), agents: [{ ...local[0], note: "最近刷新超时，保留上次缓存", pools: [{ windows: [w("weekly", 40, -5)] }] }], magpies: [] });
  const lone = ents(block(h.html(), LOCAL));
  assert.ok(lone.length === 1 && lone[0].includes(">待刷新</span>") && lone[0].includes('<small class="cq-note">最近刷新超时，保留上次缓存</small>'));

  // 6. SSE with a renamed, reordered source keeps folds, order and focus.
  h.doc.activeElement = h.node('class="cq-disclose" data-quota-fold="m|"');
  h.body.focused = null;
  h.Q.onEvent(snap([vps, { ...devbox, name: "Build box" }]));
  html = h.html();
  dev = block(html, DEV);
  assert.ok(html.indexOf(VPS) < html.indexOf(DEV) && dev.includes("Build box<span class=\"cq-origin\">Magpie</span>") && dev.includes("cq-mutedrow"));
  assert.equal(h.body.focused.attrs.get("data-qo"), "g:m|");
  h.doc.activeElement = null;
  h.click('data-quota-fold="m|"');
  assert.ok(block(h.html(), LOCAL).includes(">3 组额度</button>"), "every block folds");

  // 7. Reload: saved group choices return, session-only folds do not.
  const again = createHarness({ store });
  await again.load(snap());
  html = again.html();
  assert.ok(block(html, LOCAL).includes(">3 组额度</button>") && !block(html, DEV).includes("cq-closed\" data-quota-fold"));
  assert.ok(block(html, DEV).includes("cq-others") && !html.includes("cq-mutedrow"));
  assert.equal(again.requests.length, 2);

  // 8. Default fold: at least 3 accounts and strictly more than half without a
  //    reading; 0% and over are readings, an expired window is not. Fixed by
  //    the first reading, so later data neither unfolds nor moves it.
  const e = createHarness();
  const ok = (kind, pools = [{ windows: [w("5h", 50, 60)] }]) => ({ kind, name: kind, status: "ok", pools });
  const bad = (kind) => ({ kind, name: kind, status: "error", note: "读取失败" });
  const src = (id, accounts) => ({ source_id: id, name: id, fetched_at: at(0), accounts });
  const zero = src("zero", [ok("a", [{ windows: [w("5h", 0, 60)] }]), ok("b", [{ windows: [w("weekly", 40, 600, { over: true })] }]), bad("c")]);
  const half = src("half", [ok("a"), ok("b"), bad("c"), bad("d")]);
  const pair = src("pair", [bad("a"), bad("b")]);
  await e.load({ updated_at: at(0), agents: [], magpies: [src("gone", [ok("a"), ok("b", [{ windows: [w("weekly", 100, -5)] }]), bad("c")]), zero, half, pair] });
  html = e.html();
  const folded = (id) => block(html, 'data-quota-magpie="s:|' + id + '"').includes('class="cq-closed" data-quota-fold');
  assert.deepEqual(["gone", "zero", "half", "pair"].map(folded), [true, false, false, false]);
  assert.ok(html.indexOf('"s:|pair"') < html.indexOf('"s:|gone"'), "the folded source follows");
  assert.ok(ents(block(html, 'data-quota-magpie="s:|zero"')).every((e) => e.includes('class="cq-bar is-exhausted"')));
  e.Q.onEvent({ updated_at: at(0), agents: [], magpies: [src("gone", [ok("a"), ok("b"), ok("c")]), zero, half, pair] });
  html = e.html();
  assert.ok(folded("gone") && html.indexOf('"s:|pair"') < html.indexOf('"s:|gone"'));

  // 9. Local machine first even when listed later; the phone sheet shows the same overview.
  const mm = createHarness({ lang: "en" });
  await mm.load({ updated_at: at(0), agents: local, magpies: [devbox], machines: [
    { machine: "mac", name: "MacBook", online: true, updated_at: at(0), agents: [local[0]] },
    { machine: "", name: "hub", local: true, online: true, updated_at: at(0), agents: local, magpies: [devbox] },
  ] });
  html = mm.html();
  assert.ok(html.indexOf(LOCAL) < html.indexOf('data-quota-machine-group="mac"') && html.includes('hub<span class="cq-origin">Local</span>'));
  assert.ok(html.includes(">Resets in 6d 11h</span>") && block(html, DEV).includes("7 accounts <span class=\"cq-issue\">2 issues</span>"));
  const desk = createHarness();
  await desk.load(snap());
  const deskHtml = desk.html();
  const sheet = createHarness({ narrow: true });
  await sheet.load(snap());
  assert.ok(sheet.getEl("#quota-popover").classList.contains("is-sheet"));
  assert.equal(sheet.html(), deskHtml, "the sheet and the desktop panel share one markup");
})().then(() => console.log("web quota overview tests ok")).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
`
	if out, err := runNodeScript(t, "", script); err != nil || !strings.Contains(string(out), "web quota overview tests ok") {
		t.Fatalf("web quota overview test failed: %v\n%s", err, string(out))
	}
}
