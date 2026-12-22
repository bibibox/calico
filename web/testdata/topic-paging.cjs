"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

function runStateMachineTests() {
  const requests = [];
  let reply;
  const ctx = vm.createContext({
    $: () => null, thPopList: null, tdDrawer: null, tdBodyEl: null, esc: String, curLang: () => "en",
    entryKey: e => e.id, entryIdNum: id => Number(id?.slice(1) || 0),
    sup: {}, activeThreadRoot: "e1", activeThreadAnchor: "e10", tdRootFetchTried: new Set(),
    identityProfile: { rev: 0 }, tdOpenFocus: null, tdDraftRoot: null, clearTimeout, setTimeout, performance,
    PAW_SVG_INNER: "", SUPER_WK_FADE_MS: 160, identityDisplayName: () => "Calico",
    resolveCurrentThinkingPhrase: () => "", formatSlowTypingMeta: () => "",
    formatStuckTypingText: () => "", renderRouterStuckActionsHTML: () => "", captureCalicoAnchor: () => null,
    pendingSays: [], pendingChatDeleteSig: () => "", isPendingChatDelete: () => false,
    api: url => { requests.push(url); return reply(); },
  });
  const makeSProxy = (c) => new Proxy(c, {
    get(t, k) { return k === "tdEntries" ? vm.runInContext("tdEntries", c) : t[k]; },
    set(t, k, v) { if (k === "tdEntries") { t.__setTd = v; vm.runInContext("tdEntries = __setTd", c); return true; } t[k] = v; return true; },
  });
  ctx.__S = makeSProxy(ctx);
  for (const file of ["i18n.js", "js/04c-calico-chat-threads.js", "js/04d-calico-chat-paging.js", "js/17-thread-drawer.js"]) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, "..", file), "utf8"), ctx, { filename: file });
  }
  ctx.CalicoI18n.setLang("en");
  ctx.tx = (key, fallback, vars) => ctx.CalicoI18n.t(key, vars, fallback);
  const messages = ids => ids.map(id => ({ id, role: "calico", topic: "Sketches", text: id }));
  function page(ids, older, newer, latest = "e30", total = 5) {
    return {
      topic: { root_id: "e1", latest_id: latest, latest_role: "calico", latest_at: "2026-12-17T08:00:00Z", entry_ids: ids, topic: "Sketches", total_count: total },
      entries: messages(ids), has_older: older, has_newer: newer,
    };
  }
  const thread = () => ctx.computeReplyThreads(vm.runInContext("tdEntries", ctx)).allThreads.get("e1");
  const loaded = () => Array.from(thread().list, e => e.id);
  const count = () => ctx.threadCountText(thread());
  const statusHtml = direction => {
    const item = ctx.threadPageStatus(direction);
    return item ? item.render() : "";
  };

  return (async () => {
    reply = () => page(["e9", "e10", "e20"], true, true);
    await ctx.fetchThreadTopic("entry", "e10", () => true);
    // Header count shows total directly without pagination jargon.
    assert.equal(count(), "5 messages");
    // Idle paged state renders zero manual buttons or placeholders.
    assert.equal(statusHtml("before"), "");
    assert.equal(statusHtml("after"), "");

    // An overlapping snapshot can use a newer root than the stored topic.
    ctx.sup = {
      topics: [{ ...page(["e20", "e30", "e40"], false, false, "e40").topic, root_id: "e20" }],
      entries: messages(["e20", "e30", "e40"]),
    };
    ctx.syncThreadDrawer();
    ctx.syncThreadDrawer();
    assert.deepEqual(loaded(), ["e9", "e10", "e20"]);
    assert.equal(count(), "6 messages");
    assert.ok(thread().hasNewer);

    let resume;
    reply = () => new Promise(resolve => { resume = resolve; });
    const pending = ctx.loadThreadPage("before");
    await ctx.loadThreadPage("before");
    assert.equal(requests.length, 2);
    assert.match(requests.at(-1), /entry=e10&before=e9$/);
    const loadingBefore = statusHtml("before");
    assert.match(loadingBefore, /class="td-page-status is-loading"/);
    assert.match(loadingBefore, /Loading earlier messages…/);
    assert.doesNotMatch(loadingBefore, /<button|\.btn|td-page"/);
    resume(page(["e9", "e1"], false, true));
    await pending;
    assert.deepEqual(loaded(), ["e1", "e9", "e10", "e20"]);
    assert.equal(count(), "6 messages");
    assert.equal(thread().hasOlder, false);
    assert.equal(thread().hasNewer, true);
    assert.equal(statusHtml("before"), "");
    assert.equal(statusHtml("after"), "");

    reply = () => { throw new Error("offline"); };
    await ctx.loadThreadPage("after");
    const errAfter = statusHtml("after");
    assert.match(errAfter, /class="td-page-status is-error is-after"/);
    assert.match(errAfter, /class="td-page-retry" data-td-page="after"/);
    assert.match(errAfter, /Retry/);
    assert.doesNotMatch(errAfter, /\bbtn\b/);
    assert.equal(count(), "6 messages");

    // Auto-trigger refuses to loop while direction is in error state; manual retry clears it.
    const autoSkipped = await ctx.loadThreadPage("after", { auto: true });
    assert.equal(autoSkipped, false);

    reply = () => page(["e30"], true, false);
    await ctx.loadThreadPage("after");
    assert.match(requests.at(-1), /entry=e10&after=e20$/);
    assert.ok(thread().hasNewer, "a stale page cannot erase the pending tail");
    reply = () => page(["e40"], true, false, "e40", 6);
    await ctx.loadThreadPage("after");
    assert.equal(count(), "6 messages");
    assert.equal(thread().hasOlder, false);
    assert.equal(thread().hasNewer, false);

    ctx.sup.earlier = true;
    ctx.sup.topics = [page(["e40", "e41"], false, false, "e41").topic];
    ctx.sup.entries = messages(["e40", "e41"]);
    ctx.syncThreadDrawer();
    ctx.syncThreadDrawer();
    assert.deepEqual(loaded(), ["e1", "e9", "e10", "e20", "e30", "e40", "e41"]);
    assert.equal(count(), "7 messages");

    // After a long disconnect the live snapshot may have lost entire pages.
    ctx.sup = {};
    reply = () => page(["e1", "e50"], false, false, "e50", 2);
    await ctx.fetchThreadTopic("entry", "e50", () => true);
    ctx.sup = {
      earlier: true, entries: messages(["e720"]),
      topics: [{ ...page(["e720"], false, false, "e720", 1).topic, root_id: "e720" }],
    };
    ctx.syncThreadDrawer();
    ctx.syncThreadDrawer();
    assert.deepEqual(loaded(), ["e1", "e50"]);
    assert.equal(thread().hasNewer, true);
    assert.equal(count(), "2 loaded", "do not guess the total from a disjoint snapshot");
    // An overlapping follow-up snapshot still cannot fill the original gap.
    ctx.sup.entries = messages(["e720", "e721"]);
    ctx.sup.topics = [page(["e720", "e721"], false, false, "e721", 2).topic];
    ctx.syncThreadDrawer();
    assert.deepEqual(loaded(), ["e1", "e50"]);
    assert.equal(count(), "2 loaded");
    reply = () => page(["e70", "e80"], true, true, "e721", 6);
    await ctx.loadThreadPage("after");
    assert.match(requests.at(-1), /after=e50$/);
    assert.equal(count(), "6 messages");
    reply = () => page(["e720", "e721"], true, false, "e721", 6);
    await ctx.loadThreadPage("after");
    assert.match(requests.at(-1), /after=e80$/);
    assert.deepEqual(loaded(), ["e1", "e50", "e70", "e80", "e720", "e721"]);
    assert.equal(thread().hasNewer, false);
    assert.equal(count(), "6 messages");

    // An old quote can survive in the topic index beyond the contiguous tail.
    ctx.sup = {};
    reply = () => page(["e1", "e50"], false, false, "e50", 2);
    await ctx.fetchThreadTopic("entry", "e50", () => true);
    ctx.sup = {
      earlier: true, entries: messages(["e720", "e721"]),
      topics: [page(["e50", "e720", "e721"], false, false, "e721", 3).topic],
    };
    ctx.syncThreadDrawer();
    assert.deepEqual(loaded(), ["e1", "e50"]);
    assert.ok(thread().hasNewer);
    assert.equal(count(), "2 loaded");

    // Exercise cleanup independently of the scheduler's open-drawer guard.
    const cached = vm.runInContext("tdEntries", ctx);
    ctx.tdRootFetchTried.add("e1|e50|0");
    Object.assign(ctx, {
      canTrimOlderAtBottom: () => true, clearTimeout, calicoStickBottom: true,
      cancelOlderRecheckRAF() {}, renderSuper() {}, navCur: 0, captureViewScroll() {}, syncCalicoResizeBaseline() {},
    });
    vm.runInContext('older = Array.from({ length: 260 }, (_, i) => ({ id: "e" + (i + 1) }))', ctx);
    assert.ok(ctx.maybeTrimOlderAtBottom({ scrollTop: 200, scrollHeight: 500, clientHeight: 300 }));
    assert.equal(vm.runInContext("older.length", ctx), 58);
    assert.equal(vm.runInContext("tdEntries", ctx), cached);
    assert.ok(ctx.tdRootFetchTried.has("e1|e50|0"));
    vm.runInContext("anchorWin = { entries: [] }", ctx);
    ctx.exitAnchorWindowToTail();
    assert.equal(vm.runInContext("tdEntries", ctx), cached);
    assert.ok(ctx.tdRootFetchTried.has("e1|e50|0"));

    // A standalone demo message has no topic. Genuine failures remain retryable without bordered .btn.
    ctx.sup = {};
    vm.runInContext("resetThreadPaging()", ctx);
    reply = () => { throw Object.assign(new Error("no topic"), { status: 404 }); };
    await ctx.ensureThreadRootLoaded("e1");
    assert.equal(vm.runInContext("tdPageError", ctx), "");
    assert.equal(vm.runInContext("tdLoadingRoot", ctx), false);
    reply = () => { throw new Error("offline"); };
    await ctx.ensureThreadRootLoaded("e1", true);
    const errInitial = statusHtml("initial");
    assert.match(errInitial, /class="td-page-status is-error"/);
    assert.match(errInitial, /data-td-page="initial"/);
    assert.match(errInitial, /Retry/);
    assert.doesNotMatch(errInitial, /\bbtn\b/);

    // Keep every explicitly loaded page, including the first one beyond the cache cap.
    ctx.sup = {};
    const ids = Array.from({ length: 500 }, (_, i) => "e" + (i + 1));
    reply = () => page(ids.slice(0, 40), false, true, "e500", 500);
    await ctx.fetchThreadTopic("entry", "e1", () => true);
    for (let i = 40; i < ids.length; i += 40) {
      reply = () => page(ids.slice(i, i + 40), true, i + 40 < ids.length, "e500", 500);
      await ctx.loadThreadPage("after");
    }
    assert.deepEqual(loaded(), ids);
    assert.equal(count(), "500 messages");

    // Switching to a worker trims the cache to 480 rows, including the anchor.
    const saved = ctx.captureThreadPage();
    vm.runInContext("resetThreadPaging()", ctx);
    assert.equal(vm.runInContext("tdEntries.length", ctx), 480);
    ctx.restoreThreadPage(saved);
    assert.deepEqual(loaded(), ids, "restore the whole page, including evicted rows");
    vm.runInContext("resetThreadPaging()", ctx);
    ctx.isPendingChatDelete = id => id === "e1";
    ctx.restoreThreadPage(saved);
    assert.equal(ctx.activeThreadTopic(), null, "pending deletions invalidate the saved page");
    ctx.isPendingChatDelete = () => false;
    ctx.sup = { chat_revision: 1 };
    ctx.restoreThreadPage(saved);
    assert.equal(ctx.activeThreadTopic(), null, "never restore a page from an older revision");

    reply = () => page(["e10"], true, true);
    await ctx.fetchThreadTopic("entry", "e10", () => true);
    reply = () => new Promise(resolve => { resume = resolve; });
    const stale = ctx.loadThreadPage("after");
    vm.runInContext("tdOpenSeq++; resetThreadPaging()", ctx);
    reply = () => page(["e30"], true, false);
    await ctx.fetchThreadTopic("entry", "e30", () => true);
    resume(page(["e20"], true, true));
    await stale;
    assert.deepEqual(loaded(), ["e30"]);

    // A paged detail preserves live typing health and worker metadata from the snapshot.
    ctx.sup = {
      chat_revision: 1,
      entries: messages(["e30"]),
      topics: [{
        ...page(["e30"], false, false, "e30", 1).topic,
        root_id: "e30",
        router_busy: true,
        router_busy_since: "2026-12-17T00:00:00Z",
        worker_links: { liveWk: { entry_id: "e30", owns: true } },
        workers: ["liveWk"],
        worker_links_trimmed: true,
      }],
    };
    const liveMerged = thread();
    assert.equal(liveMerged.routerBusy, true);
    assert.equal(liveMerged.routerBusySince, "2026-12-17T00:00:00Z");
    assert.ok(liveMerged.workerLinks.liveWk);
    assert.equal(liveMerged.workerLinksTrimmed, false);
  })();
}

