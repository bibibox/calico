"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

function runInPlaceTopicPagingTests() {
  const requests = [];
  let reply;
  let renderCount = 0;
  let fakeNow = 10000;
  const ctx = vm.createContext({
    $: () => null,
    $$: () => [],
    document: {
      addEventListener() {},
      querySelector: () => null,
      querySelectorAll: () => [],
      activeElement: null,
      hidden: false,
    },
    window: {},
    location: { hash: "#/calico" },
    replaceHash() {},
    store: { get: (_, d) => d, set() {}, del() {} },
    thPopList: null,
    esc: String,
    curLang: () => "en",
    entryKey: e => e.id,
    entryIdNum: id => Number(String(id || "").replace(/^e/, "")) || 0,
    sup: {},
    view: "calico",
    older: [],
    pendingSays: [],
    promotedPendingKeys: new Map(),
    getWorkerLookup: () => ({ byName: new Map() }),
    isHiddenSuperEntry: () => false,
    toValidTs: () => 0,
    resolveThread: (info, rootId, anchorId = "") => {
      if (!info || !rootId) return null;
      const map = info.allThreads || info.threads;
      return map?.get(rootId)
        || (anchorId ? map?.get((info.allMsgToRoot || info.msgToRoot)?.get(anchorId) || "") : null)
        || map?.get((info.allMsgToRoot || info.msgToRoot)?.get(rootId) || "")
        || null;
    },
    activeThreadRoot: "e1",
    activeThreadAnchor: "e10",
    activeWorkerKey: "",
    tdRootFetchTried: new Set(),
    identityProfile: { rev: 0 },
    superSearchOpen: false,
    pickOpen: false,
    dirCtx: null,
    chpOpen: false,
    sideOverlayOpen: false,
    openInlineDecisionId: null,
    notesOpen: false,
    pinnedTopicsLocal: new Map(),
    serverHasPinnedTopics: false,
    _topicPinAppliedSeq: 0,
    _topicPinSeq: 0,
    _topicPinSettledSeq: new Map(),
    addEventListener() {},
    isLayoutGliding: () => false,
    ScrollController: { capturePrependAnchor: () => null },
    clearTimeout,
    setTimeout,
    queueMicrotask,
    performance: { now: () => fakeNow },
    renderSuper: () => { renderCount++; },
    renderCalicoThreadsMenu: () => {},
    invalidateCalicoThreadsMenu: () => {},
    invalidateEntryCaches: () => {},
    syncActiveThreadMarks: () => {},
    allKnownEntries: () => [...(ctx.sup?.entries || []), ...vm.runInContext("tdEntries", ctx)],
    pendingChatDeleteSig: () => "",
    isPendingChatDelete: () => false,
    cleanTopicText: (s) => String(s || "").trim(),
    normalizeTopicKey: (s) => String(s || "").trim().toLowerCase(),
    normalizePinnedTopicKey: (s) => String(s || "").trim().toLowerCase(),
    topicCandidatePinKeys: (th) => [String(th?.topic || "").trim().toLowerCase()].filter(Boolean),
    isTopicRowPinned: () => false,
    syncPinnedTopicsFallbackFromState: () => {},
    viewScroller: () => ({ scrollTop: 0, scrollHeight: 1000, clientHeight: 600 }),
    captureCalicoPos: () => ({ atBottom: true, scrollTop: 0 }),
    api: url => { requests.push(url); return reply(); },
  });
  for (const file of ["i18n.js", "js/04c-calico-chat-threads.js", "js/04d-calico-chat-paging.js", "js/17a-notebook-threads.js", "js/17-topic-view.js"]) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, "..", file), "utf8"), ctx, { filename: file });
  }
  ctx.CalicoI18n.setLang("en");
  ctx.tx = (key, fallback, vars) => ctx.CalicoI18n.t(key, vars, fallback);

  const messages = ids => ids.map(id => ({ id, role: "calico", topic: "Sketches", text: id }));
  function page(ids, older, newer, latest = "e30", total = 5) {
    return {
      topic: {
        root_id: "e1",
        latest_id: latest,
        latest_role: "calico",
        latest_at: "2026-12-17T08:00:00Z",
        entry_ids: ids,
        topic: "Sketches",
        total_count: total,
      },
      entries: messages(ids),
      has_older: older,
      has_newer: newer,
    };
  }
  const thread = () => ctx.computeReplyThreads(vm.runInContext("tdEntries", ctx)).allThreads.get("e1");
  const loaded = () => Array.from(thread().list, e => e.id);
  const pageItems = () => {
    const p = ctx.getTopicSlicePageItems();
    return { before: p.beforeItems[0] || null, after: p.afterItems[0] || null };
  };

  return (async () => {
    // 1. Initial slice fetch populates tdEntries without polluting older[]
    reply = () => page(["e9", "e10", "e20"], true, true);
    await ctx.fetchThreadTopic("entry", "e10", () => true);
    assert.deepEqual(loaded(), ["e9", "e10", "e20"]);
    assert.equal(ctx.older.length, 0, "cold topic slice must never pollute main older[] array");
    assert.equal(pageItems().before, null, "idle paged state renders zero manual buttons");
    assert.equal(pageItems().after, null, "idle paged state renders zero manual buttons");

    // 2. Live snapshot tail overlap marks has_newer cleanly without dropping slice
    ctx.sup = {
      topics: [{ ...page(["e20", "e30", "e40"], false, false, "e40").topic, root_id: "e20" }],
      entries: messages(["e20", "e30", "e40"]),
    };
    ctx.syncThreadTopicTail();
    ctx.syncThreadTopicTail();
    assert.deepEqual(loaded(), ["e9", "e10", "e20"]);
    assert.ok(thread().hasNewer);

    // 3. Before page load dedupes concurrent requests and renders frameless loading status
    let resume;
    reply = () => new Promise(resolve => { resume = resolve; });
    const pending = ctx.loadThreadPage("before");
    await ctx.loadThreadPage("before");
    assert.equal(requests.length, 2);
    assert.match(requests.at(-1), /entry=e10&before=e9$/);
    const loadingBefore = pageItems().before?.render() || "";
    assert.match(loadingBefore, /class="topic-slice-status is-loading"/);
    assert.match(loadingBefore, /Loading earlier messages…/);
    assert.doesNotMatch(loadingBefore, /<button|\bbtn\b/);
    resume(page(["e9", "e1"], false, true));
    await pending;
    assert.deepEqual(loaded(), ["e1", "e9", "e10", "e20"]);
    assert.equal(thread().hasOlder, false);
    assert.equal(thread().hasNewer, true);
    assert.equal(pageItems().before, null);

    // 4. Error renders frameless retry button and blocks auto-retry loop until manual retry
    reply = () => { throw new Error("offline"); };
    await ctx.loadThreadPage("after");
    const errAfter = pageItems().after?.render() || "";
    assert.match(errAfter, /class="topic-slice-status is-error is-after"/);
    assert.match(errAfter, /class="topic-slice-retry" data-topic-page="after"/);
    assert.match(errAfter, /Retry/);
    assert.doesNotMatch(errAfter, /\bbtn\b/);
    const autoSkipped = await ctx.loadThreadPage("after", { auto: true });
    assert.equal(autoSkipped, false, "auto-trigger refuses to loop while direction is in error state");

    // 5. Manual retry clears error and finishes newer tail
    reply = () => page(["e30"], true, false);
    await ctx.loadThreadPage("after");
    assert.match(requests.at(-1), /entry=e10&after=e20$/);
    assert.ok(thread().hasNewer, "stale page cannot erase pending tail");
    reply = () => page(["e40"], true, false, "e40", 6);
    await ctx.loadThreadPage("after");
    assert.equal(thread().hasOlder, false);
    assert.equal(thread().hasNewer, false);
    assert.equal(pageItems().after, null);

    // 6. Live tail merges new entries seamlessly when has_newer === false
    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e40", "e41"], false, false, "e41").topic];
    ctx.sup.entries = messages(["e40", "e41"]);
    ctx.syncThreadTopicTail();
    assert.deepEqual(loaded(), ["e1", "e9", "e10", "e20", "e30", "e40", "e41"]);
    assert.ok(renderCount > 0, "paging triggers in-place #super-thread rerenders");

    // 6b. Stale precomputed knownThreadInfo passed to resolveFilteredSuperEntries must NOT drop just-promoted send
    const reqsBefore6b = requests.length;
    ctx.sup.topics = [page(["e40", "e41", "e42"], false, false, "e42", 7).topic];
    ctx.sup.entries = messages(["e40", "e41", "e42"]);
    const knownBefore6b = ctx.allKnownEntries();
    const staleInfo6b = ctx.computeReplyThreads(knownBefore6b);
    const slice6b = ctx.resolveFilteredSuperEntries(knownBefore6b, staleInfo6b);
    assert.deepEqual(Array.from(slice6b.entries, e => e.id), ["e1", "e9", "e10", "e20", "e30", "e40", "e41", "e42"],
      "just-sent entry must stay visible on the exact SSE render without disappearing for a frame");
    assert.equal(slice6b.th.hasNewer, false);
    assert.equal(requests.length, reqsBefore6b, "no redundant /api/super/topics/view fetch");

    // 6c. Cold topic whose previous latest_id (e42) is outside sup.entries (earlier=true) bridges single send seamlessly
    const reqsBefore6c = requests.length;
    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e1", "e42", "e200"], false, false, "e200", 8).topic];
    ctx.sup.entries = messages(["e180", "e200"]);
    const knownBefore6c = ctx.allKnownEntries();
    const staleInfo6c = ctx.computeReplyThreads(knownBefore6c);
    const slice6c = ctx.resolveFilteredSuperEntries(knownBefore6c, staleInfo6c);
    assert.deepEqual(Array.from(slice6c.entries, e => e.id), ["e1", "e9", "e10", "e20", "e30", "e40", "e41", "e42", "e200"],
      "cold topic send outside sup.entries tail window must append in-place without bounce or refetch");
    assert.equal(slice6c.th.hasNewer, false);
    assert.equal(slice6c.th.totalUnknown, false);
    assert.equal(requests.length, reqsBefore6c, "cold single send must not trigger refetch");

    // 6d. Cold topic with >=2 prior IDs before previous latest_id bridges multi-entry tail (user send + reply)
    const reqsBefore6d = requests.length;
    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e1", "e42", "e200", "e201", "e202"], false, false, "e202", 10).topic];
    ctx.sup.entries = messages(["e201", "e202"]);
    const slice6d = ctx.resolveFilteredSuperEntries(ctx.allKnownEntries(), ctx.computeReplyThreads(ctx.allKnownEntries()));
    assert.deepEqual(Array.from(slice6d.entries, e => e.id), ["e1", "e9", "e10", "e20", "e30", "e40", "e41", "e42", "e200", "e201", "e202"]);
    assert.equal(slice6d.th.hasNewer, false);
    assert.equal(requests.length, reqsBefore6d);

    // 6e. Deep-cold rapid double-send coalesced into 1 SSE tick (previous latest evicted from LIMIT-2 tailIDs) bridges via promotedPendingKeys
    const reqsBefore6e = requests.length;
    ctx.promotedPendingKeys.set("e700", "_p10");
    ctx.promotedPendingKeys.set("e701", "_p11");
    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e1", "e700", "e701"], false, false, "e701", 12).topic];
    ctx.sup.entries = messages(["e700", "e701"]);
    const slice6e = ctx.resolveFilteredSuperEntries(ctx.allKnownEntries(), ctx.computeReplyThreads(ctx.allKnownEntries()));
    assert.deepEqual(Array.from(slice6e.entries, e => e.id).slice(-3), ["e202", "e700", "e701"]);
    assert.equal(slice6e.th.hasNewer, false);
    assert.equal(requests.length, reqsBefore6e);

    // 6f. Gap safety guard: non-local multi-entry jump from root-only cold topic still marks totalUnknown/hasNewer
    reply = () => page(["e1"], false, false, "e1", 1);
    await ctx.fetchThreadTopic("entry", "e1", () => true);
    ctx.promotedPendingKeys.clear();
    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e1", "e800", "e801"], false, false, "e801", 5).topic];
    ctx.sup.entries = messages(["e800", "e801"]);
    assert.equal(ctx.syncThreadTopicTail(), true);
    assert.equal(thread().hasNewer, true, "unproven multi-entry gap from root must fall back to server paging");
    assert.equal(thread().totalUnknown, true);

    // 7. Auto-paging cooldown & scroll-edge trigger
    reply = () => page(["e2", "e3"], true, false, "e41", 10);
    await ctx.fetchThreadTopic("entry", "e3", () => true);
    fakeNow += 1000;
    let triggered = ctx.maybeAutoLoadTopicPage({ direction: "before", st: 40, ch: 600, sh: 2000 });
    assert.equal(triggered, true, "near-top scroll triggers auto before load");
  })();
}

