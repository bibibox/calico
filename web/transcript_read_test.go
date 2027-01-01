package web

import "testing"

// 11a's shared read of a log (/api/transcript) with 18's worker drawer on it: one request per link and exact query on
// its way, shared by the views asking it; never across formats, cwd, machines, this Hub alone and a linked one, a Hub
// linked again elsewhere (01's loadHubs) or another sign-in; cancelled once every view has let go, not when one asks
// again in the same turn; a prefetch keeps it; one on its way 10s, or landed, is asked anew. An answer or error so
// overtaken never lands: its views get the link's fresh one, a prefetch alone of a link since replaced or another
// sign-in nothing. A Hub let go (01's releaseHub) takes the logs it left cached with it, and what its chats still wait
// on from it (a page back, the list of my messages, a run's steps) lands nowhere.
func TestSharedTranscriptRead(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
// A promise never settled would end the run early with nothing failed: finishing is part of the test.
let finished = false;
process.on("exit", () => { if (!finished) { console.error("the test did not run to its end"); process.exitCode = 1; } });

const h01 = fs.readFileSync("js/01-auth-state-notify.js", "utf8");
const h11 = fs.readFileSync("js/11a-ext-history.js", "utf8"), h18 = fs.readFileSync("js/18-worker-drawer.js", "utf8").replaceAll("__S.", "");
const h18a = fs.readFileSync("js/18a-worker-drawer-stub.js", "utf8");
const h12b = fs.readFileSync("js/12b-agent-chat-stream.js", "utf8"), h12c = fs.readFileSync("js/12c-agent-thread-render.js", "utf8");
const h12d = fs.readFileSync("js/12d-session-card.js", "utf8");
const cut = (src, from, to) => { const i = src.indexOf(from), j = src.indexOf(to, i); assert.ok(i >= 0 && j > i, from); return src.slice(i, j); };
const calls = [], threadCache = new Map(), els = {}, cards = [];
let now = 0, linked = [{ key: "a", url: "https://a", token: "ta" }];
const tick = () => new Promise((r) => setImmediate(r));
const ctx = vm.createContext({
  URLSearchParams, AbortController, performance: { now: () => now }, loginSeq: 0, hubs: [], remote: new Map(),
  // 00's: a linked Hub by the one given or its mark in the path, this Hub alone when local.
  routeReq: (path, body, hub, local) => {
    const h = local ? null : hub || ctx.hubs.find((x) => path.includes("!" + x.key) || path.includes("%21" + x.key)) || null;
    return { url: (h ? h.url : "") + path, hub: h };
  },
  // This Hub's list of links, fresh entries each time; any other ask waits for the test to answer it.
  api: (path, opts = {}) => path === "/api/hubs" ? Promise.resolve({ hubs: linked.map((h) => ({ ...h })) }) : new Promise((resolve, reject) => {
    const c = { url: ctx.routeReq(path, undefined, opts.hub, opts.local).url, signal: opts.signal, resolve, reject };
    calls.push(c);
    opts.signal?.addEventListener("abort", () => reject(Object.assign(new Error("aborted"), { name: "AbortError" })));
  }),
  connectHub: (h) => ctx.remote.has(h.key) || ctx.remote.set(h.key, { hub: h }), sidAliases: new Map(),
  clearTimeout() {}, dropHubLoad() {}, dropTranscriptKeyCaches() {}, hubStateView() {}, mergedState() {}, showSessionList() {}, renderSide() {},
  closeHubChatFeeds() {}, // its chat feeds' end has its own test
  keepThread: (k, m) => threadCache.set(k, m), keepThreadPlan() {}, keepWdEarlier() {}, forgetGraph() {},
  threadCache, threadPlanCache: new Map(), threadEarlierCache: new Map(), wdHistoryEarlier: new Map(), wdHistoryFetchedAt: new Map(),
  // The chats (#thread, #wd-thread, #x-thread) paging back, their cards and runs: no page drawn, no timer run.
  $: (s) => els[s] || null, sessCardOf: (th) => cards.find((c) => c.thread === th) || null, setTimeout: () => 0,
  isCoarsePrimary: () => false, registerEarlierScroller() {}, cancelThreadScrollPin() {}, syncEarlierRow() {}, renderSessOverview() {}, toast() {},
  threadMsgs: (el) => [...(el._older || []), ...el._msgs], keepThreadEarlier() {}, scroller: () => null,
  getThreadTurnNodes: () => [], findEarlierRow: () => null, capturePrependAnchors() {}, desiredEarlierRowState: () => "none",
});
vm.runInContext(cut(h01, "  // A link let go", "  let sup = {")
  + cut(h11, "  // ── a log's read, shared", "  // ── project sessions")
  + cut(h18a, "  // A Hub let go (01's releaseHub)", "  const wdMoreState")
  + cut(h18a, "  function normTranscriptKind(", "  // An outside session's listing") + cut(h18, "  function wdTranscriptCacheKey(", "  function makeWorkerTranscriptTarget(")
  + cut(h18, "  // Its log through 11a's shared read", "  function prefetchWdHistory(")
  + cut(h12b, "  const earlierCursor = ", "  function earlierRowHTML(")
  + cut(h12b, "  function resetEarlier(", "  document.addEventListener(\"scroll\"")
  + cut(h12c, "  async function loadWorkSteps(", "  // Runs drawn open")
  + cut(h12d, "  function clearSessCard(", "  // A message's first line")
  + ";globalThis.__t = { loadHubs, readTranscript, fetchWdTranscript, wdTranscriptCacheKey, resetEarlier, loadEarlier, loadWorkSteps, openSessCard };", ctx);
const T = ctx.__t;
const q = (o = {}) => new URLSearchParams({ kind: "codex", session: "s1", grouped: "1", ...o });
const view = () => new AbortController();
const said = (text) => ({ messages: [{ kind: "assistant", text }] });

(async () => {
  await T.loadHubs();
  // Two views asking the same of the same Hub at once: one request.
  const v1 = view(), v2 = view();
  const p1 = T.readTranscript(q(), { signal: v1.signal }), p2 = T.readTranscript(q(), { signal: v2.signal });
  assert.ok(p1 === p2 && calls.length === 1);
  assert.equal(calls[0].url, "/api/transcript?kind=codex&session=s1&grouped=1");
  // Each its own: plain, a cwd, a machine, a linked Hub (by its mark or named), this Hub alone for a marked path.
  const plain = q();
  plain.delete("grouped");
  const noted = [T.readTranscript(plain)];
  for (const [o, opts] of [[{ cwd: "/w" }, {}], [{ machine: "m1" }, {}], [{ machine: "m1!a" }, {}], [{}, { hub: ctx.hubs[0] }], [{ machine: "m1!a" }, { local: true }]]) {
    noted.push(T.readTranscript(q(o), opts));
  }
  assert.equal(new Set([p1, ...noted]).size, 7, "no two share");
  assert.deepEqual(calls.slice(1).map((c) => c.url), [
    "/api/transcript?kind=codex&session=s1", "/api/transcript?kind=codex&session=s1&grouped=1&cwd=%2Fw",
    "/api/transcript?kind=codex&session=s1&grouped=1&machine=m1", "https://a/api/transcript?kind=codex&session=s1&grouped=1&machine=m1%21a",
    "https://a/api/transcript?kind=codex&session=s1&grouped=1", "/api/transcript?kind=codex&session=s1&grouped=1&machine=m1%21a"]);

  // One view leaving keeps it for the other; the last one leaving cancels it, and the next ask goes out anew.
  v1.abort(); await tick();
  assert.equal(calls[0].signal.aborted, false, "another view still waits");
  v2.abort(); await p1.catch(() => {});
  assert.equal(calls[0].signal.aborted, true, "nobody waits: cancelled");
  const v3 = view(), p3 = T.readTranscript(q(), { signal: v3.signal });
  assert.ok(p3 !== p1 && calls.length === 8, "asked anew");
  // Let go and asked again in the same turn (a view reopening its own read): kept, no second request.
  v3.abort();
  const v4 = view(), p4 = T.readTranscript(q(), { signal: v4.signal });
  await tick();
  assert.ok(p4 === p3 && calls.length === 8 && !calls[7].signal.aborted);
  // A prefetch (no signal) keeps it to its end.
  T.readTranscript(q());
  v4.abort(); await tick();
  assert.equal(calls[7].signal.aborted, false, "a prefetch keeps it");
  // Landed: never handed out again.
  calls[7].resolve({ messages: [{ kind: "user", text: "hi" }] });
  assert.deepEqual(await p3, { messages: [{ kind: "user", text: "hi" }] });
  T.readTranscript(q());
  assert.equal(calls.length, 9, "a landed read is not reused");

  // Its Hub's list read again, same address and token: the same link, shared and kept. Linked again elsewhere (another
  // address, same key) or another sign-in: never one asked before; on its way 10s: anew.
  const before = calls.length, a1 = T.readTranscript(q(), { hub: ctx.hubs[0] });
  await T.loadHubs();
  assert.ok(T.readTranscript(q(), { hub: ctx.hubs[0] }) === a1 && calls.length === before, "the same link");
  linked = [{ key: "a", url: "https://a2", token: "ta" }];
  await T.loadHubs();
  assert.ok(T.readTranscript(q(), { hub: ctx.hubs[0] }) !== a1 && calls.length === before + 1, "a Hub linked again");
  const l1 = T.readTranscript(q({ session: "s2" }));
  ctx.loginSeq = 1;
  assert.ok(T.readTranscript(q({ session: "s2" })) !== l1, "another sign-in");
  // What the earlier sign-in's read answers lands nowhere, nor is it asked again.
  const n0 = calls.length;
  calls[n0 - 2].resolve(said("before"));
  await assert.rejects(l1, { name: "AbortError" });
  assert.equal(calls.length, n0);
  const n = calls.length, t1 = T.readTranscript(q({ session: "s3" }));
  now += 9999;
  assert.ok(T.readTranscript(q({ session: "s3" })) === t1 && calls.length === n + 1);
  now += 1;
  const t2 = T.readTranscript(q({ session: "s3" }));
  assert.ok(t2 !== t1 && calls.length === n + 2, "on its way 10s: asked anew");
  // The read so overtaken, landing first, hands its waiters the newer one's answer, no third request.
  calls[n].resolve(said("older"));
  calls[n + 1].resolve(said("newer"));
  assert.ok((await t1).messages[0].text === "newer" && (await t2).messages[0].text === "newer" && calls.length === n + 2);

  // The worker drawer: its read and a prefetch of the same log share one request on its own Hub; its cache is kept.
  const target = { kind: "codex", session: "w1", cwd: "/w", machine: "m2", hub: "a" };
  const m = calls.length, drawer = view();
  const wd = T.fetchWdTranscript(target, drawer.signal), pre = T.fetchWdTranscript(target);
  assert.equal(calls.length, m + 1, "one request");
  assert.equal(calls[m].url, "https://a2/api/transcript?kind=codex&session=w1&cwd=%2Fw&machine=m2");
  drawer.abort(); await tick();
  assert.equal(calls[m].signal.aborted, false, "the prefetch still wants it");
  calls[m].resolve({ messages: [{ kind: "assistant", text: "done" }], earlier: 4 });
  const [r1, r2] = await Promise.all([wd, pre]);
  assert.ok(r1.messages[0].text === "done" && r1.earlier === 4 && r2.earlier === 4);
  assert.ok(threadCache.has("s:m2:codex:w1") && ctx.wdHistoryFetchedAt.has("s:m2:codex:w1"));
  // The drawer alone, let go: cancelled.
  const alone = view(), p = T.fetchWdTranscript({ ...target, session: "w2" }, alone.signal);
  alone.abort();
  await p.catch(() => {});
  assert.equal(calls.at(-1).signal.aborted, true);

  // A worker's log prefetched on its Hub's link, linked again elsewhere on its way: the drawer reads it on the new
  // link; what the old link answers later never lands in the cache, nor is the prefetch, alone, asked on the new link.
  const fx = { id: "H!fx", kind: "codex", hub: "fx", machine: "!fx", cwd: "/tmp", session: "log" }, fxKey = "h:H!fx";
  linked = [linked[0], { key: "fx", url: "https://fx/early", token: "t" }];
  await T.loadHubs();
  const e0 = calls.length, early = T.fetchWdTranscript(fx);
  linked = [linked[0], { key: "fx", url: "https://fx/current", token: "t" }];
  await T.loadHubs();
  const current = T.fetchWdTranscript(fx, view().signal);
  assert.deepEqual(calls.slice(e0).map((c) => c.url.split("/api/")[0]), ["https://fx/early", "https://fx/current"]);
  calls[e0 + 1].resolve(said("current"));
  assert.equal((await current).messages[0].text, "current");
  calls[e0].resolve(said("early"));
  await assert.rejects(early, { name: "AbortError" });
  assert.equal(threadCache.get(fxKey)[0].text, "current", "the old link's answer never lands");
  assert.equal(calls.length, e0 + 2, "a prefetch alone is not asked again");
  // Nor its error: a 404 of the old link is never the new link's (11a's openHist would forget the record); a view
  // leaving meanwhile lets the new link's read go with it, a prefetch it shared no longer holding it.
  const g0 = calls.length, hv = view(), hp = T.readTranscript(q({ machine: "m!fx" }), { signal: hv.signal });
  assert.equal(T.readTranscript(q({ machine: "m!fx" })), hp, "a prefetch shares it");
  linked = [linked[0], { key: "fx", url: "https://fx/next", token: "t" }];
  await T.loadHubs();
  calls[g0].reject(Object.assign(new Error("not found"), { status: 404 }));
  await tick();
  assert.ok(calls.length === g0 + 2 && calls[g0 + 1].url.startsWith("https://fx/next/"), "asked on the new link");
  hv.abort();
  await assert.rejects(hp, { name: "AbortError" });
  assert.equal(calls[g0 + 1].signal.aborted, true, "nobody waits: cancelled");
  // Another sign-in, or the Hub let go, meanwhile: nothing lands, nor is asked for it.
  const s0 = calls.length, signedOut = T.fetchWdTranscript(fx);
  ctx.loginSeq++;
  calls[s0].resolve(said("before"));
  await assert.rejects(signedOut, { name: "AbortError" });
  const got = T.fetchWdTranscript(fx);
  calls[s0 + 1].resolve(said("next"));
  await got;
  // What a Hub's logs left cached, by any view's key (a worker's, the history's grouped, a pane's, a machine's): a new
  // name keeps it; let go, it goes, log, plan, pages and freshness. Other Hubs' (one whose key begins alike) and this
  // Hub's stay.
  const caches = [threadCache, ctx.threadPlanCache, ctx.threadEarlierCache, ctx.wdHistoryEarlier, ctx.wdHistoryFetchedAt];
  const fxKeys = [fxKey, "grouped:" + fxKey, "p:pane!fx", "s:m!fx:codex:log"], others = ["h:H!a", "s:!a:codex:w1", "h:H!fx2", "h:H"];
  for (const m of caches) for (const k of [...fxKeys, ...others]) if (!m.has(k)) m.set(k, 1);
  linked = [linked[0], { key: "fx", url: "https://fx/next", token: "t", name: "renamed" }];
  await T.loadHubs();
  assert.ok(threadCache.get(fxKey)[0].text === "next" && caches.every((m) => [...fxKeys, ...others].every((k) => m.has(k))), "a new name keeps it");
  const unlinked = T.fetchWdTranscript(fx);
  linked = [linked[0]];
  await T.loadHubs();
  calls[s0 + 2].reject(Object.assign(new Error("not found"), { status: 404 }));
  await assert.rejects(unlinked, { name: "AbortError" });
  assert.equal(calls.length, s0 + 3);
  for (const m of caches) {
    assert.deepEqual(fxKeys.filter((k) => m.has(k)), [], "let go, its Hub's cache goes");
    assert.deepEqual(others.filter((k) => m.has(k)), others, "others' stay");
  }
  // Its chats waiting on it, linked again elsewhere under its key: a page back, the list of my messages, a run's steps.
  // What the old link answers lands nowhere, in the chat or its cache, its loading with it; another Hub's chat keeps its
  // own, and the new link's page lands.
  linked = [linked[0], { key: "fixture", url: "https://fixture/early", token: "t" }];
  await T.loadHubs();
  const k0 = calls.length;
  const paging = (sel, url, id) => {
    const el = els[sel] = {};
    T.resetEarlier(el, url, id);
    el._liveEarlier = 22; el._msgs = [{ kind: "user", text: "base" }];
    T.loadEarlier(el, { auto: true });
    return el;
  };
  const pane = paging("#thread", (c) => "/api/panes/pane!fixture/earlier?before=" + c, "p:pane!fixture");
  const other = paging("#wd-thread", (c) => "/api/transcript?session=w1&machine=m%21a&before=" + c, "s:m!a:codex:w1");
  const hist = els["#x-thread"] = { _workSteps: new Map(), _workURL: (w) => "/api/transcript/work?machine=m%21fixture&block=" + w.block };
  const card = { thread: hist, ovGen: 0, ovURL: "" };
  cards.push(card);
  T.openSessCard(card, "/api/transcript/overview?machine=m%21fixture", true);
  T.loadWorkSteps(hist, { dataset: { lazyWork: "b1" } });
  assert.deepEqual(calls.slice(k0).map((c) => c.url.split("/api/")[0]), ["https://fixture/early", "https://a2", "https://fixture/early", "https://fixture/early"]);
  linked = [linked[0], { key: "fixture", url: "https://fixture/current", token: "t" }];
  await T.loadHubs();
  for (const c of calls.slice(k0)) c.resolve(said("late"));
  await tick();
  assert.ok(!pane._older && !pane._loadingEarlier && !threadCache.has("p:pane!fixture"), "the old link's page lands nowhere");
  assert.ok(!card.ov && !hist._workSteps.has("b1"), "nor its list or steps");
  assert.ok(other._older[0].text === "late" && threadCache.get("s:m!a:codex:w1")[0].text === "late", "another Hub's lands");
  pane._liveEarlier = 22;
  const again = T.loadEarlier(pane, { auto: true });
  assert.ok(calls.at(-1).url.startsWith("https://fixture/current/"));
  calls.at(-1).resolve(said("current"));
  await again;
  assert.equal(threadCache.get("p:pane!fixture")[0].text, "current", "the new link's lands");

  // The history page keeps its grouped turns apart from a worker drawer's plain read of the same record ("h:" + id).
  assert.equal(T.wdTranscriptCacheKey({ id: "x" }), "h:x");
  assert.match(cut(h11, "  async function openHist(", "\n  }\n"), /const cacheKey = "grouped:" \+ key;[^\n]*\n[\s\S]*primeThread\(el, cacheKey\);[\s\S]*keepThread\(cacheKey, el\._msgs\);/);
  finished = true;
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("shared transcript read: %v\n%s", err, out)
	}
}