function runScrollAutoPagingAndMinimalUITests() {
  const ROW_H = 120;
  const STATUS_H = 32;
  let fakeNow = 1000;
  const timers = new Map();
  let nextTimerId = 1;
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = nextTimerId++;
    timers.set(id, { fn, due: fakeNow + Math.max(0, Number(ms) || 0) });
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const advanceTimers = (ms) => {
    fakeNow += ms;
    let guard = 0;
    while (guard++ < 30) {
      const due = [...timers.entries()].filter(([, t]) => t.due <= fakeNow).sort((a, b) => a[1].due - b[1].due);
      if (!due.length) break;
      const [id, t] = due[0];
      timers.delete(id);
      t.fn();
    }
  };

  function makeClassList(el) {
    const set = new Set();
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); el._className = [...set].join(" "); },
      remove: (...cs) => { for (const c of cs) set.delete(c); el._className = [...set].join(" "); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); el._className = [...set].join(" "); return on; },
      contains: c => set.has(c),
      _set: s => { set.clear(); for (const c of String(s || "").trim().split(/\s+/).filter(Boolean)) set.add(c); el._className = [...set].join(" "); },
    };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    let _innerHTML = "";
    let _scrollTop = 0;
    let _clientHeight = id === "td-body" ? 600 : 100;
    const el = {
      id, tagName, hidden: false, disabled: false, textContent: "", title: "",
      dataset: {}, children: [], _className: "", style: {},
      get className() { return el._className; },
      set className(v) { el.classList._set(v); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) {
        _innerHTML = String(v || "");
        el._parsedRows = null;
      },
      get clientHeight() { return _clientHeight; },
      set clientHeight(v) { _clientHeight = Number(v) || 0; },
      get scrollHeight() {
        if (el.id === "td-body") {
          const list = byId.get("#td-list");
          const html = list?.innerHTML || "";
          const nodes = (html.match(/<article class="td-node\b/g) || []).length;
          const statuses = (html.match(/<div class="td-page-status\b/g) || []).length;
          return Math.max(el.clientHeight, nodes * ROW_H + statuses * STATUS_H);
        }
        return _clientHeight;
      },
      get scrollTop() { return _scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        _scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const arr = listeners.get(type);
        if (!arr) return;
        const i = arr.indexOf(fn);
        if (i >= 0) arr.splice(i, 1);
      },
      dispatch(type, ev = {}) {
        const event = { type, target: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(event);
        return event;
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) || ""; },
      querySelector: () => null,
      querySelectorAll: () => [],
      closest: () => null,
      focus() {},
      blur() {},
    };
    el.classList = makeClassList(el);
    return el;
  }

  const byId = new Map();
  for (const sel of [
    "#thread-drawer", "#td-body", "#td-list", "#td-meta", "#td-title",
    "#td-target-text", "#td-target-reset", "#td-composer", "#td-input", "#td-send",
    "#td-working", "#td-workers", "#td-locate-root", "#td-close", "#td-return",
  ]) {
    byId.set(sel, makeEl(sel.slice(1)));
  }
  const tdDrawer = byId.get("#thread-drawer");
  const tdBody = byId.get("#td-body");
  const tdList = byId.get("#td-list");
  const tdMeta = byId.get("#td-meta");
  const tdTargetText = byId.get("#td-target-text");
  const tdTargetReset = byId.get("#td-target-reset");
  tdDrawer.hidden = false;

  let capturedComposerOpts = null;
  const requests = [];
  let reply;
  const sentMessages = [];

  const ctx = vm.createContext({
    $: sel => byId.get(sel) || null,
    $$: () => [],
    document: {
      hidden: false, activeElement: null,
      addEventListener() {}, removeEventListener() {},
      querySelector: () => null, querySelectorAll: () => [],
    },
    window: { getSelection: () => null },
    innerWidth: 1440,
    innerHeight: 900,
    addEventListener() {},
    bindDrawerSheetDrag() {},
    thPopList: null,
    tdDrawer,
    tdBodyEl: tdBody,
    esc: s => String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"),
    curLang: () => "zh",
    entryKey: e => e?.id || e?._localId || "",
    entryIdNum: id => Number(String(id || "").slice(1) || 0),
    sup: {},
    activeThreadRoot: "e1",
    activeThreadAnchor: "e15",
    drawerReplyTarget: null,
    drawerReplyExcerpt: "",
    replyTo: null,
    tdRootFetchTried: new Set(),
    identityProfile: { rev: 0 },
    peerAvatarVersion: 0,
    tdOpenFocus: null,
    tdLastCount: 0,
    tdForceScroll: false,
    tdLastSig: "",
    tdRenameState: null,
    pendingSays: [],
    pickedReplyOpts: new Map(),
    openInlineDecisionId: null,
    AT_BOTTOM_PX: 36,
    ICON_SHARE: "",
    PAW_SVG_INNER: "", SUPER_WK_FADE_MS: 160, identityDisplayName: () => "Calico",
    resolveCurrentThinkingPhrase: () => "", formatSlowTypingMeta: () => "",
    formatStuckTypingText: () => "", renderRouterStuckActionsHTML: () => "", captureCalicoAnchor: () => null,
    tdDraftRoot: null,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    performance: { now: () => fakeNow },
    isLayoutGliding: () => false,
    markProgrammaticScroll() {},
    canPatchSuperDom: () => false,
    captureInlineInputFocus: () => null,
    restoreInlineInputFocus() {},
    observeRichVisuals() {},
    hydrateRichContent() {},
    hydrateRichNodes() {},
    getActiveInlineFocus: () => null,
    activeCardPendingIdSet: () => new Set(),
    activePending: () => [],
    dayBounds: () => "2026-12-18",
    computeMsgStateContext: () => ({ sig: "" }),
    getWorkerLookup: () => ({ byName: new Map() }),
    getAgentByName: () => new Map(),
    computeSuperAttachedSpawns: () => ({ byCalicoKey: new Map() }),
    resolveAttachedWorkerInfos: () => [],
    entryPendingNow: () => false,
    resolveCopyOpenTarget: () => null,
    isCopyOpenUsed: () => false,
    isPureCheckEntry: () => false,
    resolveEntryMicroState: () => null,
    msgStateSlotSig: () => "",
    entryGroundingSig: () => "",
    effectiveClaps: () => 0,
    superBusyShown: null,
    renderGroundingHintBtnHtml: () => "",
    isStructuredExternalQuote: () => false,
    replyOptsSig: () => "",
    replyOptsMarkup: () => "",
    calicoRowAvatarHTML: () => "",
    calicoAvatarImgHTML: () => "",
    sepTime: () => "10:00",
    fullTime: () => "2026-12-18 10:00",
    renderEntryArtifacts: () => "",
    renderSourceBadgeHtml: () => "",
    renderAttachedWorkersHtml: () => "",
    renderUserLeftPawSlotHtml: () => "",
    renderUserBelowStateBarHtml: () => "",
    renderCalicoBody: t => String(t || ""),
    userText: t => String(t || ""),
    plainLine: t => String(t || ""),
    splitUserAttachmentBlock: t => ({ body: String(t || ""), paths: [] }),
    cleanSelectionQuoteText: t => String(t || "").trim(),
    cleanTopicText: t => String(t || "").trim(),
    resolveQuoteEntryTopic: () => "",
    resolveThread: (info, root) => info.allThreads.get(root) || null,
    quoteWhoLabel: w => w || "",
    threadWhoLabel: m => (m?.role === "user" ? "你" : "Calico"),
    threadCleanText: m => String(m?.text || ""),
    threadSnippet: (t, n) => String(t || "").slice(0, n || 24),
    formatQuoteSnippet: t => ({ plain: String(t || ""), html: String(t || "") }),
    isSilentAckEntering: () => false,
    isWindowUnfocused: () => false,
    updateReloadPassiveReadPaused: false,
    isUserRecentlyActive: () => true,
    isTopicUnread: () => false,
    markTopicRead() {},
    syncThreadComposerHint() {},
    syncThreadSendBtn() {},
    syncDrawerRenameHeaderUI() {},
    renderThreadWorkers() {},
    stopRouterHealthTick() {},
    isHubDisconnected: () => false,
    hydratedFromCache: false,
    liveSuperSynced: true,
    pendingChatDeleteSig: () => "",
    isPendingChatDelete: () => false,
    targetNow: () => ({ machine: "local" }),
    setReply() {},
    view: "calico",
    viewScroller: () => null,
    isCalicoNearBottom: () => true,
    computeUnreadInfo: () => ({ count: 0 }),
    sendSuper: async (text, re) => { sentMessages.push({ text, re }); },
    bindComposer: (_form, _inp, onSend, _m, opts) => {
      capturedComposerOpts = { onSend, ...opts };
      return {};
    },
    api: url => { requests.push(url); return reply(url); },
  });
  const makeSProxy = (c) => new Proxy(c, {
    get(t, k) { return k === "tdEntries" ? vm.runInContext("tdEntries", c) : t[k]; },
    set(t, k, v) { if (k === "tdEntries") { t.__setTd = v; vm.runInContext("tdEntries = __setTd", c); return true; } t[k] = v; return true; },
  });
  ctx.__S = makeSProxy(ctx);
  for (const file of ["i18n.js", "js/04c-calico-chat-threads.js", "js/04d-calico-chat-paging.js", "js/17-thread-drawer.js"]) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, "..", file), "utf8"), ctx, { filename: file });
  }
  ctx.CalicoI18n.setLang("zh");
  ctx.tx = (key, fallback, vars) => ctx.CalicoI18n.t(key, vars, fallback);

  const mkMsgs = (from, to) => {
    const out = [];
    for (let i = from; i <= to; i++) {
      out.push({
        id: "e" + i,
        role: i % 2 === 1 ? "user" : "calico",
        topic: "自动分页话题",
        text: "消息 #" + i,
        at: new Date(Date.parse("2026-12-17T08:00:00Z") + i * 60000).toISOString(),
      });
    }
    return out;
  };
  const mkPage = (from, to, older, newer, latestId = "e30", total = 30) => {
    const entries = mkMsgs(from, to);
    return {
      topic: {
        root_id: "e1",
        latest_id: latestId,
        latest_role: "calico",
        latest_at: "2026-12-17T08:30:00Z",
        preview: "真实最新结论 #" + latestId,
        entry_ids: entries.map(e => e.id),
        topic: "自动分页话题",
        title: "自动分页话题",
        total_count: total,
      },
      entries,
      has_older: older,
      has_newer: newer,
    };
  };

  return (async () => {
    // 1. Open middle slice e11..e20 (10 rows * 120px = 1200px, clientHeight = 600px, maxRange = 600px).
    // Both has_older and has_newer are true; real latest is e30 (not yet loaded in this slice).
    reply = () => mkPage(11, 20, true, true, "e30", 30);
    await ctx.fetchThreadTopic("entry", "e15", () => true);
    ctx.syncThreadDrawer({ force: true });

    // Normal state: zero manual .btn / .td-page buttons, clean header count, real-latest footer anchor.
    assert.equal(tdMeta.textContent, "共 30 条消息");
    assert.doesNotMatch(tdList.innerHTML, /td-page-status|data-td-page|class="[^"]*\bbtn\b[^"]*td-page/);
    assert.match(tdTargetText.innerHTML, /自动接续最新/);
    assert.doesNotMatch(tdTargetText.innerHTML, /接续已加载的最后一条/);

    // Default reply in middle slice anchors to real latest e30, NOT old e20!
    assert.ok(capturedComposerOpts?.beforeSend, "thread drawer composer beforeSend must be wired");
    const defaultReplyCtx = capturedComposerOpts.beforeSend();
    assert.equal(defaultReplyCtx.targetRe.entry, "e30", "default reply must anchor to real latest message e30");
    assert.equal(defaultReplyCtx.targetRe.text, "真实最新结论 #e30");

    // Explicit branch reply honors user-selected message e15.
    ctx.drawerReplyTarget = "e15";
    const explicitReplyCtx = capturedComposerOpts.beforeSend();
    assert.equal(explicitReplyCtx.targetRe.entry, "e15", "explicit drawerReplyTarget must be preserved");

    // 2. Programmatic scroll to top does NOT auto-trigger paging.
    ctx.setTdScrollTop(0, 120);
    tdBody.dispatch("scroll");
    assert.equal(requests.length, 1, "programmatic scroll must not trigger auto-paging");

    // Advance past programmatic window and place user in middle of stream.
    fakeNow += 200;
    ctx.setTdScrollTop(420, 10);
    fakeNow += 200;

    // 3. User scrolls UP near top (scrollTop = 180 <= 240): auto-triggers loadThreadPage('before').
    let resolveBefore;
    reply = () => new Promise(r => { resolveBefore = r; });
    tdBody.scrollTop = 180;
    tdBody.dispatch("scroll");
    assert.equal(requests.length, 2, "scrolling near top must auto-trigger before fetch");
    assert.match(requests.at(-1), /before=e11$/);
    assert.match(tdList.innerHTML, /class="td-page-status is-loading" data-td-page-status="before"/);
    assert.match(tdList.innerHTML, /加载更早消息…/);
    assert.doesNotMatch(tdList.innerHTML, /<button[^>]*td-page/);

    // Resolve older batch e6..e10 (5 rows = +600px): reading position is preserved without jumping!
    const topBeforePrepend = tdBody.scrollTop;
    const heightBeforePrepend = tdBody.scrollHeight;
    resolveBefore(mkPage(6, 10, true, true, "e30", 30));
    await new Promise(setImmediate);
    const expectedTop = topBeforePrepend + (tdBody.scrollHeight - heightBeforePrepend);
    assert.equal(tdBody.scrollTop, expectedTop, "prepending older messages preserves scrollTop reading position");
    assert.doesNotMatch(tdList.innerHTML, /td-page-status/, "loading text clears cleanly after prepend");

    // 4. User scrolls DOWN near bottom (distBottom = 180 <= 240): auto-triggers loadThreadPage('after').
    fakeNow += 200;
    let resolveAfter;
    reply = () => new Promise(r => { resolveAfter = r; });
    const maxRangeNow = tdBody.scrollHeight - tdBody.clientHeight;
    tdBody.scrollTop = maxRangeNow - 180;
    tdBody.dispatch("scroll");
    assert.equal(requests.length, 3, "scrolling near bottom must auto-trigger after fetch");
    assert.match(requests.at(-1), /after=e20$/);
    assert.match(tdList.innerHTML, /class="td-page-status is-loading is-after" data-td-page-status="after"/);
    assert.match(tdList.innerHTML, /加载更晚消息…/);

    const topBeforeAppend = tdBody.scrollTop;
    resolveAfter(mkPage(21, 30, true, false, "e30", 30));
    await new Promise(setImmediate);
    assert.equal(tdBody.scrollTop, topBeforeAppend, "appending newer messages must not jump scrollTop");
    assert.doesNotMatch(tdList.innerHTML, /td-page-status/);

    // 5. Error stops auto-retry loop; clicking frameless retry text recovers cleanly.
    fakeNow += 200;
    reply = () => Promise.reject(new Error("network down"));
    tdBody.scrollTop = 100;
    tdBody.dispatch("scroll");
    await new Promise(setImmediate);
    assert.equal(requests.length, 4);
    assert.equal(vm.runInContext("tdPageError", ctx), "before");
    assert.match(tdList.innerHTML, /class="td-page-status is-error" data-td-page-status="before"/);
    assert.match(tdList.innerHTML, /class="td-page-retry" data-td-page="before">加载失败 · 重试<\/button>/);
    assert.doesNotMatch(tdList.innerHTML, /class="[^"]*(?:^| )btn(?: |"|[^-])/);

    // Subsequent scrolls and wheel events at top MUST NOT auto-retry in a loop.
    fakeNow += 500;
    tdBody.scrollTop = 0;
    tdBody.dispatch("scroll");
    tdBody.dispatch("wheel", { deltaY: -120 });
    await new Promise(setImmediate);
    assert.equal(requests.length, 4, "error state must block further auto-retry triggers");

    // Clicking the frameless retry text invokes manual retry and recovers.
    reply = () => mkPage(1, 5, false, false, "e30", 30);
    const retryTarget = {
      dataset: { tdPage: "before" },
      closest: sel => (sel === "[data-td-page]" ? retryTarget : null),
    };
    tdList.dispatch("click", { target: retryTarget });
    await new Promise(setImmediate);
    assert.equal(requests.length, 5, "clicking frameless retry text must trigger recovery fetch");
    assert.match(requests.at(-1), /before=e6$/);
    assert.equal(vm.runInContext("tdPageError", ctx), "");
    assert.doesNotMatch(tdList.innerHTML, /td-page-status/);

    // 6. Short content (< 1 viewport) auto-fills and stops safely on no-progress / cap.
    vm.runInContext("resetThreadPaging()", ctx);
    fakeNow += 500;
    // 2 rows = 240px < clientHeight 600px (maxRange = 0).
    reply = () => mkPage(19, 20, true, false, "e20", 20);
    await ctx.fetchThreadTopic("entry", "e20", () => true);
    ctx.syncThreadDrawer({ force: true });
    const reqsBeforeShort = requests.length;
    // Server returns duplicate empty progress while keeping has_older=true -> must stop after 1 try (no loop!).
    reply = () => mkPage(19, 20, true, false, "e20", 20);
    ctx.scheduleTdAutoFillCheck(40);
    advanceTimers(100);
    await new Promise(setImmediate);
    advanceTimers(500);
    await new Promise(setImmediate);
    assert.equal(requests.length, reqsBeforeShort + 1, "short-content auto-fill must stop immediately when page makes no progress");

    // Wheel up at scrollTop === 0 on short content (when error/no-progress cleared) triggers before.
    vm.runInContext('tdPageNoProgress = ""', ctx);
    fakeNow += 300;
    reply = () => mkPage(15, 18, false, false, "e20", 20);
    tdBody.scrollTop = 0;
    tdBody.dispatch("wheel", { deltaY: -80 });
    await new Promise(setImmediate);
    assert.equal(requests.length, reqsBeforeShort + 2, "wheel up at top boundary triggers before load");

    // 7. Missing-root fallback (.td-older) renders unified frameless status line (zero grey card / zero .btn).
    vm.runInContext("resetThreadPaging()", ctx);
    ctx.sup = {
      earlier: true,
      entries: mkMsgs(915, 916),
      topics: [{
        root_id: "e900", latest_id: "e916", latest_role: "calico", latest_at: "2026-12-17T08:16:00Z",
        topic: "历史起点话题", title: "历史起点话题", total_count: 16,
        entry_ids: ["e900", "e915", "e916"],
        missing_root: { id: "e900", who: "user", text: "早期起点" },
      }],
    };
    ctx.activeThreadRoot = "e900";
    ctx.activeThreadAnchor = "e916";
    ctx.syncThreadDrawer({ force: true });
    assert.match(tdList.innerHTML, /class="td-page-status td-older is-action"/);
    assert.match(tdList.innerHTML, /class="td-page-retry td-older-btn" data-td-load-older/);
    assert.doesNotMatch(tdList.innerHTML, /class="(?:[^"]* )?btn(?: |[^"-]|")|td-older-quote|td-older-top/);
    const reqsBeforeRootClick = requests.length;
    reply = () => ({ topic: { root_id: "e900", latest_id: "e916", entry_ids: ["e900", "e915", "e916"], topic: "历史起点话题", total_count: 3 }, entries: [...mkMsgs(900, 900), ...mkMsgs(915, 916)], has_older: false, has_newer: false });
    const olderTarget = {
      closest: sel => (sel === "[data-td-load-older]" ? olderTarget : null),
    };
    tdList.dispatch("click", { target: olderTarget });
    await new Promise(setImmediate);
    assert.equal(requests.length, reqsBeforeRootClick + 1, "clicking frameless td-older-btn triggers manual root recovery");
    assert.doesNotMatch(tdList.innerHTML, /td-older/, "root recovery clears missing-root status line");
  })();
}

