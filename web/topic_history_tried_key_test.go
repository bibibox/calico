package web

import "testing"

// TestTopicHistoryTriedKeyRegression verifies all 4 state-machine fixes for
// topic history cold-fetch poisoning and near-window truncation:
//  1. Duplicate click on the same topic pill while a cold switch is in flight
//     reuses the pending request instead of self-canceling it.
//  2. Canceling an in-flight cold switch clears its triedKey so re-entering the
//     topic performs a fresh /api/super/topics/view fetch and renders full history.
//  3. Cross-topic switch clears triedKey even when the previous topic had a
//     near-window root distinct from the server true root, and
//     reconcileChatDeletion clears tdRootFetchTried alongside the LRU.
//  4. fetchThreadTopic returning null on an in-flight chat_revision bump does
//     not lock the topic with _loaded: true (retries once safely, and falls back
//     without _loaded: true if retry also returns null), and LRU hits resolve
//     using lruRec.rootId rather than downgrading to a truncated sup.topics row.
func TestTopicHistoryTriedKeyRegression(t *testing.T) {
	t.Parallel()

	const script = `
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

function extractFn(src, sig) {
  const start = src.indexOf(sig);
  if (start < 0) throw new Error("missing function: " + sig);
  const end = src.indexOf("\n  }", start);
  if (end < 0) throw new Error("unclosed function: " + sig);
  return src.slice(start, end + 4);
}

const topicViewCode = require("./testdata/topic-view-fns.cjs");
const nbSrc = ["js/17a-notebook-threads.js", "js/17-topic-view.js"].map((f) => fs.readFileSync(f, "utf8")).join("\n");
const lbSrc = fs.readFileSync("js/14-files-lightbox.js", "utf8");

const fns = [
  extractFn(lbSrc, "function reconcileChatDeletion("),
].join("\n\n");

assert.ok(nbSrc.includes("!tdLoadingRoot && !tdPageBusy && !th?.hasNewer &&"), "resolveFilteredSuperEntries must guard missId with !th?.hasNewer");
assert.equal(nbSrc.includes("keepTried"), false, "keepTried workaround must be removed");
assert.ok(nbSrc.includes('armPendingTopicSwitch(seq, "", topic, prev, { skipHash: opts.skipHash, '), "openTopicByTitle must forward skipHash to armPendingTopicSwitch");

function makeHarness() {
  const apiCalls = [];
  const commits = [];
  const savedLRU = new Map();

  const sup = {
    chat_revision: 1,
    earlier: true,
    entries: [
      { id: "e10", role: "user", text: "near A1", topic: "Topic A" },
      { id: "e11", role: "assistant", text: "near A2", topic: "Topic A" },
      { id: "e20", role: "user", text: "near B1", topic: "Topic B" },
      { id: "e21", role: "assistant", text: "near B2", topic: "Topic B" },
    ],
    topics: [
      { root_id: "e10", topic: "Topic A", latest_id: "e11", entry_ids: ["e10", "e11"], total_count: 60, has_older: false, has_newer: false },
      { root_id: "e20", topic: "Topic B", latest_id: "e21", entry_ids: ["e20", "e21"], total_count: 40, has_older: false, has_newer: false },
    ],
    threads: [],
  };

  let apiHandler = () => { throw new Error("unexpected api call"); };

  const ctx = {
    sup,
    view: "calico",
    cachePreAuth: false,
    pendingTopicRenameAnchor: null,
    activeThreadRoot: null,
    activeThreadAnchor: "",
    _topicFilterFallbackTopic: "",
    _threadTopicDetail: null,
    tdEntries: [],
    tdOpenSeq: 0,
    tdLoadingRoot: false,
    tdPageBusy: "",
    tdPageError: "",
    tdPageNoProgress: "",
    tdPageLastTriggerAt: 0,
    _topicHiddenHead: 0,
    tdRootFetchTried: new Set(),
    pendingTopicSwitch: null,
    ScrollController: { beginProgrammatic() {} },
    markProgrammaticScroll() {},
    superDraftKey: "main",
    _tdReplies: new Map(),
    _tdDraftRoots: new Map(),
    _topicSavedAnchorWin: null,
    lastUnpinnedTopicRoot: "", clearLastUnpinnedTopicIfMatch: () => false, migrateLastUnpinnedTopicRoot: () => false, rememberRecentUnpinnedTopic: () => false, _recentMatches: () => false,
    _topicFilterSavedMainPos: null,
    pendingOlderCommit: null,
    stickyRenderedQuotes: new Set(),
    _lastRenderedSuperEntries: null,
    older: [],
    olderMore: null,
    anchorWin: null,
    replyTo: null,
    setReply: () => {},
    invalidateEntryCaches: () => {},
    closeSuperSearchFn: null,
    hideSearchPanel: () => {},
    searchQuery: "",
    searchHits: [],
    searchFlat: [],
    closeThreadDrawer: () => {},
    promotedPendingKeys: new Map(),
    committingChatDeleteIds: new Set(),
    TOPIC_PENDING_SOFT_MS: 150,
    $: () => null,
    setTimeout: () => 1,
    clearTimeout: () => {},
    setNbLoading: () => {},
    renderSuper: () => {},
    toast: (msg) => { throw new Error("unexpected toast: " + msg); },
    tx: (k) => k,
    mkTopicEl: () => ({ appendChild() {}, style: { setProperty() {} }, remove() {} }),
    cleanTopicText: (s) => String(s || "").trim(),
    normalizeTopicKey: (s) => String(s || "").trim().toLowerCase(),
    entryIdNum: (id) => Number(String(id || "").replace(/^e/, "")) || 0,
    getSavedTopicScrollPos: () => null,
    _savedAnchor: () => "",
    allKnownEntries: () => sup.entries.slice(),
    computeReplyThreads: (entries) => {
      const byId = new Map((entries || []).map((e) => [e.id, e]));
      const allThreads = new Map();
      const allMsgToRoot = new Map();
      for (const t of sup.topics || []) {
        const list = (t.entry_ids || []).map((id) => byId.get(id)).filter(Boolean);
        const obj = {
          rootId: t.root_id,
          topic: t.topic,
          latest: { id: t.latest_id },
          entryIDs: t.entry_ids || [],
          totalCount: t.total_count || list.length,
          list,
          hasOlder: !!t.has_older,
          hasNewer: !!t.has_newer,
          paged: t.has_older != null && !!t.has_older,
        };
        allThreads.set(t.root_id, obj);
        for (const id of (t.entry_ids || [])) allMsgToRoot.set(id, t.root_id);
      }
      if (ctx._threadTopicDetail?.topic?.root_id) {
        const t = ctx._threadTopicDetail.topic;
        const tById = new Map(ctx.tdEntries.map((e) => [e.id, e]));
        const list = (t.entry_ids || []).map((id) => tById.get(id) || byId.get(id)).filter(Boolean);
        const obj = {
          rootId: t.root_id,
          topic: t.topic,
          latest: { id: t.latest_id },
          entryIDs: t.entry_ids || [],
          totalCount: t.total_count || list.length,
          list,
          hasOlder: !!t.has_older,
          hasNewer: !!t.has_newer,
          paged: !!t.has_older || !!t.has_newer,
        };
        allThreads.set(t.root_id, obj);
        for (const id of (t.entry_ids || [])) allMsgToRoot.set(id, t.root_id);
      }
      return { byId, allThreads, allMsgToRoot };
    },
    resolveThread: (info, rootId, anchorId = "") => {
      if (!info) return null;
      return info.allThreads.get(rootId)
        || (anchorId ? info.allThreads.get(info.allMsgToRoot.get(anchorId) || "") : null)
        || info.allThreads.get(info.allMsgToRoot.get(rootId) || "")
        || null;
    },
    activeThreadTopic: () => ctx._threadTopicDetail?.topic || null,
    mergeTdEntries: (entries) => {
      const m = new Map(ctx.tdEntries.map((e) => [e.id, e]));
      for (const e of (entries || [])) if (e?.id) m.set(e.id, e);
      ctx.tdEntries = [...m.values()].sort((a, b) => ctx.entryIdNum(a.id) - ctx.entryIdNum(b.id));
    },
    syncThreadTopicTail: () => false,
    tsLRUSaveActive: () => {
      if (ctx._threadTopicDetail?.topic?.root_id) {
        ctx.tsLRUSave(ctx._threadTopicDetail, ctx.tdEntries);
      }
    },
    tsLRUSave: (detail, entries) => {
      if (detail?.topic?.root_id) {
        savedLRU.set(detail.topic.root_id, {
          rootId: detail.topic.root_id,
          revision: detail.revision,
          topic: { ...detail.topic },
          entries: entries.slice(),
        });
      }
    },
    tsLRUGet: (rootId, topic) => {
      if (savedLRU.has(rootId)) return savedLRU.get(rootId);
      const tk = ctx.normalizeTopicKey(topic);
      for (const rec of savedLRU.values()) {
        if (tk && ctx.normalizeTopicKey(rec.topic?.topic) === tk) return rec;
      }
      return null;
    },
    clearTopicSliceLRU: () => { savedLRU.clear(); },
    commitTopicFilter: (canonRoot, focusMsgId, effAnchor, opts, info, prev) => {
      ctx.activeThreadRoot = canonRoot;
      ctx.activeThreadAnchor = effAnchor || "";
      const resolved = ctx.resolveThread(info, canonRoot, effAnchor);
      commits.push({ canonRoot, focusMsgId, effAnchor, _loaded: !!opts?._loaded, prev, resolved });
    },
    openTopicByTitle: () => {},
    ingestEntryFileMeta: () => {},
    flushParkedSuperRows: () => {},
    syncTopicStageUI: () => {},
    syncTopicFilterHash: () => {},
    viewScroller: () => null,
    isCalicoNearBottom: () => true,
    captureCalicoPos: () => null,
    focusEntryInTopicStage: () => {},
    mergeThreadPage: (prev, res) => res.topic,
    exitAnchorWindowToTail: () => {},
    api: (url) => {
      apiCalls.push(url);
      return apiHandler(url, apiCalls.length);
    },
    console,
    Promise,
    Set,
    Map,
    Array,
    String,
    Number,
    Object,
    encodeURIComponent,
    setTimeoutFn: setTimeout,
  };

  vm.createContext(ctx);
  vm.runInContext(topicViewCode(ctx) + "\n" + fns, ctx);

  return {
    ctx,
    apiCalls,
    commits,
    savedLRU,
    setApiHandler: (fn) => { apiHandler = fn; },
    flushMicrotasks: async () => {
      for (let i = 0; i < 40; i++) await Promise.resolve();
    },
  };
}

function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function fullTopicPayload(rootId, topic, count = 60, hasOlder = true) {
  const entry_ids = [];
  const entries = [];
  for (let i = 1; i <= count; i++) {
    const id = "e" + (1000 + i);
    entry_ids.push(id);
    entries.push({ id, role: i % 2 ? "user" : "assistant", text: topic + " #" + i, topic });
  }
  entry_ids[0] = rootId;
  entries[0].id = rootId;
  return {
    topic: {
      root_id: rootId,
      topic,
      latest_id: entry_ids.at(-1),
      entry_ids,
      total_count: hasOlder ? count + 10 : count,
      has_older: hasOlder,
      has_newer: false,
    },
    entries,
  };
}

(async () => {
  // Scenario 1: In-flight cold fetch + duplicate click on same pill reuses pending request;
  // P2: position override or skipHash mismatch does NOT silently reuse the in-flight request.
  {
    const h = makeHarness();
    const d1 = makeDeferred();
    h.setApiHandler(() => d1.promise);

    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    assert.equal(h.apiCalls.length, 1, "first click triggers cold fetch");
    assert.ok(h.ctx.pendingTopicSwitch, "pendingTopicSwitch must be armed");

    // Second click on same pill (same near-window rootId / fallbackTopic / skipHash)
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "topic a" });
    assert.equal(h.apiCalls.length, 1, "duplicate click must reuse in-flight request");
    assert.equal(h.commits.length, 0, "duplicate click must not prematurely commit 2-entry slice");

    d1.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    await h.flushMicrotasks();
    assert.equal(h.commits.length, 1, "resolved in-flight request commits once");
    assert.equal(h.commits[0].canonRoot, "e1", "commits server true root_id");
    assert.equal(h.commits[0].resolved.list.length, 60, "commits full 60 entries");
    assert.equal(h.commits[0].resolved.hasOlder, true, "preserves hasOlder=true");

    // P2: ignoreSavedPos or skipHash mismatch must start a new request instead of reusing.
    const h2 = makeHarness();
    const p1 = makeDeferred();
    const p2 = makeDeferred();
    h2.setApiHandler((_, n) => (n === 1 ? p1.promise : p2.promise));
    h2.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A", skipHash: false });
    assert.equal(h2.apiCalls.length, 1);
    h2.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A", skipHash: true });
    assert.equal(h2.apiCalls.length, 2, "skipHash mismatch must not silently reuse pendingTopicSwitch");
    p1.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    p2.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    await h2.flushMicrotasks();
    assert.equal(h2.commits.length, 1);

    const h3 = makeHarness();
    const q1 = makeDeferred();
    const q2 = makeDeferred();
    h3.setApiHandler((_, n) => (n === 1 ? q1.promise : q2.promise));
    h3.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    assert.equal(h3.apiCalls.length, 1);
    h3.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A", ignoreSavedPos: true });
    assert.equal(h3.apiCalls.length, 2, "ignoreSavedPos override must not silently reuse pendingTopicSwitch");
    q1.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    q2.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    await h3.flushMicrotasks();
    assert.equal(h3.commits.length, 1);
  }

  // Scenario 2: Cold fetch canceled -> re-enter topic still cold-fetches full history (no triedKey poisoning).
  {
    const h = makeHarness();
    const d1 = makeDeferred();
    const d2 = makeDeferred();
    h.setApiHandler((_, n) => (n === 1 ? d1.promise : d2.promise));

    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    assert.equal(h.apiCalls.length, 1);
    assert.ok(h.ctx.tdRootFetchTried.size > 0);

    // Cancel pending switch (simulates switching away to another view/topic).
    h.ctx.clearPendingTopicSwitch({ cancel: true });
    assert.equal(h.ctx.tdRootFetchTried.size, 0, "clearPendingTopicSwitch must delete triedKey");

    // Re-enter Topic A -> must cold fetch again instead of falling through to 2-row slice.
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    assert.equal(h.apiCalls.length, 2, "re-enter after cancel must issue fresh cold fetch");

    // Resolving stale d1 must be ignored.
    d1.resolve(fullTopicPayload("e1", "Topic A", 2, false));
    await h.flushMicrotasks();
    assert.equal(h.commits.length, 0, "stale canceled fetch must not commit");

    d2.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    await h.flushMicrotasks();
    assert.equal(h.commits.length, 1, "fresh fetch commits full slice");
    assert.equal(h.commits[0].resolved.list.length, 60, "renders full 60 entries");
  }

  // Scenario 3: Cross-topic switch with near-window root vs server true root + reconcileChatDeletion clears tdRootFetchTried.
  {
    const h = makeHarness();
    h.setApiHandler((url) => {
      if (url.includes("e11")) return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
      return Promise.resolve(fullTopicPayload("e2", "Topic B", 40, true));
    });

    // Inject a stale near-window triedKey for Topic A ("e10|e11") while active true root is "e1".
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e1");
    h.ctx.tdRootFetchTried.add("e10|e11");

    // Switch directly to Topic B (without returning to main chat).
    h.ctx.enterTopicFilter("e20", "", "e21", { fallbackTopic: "Topic B" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e2");
    assert.equal(h.ctx.tdRootFetchTried.has("e10|e11"), false, "cross-topic switch must clear stale near-window triedKey");

    // reconcileChatDeletion must clear both LRU and tdRootFetchTried.
    h.ctx.tdRootFetchTried.add("e20|e21");
    h.ctx.reconcileChatDeletion({ chat_revision: 2, deleted_entries: ["e999"], entries: h.ctx.sup.entries });
    assert.equal(h.ctx.tdRootFetchTried.size, 0, "reconcileChatDeletion must clear tdRootFetchTried");
  }

  // Scenario 4a: fetchThreadTopic returns null on multiple chat_revision races -> retries while rev changes (up to 3),
  // never locks _loaded:true on fallback, and sets tdPageError="before" when falling back to truncated slice.
  {
    const h = makeHarness();
    let call = 0;
    h.setApiHandler(() => {
      call++;
      if (call <= 2) {
        // Two consecutive in-flight chat_revision bumps.
        h.ctx.sup.chat_revision = call + 1;
        return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
      }
      return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    });

    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h.flushMicrotasks();
    assert.equal(h.apiCalls.length, 3, "two chat_revision races retry until succeeding on attempt 3");
    assert.equal(h.commits.length, 1, "retry commits full topic");
    assert.equal(h.commits[0].canonRoot, "e1");
    assert.equal(h.commits[0].resolved.list.length, 60);
    assert.equal(h.ctx.tdPageError, "", "successful retry clears tdPageError");

    // Exhaust retry budget with continuous chat_revision bumps -> fallback must NOT set _loaded:true and MUST expose tdPageError="before".
    const hCap = makeHarness();
    let capAllowSuccess = false;
    let capReturnNull = false;
    hCap.setApiHandler(() => {
      if (capAllowSuccess) return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
      if (capReturnNull) return Promise.resolve(null);
      hCap.ctx.sup.chat_revision += 1;
      return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
    });
    hCap.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await hCap.flushMicrotasks();
    assert.equal(hCap.apiCalls.length, 4, "1 initial + max 3 rev retries = 4 calls");
    assert.equal(hCap.commits.length, 1, "falls back after retry cap");
    assert.equal(hCap.commits[0]._loaded, false, "fallback after rev race cap must NOT lock with _loaded:true");
    assert.equal(hCap.ctx.tdRootFetchTried.size, 0, "fallback must leave triedKey clear");
    assert.equal(hCap.ctx.tdPageError, "before", "fallback on missing slice must expose tdPageError='before' retry banner");

    // P1: clicking retry button on degraded fallback (activeThreadTopic()===null) must actually fetch;
    // first retry fails (returns null) -> keeps tdPageError="before".
    capReturnNull = true;
    const ret1 = await hCap.ctx.loadThreadPage("before", { auto: false });
    await hCap.flushMicrotasks();
    assert.equal(ret1, true, "manual retry on degraded fallback must invoke ensureTopicSliceLoaded");
    assert.equal(hCap.apiCalls.length, 5, "manual retry must issue fetch request");
    assert.equal(hCap.ctx.tdPageError, "before", "failed retry must keep tdPageError='before' so user can retry again");

    // Second manual retry succeeds -> clears tdPageError and hydrates full 60 entries.
    capReturnNull = false;
    capAllowSuccess = true;
    const ret2 = await hCap.ctx.loadThreadPage("before", { auto: false });
    await hCap.flushMicrotasks();
    assert.equal(ret2, true, "second manual retry invokes ensureTopicSliceLoaded");
    assert.equal(hCap.apiCalls.length, 6, "second manual retry issues fetch request");
    assert.equal(hCap.ctx.tdPageError, "", "successful retry clears tdPageError");
    assert.equal(hCap.ctx.activeThreadRoot, "e1", "successful retry updates activeThreadRoot to true root");
    assert.equal(hCap.ctx.tdEntries.length, 60, "successful retry restores full 60 entries");

    // When chat_revision did NOT change and server returned null -> no retry spin, fallback exposes tdPageError="before".
    const h2 = makeHarness();
    h2.setApiHandler(() => Promise.resolve(null));
    h2.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h2.flushMicrotasks();
    assert.equal(h2.apiCalls.length, 1, "non-revision null response must not retry spin");
    assert.equal(h2.commits.length, 1, "falls back immediately");
    assert.equal(h2.commits[0]._loaded, false, "fallback after null must NOT lock topic with _loaded:true");
    assert.equal(h2.ctx.tdRootFetchTried.size, 0, "fallback after null must leave triedKey clear");
    assert.equal(h2.ctx.tdPageError, "before", "fallback on missing slice exposes tdPageError='before'");

    // P2: cross-topic fallback must clear old _threadTopicDetail & tdEntries BEFORE computing freshInfo.
    const hCross = makeHarness();
    hCross.setApiHandler((url) => url.includes("e11") ? Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true)) : Promise.resolve(null));
    hCross.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await hCross.flushMicrotasks();
    assert.equal(hCross.ctx.activeThreadRoot, "e1");
    assert.equal(hCross.ctx.tdEntries.length, 60);
    hCross.ctx.enterTopicFilter("e20", "", "e21", { fallbackTopic: "Topic B" });
    await hCross.flushMicrotasks();
    assert.equal(hCross.ctx.activeThreadRoot, "e20");
    assert.equal(hCross.ctx._threadTopicDetail, null, "cross-topic fallback resets _threadTopicDetail");
    assert.equal(hCross.ctx.tdEntries.length, 0, "cross-topic fallback clears stale tdEntries from previous topic");
    assert.equal(hCross.ctx.tdPageError, "before", "cross-topic fallback exposes retry banner");
  }

  // Scenario 4b: LRU hit resolves using lruRec.rootId ("e1") instead of downgrading to sup.topics near-window ("e10").
  {
    const h = makeHarness();
    const cached = fullTopicPayload("e1", "Topic A", 60, true);
    h.savedLRU.set("e1", {
      rootId: "e1",
      revision: 1,
      topic: cached.topic,
      entries: cached.entries,
    });

    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h.flushMicrotasks();
    assert.equal(h.apiCalls.length, 0, "LRU hit must not fire cold fetch");
    assert.equal(h.commits.length, 1, "LRU hit commits immediately");
    assert.equal(h.commits[0].canonRoot, "e1", "LRU hit must keep server true rootId");
    assert.equal(h.commits[0].resolved.list.length, 60, "LRU hit must keep full 60 entries");
    assert.equal(h.commits[0].resolved.hasOlder, true, "LRU hit must preserve hasOlder=true (not downgrade to sup.topics near-window false)");
  }

  // Scenario 5 (P0): A(60) -> cold switch B(40) -> LRU switch back to A -> LRU switch back to B must NOT overwrite B's 40-entry LRU with empty tdEntries!
  {
    const h = makeHarness();
    h.setApiHandler((url) => {
      if (url.includes("e11")) return Promise.resolve(fullTopicPayload("e1", "Topic A", 60, true));
      return Promise.resolve(fullTopicPayload("e2", "Topic B", 40, true));
    });

    // 1) Cold enter Topic A (60 entries)
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e1");
    assert.equal(h.savedLRU.get("e1")?.entries?.length, 60);

    // 2) Cold enter Topic B (40 entries)
    h.ctx.enterTopicFilter("e20", "", "e21", { fallbackTopic: "Topic B" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e2");
    assert.equal(h.savedLRU.get("e2")?.entries?.length, 40);

    // 3) LRU switch back to Topic A -> MUST preserve Topic B's full 40 entries in LRU!
    h.ctx.enterTopicFilter("e10", "", "e11", { fallbackTopic: "Topic A" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e1");
    assert.equal(h.savedLRU.get("e2")?.entries?.length, 40, "switching to A via LRU must NOT overwrite B's 40-entry LRU with empty tdEntries");

    // 4) LRU switch back to Topic B -> MUST still render all 40 entries!
    h.ctx.enterTopicFilter("e20", "", "e21", { fallbackTopic: "Topic B" });
    await h.flushMicrotasks();
    assert.equal(h.ctx.activeThreadRoot, "e2");
    assert.equal(h.commits.at(-1).resolved.list.length, 40, "returning to B via LRU must keep all 40 entries");
    assert.equal(h.commits.at(-1).resolved.hasOlder, true, "returning to B via LRU must keep hasOlder=true");
    assert.equal(h.savedLRU.get("e1")?.entries?.length, 60, "returning to B via LRU must preserve A's 60-entry LRU");
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, ".", script)
	if err != nil {
		t.Fatalf("topic history triedKey regression failed: %v\n%s", err, string(out))
	}
}
