  // ───────────────────────────── Calico conversation search
  let searchTimer = 0, searchAbort = null, searchSeq = 0;
  let superSearchOpen = false, calicoMenuOpen = false, closeSuperSearchFn = null, openSuperSearchWithQueryFn = null, openSuperSearchForTopicsFn = null;
  const hasTopRightOverlay = () => !!(superSearchOpen || calicoMenuOpen);
  function closeCalicoMenus() {
    calicoMenuOpen = false;
    $$(".menu").forEach((m) => { if (!m.hidden) m.hidden = true; });
  }
  function closeAllCalicoPopovers() {
    closeCalicoMenus();
    if (superSearchOpen) closeSuperSearchFn?.(false);
    closeCalicoHeadPop();
  }
  let searchQuery = "", searchHits = [], searchTotal = 0, searchHasMore = false, searchIdx = -1;
  let searchTasks = [], searchTasksExpanded = false, searchFlat = [];
  let searchTopics = [], searchTopicsExpanded = false, searchScopeMode = "all";
  {
    const PAGE_SIZE = 30;
    let searchWorkers = null, searchMemories = null, searchRemoteTopics = null, searchPending = false, searchLastScope = "all";
    let searchNextCursor = "", searchMoreLoading = false, searchMoreAbort = null;
    let timeline = { items: [], cursor: "", hasMore: false, loaded: false };
    const btn = $("#super-search-btn"), kbdEl = $("#super-search-kbd"), wrap = $("#super-search"), card = $("#super-search-card"), input = $("#super-search-input");
    const scopeTabsWrap = $("#super-search-scopes");
    const getScopeTabs = () => Array.from(scopeTabsWrap?.querySelectorAll?.("[data-ss-scope]") || []);
    const clearBtn = $("#super-search-clear"), closeBtn = $("#super-search-close");
    const metaEl = $("#super-search-meta"), panel = $("#super-search-panel");
    const headEl = $("#super-search-head"), listEl = $("#super-search-list"), hintEl = $("#super-search-hint");
    const isMac = /Mac|iPhone|iPad/.test(navigator.platform || "");

    const syncSearchBtnTitle = () => {
      if (kbdEl) kbdEl.textContent = isMac ? "⌘K" : "Ctrl K";
      if (btn && matchMedia("(pointer: fine)").matches) {
        btn.title = tx("calico.searchShortcut", "搜索对话 ({key})", { key: isMac ? "⌘K" : "Ctrl+K" });
      }
    };
    const syncSearchScopeUI = () => {
      const isTopic = searchScopeMode === "topic";
      const isMine = searchScopeMode === "mine";
      wrap?.classList?.toggle("is-scope-topic", isTopic);
      wrap?.classList?.toggle("is-scope-mine", isMine);
      if (scopeTabsWrap) {
        scopeTabsWrap.setAttribute?.("aria-label", tx("search.scopesAria", "搜索范围"));
        for (const tab of getScopeTabs()) {
          const sc = tab.dataset?.ssScope || tab.getAttribute?.("data-ss-scope") || "";
          const on = sc === searchScopeMode;
          tab.setAttribute?.("aria-selected", String(on));
          tab.tabIndex = on ? 0 : -1;
          if (sc === "all") tab.textContent = tx("search.scopeAll", "全部");
          else if (sc === "mine") tab.textContent = tx("search.scopeMine", "我发的");
          else if (sc === "topic") tab.textContent = tx("search.scopeTopic", "话题");
        }
      }
      if (input) {
        input.placeholder = isTopic
          ? tx("search.placeholderTopic", "搜索全部历史话题…")
          : isMine
            ? tx("search.placeholderMine", "搜索我发过的消息…")
            : tx("search.placeholder", "搜索对话或任务（多词用空格分隔）…");
      }
    };
    syncSearchBtnTitle();
    syncSearchScopeUI();

    const activeTimelineHits = () => {
      let src = timeline.loaded ? timeline.items : collectLocalUserTimelineSeed();
      if (typeof isPendingChatDelete === "function") {
        src = src.filter((h) => h && h.id && !isPendingChatDelete(h.id));
      }
      if (timeline.loaded && src.length && typeof resolveLocalReplySnippetMap === "function") {
        let localReplies = null;
        src = src.map((h) => {
          if (h.reply_snippet && h.topic) return h;
          if (!localReplies) localReplies = resolveLocalReplySnippetMap();
          const matched = localReplies.get(h.id);
          if (!matched) return h;
          const nextReply = h.reply_snippet || matched.snippet || "";
          const nextTopic = h.topic || matched.topic || "";
          if (nextReply === (h.reply_snippet || "") && nextTopic === (h.topic || "")) return h;
          return { ...h, reply_snippet: nextReply, ...(nextTopic ? { topic: nextTopic } : {}) };
        });
      }
      return src;
    };
    const resetPagination = ({ clearTimeline = false } = {}) => {
      searchMoreAbort?.abort();
      searchMoreAbort = null;
      searchMoreLoading = false;
      searchNextCursor = "";
      if (clearTimeline) timeline = { items: [], cursor: "", hasMore: false, loaded: false };
    };
    const syncSearchActive = (scrollInto = true) => {
      if (!listEl || !input) return;
      const items = $$(".ss-item", listEl);
      items.forEach((el, idx) => {
        const on = idx === searchIdx;
        el.classList.toggle("active", on);
        el.setAttribute("aria-selected", String(on));
        if (on && scrollInto) el.scrollIntoView({ block: "nearest" });
      });
      const activeId = searchIdx >= 0 && items[searchIdx] ? items[searchIdx].id : "";
      if (activeId) input.setAttribute("aria-activedescendant", activeId);
      else input.removeAttribute("aria-activedescendant");
    };
    function showSearchPanel() {
      if (!panel || !input) return;
      panel.hidden = false;
      input.setAttribute("aria-expanded", "true");
    }
    window.__calicoHideSearchPanel = () => {
      if (!panel || !input) return;
      panel.hidden = true;
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
    };

    const renderSearchResults = (q, hits, total, hasMore, opts = {}) => {
      const scopeChanged = searchScopeMode !== searchLastScope;
      searchLastScope = searchScopeMode;
      const queryChanged = q !== searchQuery;
      const prevKey = !queryChanged && !scopeChanged && searchIdx >= 0 && searchFlat[searchIdx] ? searchFlat[searchIdx].key : "";
      searchQuery = q;
      searchHits = Array.isArray(hits) ? hits : [];
      searchTotal = Number(total) || 0;
      searchHasMore = !!hasMore;
      if (opts.nextCursor !== undefined) searchNextCursor = String(opts.nextCursor || "");
      else if (queryChanged || scopeChanged) searchNextCursor = "";
      if (queryChanged || scopeChanged) {
        searchTasksExpanded = false;
        searchTopicsExpanded = false;
        searchWorkers = null;
        searchMemories = null;
        searchRemoteTopics = null;
        searchMoreLoading = false;
      }
      if (opts.workers !== undefined) searchWorkers = opts.workers;
      if (opts.memories !== undefined) searchMemories = opts.memories;
      if (opts.topics !== undefined) searchRemoteTopics = opts.topics;
      searchPending = !!opts.pendingRemote;
      const isTopicMode = searchScopeMode === "topic";
      const isMineMode = searchScopeMode === "mine";
      const isEmptyQuery = !q;
      const isOverview = isEmptyQuery && !isTopicMode && !isMineMode;
      const showMyTimeline = isEmptyQuery && !isTopicMode;
      const allTimelineHits = showMyTimeline ? activeTimelineHits() : [];
      const timelineHits = isOverview ? allTimelineHits.slice(0, SEARCH_OVERVIEW_MINE_N) : allTimelineHits;
      const mineOverviewHasMore = isOverview && (allTimelineHits.length > SEARCH_OVERVIEW_MINE_N || (timeline.loaded && timeline.hasMore) || (!timeline.loaded && !!sup?.earlier));
      const parsedGlobal = (!isTopicMode && !isMineMode && !isEmptyQuery) ? parseTaskStatusPrefix(q) : { statusFilter: "", textQuery: "" };
      const skipGlobalTopics = !isTopicMode && (isMineMode || !!parsedGlobal.statusFilter);
      const workerHasMore = !isTopicMode && !isMineMode && !!searchWorkers?.has_more;
      const memResults = !isTopicMode && !isMineMode && !isEmptyQuery && Array.isArray(searchMemories?.results) ? searchMemories.results : [];
      const memTotal = !isTopicMode && !isMineMode && !isEmptyQuery ? (Number(searchMemories?.total) || memResults.length) : 0;
      const memHasMore = !isTopicMode && !isMineMode && !isEmptyQuery && !!searchMemories?.has_more;
      const activeHits = (isTopicMode || showMyTimeline) ? [] : searchHits;
      searchTasks = (isTopicMode || isMineMode) ? [] : (isEmptyQuery ? collectArchivedWorkerTasks() : searchTasksLocal(q, searchWorkers?.results));
      searchTopics = isTopicMode
        ? (isEmptyQuery ? collectLocalTopics() : mergeTopicSearchResults(q, searchTopicsLocal(q), searchRemoteTopics))
        : isOverview
          ? collectLocalTopics()
          : (skipGlobalTopics ? [] : mergeTopicSearchResults(q, searchTopicsLocal(q), searchRemoteTopics));
      const topicHasMore = !isEmptyQuery && !skipGlobalTopics && !!searchRemoteTopics?.has_more;
      if (headEl) headEl.hidden = true;
      if (showMyTimeline && isMineMode && !timelineHits.length && timeline.loaded) {
        searchFlat = [];
        if (metaEl) { metaEl.hidden = true; metaEl.textContent = ""; }
        if (hintEl) hintEl.textContent = tx("search.hintDefault", "多词用空格分隔");
        if (listEl) listEl.innerHTML = `<div class="ss-empty">${esc(tx("search.emptyMineTimeline", "还没有发过消息"))}</div>`;
        searchIdx = -1;
        showSearchPanel();
        input?.removeAttribute("aria-activedescendant");
        return;
      }
      if ((isEmptyQuery || searchPending) && !timelineHits.length && !searchTopics.length && !searchTasks.length && !activeHits.length && !memResults.length) {
        searchFlat = [];
        if (metaEl) { metaEl.hidden = true; metaEl.textContent = ""; }
        if (hintEl) hintEl.textContent = isTopicMode ? tx("search.hintTopicInput", "输入关键词搜索全部历史话题") : tx("search.hintDefault", "多词用空格分隔");
        if (listEl) listEl.innerHTML = "";
        searchIdx = -1;
        window.__calicoHideSearchPanel();
        return;
      }
      const shownTopics = (isTopicMode || (!isOverview && searchTopicsExpanded)) ? searchTopics : searchTopics.slice(0, SEARCH_TOPIC_COLLAPSED_N);
      const shownTasks = searchTasksExpanded ? searchTasks : searchTasks.slice(0, SEARCH_TASK_COLLAPSED_N);
      const chatTotal = (isTopicMode || showMyTimeline) ? 0 : (searchTotal || activeHits.length);
      const topicTotal = isTopicMode && !isEmptyQuery && !searchPending ? Math.max(searchTopics.length, Number(searchRemoteTopics?.total) || 0) : searchTopics.length;
      const totalCombined = topicTotal + searchTasks.length + chatTotal + memTotal;
      const shownCombined = shownTopics.length + shownTasks.length + activeHits.length + memResults.length;
      if (!isEmptyQuery && !shownTopics.length && !shownTasks.length && !activeHits.length && !memResults.length) {
        const empty = buildSearchEmptyView({ q, isTopicMode, isMineMode, workerHasMore });
        searchFlat = [];
        if (metaEl) { metaEl.hidden = false; metaEl.textContent = empty.meta; }
        if (hintEl) hintEl.textContent = empty.hint;
        if (listEl) listEl.innerHTML = empty.html;
        searchIdx = -1;
        showSearchPanel();
        input?.removeAttribute("aria-activedescendant");
        return;
      }
      const partial = !searchPending && (
        (!isTopicMode && !showMyTimeline && (searchHasMore || memHasMore || shownTasks.length < searchTasks.length || shownTopics.length < searchTopics.length))
        || (topicHasMore && totalCombined > shownCombined)
      );
      const shownCount = searchPending ? (shownTopics.length + shownTasks.length) : shownCombined;
      const totalCount = searchPending ? (searchTopics.length + searchTasks.length) : totalCombined;
      if (metaEl) {
        metaEl.hidden = showMyTimeline;
        metaEl.textContent = showMyTimeline ? "" : (partial ? tx("search.countMore", "{shown}/{total} 条", { shown: shownCount, total: totalCount }) : tx("search.countTotal", "{total} 条", { total: totalCount }));
      }
      if (hintEl) {
        hintEl.textContent = buildSearchHintText({
          isTopicMode, isMineMode, isEmptyQuery, isOverview,
          hasTimelineHits: timelineHits.length > 0, hasOverviewTopics: isOverview && shownTopics.length > 0,
          workerHasMore, partial, totalCount, shownCount,
        });
      }
      const built = buildSearchListParts({
        q, isTopicMode, isMineMode, isEmptyQuery, isOverview,
        timelineHits, timelineHasMore: isEmptyQuery && isMineMode && timeline.loaded && timeline.hasMore,
        mineOverviewHasMore, moreLoading: isOverview ? false : searchMoreLoading,
        shownTopics, totalTopics: searchTopics.length, topicHasMore, topicsExpanded: searchTopicsExpanded,
        activeHits, hitsHasMore: searchHasMore, hitsNextCursor: searchNextCursor,
        shownTasks, totalTasks: searchTasks.length, workerHasMore, tasksExpanded: searchTasksExpanded,
        memResults, searchPending,
      });
      searchFlat = built.flat;
      searchIdx = prevKey ? Math.max(0, searchFlat.findIndex((x) => x.key === prevKey)) : 0;
      const prevScrollTop = (!queryChanged && !scopeChanged && listEl) ? (listEl.scrollTop || 0) : 0;
      if (listEl) {
        listEl.innerHTML = built.html;
        listEl.scrollTop = prevScrollTop;
      }
      showSearchPanel();
      syncSearchActive(false);
    };

    const refreshSearchResults = () => {
      if (superSearchOpen) renderSearchResults(searchQuery, searchHits, searchTotal, searchHasMore, { pendingRemote: searchPending });
    };
    window.__calicoRefreshSearchResults = refreshSearchResults;
    window.__calicoRefreshSearchLang = () => { syncSearchBtnTitle(); syncSearchScopeUI(); refreshSearchResults(); };

    const fetchSearchAPI = async ({ q = "", limit = PAGE_SIZE, scope = "", role = "", cursor = "" }, ctrl, seq) => {
      const qs = new URLSearchParams();
      if (q) qs.set("q", q);
      qs.set("limit", String(limit));
      if (scope) qs.set("scope", scope);
      if (role) qs.set("role", role);
      if (cursor) qs.set("cursor", cursor);
      const res = await authFetch(`/api/super/search?${qs.toString()}`, {
        credentials: "same-origin",
        ...(ctrl ? { signal: ctrl.signal } : {}),
      });
      if (seq !== searchSeq) return null;
      noteBuild(res.headers.get("X-Calico-Web"));
      if (res.status === 401) { showLogin(); return null; }
      if (!res.ok) throw new Error(res.statusText);
      const data = await res.json();
      return seq === searchSeq ? data : null;
    };

    const loadMoreSearchResults = async () => {
      if (searchMoreLoading || !superSearchOpen) return;
      const isTl = !searchQuery && searchScopeMode === "mine";
      const isMineKw = !!searchQuery && searchScopeMode === "mine";
      const cursor = isTl ? timeline.cursor : isMineKw ? searchNextCursor : "";
      const canMore = isTl ? (timeline.loaded && timeline.hasMore && !!cursor) : isMineKw ? (searchHasMore && !!cursor) : false;
      if (!canMore) return;
      const q = searchQuery, seq = searchSeq;
      searchMoreAbort?.abort();
      const ctrl = typeof AbortController === "function" ? new AbortController() : null;
      searchMoreAbort = ctrl;
      searchMoreLoading = true;
      refreshSearchResults();
      try {
        const data = await fetchSearchAPI({ q, limit: PAGE_SIZE, role: "user", cursor }, ctrl, seq);
        if (!data || seq !== searchSeq || input.value.trim() !== q) return;
        const incoming = Array.isArray(data.results) ? data.results.filter((h) => h && h.id && h.role === "user") : [];
        const nextCur = String(data.next_cursor || "");
        const hasMore = !!data.has_more && incoming.length > 0 && !!nextCur;
        searchMoreLoading = false;
        if (isTl) {
          const seen = new Set(timeline.items.map((x) => x.id));
          for (const h of incoming) if (!seen.has(h.id)) { seen.add(h.id); timeline.items.push(h); }
          timeline.cursor = nextCur;
          timeline.hasMore = hasMore;
          if (searchScopeMode === "mine") renderSearchResults("", [], 0, false);
        } else {
          const merged = searchHits.slice();
          const seen = new Set(merged.map((x) => x.id));
          for (const h of incoming) if (!seen.has(h.id)) { seen.add(h.id); merged.push(h); }
          renderSearchResults(q, merged, Math.max(Number(data.total) || 0, merged.length), hasMore, { nextCursor: nextCur });
        }
      } catch (_err) {
        if (seq === searchSeq) { searchMoreLoading = false; refreshSearchResults(); }
      }
    };

    const runSuperSearch = async (raw) => {
      const q = String(raw || "").trim(), mode = searchScopeMode, seq = ++searchSeq;
      searchAbort?.abort();
      resetPagination();
      const ctrl = typeof AbortController === "function" ? new AbortController() : null;
      searchAbort = ctrl;
      if (!q) {
        if (mode === "topic" || timeline.loaded) { renderSearchResults("", [], 0, false); return; }
        try {
          const data = await fetchSearchAPI({ limit: PAGE_SIZE, role: "user" }, ctrl, seq);
          if (!data || seq !== searchSeq || input.value.trim() !== "") return;
          const incoming = Array.isArray(data.results) ? data.results.filter((h) => h && h.id && h.role === "user") : [];
          const nextCur = String(data.next_cursor || "");
          timeline = { items: incoming, cursor: nextCur, hasMore: !!data.has_more && incoming.length > 0 && !!nextCur, loaded: true };
          if (superSearchOpen && searchScopeMode !== "topic") renderSearchResults("", [], 0, false);
        } catch (_err) {}
        return;
      }
      if (mode === "topic") {
        const [topics] = await Promise.allSettled([fetchSearchAPI({ q, limit: PAGE_SIZE, scope: "topic" }, ctrl, seq)]);
        if (seq !== searchSeq || searchScopeMode !== "topic" || input.value.trim() !== q) return;
        renderSearchResults(q, [], 0, false, { topics: topics.status === "fulfilled" ? topics.value : null });
        return;
      }
      if (mode === "mine") {
        const [mine] = await Promise.allSettled([fetchSearchAPI({ q, limit: PAGE_SIZE, role: "user" }, ctrl, seq)]);
        if (seq !== searchSeq || searchScopeMode !== "mine" || input.value.trim() !== q) return;
        const data = mine.status === "fulfilled" ? mine.value : null;
        const hits = Array.isArray(data?.results) ? data.results.filter((h) => h && h.role === "user") : [];
        const nextCur = String(data?.next_cursor || "");
        renderSearchResults(q, hits, data?.total, !!data?.has_more && !!nextCur, { nextCursor: nextCur });
        return;
      }
      const { statusFilter, textQuery } = parseTaskStatusPrefix(q);
      const [chat, topics, workers, memories] = await Promise.allSettled([
        fetchSearchAPI({ q, limit: PAGE_SIZE }, ctrl, seq),
        !statusFilter ? fetchSearchAPI({ q, limit: 12, scope: "topic" }, ctrl, seq) : null,
        textQuery ? fetchSearchAPI({ q: textQuery, limit: 50, scope: "worker" }, ctrl, seq) : null,
        textQuery ? fetchSearchAPI({ q: textQuery, limit: 8, scope: "memory" }, ctrl, seq) : null,
      ]);
      if (seq !== searchSeq || searchScopeMode !== "all" || input.value.trim() !== q) return;
      const data = chat.status === "fulfilled" ? chat.value : null;
      renderSearchResults(q, data?.results, data?.total, data?.has_more, {
        topics: topics.status === "fulfilled" ? topics.value : null,
        workers: workers.status === "fulfilled" ? workers.value : null,
        memories: memories.status === "fulfilled" ? memories.value : null,
      });
    };

    let searchCloseTimer = 0, searchInputLastFocusedAt = 0;
    let searchKeyNavAt = 0, lastSearchHoverX = NaN, lastSearchHoverY = NaN;
    const cancelPendingSearchClose = () => {
      if (searchCloseTimer) { clearTimeout(searchCloseTimer); searchCloseTimer = 0; }
      wrap?.removeAttribute?.("data-closing");
    };
    const waitCloseAnims = (anims, onDone) => {
      if (!anims.length) { onDone(); return; }
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        if (searchCloseTimer) { clearTimeout(searchCloseTimer); searchCloseTimer = 0; }
        onDone();
      };
      searchCloseTimer = setTimeout(finish, 240);
      Promise.allSettled(anims.map((a) => a.finished)).then(finish);
    };
    const revealSearchOverlay = (wasHidden) => {
      cancelPendingSearchClose();
      closeCalicoThreadsPop({ sync: false });
      closeCalicoMenus();
      clearDrawerReturnStack({ syncHistory: false });
      superSearchOpen = true;
      if (typeof syncRootVHNow === "function") syncRootVHNow();
      if (typeof flushParkedSuperRows === "function") flushParkedSuperRows();
      wrap.hidden = false;
      btn.classList.add("on");
      btn.setAttribute("aria-expanded", "true");
      syncNotebookVisibility();
      input.focus({ preventScroll: true });
      if (wasHidden) { searchTasksExpanded = false; searchTopicsExpanded = false; }
    };

    const openSuperSearch = (arg = false) => {
      if (!wrap || !input || !btn) return;
      const opts = (arg && typeof arg === "object") ? arg : { selectExisting: !!arg };
      const wasHidden = !superSearchOpen || wrap.hidden || wrap.hasAttribute?.("data-closing");
      const nextScope = opts.scope === "topic" ? "topic" : opts.scope === "mine" ? "mine" : (wasHidden ? "all" : searchScopeMode);
      const scopeChanged = nextScope !== searchScopeMode;
      if (wasHidden) resetPagination({ clearTimeline: true });
      if (scopeChanged) {
        clearTimeout(searchTimer);
        searchAbort?.abort();
        resetPagination();
        searchSeq++;
        searchScopeMode = nextScope;
        searchTasksExpanded = false;
        searchTopicsExpanded = false;
        searchRemoteTopics = null;
      }
      if (wasHidden && nextScope === "topic") input.value = "";
      syncSearchScopeUI();
      revealSearchOverlay(wasHidden);
      if (opts.selectExisting && !wasHidden && input.value) input.select();
      const q = input.value.trim();
      if (clearBtn) clearBtn.hidden = !input.value.length;
      if (q) {
        if (!scopeChanged && searchScopeMode === searchLastScope && q === searchQuery && !searchPending && (searchFlat.length || !panel.hidden)) showSearchPanel();
        else {
          renderSearchResults(q, [], 0, false, { pendingRemote: true, topics: null, workers: null, memories: null, nextCursor: "" });
          runSuperSearch(q);
        }
      } else {
        renderSearchResults("", [], 0, false, { topics: null, workers: null, memories: null, nextCursor: "" });
        if (searchScopeMode !== "topic" && !timeline.loaded) runSuperSearch("");
      }
      ensureHistoryLoaded();
    };
    const closeSuperSearch = (refocus = false) => {
      if (!wrap || !input || !btn) return;
      clearTimeout(searchTimer);
      searchAbort?.abort();
      resetPagination();
      searchSeq++;
      if (searchCloseTimer) { clearTimeout(searchCloseTimer); searchCloseTimer = 0; }
      searchKeyNavAt = 0; lastSearchHoverX = NaN; lastSearchHoverY = NaN;
      const alreadyHidden = wrap.hidden && !wrap.hasAttribute?.("data-closing");
      superSearchOpen = false;
      if (typeof syncRootVHNow === "function") syncRootVHNow();
      if (searchScopeMode !== "all") {
        searchScopeMode = "all";
        searchRemoteTopics = null;
        searchTopicsExpanded = false;
        syncSearchScopeUI();
      }
      btn.classList.remove("on");
      btn.setAttribute("aria-expanded", "false");
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
      syncNotebookVisibility();
      if (refocus && view === "calico") {
        if (shouldAutoFocusInput()) superInputEl()?.focus({ preventScroll: true });
        else btn.focus({ preventScroll: true });
      } else if (document.activeElement === input) {
        input.blur();
      }
      if (alreadyHidden || prefersReducedMotion() || document.hidden || typeof wrap.getAnimations !== "function") {
        wrap.removeAttribute?.("data-closing");
        wrap.hidden = true;
        window.__calicoHideSearchPanel();
        return;
      }
      const collectAnims = () => [...(wrap.getAnimations?.() || []), ...(card?.getAnimations?.() || [])];
      if (canTransitionDisplay()) {
        wrap.removeAttribute?.("data-closing");
        wrap.hidden = true;
        if (panel && !panel.hidden) {
          waitCloseAnims(collectAnims(), () => { if (!superSearchOpen && wrap.hidden) window.__calicoHideSearchPanel(); });
        }
        return;
      }
      wrap.setAttribute("data-closing", "");
      waitCloseAnims(collectAnims(), () => {
        if (wrap.hasAttribute?.("data-closing")) {
          wrap.removeAttribute?.("data-closing");
          wrap.hidden = true;
          window.__calicoHideSearchPanel();
        }
      });
    };
    closeSuperSearchFn = closeSuperSearch;
    openSuperSearchForTopicsFn = () => openSuperSearch({ scope: "topic" });
    openSuperSearchWithQueryFn = (rawQ, preloaded = null) => {
      const q = String(rawQ || "").trim();
      if (!wrap || !input || !btn) return false;
      if (searchScopeMode !== "all") {
        searchScopeMode = "all";
        searchRemoteTopics = null;
        searchTopicsExpanded = false;
        syncSearchScopeUI();
      }
      input.value = q;
      if (clearBtn) clearBtn.hidden = !q.length;
      if (q && preloaded && Array.isArray(preloaded.results)) {
        const wasHidden = !superSearchOpen || wrap.hidden || wrap.hasAttribute?.("data-closing");
        revealSearchOverlay(wasHidden);
        clearTimeout(searchTimer);
        searchAbort?.abort();
        resetPagination();
        searchSeq++;
        renderSearchResults(q, preloaded.results, preloaded.total || preloaded.results.length, !!preloaded.has_more, { topics: null, workers: null, memories: null, nextCursor: "" });
        ensureHistoryLoaded();
        return true;
      }
      openSuperSearch(false);
      return true;
    };

    const setSearchScope = (nextScope, { focusInput = true } = {}) => {
      const next = (nextScope === "topic" || nextScope === "mine") ? nextScope : "all";
      if (next === searchScopeMode) { if (focusInput) input?.focus({ preventScroll: true }); return; }
      clearTimeout(searchTimer);
      searchAbort?.abort();
      resetPagination();
      searchSeq++;
      searchScopeMode = next;
      searchTasksExpanded = false;
      searchTopicsExpanded = false;
      searchRemoteTopics = null;
      syncSearchScopeUI();
      const q = input.value.trim();
      if (q) {
        renderSearchResults(q, [], 0, false, { pendingRemote: true, topics: null, workers: null, memories: null, nextCursor: "" });
        runSuperSearch(q);
      } else {
        renderSearchResults("", [], 0, false, { topics: null, workers: null, memories: null, nextCursor: "" });
        if (next !== "topic" && !timeline.loaded) runSuperSearch("");
      }
      if (focusInput) input?.focus({ preventScroll: true });
    };
    const selectSearchTopic = (tp) => {
      if (!tp) return;
      closeSuperSearch(false);
      if (document.activeElement === input) input?.blur();
      if (typeof openTopicFromSearch === "function") openTopicFromSearch(tp);
    };
    const selectSearchTask = (task) => {
      if (!task?.action) return;
      closeSuperSearch(false);
      if (document.activeElement === input) input?.blur();
      const act = task.action;
      if (act.kind === "worker") {
        if (act.paneId) { markPaneSeen(act.paneId); renderSessions(); }
        openWorkerFromAnywhere({ worker: act.worker || "", paneId: act.paneId || "", histId: act.histId || "", archiveOnly: !!act.archiveOnly });
      } else if (act.kind === "pane" && act.paneId) {
        markPaneSeen(act.paneId); renderSessions(); openWorkerFromAnywhere({ paneId: act.paneId });
      } else if (act.kind === "ext" && act.extId) {
        location.hash = "#/x/" + encodeURIComponent(act.extId); route();
      } else if (act.kind === "hist" && act.histId) {
        location.hash = "#/h/" + encodeURIComponent(act.histId); route();
      }
    };
    const selectSearchHit = (hitOrId) => {
      const hit = typeof hitOrId === "string" ? { id: hitOrId, targetId: "" } : (hitOrId || {});
      const id = hit.id || "";
      if (!id) return;
      const vv = window.visualViewport;
      const recentlyFocused = document.activeElement === input || (searchInputLastFocusedAt > 0 && performance.now() - searchInputLastFocusedAt < 1200);
      const vvShrunk = !!(vv && typeof innerHeight === "number" && innerHeight - vv.height > 80);
      const kbActive = !!(vvShrunk || lastKI > 0 || lastKT > 0 || (lastBaseH > 0 && lastVHNum > 0 && lastBaseH - lastVHNum > 80));
      const expectKbDismiss = !!(kbActive || (recentlyFocused && (narrow() || isTabletTouchLockEligible())));
      closeSuperSearch(false);
      if (document.activeElement === input) input?.blur();
      jumpToEntry(id, { sourceId: id, targetId: hit.targetId || "", expectKbDismiss, recordReturn: true });
    };
    const selectSearchMemory = (m) => {
      if (!m) return;
      const q = searchQuery;
      closeSuperSearch(false);
      if (document.activeElement === input) input?.blur();
      openMemoryFromSearch(m, q);
    };

    const searchIme = trackIME(input);
    const scheduleSearchInput = () => {
      const raw = input.value;
      if (clearBtn) clearBtn.hidden = !raw.length;
      clearTimeout(searchTimer);
      searchAbort?.abort();
      resetPagination();
      searchSeq++;
      const q = raw.trim();
      if (!q) {
        renderSearchResults("", [], 0, false, { topics: null, workers: null, memories: null, nextCursor: "" });
        if (searchScopeMode !== "topic" && !timeline.loaded) runSuperSearch("");
        return;
      }
      renderSearchResults(q, [], 0, false, { pendingRemote: true, topics: null, workers: null, memories: null, nextCursor: "" });
      searchTimer = setTimeout(() => runSuperSearch(raw), 180);
    };

    scopeTabsWrap?.addEventListener("click", (e) => {
      const tab = e.target?.closest?.("[data-ss-scope]");
      if (!tab) return;
      e.preventDefault();
      setSearchScope(tab.dataset?.ssScope || tab.getAttribute?.("data-ss-scope") || "all", { focusInput: true });
    });
    scopeTabsWrap?.addEventListener("keydown", (e) => {
      const tabs = getScopeTabs();
      if (!tabs.length) return;
      const curIdx = Math.max(0, tabs.findIndex((t) => (t.dataset?.ssScope || t.getAttribute?.("data-ss-scope")) === searchScopeMode));
      let nextIdx = -1;
      if (e.key === "ArrowRight") nextIdx = (curIdx + 1) % tabs.length;
      else if (e.key === "ArrowLeft") nextIdx = (curIdx - 1 + tabs.length) % tabs.length;
      else if (e.key === "Home") nextIdx = 0;
      else if (e.key === "End") nextIdx = tabs.length - 1;
      else if (e.key === "ArrowDown" || e.key === "Enter") { e.preventDefault(); input?.focus({ preventScroll: true }); return; }
      if (nextIdx >= 0) {
        e.preventDefault();
        const targetTab = tabs[nextIdx];
        setSearchScope(targetTab.dataset?.ssScope || targetTab.getAttribute?.("data-ss-scope") || "all", { focusInput: false });
        targetTab.focus?.({ preventScroll: true });
      }
    });
    btn?.addEventListener("click", (e) => {
      e.preventDefault();
      if (!superSearchOpen || wrap.hidden || wrap.hasAttribute?.("data-closing")) openSuperSearch(false);
      else closeSuperSearch(true);
    });
    clearBtn?.addEventListener("click", () => {
      clearTimeout(searchTimer);
      searchAbort?.abort();
      resetPagination();
      searchSeq++;
      input.value = "";
      clearBtn.hidden = true;
      renderSearchResults("", [], 0, false, { topics: null, workers: null, memories: null, nextCursor: "" });
      if (searchScopeMode !== "topic" && !timeline.loaded) runSuperSearch("");
      input.focus({ preventScroll: true });
    });
    closeBtn?.addEventListener("click", () => closeSuperSearch(true));
    wrap?.addEventListener("mousedown", (e) => { if (e.target === wrap) closeSuperSearch(false); });
    input?.addEventListener("input", () => { if (!searchIme.composing) scheduleSearchInput(); });
    input?.addEventListener("compositionend", () => scheduleSearchInput());
    input?.addEventListener("focus", () => {
      searchInputLastFocusedAt = performance.now();
      if (input.value.trim() === searchQuery && searchFlat.length && panel.hidden) showSearchPanel();
    });
    input?.addEventListener("blur", () => { searchInputLastFocusedAt = performance.now(); });
    input?.addEventListener("keydown", (e) => {
      if (isIMEComposing(e, searchIme)) return;
      if (isPostCompositionSafariEnter(e, searchIme)) { e.preventDefault(); return; }
      if (e.key === "ArrowDown" && searchFlat.length) {
        e.preventDefault();
        if (panel.hidden) showSearchPanel();
        searchKeyNavAt = performance.now();
        searchIdx = (searchIdx + 1) % searchFlat.length;
        syncSearchActive(true);
        if (!searchMoreLoading) {
          if (!searchQuery && searchScopeMode === "mine" && timeline.loaded && timeline.hasMore) {
            let lastHitIdx = -1;
            for (let i = searchFlat.length - 1; i >= 0; i--) if (searchFlat[i]?.kind === "hit") { lastHitIdx = i; break; }
            if (lastHitIdx >= 0 && searchIdx >= Math.max(0, lastHitIdx - 2) && searchIdx <= lastHitIdx) loadMoreSearchResults();
          } else if (searchQuery && searchScopeMode === "mine" && searchHasMore && searchNextCursor && searchIdx >= searchFlat.length - 3) {
            loadMoreSearchResults();
          }
        }
      } else if (e.key === "ArrowUp" && searchFlat.length) {
        e.preventDefault();
        if (panel.hidden) showSearchPanel();
        searchKeyNavAt = performance.now();
        searchIdx = (searchIdx - 1 + searchFlat.length) % searchFlat.length;
        syncSearchActive(true);
      } else if (e.key === "Enter") {
        e.preventDefault();
        const q = input.value.trim();
        if (q === searchQuery && searchFlat.length) {
          const active = searchFlat[Math.max(0, searchIdx)];
          if (active?.kind === "topic") selectSearchTopic(active.topic);
          else if (active?.kind === "task") selectSearchTask(active.task);
          else if (active?.kind === "memory") selectSearchMemory(active.memory);
          else if (active?.kind === "hit" && active.hit?.id) selectSearchHit({ id: active.hit.id, targetId: active.hit.target_id || "" });
        } else if (q) {
          clearTimeout(searchTimer);
          runSuperSearch(q);
        }
      }
    });
    listEl?.addEventListener("pointerover", (e) => {
      if (e.pointerType === "touch") return;
      if (Number.isFinite(e.clientX) && Number.isFinite(e.clientY)) {
        if (e.clientX === lastSearchHoverX && e.clientY === lastSearchHoverY && (performance.now() - searchKeyNavAt) < 220) return;
        lastSearchHoverX = e.clientX; lastSearchHoverY = e.clientY;
      }
      const item = e.target?.closest?.(".ss-item");
      if (!item) return;
      const raw = item.dataset?.ssIdx ?? item.getAttribute?.("data-ss-idx");
      const idx = (raw != null && raw !== "") ? Number(raw) : -1;
      if (Number.isInteger(idx) && idx >= 0 && idx < searchFlat.length && idx !== searchIdx) {
        searchIdx = idx;
        syncSearchActive(false);
      }
    });
    listEl?.addEventListener("scroll", () => {
      if (!superSearchOpen || !listEl || panel?.hidden || searchMoreLoading) return;
      const moreEl = listEl.querySelector?.("[data-act=ss-load-more]");
      if (!moreEl) return;
      const relTop = moreEl.offsetParent === listEl
        ? moreEl.offsetTop
        : (moreEl.offsetTop - (listEl.offsetTop || 0));
      const nearBottom = relTop > 0
        ? (relTop <= (listEl.scrollTop || 0) + (listEl.clientHeight || 0) + 120)
        : ((listEl.scrollHeight || 0) - (listEl.scrollTop || 0) - (listEl.clientHeight || 0) <= 140);
      if (nearBottom) loadMoreSearchResults();
    }, { passive: true });
    listEl?.addEventListener("click", (e) => {
      if (e.target.closest("[data-act=ss-load-more]")) { e.preventDefault(); loadMoreSearchResults(); input?.focus({ preventScroll: true }); return; }
      if (e.target.closest("[data-act=ss-widen-all]")) { e.preventDefault(); setSearchScope("all", { focusInput: true }); return; }
      const switchBtn = e.target.closest("[data-act=ss-switch-scope]");
      if (switchBtn) { e.preventDefault(); setSearchScope(switchBtn.dataset?.scope || switchBtn.getAttribute?.("data-scope") || "all", { focusInput: true }); return; }
      if (e.target.closest("[data-act=ss-topics-toggle]")) { e.preventDefault(); searchTopicsExpanded = !searchTopicsExpanded; refreshSearchResults(); input?.focus({ preventScroll: true }); return; }
      if (e.target.closest("[data-act=ss-tasks-toggle]")) { e.preventDefault(); searchTasksExpanded = !searchTasksExpanded; refreshSearchResults(); input?.focus({ preventScroll: true }); return; }
      const topicItem = e.target.closest(".ss-item[data-topic-idx]");
      if (topicItem) {
        const ti = Number(topicItem.dataset.topicIdx);
        const shown = (searchScopeMode === "topic" || (!!searchQuery && searchTopicsExpanded)) ? searchTopics : searchTopics.slice(0, SEARCH_TOPIC_COLLAPSED_N);
        if (Number.isInteger(ti) && shown[ti]) { e.preventDefault(); selectSearchTopic(shown[ti]); return; }
      }
      const taskItem = e.target.closest(".ss-item[data-task-idx]");
      if (taskItem) {
        const ti = Number(taskItem.dataset.taskIdx);
        const shown = searchTasksExpanded ? searchTasks : searchTasks.slice(0, SEARCH_TASK_COLLAPSED_N);
        if (Number.isInteger(ti) && shown[ti]) { e.preventDefault(); selectSearchTask(shown[ti]); return; }
      }
      const memItem = e.target.closest(".ss-item[data-mem-idx]");
      if (memItem) {
        const mi = Number(memItem.dataset.memIdx);
        const mems = Array.isArray(searchMemories?.results) ? searchMemories.results : [];
        if (Number.isInteger(mi) && mems[mi]) { e.preventDefault(); selectSearchMemory(mems[mi]); return; }
      }
      const item = e.target.closest(".ss-item[data-hit-id]");
      if (item) { e.preventDefault(); selectSearchHit({ id: item.dataset.hitId, targetId: item.dataset.targetId || "" }); }
    });
    document.addEventListener("mousedown", (e) => {
      if (!superSearchOpen || !wrap || wrap.hidden || wrap.hasAttribute?.("data-closing")) return;
      if ((card && card.contains(e.target)) || btn?.contains(e.target)) return;
      closeSuperSearch(false);
    });
    document.addEventListener("keydown", (e) => {
      const find = (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k";
      if (view !== "calico" || !(find || e.key === "Escape") || document.querySelector("dialog[open]")) return;
      if (find) { e.preventDefault(); openSuperSearch(true); return; }
      if (e.key === "Escape" && superSearchOpen && wrap && !wrap.hidden && !wrap.hasAttribute?.("data-closing") && !e.isComposing && e.keyCode !== 229) {
        if (pickOpen || pendingOpen) return;
        e.preventDefault();
        closeSuperSearch(true);
      }
    });
  }
  function hideSearchPanel() {
    window.__calicoHideSearchPanel?.();
  }
  function openSuperSearchForTopics() {
    openSuperSearchForTopicsFn?.();
  }