function runStaticGuardTests() {
  const rootDir = path.join(__dirname, "..", "..");
  const drawerJs = fs.readFileSync(path.join(rootDir, "web/js/17-thread-drawer.js"), "utf8");
  const drawerCss = fs.readFileSync(path.join(rootDir, "web/css/02-drawers-files-lightbox.css"), "utf8");
  const i18nJs = fs.readFileSync(path.join(rootDir, "web/i18n.js"), "utf8");

  assert.equal(drawerJs.includes("btn small td-page"), false, "no manual .btn.small.td-page in 17-thread-drawer.js");
  assert.equal(drawerJs.includes("btn small td-older-btn"), false, "no bordered .btn.small.td-older-btn in 17-thread-drawer.js");
  assert.equal(drawerJs.includes("drawer.threadPageCount"), false, "no drawer.threadPageCount pagination jargon");
  assert.equal(drawerJs.includes("drawer.threadFollowPage"), false, "no drawer.threadFollowPage pagination jargon");
  assert.equal(drawerCss.includes(".td-page {"), false, "legacy .td-page rule must be removed");
  assert.equal(/^\.td-older\s*\{/m.test(drawerCss), false, "legacy grey-box .td-older card rule must be removed");
  assert.equal(drawerCss.includes(".td-older-quote"), false, "legacy .td-older-quote card rule must be removed");
  assert.ok(drawerCss.includes(".td-page-status {"), "frameless .td-page-status rule must exist");
  assert.ok(drawerCss.includes(".td-page-retry {"), "frameless .td-page-retry rule must exist");

  for (const key of ["drawer.threadLoadingEarlier", "drawer.threadLoadingLater"]) {
    assert.equal(i18nJs.split(`"${key}":`).length - 1, 2, `${key} must be defined in both ZH and EN`);
  }
  for (const removed of ["drawer.threadEarlier", "drawer.threadLater", "drawer.threadPageCount", "drawer.threadFollowPage"]) {
    assert.equal(i18nJs.includes(`"${removed}":`), false, `removed key ${removed} must not remain in i18n.js`);
  }

}

async function run() {
  await runStateMachineTests();
  await runScrollAutoPagingAndMinimalUITests();
  runStaticGuardTests();
}
run().catch(err => { console.error(err); process.exitCode = 1; });
