package web

import "testing"

// TestTopicWorkerOnlyMigrationAndGuards verifies P1-1 and P2 frontend behavior
// for synthetic worker-only topic views ("topic:<key>"):
//  1. Non-local SSE first real message arrival bridges directly from empty state
//     (never has_newer=true / entry_ids=[]) and atomically migrates detail,
//     activeThreadRoot, URL hash, LRU cache, and scroll pos to live.root_id,
//     preventing duplicate allThreads slots and permanently-unread replies.
//  2. Local first message send + SSE promotion migrates atomically with zero
//     duplicates and subsequent replies marked read cleanly.
//  3. loadThreadPage("after"/"before") and fetchThreadTopic never emit 400
//     requests for synthetic "topic:<key>" roots or undefined cursors.
//  4. computeReplyThreads, isTopicVisuallyUnread, and syncTopicReadFromMainViewport
//     handle the pre-migration overlap window cleanly without duplicates or stuck unread.
//  5. hasTopicSliceMissing treats paged empty views as loaded (not missing) while
//     keeping unpaged empty stubs and non-empty missing views marked missing.
//  6. reconcileChatDeletion does not close an open worker-only topic on unrelated
//     non-deletion chat_revision bumps, and closes cleanly if the server returns 404.
//  7. Closed worker-only topic preserves Closed=true so the topbar keeps Reopen.
func TestTopicWorkerOnlyMigrationAndGuards(t *testing.T) {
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
const thSrc = fs.readFileSync("js/04c-calico-chat-threads.js", "utf8");
const chSrc = fs.readFileSync("js/04-calico-chat.js", "utf8");
const pgSrc = fs.readFileSync("js/04d-calico-chat-paging.js", "utf8");
const auSrc = fs.readFileSync("js/01-auth-state-notify.js", "utf8");

const code = [
  extractFn(auSrc, "function stripPinnedTopicDisplayString("),
  extractFn(auSrc, "function topicLatestUnreadCandidate("),
  extractFn(auSrc, "function isTopicUnread("),
  extractFn(auSrc, "function isTopicVisuallyUnread("),
  extractFn(auSrc, "function markTopicRead("),
  extractFn(auSrc, "function syncTopicReadFromMainViewport("),
  extractFn(thSrc, "function topicThread("),
  extractFn(thSrc, "function computeReplyThreads("),
  extractFn(chSrc, "function resolveThread("),
  extractFn(pgSrc, "function mergeTdEntries("),
  extractFn(pgSrc, "function allKnownEntries("),
  extractFn(lbSrc, "function reconcileChatDeletion("),
].join("\n\n");

function workerOnlyPayload(topic = "CirclePhase1", extra = {}) {
  const key = topic.trim().toLowerCase();
  return {
    topic: {
      root_id: "topic:" + key,
      latest_id: "",
      topic,
      title: topic,
      total_count: 0,
      reply_count: 0,
      workers: ["impl-circle-phase1"],
      active_workers: extra.closed ? [] : ["impl-circle-phase1"],
      ...extra,
    },
    entries: [],
    has_older: false,
    has_newer: false,
  };
}

function makeHarness() {
  const apiCalls = [];
  const hashHistory = [];
  const markReadSends = [];
  let apiHandler = () => Promise.resolve(null);

  const sup = {
    chat_revision: 1,
    earlier: false,
    entries: [
      { id: "e10", role: "user", text: "other topic", topic: "MainDev" },
    ],
    topics: [
      { root_id: "e10", topic: "MainDev", latest_id: "e10", entry_ids: ["e10"], total_count: 1 },
    ],
    threads: [],
    workers: [
      { name: "impl-circle-phase1", topic: "CirclePhase1", thread: "chat:main", status: "waiting" },
    ],
    ended_worker_index: [],
  };

  const mockScroller = {
    clientHeight: 600,
    scrollTop: 0,
    getBoundingClientRect: () => ({ top: 0, bottom: 600, height: 600 }),
  };
  const mockBox = { parentElement: mockScroller, querySelector: () => null };

  const ctx = {
    sup,
    view: "calico",
    cachePreAuth: false,
    location: { hash: "#/calico" },
    document: { hidden: false },
    activeThreadRoot: null,
    activeThreadAnchor: "",
    _topicFilterFallbackTopic: "",
    _topicFilterHashSynced: false,
    _threadTopicDetail: null,
    tdEntries: [],
    tdOpenSeq: 0,
    tdLoadingRoot: false,
    tdPageBusy: "",
    tdPageError: "",
    tdPageNoProgress: "",
    tdPageLastTriggerAt: 0,
    _tdLoadLock: { rootSeq: 0, rootTriedKey: "", pageSeq: 0 },
    tdTopicRevisionReload: null,
    tdTopicRevisionReloadGen: 0,
    _topicHiddenHead: 0,
    _tsbUiSig: "",
    _lastMarkedRoot: null,
    _nbWkExpRoot: "",
    tsbRenameState: null,
    _topicInfoCache: null,
    _knownEntriesCache: null,
    _lastRenderedSuperEntries: null,
    _topicSliceLRU: new Map(),
    _topicScrollPos: new Map(),
    tdRootFetchTried: new Set(),
    pendingTopicSwitch: null,
    ScrollController: { beginProgrammatic() {} },
    markProgrammaticScroll() {},
    superDraftKey: "main", MAIN_DRAFT: "main",
    readDraftMapFromStore: () => new Map(),
    writeDraftMapToStore: () => {},
    _tdReplies: new Map(),
    _tdDraftRoots: new Map(),
    _topicSavedAnchorWin: null,
    lastUnpinnedTopicRoot: "", clearLastUnpinnedTopicIfMatch: () => false, migrateLastUnpinnedTopicRoot: () => false, rememberRecentUnpinnedTopic: () => false, _recentMatches: () => false,
    _topicFilterSavedMainPos: null,
    pendingOlderCommit: null,
    pendingTopicRenameAnchor: null,
    stickyRenderedQuotes: new Set(),
    pendingSays: [],
    promotedPendingKeys: new Map(),
    older: [],
    olderMore: null,
    anchorWin: null,
    replyTo: null,
    committingChatDeleteIds: new Set(),
    superSearchOpen: false,
    readCursorId: "e10",
    serverReadCursorId: "e10",
    activeCardPendingIdSet: () => new Set(),
    _sessionReadEntryIds: new Map(),
    _sessionReadGen: 0,
    topicFloorId: "e10",
    _hasAnyTopicUnread: false,
    _lastTopicScanKey: "",
    _lastTopicViewportKey: "",
    _topicReadSyncLastAt: 0,
    _topicDwellTimers: new Map(),
    updateReloadPassiveReadPaused: false,
    sessionUnreadMarkerId: "",
    thPopList: null,
    TOPIC_SLICE_LRU_MAX: 8,
    TOPIC_PENDING_SOFT_MS: 150,
    TOPIC_INIT_TAIL: 20,
    TOPIC_TAIL_STEP: 20,
    TD_AUTO_PAGE_COOLDOWN_MS: 350,
    TD_CACHE_MAX: 400,
    TOPIC_READ_DWELL_MS: 1400,
    identityProfile: { rev: 1 },
    curLang: () => "en",
    tx: (k, d) => d || k,
    $: (sel) => (sel === "#super-thread" ? mockBox : null),
    setTimeout: () => 1,
    clearTimeout: () => {},
    performance: { now: () => Date.now() },
    replaceHash: (h) => { ctx.location.hash = h; hashHistory.push(h); },
    isWindowUnfocused: () => false,
    isUserRecentlyActive: () => true,
    isMainChatObscuredForRead: () => false,
    isSubstantiveUnread: (e) => e?.role === "calico",
    entriesFingerprint: (es) => (es || []).map((e) => e?.id || e?._localId || "").join(","),
    effectiveReadCursorNum: () => Math.max(ctx.entryIdNum(ctx.readCursorId), ctx.entryIdNum(ctx.serverReadCursorId)),
    topicFloorNum: () => ctx.entryIdNum(ctx.topicFloorId),
    serverReadIds: () => new Set(),
    isTopicEntryRead: (id) => ctx._sessionReadEntryIds.has(id),
    sendTopicRead: (id, advance) => { ctx._sessionReadEntryIds.set(id, { advance }); markReadSends.push(id); },
    clearTopicDwellTimer: () => {},
    clearAllTopicDwellTimers: () => {},
    applyPendingReadCursor: () => {},
    commitChatRead: () => {},
    computeUnreadInfo: () => ({ count: 0 }),
    clearUnreadMarker: () => {},
    updateSuperJump: () => {},
    renderSide: () => {},
    renderCalicoThreadsMenu: () => {},
    setNbLoading: () => {},
    setReply: () => {},
    hideSearchPanel: () => {},
    closeSuperSearchFn: null,
    closeThreadDrawer: () => { ctx.activeThreadRoot = null; ctx._threadTopicDetail = null; },
    exitTopicFilter: () => { ctx.activeThreadRoot = null; ctx._threadTopicDetail = null; },
    isWideNotesViewport: () => true,
    DrawerShell: { clearNotesOverlay: () => {} },
    searchQuery: "",
    searchHits: [],
    searchFlat: [],
    mkTopicEl: () => ({ appendChild() {}, style: { setProperty() {} }, remove() {} }),
    cleanTopicText: (s) => String(s || "").trim(),
    cleanNotebookTitle: (s) => String(s || "").trim(),
    topicDisp: (s) => ctx.cleanTopicText(ctx.stripPinnedTopicDisplayString(String(s || ""))),
    normalizeTopicKey: (s) => String(s || "").trim().toLowerCase(),
    normalizePinnedTopicKey: (s) => String(s || "").trim().toLowerCase(),
    isTopicRowPinned: () => false,
    topicDotTone: () => "0",
    entryKey: (e) => e?.id || e?._localId || "",
    entryIdNum: (id) => Number(String(id || "").replace(/^e/, "")) || 0,
    toValidTs: () => 0,
    threadWhoLabel: (m) => m?.role || "",
    threadEntryPlainText: (e) => e?.text || "",
    threadTitleFromText: (t) => t || "",
    topicsConflict: (a, b) => !!(a && b && a.toLowerCase() !== b.toLowerCase()),
    isPendingChatDelete: () => false,
    pendingChatDeleteSig: () => "",
    isHiddenSuperEntry: () => false,
    getWorkerLookup: () => ({ byName: new Map() }),
    liveChatEntries: () => ctx.sup.entries.concat(ctx.pendingSays),
    invalidateEntryCaches: () => { ctx._knownEntriesCache = null; ctx._topicInfoCache = null; },
    exitAnchorWindowToTail: () => {},
    getSavedTopicScrollPos: () => null,
    _savedAnchor: () => "",
    syncTopicStageUI: () => {},
    syncNotebookActiveArtifactMarks: () => {},
    flushParkedSuperRows: () => {},
    ingestEntryFileMeta: () => {},
    viewScroller: () => mockScroller,
    isCalicoNearBottom: () => true,
    captureCalicoPos: () => null,
    focusEntryInTopicStage: () => true,
    toast: () => {},
    renderSuper: () => {
      if (ctx.activeThreadRoot) {
        const k = ctx.allKnownEntries();
        ctx.resolveFilteredSuperEntries(k, ctx.computeReplyThreads(k));
      }
    },
    commitTopicFilter: (canonRoot, focusMsgId, effAnchor, opts) => {
      ctx.activeThreadRoot = canonRoot;
      ctx.activeThreadAnchor = effAnchor || canonRoot;
      ctx._topicFilterFallbackTopic = ctx.cleanTopicText(opts?.fallbackTopic || "");
      if (!opts?.skipHash) ctx.syncTopicFilterHash(canonRoot);
      ctx.renderSuper();
    },
    api: (url) => { apiCalls.push(url); return apiHandler(url, apiCalls.length); },
    console, Promise, Set, Map, Array, String, Number, Object, Math, Date, encodeURIComponent,
  };
  vm.createContext(ctx);
  vm.runInContext(topicViewCode(ctx) + "\n" + code, ctx);
  return {
    ctx,
    apiCalls,
    hashHistory,
    markReadSends,
    setApi: (fn) => { apiHandler = fn; },
    flush: async () => { for (let i = 0; i < 60; i++) await Promise.resolve(); },
  };
}

(async () => {
  // 1) P1-1 Non-local SSE first real message arrival -> direct bridge + atomic migration + zero 400 + subsequent reply read
  {
    const h = makeHarness();
    h.setApi(() => Promise.resolve(workerOnlyPayload("CirclePhase1")));
    await h.ctx.openTopicByTitle("CirclePhase1", { fromSearch: true });
    await h.flush();

    assert.equal(h.ctx.activeThreadRoot, "topic:circlephase1");
    assert.equal(h.ctx.location.hash, "#/calico?topic=CirclePhase1", "synthetic root hash must use clean topic title, not topic: prefix");
    assert.equal(h.ctx._threadTopicDetail.topic.has_newer, false);
    assert.equal(h.ctx.hasTopicSliceMissing(h.ctx.resolveActiveTopicThread()), false, "paged empty worker-only view must not be flagged missing");

    // Seed synthetic slots in LRU & scroll pos to verify atomic cleanup on migration.
    h.ctx._topicSliceLRU.set("topic:circlephase1", { rootId: "topic:circlephase1", topicKey: "circlephase1", revision: 1, topic: { ...h.ctx._threadTopicDetail.topic }, entries: [] });
    h.ctx._topicScrollPos.set("topic:circlephase1", { rootId: "topic:circlephase1", topicKey: "circlephase1", snap: { atBottom: true }, hiddenHead: 0 });
    h.ctx._tdDraftRoots.set("#circlephase1", "topic:circlephase1");

    // Non-local SSE delivers first real Calico message e50 (promotedPendingKeys does NOT contain e50).
    const e50 = { id: "e50", role: "calico", topic: "CirclePhase1", text: "Worker finished phase 1" };
    h.ctx.sup.entries = [...h.ctx.sup.entries, e50];
    h.ctx.sup.topics = [
      ...h.ctx.sup.topics,
      { root_id: "e50", latest_id: "e50", latest_role: "calico", topic: "CirclePhase1", title: "CirclePhase1", entry_ids: ["e50"], total_count: 1, reply_count: 0, unread: true },
    ];
    h.ctx.invalidateEntryCaches();

    const view1 = h.ctx.resolveFilteredSuperEntries(h.ctx.allKnownEntries());
    assert.equal(h.ctx.activeThreadRoot, "e50", "activeThreadRoot must atomically migrate to live.root_id");
    assert.equal(h.ctx.activeThreadAnchor, "e50", "activeThreadAnchor must migrate to real entry");
    assert.equal(h.ctx._threadTopicDetail.topic.root_id, "e50", "_threadTopicDetail.topic.root_id must migrate to e50");
    assert.equal(h.ctx._threadTopicDetail.topic.has_newer, false, "first non-local message must bridge directly without has_newer=true");
    assert.deepEqual(Array.from(h.ctx._threadTopicDetail.topic.entry_ids), ["e50"]);
    assert.equal(h.ctx.location.hash, "#/calico?topic=e50", "URL hash must migrate to real root_id e50");
    assert.equal(h.ctx._tdDraftRoots.get("#circlephase1"), "e50", "a draft follows its topic from now on, renamed or not");
    assert.equal(h.ctx._topicSliceLRU.has("topic:circlephase1"), false, "old synthetic LRU slot must be deleted");
    assert.equal(h.ctx._topicScrollPos.has("topic:circlephase1"), false, "old synthetic scroll pos slot must be deleted");
    assert.equal(h.ctx._topicScrollPos.has("e50"), true, "scroll pos must migrate to e50");
    assert.deepEqual(Array.from(view1.entries, (e) => e.id), ["e50"], "UI must immediately render e50 (never stuck empty)");

    const info1 = h.ctx.computeReplyThreads(h.ctx.allKnownEntries());
    assert.equal(info1.allThreads.has("e50"), true);
    assert.equal(info1.allThreads.has("topic:circlephase1"), false, "allThreads must not keep duplicate synthetic topic: slot");

    // Subsequent Calico reply e51 arrives via SSE: must NOT stay permanently unread.
    const e51 = { id: "e51", role: "calico", topic: "CirclePhase1", text: "Follow-up details", re: { entry: "e50" } };
    h.ctx.sup.entries = [...h.ctx.sup.entries, e51];
    h.ctx.sup.topics = h.ctx.sup.topics.map((t) => t.root_id === "e50"
      ? { ...t, latest_id: "e51", entry_ids: ["e50", "e51"], total_count: 2, reply_count: 1, unread: true }
      : t);
    h.ctx.invalidateEntryCaches();
    const view2 = h.ctx.resolveFilteredSuperEntries(h.ctx.allKnownEntries());
    assert.deepEqual(Array.from(view2.entries, (e) => e.id), ["e50", "e51"]);
    assert.equal(h.ctx._threadTopicDetail.topic.has_newer, false);

    const liveTopic = h.ctx.sup.topics.find((t) => t.root_id === "e50");
    assert.equal(h.ctx.isTopicVisuallyUnread(view2.th, liveTopic), false, "open migrated topic must not show visually unread");
    h.ctx._hasAnyTopicUnread = true;
    const marked = h.ctx.syncTopicReadFromMainViewport({ entries: h.ctx.allKnownEntries() });
    assert.equal(marked, true, "syncTopicReadFromMainViewport must mark active migrated topic read");
    assert.equal(h.markReadSends.at(-1), "e51", "the topic is read up to its last message");
    assert.equal(h.apiCalls.length, 1, "only initial openTopicByTitle fetch; zero 400 paging calls");
  }

  // 2) P1-1 Local first message send + promotion -> atomic migration + zero duplicates + subsequent reply read
  {
    const h = makeHarness();
    h.setApi(() => Promise.resolve(workerOnlyPayload("CirclePhase1")));
    await h.ctx.openTopicByTitle("CirclePhase1", { fromSearch: true });
    await h.flush();

    const sendCtx = h.ctx.getActiveTopicSendContext();
    assert.equal(sendCtx.topic, "CirclePhase1");
    assert.ok(!sendCtx.re, "empty worker-only send must not quote synthetic root");

    // Optimistic local pending message renders inside the synthetic empty topic.
    h.ctx.pendingSays = [{ _localId: "pending-1", role: "user", topic: "CirclePhase1", text: "Kick off phase 1" }];
    h.ctx.invalidateEntryCaches();
    const viewPending = h.ctx.resolveFilteredSuperEntries(h.ctx.allKnownEntries());
    assert.deepEqual(Array.from(viewPending.entries, (e) => e._localId), ["pending-1"]);

    // Server confirms e60 and promotes pending-1.
    const e60 = { id: "e60", role: "user", topic: "CirclePhase1", text: "Kick off phase 1" };
    h.ctx.pendingSays = [];
    h.ctx.promotedPendingKeys.set("e60", "pending-1");
    h.ctx.sup.entries = [...h.ctx.sup.entries, e60];
    h.ctx.sup.topics = [
      ...h.ctx.sup.topics,
      { root_id: "e60", latest_id: "e60", latest_role: "user", topic: "CirclePhase1", title: "CirclePhase1", entry_ids: ["e60"], total_count: 1, reply_count: 0 },
    ];
    h.ctx.invalidateEntryCaches();

    const viewConfirmed = h.ctx.resolveFilteredSuperEntries(h.ctx.allKnownEntries());
    assert.equal(h.ctx.activeThreadRoot, "e60", "local-send confirmation must migrate activeThreadRoot to e60");
    assert.equal(h.ctx._threadTopicDetail.topic.root_id, "e60");
    assert.equal(h.ctx._threadTopicDetail.topic.has_newer, false);
    assert.equal(h.ctx.location.hash, "#/calico?topic=e60");
    assert.equal(h.ctx._topicSliceLRU.has("topic:circlephase1"), false);
    assert.deepEqual(Array.from(viewConfirmed.entries, (e) => e.id), ["e60"]);

    const infoAfter = h.ctx.computeReplyThreads(h.ctx.allKnownEntries());
    assert.equal(infoAfter.allThreads.has("topic:circlephase1"), false, "no duplicate synthetic slot in allThreads");
    assert.equal(infoAfter.allThreads.has("e60"), true);

    // Calico replies e61 -> visually read & marked read cleanly.
    const e61 = { id: "e61", role: "calico", topic: "CirclePhase1", text: "On it", re: { entry: "e60" } };
    h.ctx.sup.entries = [...h.ctx.sup.entries, e61];
    h.ctx.sup.topics = h.ctx.sup.topics.map((t) => t.root_id === "e60"
      ? { ...t, latest_id: "e61", latest_role: "calico", entry_ids: ["e60", "e61"], total_count: 2, reply_count: 1, unread: true }
      : t);
    h.ctx.invalidateEntryCaches();
    const viewReply = h.ctx.resolveFilteredSuperEntries(h.ctx.allKnownEntries());
    assert.deepEqual(Array.from(viewReply.entries, (e) => e.id), ["e60", "e61"]);
    const liveTopic = h.ctx.sup.topics.find((t) => t.root_id === "e60");
    assert.equal(h.ctx.isTopicVisuallyUnread(viewReply.th, liveTopic), false);
    h.ctx._hasAnyTopicUnread = true;
    assert.equal(h.ctx.syncTopicReadFromMainViewport({ entries: h.ctx.allKnownEntries() }), true);
    assert.equal(h.markReadSends.at(-1), "e61", "the topic is read up to its last message");
    assert.equal(h.apiCalls.length, 1, "zero paging 400 requests throughout local send & reply flow");
  }

  // 3) P1-1 Hardening loadThreadPage("after"/"before") & fetchThreadTopic -> zero 400 requests
  {
    const h = makeHarness();
    h.setApi(() => Promise.resolve(workerOnlyPayload("CirclePhase1")));
    await h.ctx.openTopicByTitle("CirclePhase1", { fromSearch: true });
    await h.flush();
    const callsBefore = h.apiCalls.length;

    // Even if has_newer / has_older were corrupted to true on a synthetic empty view,
    // loadThreadPage must NEVER send ?entry=topic:... or &after=undefined / &before=undefined.
    h.ctx._threadTopicDetail.topic.has_newer = true;
    h.ctx._threadTopicDetail.topic.has_older = true;
    assert.equal(await h.ctx.loadThreadPage("after", { auto: false }), false);
    assert.equal(await h.ctx.loadThreadPage("after", { auto: true }), false);
    assert.equal(await h.ctx.loadThreadPage("before", { auto: false }), false);
    assert.equal(await h.ctx.loadThreadPage("before", { auto: true }), false);
    assert.equal(await h.ctx.fetchThreadTopic("entry", "topic:circlephase1", () => true, "after"), null);
    assert.equal(await h.ctx.fetchThreadTopic("entry", "topic:circlephase1", () => true, ""), null);
    assert.equal(await h.ctx.fetchThreadTopic("entry", "e50", () => true, "after"), null);
    assert.equal(await h.ctx.fetchThreadTopic("entry", "e50", () => true, "before"), null);
    assert.equal(h.apiCalls.length, callsBefore, "must fire ZERO requests for synthetic root or undefined cursor");
    assert.equal(h.ctx.tdPageBusy, "");
    assert.equal(h.ctx.tdPageError, "");
  }

  // 4) P1-1 Defense-in-depth before syncThreadTopicTail runs: computeReplyThreads deduplicates
  //    synthetic detail against real live topic, and unread checks match by topic key.
  {
    const h = makeHarness();
    h.setApi(() => Promise.resolve(workerOnlyPayload("CirclePhase1")));
    await h.ctx.openTopicByTitle("CirclePhase1", { fromSearch: true });
    await h.flush();

    const e70 = { id: "e70", role: "calico", topic: "CirclePhase1", text: "Direct report" };
    h.ctx.sup.entries = [...h.ctx.sup.entries, e70];
    const live70 = { root_id: "e70", latest_id: "e70", latest_role: "calico", topic: "CirclePhase1", title: "CirclePhase1", entry_ids: ["e70"], total_count: 1, reply_count: 0, unread: true };
    h.ctx.sup.topics = [...h.ctx.sup.topics, live70];
    h.ctx.invalidateEntryCaches();

    // Call computeReplyThreads BEFORE syncThreadTopicTail: still activeThreadRoot === "topic:circlephase1".
    const info = h.ctx.computeReplyThreads(h.ctx.allKnownEntries());
    assert.equal(info.allThreads.has("topic:circlephase1"), false, "stale synthetic empty detail must not duplicate real live thread in allThreads");
    assert.equal(info.allThreads.has("e70"), true);
    assert.equal(info.allMsgToRoot.get("topic:circlephase1"), "e70");
    assert.equal(h.ctx.isTopicVisuallyUnread(info.allThreads.get("e70"), live70), false, "pre-migration visual unread check must recognize active synthetic topic");
    h.ctx._hasAnyTopicUnread = true;
    assert.equal(h.ctx.syncTopicReadFromMainViewport({ entries: h.ctx.allKnownEntries(), threadInfo: info }), true);
    assert.equal(h.markReadSends.at(-1), "e70", "the topic is read up to its last message");
  }

  // 5) P2 hasTopicSliceMissing guard
  {
    const h = makeHarness();
    assert.equal(h.ctx.hasTopicSliceMissing({ rootId: "topic:circlephase1", paged: true, totalCount: 0, entryIDs: [], list: [], hasOlder: false, hasNewer: false, latest: { id: "" } }), false, "paged empty worker-only view is complete, not missing");
    assert.equal(h.ctx.hasTopicSliceMissing({ rootId: "topic:circlephase1", paged: false, totalCount: 0, entryIDs: [], list: [], latest: { id: "" } }), true, "unpaged empty stub is still missing");
    assert.equal(h.ctx.hasTopicSliceMissing({ rootId: "topic:circlephase1", paged: true, totalCount: 1, entryIDs: ["e50"], list: [], hasOlder: false, hasNewer: false, latest: { id: "e50" } }), true, "paged view with missing entries is still missing");
    assert.equal(h.ctx.hasTopicSliceMissing({ rootId: "topic:circlephase1", paged: true, totalCount: 0, entryIDs: [], list: [], hasOlder: false, hasNewer: false, latest: { id: "" } }, "e50"), true, "paged empty view with explicit focusMsgId is missing");
  }

  // 6) P2 reconcileChatDeletion non-deletion chat_revision bump must NOT close open worker-only topic
  {
    const h = makeHarness();
    let mode = "ok";
    h.setApi((url) => {
      if (mode === "404") return Promise.reject(Object.assign(new Error("topic not found"), { status: 404 }));
      return Promise.resolve(workerOnlyPayload("CirclePhase1"));
    });
    await h.ctx.openTopicByTitle("CirclePhase1", { fromSearch: true });
    await h.flush();
    assert.equal(h.ctx.activeThreadRoot, "topic:circlephase1");
    assert.equal(h.apiCalls.length, 1);

    // Unrelated topic rename bumps chat_revision 1 -> 2 with deleted_entries: []
    const snap2 = { ...h.ctx.sup, chat_revision: 2, deleted_entries: [] };
    h.ctx.reconcileChatDeletion(snap2);
    h.ctx.sup.chat_revision = 2;
    await h.flush();

    assert.equal(h.ctx.activeThreadRoot, "topic:circlephase1", "non-deletion revision bump must NOT close active worker-only topic");
    assert.equal(h.ctx._threadTopicDetail?.revision, 2, "worker-only topic must refresh detail to new chat_revision");
    assert.equal(h.apiCalls.length, 2, "reconcile reloads worker-only topic at new revision");
    assert.ok(h.apiCalls[1].includes("topic=CirclePhase1"), "reload uses canonical topic query, not synthetic entry ID");

    // If the worker-only topic itself was remotely renamed away (server returns 404), it closes cleanly.
    mode = "404";
    const snap3 = { ...h.ctx.sup, chat_revision: 3, deleted_entries: [] };
    h.ctx.reconcileChatDeletion(snap3);
    h.ctx.sup.chat_revision = 3;
    await h.flush();
    assert.equal(h.ctx.activeThreadRoot, null, "404 on revision reload closes genuinely vanished worker-only topic");
  }

  // 7) P2 Closed worker-only topic keeps closed, for its tab's menu
  {
    const h = makeHarness();
    h.setApi(() => Promise.resolve(workerOnlyPayload("ArchivedSpec", { closed: true })));
    await h.ctx.openTopicByTitle("archivedspec", { fromSearch: true });
    await h.flush();

    assert.equal(h.ctx.activeThreadRoot, "topic:archivedspec");
    assert.equal(h.ctx._threadTopicDetail.topic.topic, "ArchivedSpec");
    assert.equal(h.ctx._threadTopicDetail.topic.closed, true);
    assert.equal(h.ctx.activeThreadTopic().closed, true, "its tab offers to reopen it");
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, ".", script)
	if err != nil {
		t.Fatalf("worker-only topic migration and guards regression failed: %v\n%s", err, string(out))
	}
}