function runStaticGuardTests() {
  const rootDir = path.join(__dirname, "..", "..");
  const renderJs = fs.readFileSync(path.join(rootDir, "web/js/06-super-render.js"), "utf8");
  const i18nJs = fs.readFileSync(path.join(rootDir, "web/i18n.js"), "utf8");

  const syncTailIdx = renderJs.indexOf("if (topicFiltered) syncThreadTopicTail();");
  const knownIdx = renderJs.indexOf("const knownEntries = allKnownEntries();", renderJs.indexOf("function resolveSuperEntriesForRender()"));
  assert.ok(syncTailIdx > 0 && knownIdx > syncTailIdx, "resolveSuperEntriesForRender must sync topic tail before allKnownEntries/computeReplyThreads");
  assert.equal(fs.existsSync(path.join(rootDir, "web/js/17-thread-drawer.js")), false, "17-thread-drawer.js must be deleted");

  for (const key of ["drawer.threadLoadingEarlier", "drawer.threadLoadingLater"]) {
    assert.equal(i18nJs.split(`"${key}":`).length - 1, 2, `${key} must be defined in both ZH and EN`);
  }
}

async function run() {
  await runInPlaceTopicPagingTests();
  runStaticGuardTests();
}
run().catch(err => { console.error(err); process.exitCode = 1; });
