  // ───────────────────────────── Lazy reply-chain thread drawer runtime
  const ICON_TD_REPLY = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 14L4 9l5-5"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/></svg>`;
  const ICON_TD_LOCATE = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="3"/><path d="M12 3v3M12 18v3M3 12h3M18 12h3"/></svg>`;
  const ICON_TD_USER = `<svg viewBox="0 0 64 64" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M18.2 24.4c.4-6.8 5.2-11.2 14.4-11.4 7.2-.2 12.2 2.5 13.8 8.3"/><path d="M18.2 24.4c9.2-3.2 22.2-4.2 35-2.4"/><path d="M43.2 21.5c.2 2.4.8 4.2 3.6 7.4.6.7.1 1.7-.9 2l-2 .5c.2 2.8-.8 5.2-3.6 6.4-2.8 1.2-6.4 1-9.2-.3"/><path d="M20.2 24c-1.6 3.8-1.2 7.8 1.8 10.4"/><path d="M24.2 35.2c.2 2.4-.2 4.6-.8 6.4-5.4 2-9.2 5.8-10.9 11.9"/><path d="M23.4 41.6c4.2 3.6 10.2 3.8 15.2.6 4.6 2.1 8.5 5.6 10.9 11.3"/></g><circle cx="39.4" cy="27.2" r="1.45" fill="currentColor" stroke="none"/></svg>`;
  const _topicPinChainByKey = new Map(); // canonicalKey -> Promise (per-topic serialization)
  function rerenderSuperKeepPos() {
    const sc = viewScroller("calico");
    if (!sc) return;
    const keep = !isCalicoNearBottom(sc) ? captureCalicoAnchor(sc) : null;
    renderSuper(keep ? { restore: { ...keep, atBottom: false }, once: true, noEnterAnim: true } : { noEnterAnim: true });
  }
  function tdWorkingPawSvg(cls = "") {
    const extra = cls ? ` ${cls}` : "";
    return `<svg class="td-wk-paw${extra}" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  }
  function isInlineWorkingState(info) {
    return !!(info && !info.offline && (
      info.phase === "queued"
      || info.phase === "waking"
      || (info.phase === "working" && info.health !== "slow" && info.health !== "stuck")
    ));
  }
  function formatCompactTypingTip(info) {
    const name = identityDisplayName();
    if (info.phase === "waking") {
      return tx("calico.typing.waking", "{name} 正在醒来…", { name });
    }
    if (info.phase === "queued") {
      return tx("calico.typing.queued", "排队等待 {name} 接手…", { name });
    }
    const base = tx("calico.typing.processing", "{name} 正在处理…", { name });
    if (info.busyTopicCount > 1) {
      return `${base} · ${tx("calico.typing.multiTopic", "正并行处理 {n} 个话题", { n: info.busyTopicCount })}`;
    }
    return base;
  }
  function formatInlineWorkingPhrase(info) {
    const name = identityDisplayName();
    if (info.phase === "waking") {
      return tx("calico.typing.waking", "{name} 正在醒来…", { name });
    }
    if (info.phase === "queued") {
      return tx("calico.typing.queued", "排队等待 {name} 接手…", { name });
    }
    return resolveCurrentThinkingPhrase();
  }
  function clearThreadWorkingPhraseSwap(hostEl) {
    if (hostEl && hostEl._tdPhraseSwapTimer) {
      clearTimeout(hostEl._tdPhraseSwapTimer);
      hostEl._tdPhraseSwapTimer = 0;
    }
  }
  function patchThreadWorkingIndicatorInPlace(hostEl, info, opts = null) {
    if (!hostEl || !info || info.offline) return;
    if (isInlineWorkingState(info)) {
      const phraseEl = hostEl.querySelector?.(".td-wk-phrase");
      if (phraseEl) {
        const nextPhrase = formatInlineWorkingPhrase(info);
        const curTarget = phraseEl._wkSwapTarget || phraseEl.textContent;
        if (nextPhrase !== curTarget) {
          clearThreadWorkingPhraseSwap(hostEl);
          if (opts?.fadePhrase && !document.hidden && !prefersReducedMotion()) {
            phraseEl._wkSwapTarget = nextPhrase;
            phraseEl.classList?.add("is-swap-out");
            hostEl._tdPhraseSwapTimer = setTimeout(() => {
              hostEl._tdPhraseSwapTimer = 0;
              const target = phraseEl._wkSwapTarget;
              phraseEl._wkSwapTarget = "";
              if (target && !hostEl.hidden) phraseEl.textContent = target;
              phraseEl.classList?.remove("is-swap-out");
            }, SUPER_WK_FADE_MS);
          } else {
            phraseEl._wkSwapTarget = "";
            phraseEl.classList?.remove("is-swap-out");
            phraseEl.textContent = nextPhrase;
          }
        }
      }
      return;
    }
    if (info.health === "slow") {
      const metaEl = hostEl.querySelector?.(".td-wk-meta.is-slow");
      if (!metaEl) return;
      const nextMeta = formatSlowTypingMeta(info);
      metaEl.hidden = !nextMeta;
      if (metaEl.textContent !== nextMeta) metaEl.textContent = nextMeta;
      return;
    }
    if (info.health === "stuck") {
      const txtEl = hostEl.querySelector?.(".td-wk-text");
      if (!txtEl) return;
      const nextTxt = formatStuckTypingText(info);
      if (txtEl.textContent !== nextTxt) txtEl.textContent = nextTxt;
    }
  }
  function renderThreadWorkingIndicatorHTML(info) {
    const name = identityDisplayName();
    if (info.offline) {
      const txt = tx("calico.typing.offline", "连接已断开，重连后同步 {name} 状态", { name });
      return `<div class="td-wk-inline is-offline" role="note">${tdWorkingPawSvg("is-offline")}<span class="td-wk-text">${esc(txt)}</span></div>`;
    }
    if (info.phase === "waking" || info.phase === "queued") {
      const tip = formatCompactTypingTip(info);
      const phrase = formatInlineWorkingPhrase(info);
      return `<div class="td-wk-inline is-queued" role="note" title="${esc(tip)}" aria-label="${esc(tip)}">${tdWorkingPawSvg("is-queued")}<span class="td-wk-phrase">${esc(phrase)}</span></div>`;
    }
    if (info.health === "stuck") {
      const txt = formatStuckTypingText(info);
      const actionsHtml = renderRouterStuckActionsHTML(info.paneId);
      return `<div class="td-wk-inline is-stuck" role="note"><span class="td-wk-main">${tdWorkingPawSvg("is-stuck")}<span class="td-wk-text">${esc(txt)}</span></span>${actionsHtml}</div>`;
    }
    if (info.health === "slow") {
      const txt = info.isRetrying
        ? tx("calico.typing.retrying", "{name} 正在自动重试…", { name })
        : tx("calico.typing.slowSilent", "{name} 处理较久 · 暂无新输出", { name });
      const meta = formatSlowTypingMeta(info);
      const metaHtml = `<span class="td-wk-meta is-slow"${meta ? "" : " hidden"}>${esc(meta)}</span>`;
      return `<div class="td-wk-inline is-slow" role="note"><span class="td-wk-main">${tdWorkingPawSvg("is-slow")}<span class="td-wk-text">${esc(txt)}</span></span>${metaHtml}</div>`;
    }
    const tip = formatCompactTypingTip(info);
    const phrase = formatInlineWorkingPhrase(info);
    return `<div class="td-wk-inline is-active" role="note" title="${esc(tip)}" aria-label="${esc(tip)}">${tdWorkingPawSvg("is-active")}<span class="td-wk-phrase">${esc(phrase)}</span></div>`;
  }
  var tdFocusSeq = 0, tdOpenSeq = 0, tdRootLoadSeq = 0, tdLoadingRootFor = "", tdTopicRevisionReload = null, tdTopicRevisionReloadGen = 0;
  async function toggleTopicPin(pinKey, rootId = "", topic = "", title = "") {
    const cleanTopic = cleanTopicText(typeof extractPinnedTopicDisplay === "function" ? extractPinnedTopicDisplay(topic) : topic);
    if (!cleanTopic) return;
    const canonKey = normalizePinnedTopicKey(cleanTopic);
    if (!canonKey) return;
    const cleanRootId = String(rootId || "").trim();
    const fakeTh = {
      rootId: cleanRootId,
      topic: cleanTopic,
      topicKey: normalizeTopicKey(cleanTopic),
      _pinKey: String(pinKey || "").trim() || canonKey,
    };
    const cands = topicCandidatePinKeys(fakeTh);
    const curPinned = isTopicRowPinned(fakeTh);
    const nextPinned = !curPinned;
    const opSeq = ++__S._topicPinSeq;
    for (const [lk, lv] of [...pinnedTopicsLocal.entries()]) {
      if (lk === canonKey || cands.some((ck) => lv.keys.includes(ck))) pinnedTopicsLocal.delete(lk);
    }
    const locRec = {
      canonKey,
      pinned: nextPinned,
      seq: opSeq,
      inflight: true,
      keys: cands.length ? cands : [canonKey],
      rootId: cleanRootId,
      topic: cleanTopic,
    };
    pinnedTopicsLocal.set(canonKey, locRec);
    syncPinnedTopicsFallbackFromState();
    invalidateCalicoThreadsMenu();
    renderCalicoThreadsMenu();
    const dispTitle = cleanTopicText(title) || cleanTopic;
    if (typeof toast === "function") {
      toast(nextPinned
        ? tx("notes.topicPinnedToast", "已置顶「{title}」", { title: dispTitle })
        : tx("notes.topicUnpinnedToast", "已取消置顶「{title}」", { title: dispTitle }));
    }
    const prevChain = _topicPinChainByKey.get(canonKey) || Promise.resolve();
    const runOp = async () => {
      const curLoc = pinnedTopicsLocal.get(canonKey);
      if (!curLoc || curLoc.seq !== opSeq) return;
      try {
        const res = await api("/api/super/topics/pin", {
          body: { key: canonKey, root_id: cleanRootId, topic: cleanTopic, pinned: nextPinned },
        });
        const hasResList = !!(res && Array.isArray(res.pinned_topics));
        const lastForTopic = _topicPinSettledSeq.get(canonKey) || 0;
        const isLatestForTopic = opSeq >= lastForTopic;
        if (isLatestForTopic) _topicPinSettledSeq.set(canonKey, opSeq);
        if (hasResList) {
          __S.serverHasPinnedTopics = true;
          markPinnedTopicsMigrated();
          if (opSeq >= __S._topicPinAppliedSeq) {
            __S._topicPinAppliedSeq = opSeq;
            __S.sup.pinned_topics = res.pinned_topics.slice();
          } else if (isLatestForTopic) {
            applySingleTopicPinToServerList(locRec.keys, cleanTopic, nextPinned);
          }
        } else if (isLatestForTopic) {
          if (__S.serverHasPinnedTopics) {
            applySingleTopicPinToServerList(locRec.keys, cleanTopic, nextPinned);
          } else {
            applySingleTopicPinToCommittedFallback(locRec.keys, { key: canonKey, root_id: cleanRootId, topic: cleanTopic }, nextPinned);
          }
        }
        if (pinnedTopicsLocal.get(canonKey)?.seq === opSeq) {
          pinnedTopicsLocal.delete(canonKey);
        }
        syncPinnedTopicsFallbackFromState();
        invalidateCalicoThreadsMenu();
        renderCalicoThreadsMenu();
      } catch (err) {
        if (err && (err.status === 404 || err.status === 405 || err.status === 501)) {
          const lastForTopic = _topicPinSettledSeq.get(canonKey) || 0;
          if (opSeq >= lastForTopic) {
            _topicPinSettledSeq.set(canonKey, opSeq);
            applySingleTopicPinToCommittedFallback(locRec.keys, { key: canonKey, root_id: cleanRootId, topic: cleanTopic }, nextPinned);
          }
          if (pinnedTopicsLocal.get(canonKey)?.seq === opSeq) {
            pinnedTopicsLocal.delete(canonKey);
          }
          syncPinnedTopicsFallbackFromState();
          return;
        }
        if (pinnedTopicsLocal.get(canonKey)?.seq === opSeq) {
          pinnedTopicsLocal.delete(canonKey);
        }
        syncPinnedTopicsFallbackFromState();
        invalidateCalicoThreadsMenu();
        renderCalicoThreadsMenu();
        if (typeof toast === "function" && err?.message) toast(err.message, "attn");
      }
    };
    const nextChain = prevChain.catch(() => {}).then(runOp);
    _topicPinChainByKey.set(canonKey, nextChain);
    try {
      await nextChain;
    } finally {
      if (_topicPinChainByKey.get(canonKey) === nextChain) {
        _topicPinChainByKey.delete(canonKey);
      }
    }
  }
  async function openTopicByTitle(rawTopic, opts = {}) {
    const topic = cleanTopicText(typeof extractPinnedTopicDisplay === "function" ? extractPinnedTopicDisplay(rawTopic) : rawTopic);
    if (!topic) return;
    const seq = ++tdOpenSeq;
    tdTopicRevisionReload = null;
    if (typeof __S.pendingTopicRenameAnchor !== "undefined") __S.pendingTopicRenameAnchor = null;
    resetThreadPaging();
    const stillCurrent = () => seq === tdOpenSeq;
    const ret = opts.fromSearch ? null : captureNotesReturnTo();
    try {
      const result = await fetchThreadTopic("topic", topic, stillCurrent);
      if (!stillCurrent() || !result) return;
      if (!result.latest_id) throw Object.assign(new Error("topic not found"), { status: 404 }); // workers of its own, no message to show
      if (__S.superSearchOpen) __S.closeSuperSearchFn?.(false);
      DrawerShell.clearNotesOverlay();
      openThreadDrawer(result.root_id, result.latest_id, result.latest_id, { ...(ret ? { returnTo: ret } : {}), _loaded: true });
    } catch (err) {
      if (!stillCurrent()) return;
      if (__S.superSearchOpen) __S.closeSuperSearchFn?.(false);
      if (err?.status === 404) {
        const msg = opts.fromSearch
          ? tx("search.topicNotFound", "未找到「{topic}」的历史对话", { topic })
          : tx("notes.pinnedTopicNotFound", "未找到「{topic}」的历史对话，可点击图钉取消置顶", { topic });
        toast(msg, "attn");
      } else {
        toast(err.message, "attn");
      }
    }
  }
  function openPinnedFallbackTopic(rawTopic) {
    return openTopicByTitle(rawTopic, { fromSearch: false });
  }
  function openTopicFromSearch(item) {
    if (!item) return;
    const topicTitle = cleanTopicText(item.topic || item.title || "");
    const rootId = String(item.rootId || "").trim();
    const entryId = String(item.entryId || "").trim();
    if (item.local && rootId) {
      const focusId = String(item.focusId || item.latestId || rootId).trim();
      const latestId = String(item.latestId || focusId || rootId).trim();
      openThreadDrawer(rootId, focusId, latestId, { ...(topicTitle ? { fallbackTopic: topicTitle } : {}), fromSearch: true });
      return;
    }
    if (/^e\d+$/.test(entryId)) {
      openThreadDrawer(entryId, entryId, entryId, { ...(topicTitle ? { fallbackTopic: topicTitle } : {}), fromSearch: true });
      return;
    }
    if (topicTitle) {
      openTopicByTitle(topicTitle, { fromSearch: true });
    }
  }
  const tdScrim = $("#thread-scrim");
  const tdTitleEl = $("#td-title");
  const tdRenameBtn = $("#td-rename-btn");
  const tdRenameForm = $("#td-rename-form");
  const tdTitleInput = $("#td-title-input");
  const tdMetaEl = $("#td-meta");
  const tdWorkersEl = $("#td-workers");
  const tdListEl = $("#td-list");
  const tdWorkingEl = $("#td-working");
  const tdComposer = $("#td-composer");
  const tdInput = $("#td-input");
  const tdSendBtn = $("#td-send");
  const tdTargetText = $("#td-target-text");
  const tdTargetReset = $("#td-target-reset");
  const tdHintEl = $("#td-hint");
  const tdLocateRootBtn = $("#td-locate-root");
  const tdWidenBtn = $("#td-widen");
  const tdCloseBtn = $("#td-close");
  const tdGripEl = $("#td-grip");

  // ───────────────────────────── Topic inline rename & 409 merge confirmation
  var TOPIC_RENAME_MAX_RUNES = 40;
  var tdRenameState = null; // { rootId, fromTopic, defaultMetaText }
  var topicMergePending = null; // { surface: "drawer"|"notes", ctx, rawInput, to, data, el, confirmBtn, cancelBtn }
  var topicMergeHintEl = null;
  var topicRenameBusy = false;

  function cleanTopicSpacesJS(raw) {
    return String(raw || "")
      .replace(/[\r\n\t]+/g, " ")
      .replace(/[\u0000-\u001F\u007F-\u009F]/g, "")
      .replace(/\s+/g, " ")
      .trim();
  }
  function findExistingTopicCollision(candidate, fromTopic = "") {
    const key = normalizeTopicKey(candidate);
    if (!key) return "";
    const exactFrom = String(fromTopic || "");
    const seenLabels = [];
    for (const grp of [...(__S.sup?.topics || []), ...(__S.sup?.threads || [])]) {
      const tp = cleanTopicText(grp?.topic || "");
      if (!tp) continue;
      if (exactFrom && tp === exactFrom) continue;
      if (normalizeTopicKey(tp) === key) seenLabels.push(tp);
    }
    for (const pin of (Array.isArray(__S.sup?.pinned_topics) ? __S.sup.pinned_topics : [])) {
      const tp = cleanTopicText(typeof extractPinnedTopicDisplay === "function" ? extractPinnedTopicDisplay(pin) : pin);
      if (!tp) continue;
      if (exactFrom && normalizeTopicKey(tp) === normalizeTopicKey(exactFrom)) continue;
      if (normalizeTopicKey(tp) === key) seenLabels.push(tp);
    }
    if (!seenLabels.length) return "";
    return seenLabels.find((l) => l === candidate) || seenLabels[0];
  }
  function validateTopicRenameValue(raw, fromTopic = "") {
    const rawTrim = String(raw || "").trim();
    const cleaned = cleanTopicSpacesJS(raw);
    if (!cleaned) {
      return { ok: false, noop: false, value: "", count: 0, reason: "empty", message: tx("topic.errEmpty", "话题名不能为空") };
    }
    if (fromTopic && (rawTrim === fromTopic || cleaned === fromTopic)) {
      return { ok: true, noop: true, value: fromTopic, count: Array.from(fromTopic).length, reason: "", message: "" };
    }
    const count = Array.from(cleaned).length;
    if (count > TOPIC_RENAME_MAX_RUNES) {
      return {
        ok: false, noop: false, value: cleaned, count, reason: "too_long",
        message: tx("topic.errTooLong", "最多 {max} 个字符（当前 {n}）", { max: TOPIC_RENAME_MAX_RUNES, n: count }),
      };
    }
    const localConflict = findExistingTopicCollision(cleaned, fromTopic);
    return {
      ok: true, noop: false, value: cleaned, count, reason: "", message: "",
      localConflict,
    };
  }
  function canRenameThreadObj(th) {
    if (globalThis.__calicoDemo || !th) return false;
    if (cleanTopicText(th.topic || "")) return true;
    if (/^e\d+$/.test(th.rootId || "")) return true;
    return Array.isArray(th.list) && th.list.some((m) => /^e\d+$/.test(m?.id || ""));
  }
  function isThreadTitleEditing() {
    return !!tdRenameState;
  }
  function isTopicRenameOrMergeActive() {
    return !!(topicMergePending || tdRenameState || __S.nbRenameState);
  }
  function formatTopicMergeHintText(data, fallbackTo) {
    const target = cleanTopicText(data?.merge_target || data?.to || fallbackTo || "");
    return tx("topic.mergeHintInline", "「{target}」已存在，是否合并？", { target });
  }
  function hideTopicMergeBar(surface = "all") {
    if (surface === "all" || topicMergePending?.surface === surface) {
      if (topicMergeHintEl) {
        topicMergeHintEl.remove?.();
        topicMergeHintEl = null;
      }
      topicMergePending = null;
    }
  }
  function showTopicMergeBar(surface, ctx, rawInput, data, opts = {}) {
    hideTopicMergeBar("all");
    const to = cleanTopicText(data?.merge_target || data?.to || rawInput || "");
    const msg = formatTopicMergeHintText(data, to);
    const el = document.createElement("div");
    el.className = surface === "notes" ? "topic-merge-hint is-notes" : "topic-merge-hint";
    el.setAttribute("role", "alert");
    el.setAttribute("aria-live", "polite");
    el.setAttribute("data-no-sheet-pull", "");
    const txtEl = document.createElement("span");
    txtEl.className = "tmh-text";
    txtEl.textContent = msg;
    const actsEl = document.createElement("span");
    actsEl.className = "tmh-acts";
    const confirmBtn = document.createElement("button");
    confirmBtn.type = "button";
    confirmBtn.className = "tmh-act is-confirm";
    confirmBtn.setAttribute("data-merge-confirm", "1");
    confirmBtn.textContent = tx("topic.mergeConfirm", "合并");
    const sepEl = document.createElement("span");
    sepEl.className = "tmh-sep";
    sepEl.setAttribute("aria-hidden", "true");
    sepEl.textContent = "·";
    const cancelBtn = document.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.className = "tmh-act is-cancel";
    cancelBtn.setAttribute("data-merge-cancel", "1");
    cancelBtn.textContent = tx("common.cancel", "取消");
    actsEl.appendChild(confirmBtn);
    actsEl.appendChild(sepEl);
    actsEl.appendChild(cancelBtn);
    el.appendChild(txtEl);
    el.appendChild(actsEl);

    confirmBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const pend = topicMergePending;
      if (!pend || pend.surface !== surface) return;
      const canonicalTarget = pend.data?.merge_target || pend.to || pend.rawInput;
      submitTopicRename(surface, pend.ctx, canonicalTarget, { allowMerge: true });
    });
    cancelBtn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (surface === "drawer") cancelThreadTitleRename({ restoreFocus: false });
      else cancelNotesTopicRename({ restoreFocus: false });
    });

    if (surface === "drawer") {
      const tdTop = tdDrawer?.querySelector?.(".td-top");
      if (tdTop) {
        if (tdWorkersEl && tdWorkersEl.parentNode === tdTop) tdTop.insertBefore(el, tdWorkersEl);
        else tdTop.appendChild(el);
      } else {
        tdDrawer?.appendChild?.(el);
      }
    } else {
      const wrap = __S.nbRenameState?.wrap;
      const card = wrap?.closest?.(".th-card") || wrap?.parentNode;
      if (card && wrap && wrap.parentNode === card) {
        card.insertBefore(el, wrap.nextSibling || null);
      } else if (thPopList) {
        thPopList.insertBefore(el, thPopList.firstChild || null);
      }
    }

    topicMergeHintEl = el;
    topicMergePending = { surface, ctx, rawInput, to, data, el, confirmBtn, cancelBtn };
  }
  function dismissTopicMergeBar(opts = {}) {
    const prev = topicMergePending;
    hideTopicMergeBar("all");
    if (!opts.restoreFocus || !prev) return;
    if (prev.surface === "drawer") {
      if (tdRenameState && tdTitleInput) tdTitleInput.focus?.({ preventScroll: true });
      else tdRenameBtn?.focus?.({ preventScroll: true });
    } else if (prev.surface === "notes" && __S.nbRenameState?.input) {
      __S.nbRenameState.input.focus?.({ preventScroll: true });
    }
  }
  function applyOptimisticTopicRenameLocal(ctx, nextTopic, res) {
    const from = String(ctx.fromTopic || "");
    const to = cleanTopicText(res?.to || nextTopic || "");
    if (!to) return;
    const entrySet = new Set(Array.isArray(ctx.entryIDs) ? ctx.entryIDs : []);
    const workerSet = new Set(Array.isArray(ctx.workers) ? ctx.workers : []);
    const matchesItem = (tp, id, idSet) => (from ? tp === from : idSet.has(id));
    for (const k of ["entries", "workers", "topics", "threads"]) { // the event stream keeps these lists too
      if (Array.isArray(__S.sup?.[k])) __S.sup[k] = __S.sup[k].slice();
    }
    if (Array.isArray(__S.sup?.entries)) {
      for (let i = 0; i < __S.sup.entries.length; i++) {
        const e = __S.sup.entries[i];
        if (!e) continue;
        if (matchesItem(e.topic || "", e.id || "", entrySet)) {
          __S.sup.entries[i] = { ...e, topic: to };
        }
      }
    }
    if (Array.isArray(__S.sup?.workers)) {
      for (let i = 0; i < __S.sup.workers.length; i++) {
        const w = __S.sup.workers[i];
        if (!w) continue;
        if (matchesItem(w.topic || "", w.name || "", workerSet)) {
          __S.sup.workers[i] = { ...w, topic: to };
        }
      }
    }
    const patchTopicArr = (arr) => {
      if (!Array.isArray(arr)) return;
      for (let i = 0; i < arr.length; i++) {
        const t = arr[i];
        if (!t) continue;
        const hit = from
          ? (t.topic === from)
          : (t.root_id === ctx.rootId || (Array.isArray(t.entry_ids) && t.entry_ids.some((id) => entrySet.has(id))));
        if (hit) {
          arr[i] = { ...t, topic: to, title: to, full_title: to };
        }
      }
    };
    patchTopicArr(__S.sup?.topics);
    patchTopicArr(__S.sup?.threads);
    if (from && Array.isArray(__S.sup?.pinned_topics)) {
      const seen = new Set();
      const nextPins = [];
      for (const rawPin of __S.sup.pinned_topics) {
        const disp = cleanTopicText(typeof extractPinnedTopicDisplay === "function" ? extractPinnedTopicDisplay(rawPin) : rawPin);
        const mapped = (disp && normalizeTopicKey(disp) === normalizeTopicKey(from)) ? to : disp;
        const k = normalizeTopicKey(mapped);
        if (!k || seen.has(k)) continue;
        seen.add(k);
        nextPins.push(mapped);
      }
      __S.sup.pinned_topics = nextPins;
      if (typeof syncPinnedTopicsFallbackFromState === "function") syncPinnedTopicsFallbackFromState();
    }
    if (typeof stickyRenderedQuotes !== "undefined") stickyRenderedQuotes.clear();
    if (typeof invalidateEntryCaches === "function") invalidateEntryCaches();
    if (typeof __S._topicInfoCache !== "undefined") __S._topicInfoCache = null;
    if (typeof __S._topicRenderKeyCache !== "undefined") __S._topicRenderKeyCache = null;
    if (typeof syncReplyDraftTopic === "function") syncReplyDraftTopic(__S.sup);
    invalidateCalicoThreadsMenu();
  }
  function updateDrawerRenameFeedback(v, serverErr = "", opts = {}) {
    if (!tdMetaEl || !tdRenameState) return;
    const errMsg = serverErr || (!v.ok && (v.reason !== "empty" || opts.showEmptyErr) ? v.message : "");
    if (errMsg) {
      tdMetaEl.textContent = errMsg;
      tdMetaEl.classList?.add?.("is-rename-err");
      return;
    }
    tdMetaEl.classList?.remove?.("is-rename-err");
    if (tdRenameState.defaultMetaText) tdMetaEl.textContent = tdRenameState.defaultMetaText;
  }
  function syncDrawerRenameHeaderUI(th) {
    const editing = !!tdRenameState;
    const headEl = tdDrawer?.querySelector?.(".td-head");
    headEl?.classList?.toggle?.("is-renaming", editing);
    if (tdTitleEl) tdTitleEl.hidden = editing;
    if (tdRenameForm) tdRenameForm.hidden = !editing;
    if (tdRenameBtn) {
      const can = !editing && canRenameThreadObj(th);
      tdRenameBtn.hidden = !can;
      if (can) {
        const isNamed = !!cleanTopicText(th?.topic || "");
        const label = isNamed
          ? tx("topic.renameAria", "重命名话题")
          : tx("topic.nameAria", "命名此话题");
        tdRenameBtn.title = label;
        tdRenameBtn.setAttribute("aria-label", label);
      }
    }
    if (tdTitleEl && !editing) {
      const can = canRenameThreadObj(th);
      tdTitleEl.classList?.toggle?.("is-renameable", can);
    }
  }
  function startThreadTitleRename(opts = {}) {
    if (!__S.activeThreadRoot || !tdRenameForm || !tdTitleInput) return;
    const info = computeReplyThreads(allKnownEntries());
    const th = resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
    if (!canRenameThreadObj(th)) return;
    if (__S.nbRenameState) cancelNotesTopicRename();
    hideTopicMergeBar("all");
    const fromTopic = cleanTopicText(th.topic || "");
    const initialVal = typeof opts.initialValue === "string" ? opts.initialValue : fromTopic;
    tdRenameState = {
      rootId: th.rootId,
      fromTopic,
      defaultMetaText: tdMetaEl?.textContent || "",
    };
    tdTitleInput.value = initialVal;
    tdTitleInput.placeholder = fromTopic
      ? tx("topic.renamePlaceholder", "输入新话题名")
      : tx("topic.unnamedPlaceholder", "输入话题名");
    syncDrawerRenameHeaderUI(th);
    updateDrawerRenameFeedback(validateTopicRenameValue(tdTitleInput.value, fromTopic));
    tdTitleInput.focus?.({ preventScroll: true });
    if (initialVal) {
      try { tdTitleInput.select?.(); } catch {}
    }
  }
  function cancelThreadTitleRename(opts = {}) {
    const wasEditing = !!tdRenameState;
    const prevMeta = tdRenameState?.defaultMetaText || "";
    tdRenameState = null;
    if (!opts.keepMergeBar) hideTopicMergeBar("drawer");
    if (tdMetaEl) {
      tdMetaEl.classList?.remove?.("is-rename-err");
      if (wasEditing && prevMeta) tdMetaEl.textContent = prevMeta;
    }
    const info = __S.activeThreadRoot ? computeReplyThreads(allKnownEntries()) : null;
    const th = info ? resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor) : null;
    syncDrawerRenameHeaderUI(th);
    if (th && !opts.skipSync) {
      if (tdTitleEl) {
        tdTitleEl.textContent = th.title;
        tdTitleEl.title = th.fullTitle || th.title;
      }
      if (tdMetaEl) {
        const parts = [threadCountText(th)];
        if (th.missingRoot) parts.push(tx("drawer.threadHasEarlierRoot", "含更早起点"));
        if (th.branchCount > 0) parts.push(tx("drawer.threadBranches", "含 {n} 处分支", { n: th.branchCount }));
        tdMetaEl.textContent = parts.join(" · ");
      }
    }
    if (opts.restoreFocus) tdRenameBtn?.focus?.({ preventScroll: true });
  }
  function cancelNotesTopicRename(opts = {}) {
    const st = __S.nbRenameState;
    if (!st) return;
    __S.nbRenameState = null;
    if (!opts.keepMergeBar) hideTopicMergeBar("notes");
    if (st.itemBtn) {
      st.itemBtn.removeAttribute?.("aria-hidden");
      if (st.prevTabIndex == null) st.itemBtn.removeAttribute?.("tabindex");
      else st.itemBtn.setAttribute?.("tabindex", st.prevTabIndex);
    }
    if (st.wrap) {
      st.wrap.classList?.remove?.("is-renaming");
      if (st.form && st.form.parentNode === st.wrap) st.wrap.removeChild(st.form);
    }
    invalidateCalicoThreadsMenu();
    if (!opts.skipRender) renderCalicoThreadsMenu();
    if (opts.restoreFocus && st.rootId && thPopList) {
      const btn = thPopList.querySelector?.(`[data-th-rename][data-th-rename-root="${CSS.escape(st.rootId)}"]`);
      btn?.focus?.({ preventScroll: true });
    }
  }
  function startNotesTopicRename(triggerBtn, opts = {}) {
    if (!triggerBtn || globalThis.__calicoDemo) return;
    if (tdRenameState) cancelThreadTitleRename();
    if (__S.nbRenameState) cancelNotesTopicRename();
    hideTopicMergeBar("all");
    const wrap = triggerBtn.closest?.(".th-row-wrap");
    if (!wrap) return;
    const rootId = String(triggerBtn.dataset.thRenameRoot || "").trim();
    const fromTopic = cleanTopicText(triggerBtn.dataset.thRenameTopic || "");
    const initialVal = typeof opts.initialValue === "string" ? opts.initialValue : fromTopic;
    const itemBtn = wrap.querySelector?.(".th-pop-item") || null;
    const prevTabIndex = itemBtn?.getAttribute?.("tabindex") ?? null;
    if (itemBtn) {
      itemBtn.setAttribute?.("tabindex", "-1");
      itemBtn.setAttribute?.("aria-hidden", "true");
    }
    const form = document.createElement("form");
    form.className = "th-inline-form";
    const input = document.createElement("input");
    input.type = "text";
    input.className = "th-inline-input";
    input.maxLength = TOPIC_RENAME_MAX_RUNES;
    input.autocomplete = "off";
    input.spellcheck = false;
    input.enterKeyHint = "done";
    input.value = initialVal;
    input.placeholder = fromTopic
      ? tx("topic.renamePlaceholderShort", "新话题名…")
      : tx("topic.unnamedPlaceholderShort", "输入话题名…");
    input.setAttribute("aria-label", fromTopic ? tx("topic.renameInputAria", "话题名称") : tx("topic.nameAria", "命名此话题"));
    form.appendChild(input);
    wrap.classList.add("is-renaming");
    wrap.appendChild(form);
    __S.nbRenameState = { rootId, fromTopic, wrap, form, input, itemBtn, prevTabIndex };

    let composing = false;
    input.addEventListener("compositionstart", () => { composing = true; });
    input.addEventListener("compositionend", () => { composing = false; });
    input.addEventListener("input", () => {
      if (topicMergePending?.surface === "notes") hideTopicMergeBar("notes");
    });
    input.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        ev.stopPropagation();
        if (composing || ev.isComposing || ev.keyCode === 229) return;
        submitTopicRename("notes", { rootId, fromTopic }, input.value);
        return;
      }
      if (composing || ev.isComposing || ev.keyCode === 229) return;
      if (ev.key === "Escape") {
        ev.preventDefault();
        ev.stopPropagation();
        cancelNotesTopicRename({ restoreFocus: true });
      }
    });
    input.addEventListener("blur", () => {
      setTimeout(() => {
        if (!__S.nbRenameState || __S.nbRenameState.input !== input || topicRenameBusy) return;
        if (topicMergePending?.surface === "notes") return;
        const ae = document.activeElement;
        if (ae && (form.contains?.(ae) || topicMergeHintEl?.contains?.(ae))) return;
        const curClean = cleanTopicSpacesJS(input.value);
        if (!curClean || (fromTopic && curClean === fromTopic)) {
          cancelNotesTopicRename();
          return;
        }
        submitTopicRename("notes", { rootId, fromTopic }, input.value, { fromBlur: true });
      }, 0);
    });
    form.addEventListener("submit", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      submitTopicRename("notes", { rootId, fromTopic }, input.value);
    });
    input.focus?.({ preventScroll: true });
    if (initialVal) {
      try { input.select?.(); } catch {}
    }
  }
  async function submitTopicRename(surface, ctx, rawInput, opts = {}) {
    if (topicRenameBusy) return false;
    const fromTopic = cleanTopicText(ctx?.fromTopic || "");
    const v = validateTopicRenameValue(rawInput, fromTopic);
    if (v.noop || (opts.fromBlur && v.reason === "empty")) {
      if (surface === "drawer") cancelThreadTitleRename({ restoreFocus: !opts.fromBlur });
      else cancelNotesTopicRename({ restoreFocus: !opts.fromBlur });
      return true;
    }
    if (!v.ok) {
      if (surface === "drawer") updateDrawerRenameFeedback(v, "", { showEmptyErr: true });
      else {
        if (typeof toast === "function") toast(v.message, "attn");
        if (opts.fromBlur) cancelNotesTopicRename();
      }
      return false;
    }
    topicRenameBusy = true;
    let lastServerErr = "";
    let inFlightAnchor = null;
    if (surface === "drawer") updateDrawerRenameFeedback(v);
    if (topicMergePending?.confirmBtn) topicMergePending.confirmBtn.disabled = true;
    try {
      let body;
      let localEntryIDs = [];
      let localWorkers = [];
      if (fromTopic) {
        body = { from: fromTopic, to: v.value };
      } else {
        const rootId = String(ctx?.rootId || "").trim();
        if (!/^e\d+$/.test(rootId)) {
          lastServerErr = tx("topic.errNoPersistedEntries", "消息尚未落盘，请稍后再命名");
          if (surface === "drawer") updateDrawerRenameFeedback(v, lastServerErr);
          else {
            if (typeof toast === "function") toast(lastServerErr, "attn");
            if (opts.fromBlur) cancelNotesTopicRename();
          }
          return false;
        }
        const curInfo = computeReplyThreads(allKnownEntries());
        const curTh = resolveThread(curInfo, rootId, rootId);
        localEntryIDs = Array.isArray(curTh?.entryIDs) ? curTh.entryIDs.filter((id) => /^e\d+$/.test(id || "")) : [rootId];
        localWorkers = Object.entries(curTh?.workerLinks || {}).filter(([n, l]) => n && l?.owns).map(([n]) => n);
        body = { thread_root: rootId, to: v.value };
      }
      if (!opts.allowMerge) body.reject_merge = true;

      // Capture whether the currently open drawer matches this topic BEFORE any
      // SSE or optimistic patch rewrites sup.entries / sup.topics, and only arm
      // the rename anchor when the open drawer actually matches so renaming an
      // unrelated topic in Notes can never hijack another drawer.
      const preOpenThread = __S.activeThreadRoot
        ? resolveThread(computeReplyThreads(allKnownEntries()), __S.activeThreadRoot, __S.activeThreadAnchor)
        : null;
      const openDrawerMatched = !!(__S.activeThreadRoot && (
        (ctx.rootId && __S.activeThreadRoot === ctx.rootId) ||
        (fromTopic && preOpenThread?.topic === fromTopic)
      ));
      const preOpenRoot = openDrawerMatched ? __S.activeThreadRoot : "";
      const preOpenSeq = tdOpenSeq;
      if (openDrawerMatched) {
        inFlightAnchor = {
          oldRootId: preOpenRoot || ctx.rootId || "",
          to: v.value,
          newRootId: "",
          at: Date.now(),
        };
        __S.pendingTopicRenameAnchor = inFlightAnchor;
      }

      const res = await api("/api/super/topics/organize", { body });
      const finalTo = cleanTopicText(res?.to || v.value);
      const nextRoot = String(res?.root_id || ctx.rootId || "").trim();
      if (inFlightAnchor && __S.pendingTopicRenameAnchor === inFlightAnchor) {
        __S.pendingTopicRenameAnchor = {
          oldRootId: preOpenRoot || ctx.rootId || "",
          to: finalTo,
          newRootId: nextRoot,
          at: Date.now(),
        };
      }
      moveThreadDraft(topicDraftKey(fromTopic) || ctx.rootId, topicDraftKey(finalTo));
      hideTopicMergeBar("all");
      if (surface === "drawer") cancelThreadTitleRename({ skipSync: true });
      else cancelNotesTopicRename();

      applyOptimisticTopicRenameLocal(
        { ...ctx, fromTopic, entryIDs: localEntryIDs, workers: localWorkers },
        finalTo,
        res,
      );
      let needColdDrawerReload = false;
      if (openDrawerMatched && __S.activeThreadRoot && preOpenSeq === tdOpenSeq) {
        if (nextRoot && nextRoot !== __S.activeThreadRoot) {
          if (__S.tdDraftRoot === __S.activeThreadRoot) {
            migrateThreadDraft(__S.activeThreadRoot, nextRoot);
            __S.tdDraftRoot = nextRoot;
          }
          __S.activeThreadRoot = nextRoot;
          __S.activeThreadAnchor = nextRoot;
        }
        _threadTopicDetail = null;
        tdPageBusy = "";
        tdPageError = "";
        tdPageNoProgress = "";
        tdManualInitialLoad = false;
        tdPageLastTriggerAt = 0;
        tdPageAutoFillCount = 0;
        cancelTdAutoPageTimers();
        tdRootFetchTried.clear();
        __S.tdLastSig = "";
        tdWorkersSig = "";
        __S._lastMarkedRoot = null;
        const postInfo = computeReplyThreads(allKnownEntries());
        needColdDrawerReload = !resolveThread(postInfo, __S.activeThreadRoot, __S.activeThreadAnchor);
      }
      renderCalicoThreadsMenu();
      if (__S.activeThreadRoot && needColdDrawerReload) {
        reconcileThreadDrawerAfterTopicRevision(__S.activeThreadRoot, finalTo);
      }
      if (__S.view === "calico" && typeof rerenderSuperKeepPos === "function") rerenderSuperKeepPos();
      if (__S.activeThreadRoot && !needColdDrawerReload) {
        syncThreadDrawer({ force: true, preserveAnchor: true });
      }
      if (typeof loadSuper === "function") loadSuper().catch?.(() => {});

      if (typeof toast === "function") {
        if (opts.allowMerge || res?.merge_target) {
          toast(tx("topic.mergedToast", "已合并到「{to}」", { to: finalTo }));
        } else if (!fromTopic) {
          toast(tx("topic.namedToast", "已命名为「{to}」", { to: finalTo }));
        } else {
          toast(tx("topic.renamedToast", "已重命名为「{to}」", { to: finalTo }));
        }
      }
      return true;
    } catch (err) {
      if (inFlightAnchor && __S.pendingTopicRenameAnchor === inFlightAnchor) {
        __S.pendingTopicRenameAnchor = null;
      }
      if (err && err.status === 409 && err.code === "merge_conflict" && err.data) {
        showTopicMergeBar(surface, { ...ctx, fromTopic }, rawInput, err.data, { fromBlur: !!opts.fromBlur });
        return false;
      }
      lastServerErr = err?.message || tx("topic.renameFailed", "重命名失败，请重试");
      if (surface === "drawer") updateDrawerRenameFeedback(v, lastServerErr);
      else {
        if (typeof toast === "function") toast(lastServerErr, "attn");
        if (opts.fromBlur) cancelNotesTopicRename();
      }
      return false;
    } finally {
      topicRenameBusy = false;
      if (topicMergePending?.confirmBtn) topicMergePending.confirmBtn.disabled = false;
      if (surface === "drawer" && tdRenameState && tdTitleInput) {
        updateDrawerRenameFeedback(validateTopicRenameValue(tdTitleInput.value, tdRenameState.fromTopic), lastServerErr);
      }
    }
  }
  function reconcileThreadDrawerAfterTopicRevision(nextRoot, reloadTopic = "", expectedRev = 0) {
    tdTopicRevisionReload = null;
    if (nextRoot) {
      if (__S.tdDraftRoot && __S.activeThreadRoot && __S.tdDraftRoot === __S.activeThreadRoot && nextRoot !== __S.activeThreadRoot) {
        migrateThreadDraft(__S.activeThreadRoot, nextRoot);
        __S.tdDraftRoot = nextRoot;
      }
      __S.activeThreadRoot = nextRoot;
      __S.activeThreadAnchor = nextRoot;
    }
    _threadTopicDetail = null;
    tdPageBusy = "";
    tdPageError = "";
    tdPageNoProgress = "";
    tdManualInitialLoad = false;
    tdPageLastTriggerAt = 0;
    tdPageAutoFillCount = 0;
    cancelTdAutoPageTimers();
    tdRootFetchTried.clear();
    __S.tdLastSig = "";
    tdWorkersSig = "";
    __S._lastMarkedRoot = null;
    if (reloadTopic) {
      const seq = tdOpenSeq;
      const gen = ++tdTopicRevisionReloadGen;
      const targetRoot = __S.activeThreadRoot;
      tdTopicRevisionReload = { openSeq: seq, gen };
      const isCurrentReload = () => !!(
        tdTopicRevisionReload &&
        tdTopicRevisionReload.openSeq === seq &&
        tdTopicRevisionReload.gen === gen &&
        seq === tdOpenSeq &&
        __S.activeThreadRoot === targetRoot
      );
      // Defer until normSup(s) finishes assigning `sup = s` so fetchThreadTopic
      // captures the new chat_revision rather than discarding its own response.
      const runReload = () => {
        if (!isCurrentReload()) return;
        if (expectedRev && (__S.sup?.chat_revision || 0) !== expectedRev) {
          tdTopicRevisionReload = null;
          return;
        }
        fetchThreadTopic("topic", reloadTopic, isCurrentReload)
          .then((fetched) => {
            if (!isCurrentReload()) return;
            tdTopicRevisionReload = null;
            if (!fetched) {
              closeThreadDrawer({ rerender: false });
              return;
            }
            if (fetched.root_id && fetched.root_id !== __S.activeThreadRoot) {
              if (__S.tdDraftRoot === __S.activeThreadRoot) {
                migrateThreadDraft(__S.activeThreadRoot, fetched.root_id);
                __S.tdDraftRoot = fetched.root_id;
              }
              __S.activeThreadRoot = fetched.root_id;
              __S.activeThreadAnchor = fetched.root_id;
            }
            syncThreadDrawer({ force: true, preserveAnchor: true });
          })
          .catch(() => {
            if (!isCurrentReload()) return;
            tdTopicRevisionReload = null;
            closeThreadDrawer({ rerender: false });
          });
      };
      if (typeof queueMicrotask === "function") queueMicrotask(runReload);
      else setTimeout(runReload, 0);
    }
  }
  let _lastThreadW = 0;
  const setThreadW = (w) => {
    const px = Math.round(w);
    _lastThreadW = px;
    if (tdDrawer) {
      tdDrawer.style.setProperty("--thread-w", px + "px");
      tdDrawer.style.setProperty("--drawer-w", px + "px");
    }
    setAppDrawerW(px);
  };
  const threadDragMax = () => drawerDragMaxW();
  function syncThreadWideUI() {
    const activeWide = !!(__S.activeThreadRoot && __S.drawerWide && isDesktopDrawerViewport());
    $("#app")?.classList?.toggle("thread-wide", activeWide);
    syncAppDrawerClasses();
    if (tdWidenBtn) {
      tdWidenBtn.setAttribute("aria-pressed", activeWide ? "true" : "false");
      const lbl = activeWide ? tx("drawer.restoreWidth", "还原宽度") : tx("drawer.widen", "拓宽抽屉");
      tdWidenBtn.title = lbl;
      tdWidenBtn.setAttribute("aria-label", lbl);
    }
  }
  function applyThreadWidth(overrideSideW) {
    if (!isDesktopDrawerViewport()) {
      if (tdDrawer?.style) tdDrawer.style.width = "";
      syncThreadWideUI();
      return;
    }
    setThreadW(unifiedDrawerW(overrideSideW));
    syncThreadWideUI();
  }
  function setThreadWide(next, opts = {}) {
    const wide = !!next;
    if (__S.drawerWide === wide && !opts.force) {
      syncThreadWideUI();
      return;
    }
    const midW = (__S._drawerGlideState?.drawerEl === tdDrawer && __S._drawerGlideState?.curW > 0) ? __S._drawerGlideState.curW : 0;
    finishDrawerGlide(true);
    const prevW = midW || _lastThreadW || __S._lastDrawerW || drawerDefaultW();
    const canResize = !opts.immediate && __S.activeThreadRoot && isDesktopDrawerViewport();
    const resizeSnap = canResize ? captureDrawerResizeSnapshot(tdDrawer) : null;
    const lockSnap = resizeSnap ? resizeSnap.lockSnap : null;
    const appEl = $("#app");
    setUnifiedDrawerWide(wide, { fromToggle: opts.fromToggle !== false });
    const targetW = isDesktopDrawerViewport() ? unifiedDrawerW(resizeSnap?.sideW) : prevW;
    const stageKind = canResize
      ? (targetW > prevW + 1 ? "widen" : (targetW < prevW - 1 ? "narrow" : ""))
      : "";
    const preStaged = stageKind ? preStageDesktopDrawer(appEl, stageKind, prevW, targetW) : "";
    applyThreadWidth(resizeSnap?.sideW);
    const nextW = _lastThreadW || __S._lastDrawerW || drawerDefaultW(resizeSnap?.sideW);
    let glided = false;
    if (canResize) {
      if (nextW > prevW + 1) glided = runDesktopDrawerGlide({ kind: "widen", drawerEl: tdDrawer, fromW: prevW, toW: nextW, lockSnap, resizeSnap });
      else if (nextW < prevW - 1) glided = runDesktopDrawerGlide({ kind: "narrow", drawerEl: tdDrawer, fromW: prevW, toW: nextW, lockSnap, resizeSnap });
    }
    if (!glided && preStaged) clearPreStagedDesktopDrawer(appEl, preStaged);
    if (!glided && __S._parkedSuperRows.length) scheduleUnparkSuperRows(viewScroller("calico"));
    if (lockSnap && __S.view === "calico") beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 300, skipInitialApply: glided });
  }
  let tdHideTimer = 0, tdFocusTimer = 0, tdLoadingRoot = false, tdWorkersSig = "";
  let tdComposerCtrl = null, tdAutoStickUntil = 0;
  let tdColdSlice = null, tdProgScrollUntil = 0, tdLastProgTop = null, tdWasAtBottom = false, tdSmoothScrolling = false;
  let tdLastScrollTop = 0, tdScrollDir = 0;
  const TD_OPEN_FOCUS_SETTLE_MS = 1200;
  const TD_OPEN_FOCUS_POST_LOAD_MS = 600;

  function markTdProgrammaticScroll(ms = 120, targetTop = null) {
    markProgrammaticScroll(ms);
    tdProgScrollUntil = Math.max(tdProgScrollUntil, performance.now() + ms);
    tdLastProgTop = typeof targetTop === "number" ? targetTop : null;
  }
  function setTdScrollTop(top, ms = 120) {
    if (!tdBodyEl) return;
    markTdProgrammaticScroll(ms, top);
    tdBodyEl.scrollTop = top;
    tdLastProgTop = tdBodyEl.scrollTop;
    tdLastScrollTop = tdBodyEl.scrollTop;
    syncTdBottomState();
  }
  function syncTdBottomState() {
    if (!tdBodyEl || !(tdBodyEl.clientHeight > 0)) return;
    tdWasAtBottom = (tdBodyEl.scrollHeight - tdBodyEl.scrollTop - tdBodyEl.clientHeight) <= 36;
  }
  function clearTdOpenFocus() {
    __S.tdOpenFocus = null;
  }
  function cancelTdColdSlice() {
    clearTimeout(tdDrawer?._fullRenderTimer);
    if (tdDrawer) {
      tdDrawer._fullRenderTimer = 0;
      tdDrawer._postBackfill = null;
    }
    tdColdSlice = null;
  }
  function activeTdOpenFocus(rootId = __S.activeThreadRoot) {
    if (!__S.tdOpenFocus) return null;
    if (__S.tdOpenFocus.seq !== tdOpenSeq || !rootId || __S.tdOpenFocus.rootId !== rootId) {
      __S.tdOpenFocus = null;
      return null;
    }
    const coldActive = !!(tdColdSlice && tdColdSlice.seq === __S.tdOpenFocus.seq);
    if (__S.tdOpenFocus.aligned && __S.tdOpenFocus.pulsed && !coldActive && !__S.tdOpenFocus.awaitingRootLoad && performance.now() >= __S.tdOpenFocus.settleUntil) {
      __S.tdOpenFocus = null;
      return null;
    }
    return __S.tdOpenFocus;
  }

  function threadWorkerRank(status, ended) {
    if (ended || status === "gone" || status === "failed") return 4;
    if (status === "blocked" || status === "error") return 0;
    if (status === "working" || status === "starting" || status === "retrying") return 1;
    return status === "waiting" ? 2 : 3;
  }
  function extractThreadWorkers(th) {
    const workers = getWorkerLookup().byName;
    const agents = getAgentByName();
    const out = [];
    for (const [name, link] of Object.entries(th?.workerLinks || {})) {
      if (!link.owns) continue;
      const w = workers.get(name);
      const live = agents.get(name);
      const ended = !!w?.ended || (!w && !live);
      const status = ended ? (w?.status === "failed" || w?.status === "error" ? w.status : "gone")
        : resolveEffectiveWorkerStatus(w, live);
      const pane = ended ? "" : (live?.pane_id || w?.pane_id || "");
      const past = !pane ? (w ? archiveForWorker(w) : workerHist(name, 0)) : null;
      const href = pane ? `#/p/${encodeURIComponent(pane)}` : past ? `#/h/${encodeURIComponent(past.id)}` : "";
      const aborted = ended && status !== "failed" && status !== "error" && isWorkerAborted(w, past);
      const stop = stopKind(status, live, w);
      out.push({
        name, ended, aborted, status, stop, pane, href, isHist: !pane && !!past,
        stopLabel: status === "blocked" ? blockedWorkerLabel(live, undefined, w) : stopKindLabel(stop),
        label: cleanLabel(w?.label || live?.label || ""),
        task: w?.task || "",
        kind: live?.kind || w?.kind || past?.kind || "",
        last_error: status === "error" || status === "retrying" ? effectiveAgentLastError(live, w) : "",
        lastActive: Math.max(toValidTs(w?.report_at), toValidTs(w?.created_at), toValidTs(past?.ended)),
      });
    }
    return out.sort((a, b) => threadWorkerRank(a.status, a.ended) - threadWorkerRank(b.status, b.ended)
      || b.lastActive - a.lastActive || a.name.localeCompare(b.name));
  }

  function renderThreadWorkers(th, force = false) {
    if (!tdWorkersEl) return;
    const tdHeadEl = tdDrawer?.querySelector?.(".td-head");
    const list = extractThreadWorkers(th);
    if (!list.length) {
      if (!tdWorkersEl.hidden || tdWorkersSig !== "") {
        tdWorkersEl.hidden = true;
        tdWorkersEl.innerHTML = "";
        tdWorkersSig = "";
      }
      tdHeadEl?.classList?.toggle("has-workers", false);
      return;
    }
    const sig = JSON.stringify(list.map((w) => [w.name, w.label || "", w.status, w.stop, w.stopLabel, w.last_error || "", w.ended ? 1 : 0, w.aborted ? 1 : 0, w.href, w.kind]));
    if (!force && sig === tdWorkersSig && !tdWorkersEl.hidden) {
      tdHeadEl?.classList?.toggle("has-workers", true);
      return;
    }
    tdWorkersSig = sig;
    tdWorkersEl.hidden = false;
    tdHeadEl?.classList?.toggle("has-workers", true);
    tdWorkersEl.innerHTML = list.map((w) => {
      const disp = w.label || w.name;
      const stLabel = w.stopLabel || STATUS_LABEL[w.status] || (w.aborted ? tx("dispatch.stopped", "已中止") : w.ended ? tx("st.stopped", "已停止") : w.status);
      const wRec = getWorkerLookup().byName.get(w.name);
      const liveA = w.pane ? find(w.pane) : null;
      const badge = renderEngineModelBadge({ kind: wRec?.kind || w.kind, run: resolveWorkerRunTuple(liveA, wRec, null), machine: liveA?.machine ?? wRec?.machine ?? "" });
      const metaTip = [w.name, badge.tip || engineDisplayName(w.kind), stLabel].filter(Boolean).join(" · ");
      const goal = w.task ? extractGoalFromTask(w.task).goal : "";
      const tip = w.last_error ? `${metaTip} — ${w.last_error}` : (goal && goal !== disp && goal !== w.name ? `${metaTip} — ${goal}` : metaTip);
      const cls = `td-worker${w.ended ? " is-ended" : ""}${w.href ? "" : " is-static"}${w.status === "error" ? " is-error" : w.status === "retrying" ? " is-retrying" : ""}`;
      const inner = `<span class="dot ${esc(w.status)}${w.stop ? ` is-${esc(w.stop)}` : ""}" aria-hidden="true"></span><span class="td-worker-name">${esc(disp)}</span>`;
      if (w.href) {
        const act = w.isHist ? tx("drawer.workerViewRecord", "查看记录") : tx("drawer.workerOpenTerm", "打开终端");
        const aria = disp !== w.name ? `${disp}（${w.name}），${stLabel}，${act}` : `${w.name}，${stLabel}，${act}`;
        return `<a class="${cls}" href="${esc(w.href)}" data-td-worker="${esc(w.name)}" data-td-status="${esc(w.status)}" title="${esc(tip)}" aria-label="${esc(aria)}">${inner}</a>`;
      }
      return `<span class="${cls}" data-td-worker="${esc(w.name)}" data-td-status="${esc(w.status)}" title="${esc(tip)}">${inner}</span>`;
    }).join("");
    tdWorkersEl._syncScrollFade?.();
  }

  function syncThreadComposerHint() {
    if (!tdHintEl) return;
    const isMac = /Mac|iPhone|iPad/.test(navigator.platform || "");
    const keyLabel = prefs.sendKey() === "mod" ? (isMac ? "⌘Enter" : "Ctrl+Enter") : "Enter";
    tdHintEl.textContent = tx("drawer.threadHint", "{key} 发送 · 同步写入主聊天流", { key: keyLabel });
    if (tdSendBtn) tdSendBtn.title = tx("drawer.threadSendTitle", "发送回复 ({key})", { key: keyLabel });
  }
  function syncThreadSendBtn(sending = tdComposerCtrl?.isSending?.() || false) {
    if (!tdSendBtn || !tdInput) return;
    const hasText = !!String(tdInput.value || "").trim();
    const hasFiles = !!(tdComposer?._files?.length);
    tdSendBtn.disabled = !!sending || (!hasText && !hasFiles);
  }
  // Read anew each time: other tabs keep theirs in the same place.
  function getThreadDraftMap() {
    return readDraftMapFromStore("draft.threads");
  }
  // A topic's draft goes by its title, an untitled thread's by its first message. Unsent text and files are the
  // composer's (bindComposer's scopes), the message replied to is here, and the text is in storage too, for a reload.
  // _tdDraftRoots keeps a message of each draft's thread: once that message is in a thread of another title or first
  // message (renamed or merged, here or in another tab, or older messages loaded), the draft follows it.
  // ponytail: a topic has one stored draft, the last tab to write it wins; a draft per tab if two on one topic matter.
  var _tdDraftKey = "";
  const _tdReplies = new Map(); // key -> { target, excerpt }
  const _tdDraftRoots = new Map(); // key -> message ID; those with text are stored along with it
  function topicDraftKey(topic) {
    const k = normalizeTopicKey(topic);
    return k ? "#" + k : "";
  }
  function storeThreadDraft(key, text) {
    const map = getThreadDraftMap(), roots = readDraftMapFromStore("draft.threads.roots"), s = String(text || "");
    if (!s.trim() && !map.has(key)) return;
    map.delete(key);
    roots.delete(key);
    if (s.trim()) {
      map.set(key, s.slice(0, 32768));
      if (_tdDraftRoots.has(key)) roots.set(key, _tdDraftRoots.get(key));
    }
    writeDraftMapToStore("draft.threads", map);
    writeDraftMapToStore("draft.threads.roots", roots);
  }
  // The shown draft's text changed.
  function setThreadDraft(rootId, val) {
    const key = _tdDraftKey || rootId;
    if (key) storeThreadDraft(key, val);
  }
  // A draft goes by another key from now on, along with any already there.
  function moveThreadDraft(from, to) {
    if (!from || !to || from === to) return;
    const map = getThreadDraftMap(), text = map.has(from) || !!tdComposerCtrl?.hasDraft(from);
    for (const key of [to, from]) { // text in storage alone, since a reload
      if (map.get(key) && !tdComposerCtrl?.hasDraft(key)) tdComposerCtrl?.putBack(key, map.get(key));
    }
    for (const m of [_tdReplies, _tdDraftRoots]) {
      if (m.has(from) && !m.has(to)) m.set(to, m.get(from));
      m.delete(from);
    }
    if (_tdDraftKey === from) _tdDraftKey = to;
    tdComposerCtrl?.rekey(from, to);
    if (!text) return; // another tab may have stored a newer one under either
    if (_tdDraftKey === to) storeThreadDraft(to, tdInput?.value);
    storeThreadDraft(from, "");
  }
  // An untitled thread's first message changed; a titled one's draft doesn't go by it.
  function migrateThreadDraft(oldRootId, newRootId) {
    moveThreadDraft(oldRootId, newRootId);
  }
  function stashThreadReply() {
    if (__S.drawerReplyTarget || __S.drawerReplyExcerpt) _tdReplies.set(_tdDraftKey, { target: __S.drawerReplyTarget, excerpt: __S.drawerReplyExcerpt });
    else _tdReplies.delete(_tdDraftKey);
  }
  // Shows the draft of the thread now opening, the one left kept as it was.
  function showThreadDraft(th, info) {
    const keyOf = (t) => topicDraftKey(t.topic) || t.rootId, key = keyOf(th), shown = _tdDraftKey;
    if (shown && __S.activeThreadRoot) stashThreadReply();
    for (const [k, id] of readDraftMapFromStore("draft.threads.roots")) {
      if (!tdComposerCtrl?.hasDraft(k)) _tdDraftRoots.set(k, id); // stored by another tab since, or before a reload
    }
    const moves = [];
    for (const [k, id] of _tdDraftRoots) {
      const now = id === th.rootId ? th : info.allThreads.get(info.allMsgToRoot.get(id));
      if (now && keyOf(now) !== k) moves.push([k, keyOf(now)]);
    }
    for (const [k] of moves) moveThreadDraft(k, "~" + k); // all off their keys first: one may go where another was
    for (const [k, to] of moves) moveThreadDraft("~" + k, to);
    _tdDraftRoots.set(key, th.rootId);
    moveThreadDraft(th.rootId, key); // kept by its first message before drafts went by title
    const r = _tdReplies.get(key), quoted = r && info.byId.has(r.target); // else that message is gone, its excerpt with it
    __S.drawerReplyTarget = quoted ? r.target : null;
    __S.drawerReplyExcerpt = quoted ? r.excerpt : "";
    __S.tdDraftRoot = th.rootId;
    _tdDraftKey = key;
    tdComposerCtrl?.syncScope();
    if (!tdInput) return;
    if (!tdInput.value) tdInput.value = getThreadDraftMap().get(key) || "";
    growThreadInput();
    syncThreadSendBtn();
  }
  function focusThreadDrawerInput() {
    if (!tdInput || !tdDrawer || tdDrawer.hidden || tdDrawer.inert || tdInput.disabled || tdInput.readOnly) return false;
    trackIME(tdInput);
    bindCompositionGuard(tdInput);
    tdInput.focus?.({ preventScroll: true });
    const end = String(tdInput.value || "").length;
    try { tdInput.setSelectionRange?.(end, end); } catch {}
    return true;
  }
  function growThreadInput() {
    if (!tdInput) return;
    if (window.CSS?.supports?.("field-sizing", "content")) {
      if (tdInput.style.height) tdInput.style.height = "";
      return;
    }
    if (!tdInput.value) {
      if (tdInput.style.height) tdInput.style.height = "";
      return;
    }
    const kbOpen = !!$("#app")?.classList?.contains?.("is-kb-open");
    const maxH = kbOpen && typeof innerHeight === "number" && innerHeight > 0
      ? Math.min(160, Math.max(56, Math.round(innerHeight * 0.26)))
      : 160;
    applyNoCollapseTextareaHeight(tdInput, maxH);
  }
  function updateThreadTargetBanner(th, byId) {
    if (!tdTargetText || !tdTargetReset) return;
    const latest = (th.latest?.id && byId.get(th.latest.id)) || th.latest || th.list.at(-1);
    if (!latest) return;
    const excerptTarget = __S.drawerReplyExcerpt
      ? ((__S.drawerReplyTarget && byId.get(__S.drawerReplyTarget)) || latest)
      : null;
    if (excerptTarget && __S.drawerReplyExcerpt) {
      const snip = formatExcerptQuotes(threadSnippet(__S.drawerReplyExcerpt, 24));
      tdTargetText.innerHTML = tx("drawer.threadExcerptQuote", "引用 <b>{who}</b> · {snip}", {
        who: esc(threadWhoLabel(excerptTarget)),
        snip: esc(snip),
      });
      tdTargetReset.textContent = tx("drawer.threadExcerptReset", "取消引用");
      tdTargetReset.hidden = false;
      return;
    }
    const explicit = __S.drawerReplyTarget && __S.drawerReplyTarget !== entryKey(latest) && byId.has(__S.drawerReplyTarget)
      ? byId.get(__S.drawerReplyTarget)
      : null;
    tdTargetReset.textContent = tx("drawer.threadTargetReset", "回到最新");
    if (explicit) {
      const at = +new Date(explicit.at) || 0;
      tdTargetText.innerHTML = tx("drawer.threadFork", "分叉回复 <b>{at}{who}</b> · {snip}", { at: esc(at ? sepTime(at) + " " : ""), who: esc(threadWhoLabel(explicit)), snip: esc(threadSnippet(threadCleanText(explicit), 18)) });
      tdTargetReset.hidden = false;
    } else {
      __S.drawerReplyTarget = null;
      __S.drawerReplyExcerpt = "";
      const at = +new Date(latest.at) || 0;
      const prefix = th.totalCount <= 1 ? tx("drawer.threadAutoQuote", "自动引用此消息") : tx("drawer.threadAutoFollow", "自动接续最新");
      tdTargetText.innerHTML = `${prefix} · <b>${esc(at ? sepTime(at) + " " : "")}${esc(threadWhoLabel(latest))}</b>`;
      tdTargetReset.hidden = true;
    }
  }
  function findThreadDrawerNode(msgId) {
    if (!tdListEl || !msgId) return null;
    const escId = CSS.escape(msgId);
    const direct = tdListEl.querySelector?.(`.td-node[data-td-id="${escId}"]`)
      || tdListEl.querySelector?.(`.td-node[data-entry-id="${escId}"]`);
    if (direct) return direct;
    if (promotedPendingKeys?.size) {
      for (const [realId, localId] of promotedPendingKeys.entries()) {
        if (localId !== msgId) continue;
        const escReal = CSS.escape(realId);
        const promoted = tdListEl.querySelector?.(`.td-node[data-td-id="${escReal}"]`)
          || tdListEl.querySelector?.(`.td-node[data-entry-id="${escReal}"]`);
        if (promoted) return promoted;
      }
    }
    return null;
  }
  function computeDrawerFocusScrollTop(node) {
    if (!tdBodyEl || !node) return null;
    if (typeof tdBodyEl.getBoundingClientRect !== "function" || typeof node.getBoundingClientRect !== "function") return null;
    const ch = tdBodyEl.clientHeight;
    if (!(ch > 0)) return null;
    const br = tdBodyEl.getBoundingClientRect();
    const nr = node.getBoundingClientRect();
    if (!br || !nr) return null;
    const maxTop = Math.max(0, tdBodyEl.scrollHeight - ch);
    return Math.max(0, Math.min(
      maxTop,
      tdBodyEl.scrollTop + (nr.top - br.top) - Math.max(16, (ch - nr.height) / 2),
    ));
  }
  function focusNodeInDrawer(msgId, opts = {}) {
    if (!tdListEl || !msgId) return false;
    const node = findThreadDrawerNode(msgId);
    if (!node) return false;
    const openSeq = tdOpenSeq;
    const openRoot = __S.activeThreadRoot;
    const urgentTone = opts.urgentTone || "";
    const applyPulse = (el) => {
      if (!el || !el.isConnected || openSeq !== tdOpenSeq || __S.activeThreadRoot !== openRoot) return;
      clearTimeout(tdFocusTimer);
      const wasAlreadyFocused = el.classList.contains("is-focused");
      tdListEl.querySelectorAll(".td-node.is-focused").forEach((n) => n.classList.remove("is-focused", "is-focus-attn", "is-focus-stuck"));
      if (wasAlreadyFocused) void el.offsetWidth;
      el.classList.add("is-focused");
      if (urgentTone === "stuck") el.classList.add("is-focus-stuck");
      else if (urgentTone === "attn") el.classList.add("is-focus-attn");
      tdFocusTimer = setTimeout(() => {
        tdFocusTimer = 0;
        el.classList.remove("is-focused", "is-focus-attn", "is-focus-stuck");
      }, urgentTone ? 1400 : 1150);
      const curFocus = activeTdOpenFocus(openRoot);
      if (curFocus && curFocus.msgId === msgId) curFocus.pulsed = true;
    };
    const recordAligned = () => {
      syncTdBottomState();
      const curFocus = activeTdOpenFocus(openRoot);
      if (curFocus && curFocus.msgId === msgId && tdBodyEl) {
        curFocus.aligned = true;
        curFocus.scrollHeight = tdBodyEl.scrollHeight;
        curFocus.clientHeight = tdBodyEl.clientHeight;
      }
    };
    if (!opts.skipScroll) {
      if (!tdBodyEl || typeof tdBodyEl.getBoundingClientRect !== "function" || typeof node.getBoundingClientRect !== "function") {
        if (!opts.scrollOnly) applyPulse(node);
        return false;
      }
      if (tdListEl?.classList && !tdListEl.classList.contains("is-focus-layout")) {
        const kids = tdListEl.children;
        const len = kids?.length || 0;
        if (len > 5) {
          let nearTail = false;
          for (let i = Math.max(0, len - 5); i < len; i++) {
            if (kids[i] === node) { nearTail = true; break; }
          }
          if (!nearTail) tdListEl.classList.add("is-focus-layout");
        }
      }
      const want = computeDrawerFocusScrollTop(node);
      if (want === null) return false;
      if (opts.instant) {
        setTdScrollTop(want, 120);
        recordAligned();
      } else {
        const seq = ++tdFocusSeq;
        const curFocus = activeTdOpenFocus(openRoot);
        if (curFocus && curFocus.msgId === msgId) curFocus.scrolling = true;
        tdSmoothScrolling = true;
        markTdProgrammaticScroll(260, null);
        const p = smartScrollCalico(tdBodyEl, want, {
          markMs: 220,
          isCanceled: () => seq !== tdFocusSeq || openSeq !== tdOpenSeq || __S.activeThreadRoot !== openRoot,
          remeasureTarget: () => {
            const cur = findThreadDrawerNode(msgId);
            return cur ? computeDrawerFocusScrollTop(cur) : null;
          },
        });
        if (p && typeof p.then === "function") {
          p.then((res) => {
            if (seq === tdFocusSeq) tdSmoothScrolling = false;
            if (curFocus && curFocus.msgId === msgId) curFocus.scrolling = false;
            if (seq !== tdFocusSeq || openSeq !== tdOpenSeq || __S.activeThreadRoot !== openRoot || res === "canceled") return;
            markTdProgrammaticScroll(120, tdBodyEl?.scrollTop ?? null);
            recordAligned();
            if (!opts.scrollOnly) applyPulse(findThreadDrawerNode(msgId) || node);
          });
          return true;
        }
        tdSmoothScrolling = false;
        if (curFocus && curFocus.msgId === msgId) curFocus.scrolling = false;
        recordAligned();
      }
    }
    if (!opts.scrollOnly) applyPulse(node);
    return true;
  }
  function clearThreadDrawerDom() {
    clearTimeout(tdFocusTimer);
    tdFocusTimer = 0;
    tdFocusSeq++;
    tdSmoothScrolling = false;
    if (tdDrawer?._scrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdDrawer._scrollRAF);
    }
    if (tdDrawer) tdDrawer._scrollRAF = 0;
    if (tdWorkersEl) {
      tdWorkersEl.hidden = true;
      tdWorkersEl.innerHTML = "";
    }
    if (tdListEl) {
      if (typeof disposeHtmlCardsIn === "function") disposeHtmlCardsIn(tdListEl);
      if (canPatchSuperDom(tdListEl)) {
        while (tdListEl.firstChild) tdListEl.removeChild(tdListEl.firstChild);
      } else if ("innerHTML" in tdListEl) {
        tdListEl.innerHTML = "";
      }
      tdListEl._tdRoot = "";
      tdListEl._tdNodes = null;
      tdListEl.classList?.remove?.("is-focus-layout");
    }
    if (tdWorkingEl) {
      clearThreadWorkingPhraseSwap(tdWorkingEl);
      tdWorkingEl.hidden = true;
      tdWorkingEl.innerHTML = "";
      tdWorkingEl._tdWkSig = "";
      tdWorkingEl.className = "td-working";
    }
    if (tdTitleEl) {
      tdTitleEl.textContent = "";
      tdTitleEl.title = "";
    }
    if (tdMetaEl) tdMetaEl.textContent = "";
    if (tdTargetText) tdTargetText.textContent = "";
    if (tdTargetReset) tdTargetReset.hidden = true;
    if (tdLocateRootBtn) tdLocateRootBtn.hidden = true;
    if (tdBodyEl) tdBodyEl.scrollTop = 0;
  }
  var _threadTopicDetail;
  const TD_PAGE_EDGE_PX = 240;
  const TD_AUTO_PAGE_COOLDOWN_MS = 120;
  const TD_AUTO_FILL_MAX = 2;
  let tdPageBusy = "", tdPageError = "", tdPageNoProgress = "", tdManualInitialLoad = false;
  let tdPageLastTriggerAt = 0, tdPageAutoFillCount = 0, tdPageScrollRAF = 0, tdPageShortTimer = 0;
  function cancelTdAutoPageTimers() {
    if (tdPageScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdPageScrollRAF);
    }
    tdPageScrollRAF = 0;
    if (tdPageShortTimer) {
      clearTimeout(tdPageShortTimer);
      tdPageShortTimer = 0;
    }
  }
  function tdAutoPageEdgePx(maxRange) {
    if (!(maxRange > 0)) return TD_PAGE_EDGE_PX;
    return Math.min(TD_PAGE_EDGE_PX, Math.max(40, Math.floor(maxRange * 0.45)));
  }
  function activeThreadTopic() {
    return (_threadTopicDetail?.revision === (__S.sup?.chat_revision || 0)) ? _threadTopicDetail.topic : null;
  }
  // Closing the drawer trims the shared cache. Keep only this page's rows
  // on the return stack so even a long, fully historical topic can reopen.
  function captureThreadPage() {
    const topic = activeThreadTopic();
    if (topic?.has_older == null || topic.root_id !== __S.activeThreadRoot) return null;
    const ids = new Set(topic.entry_ids);
    const entries = allKnownEntries().filter(e => ids.has(e.id));
    if (entries.length !== ids.size) return null;
    return { topic, entries, revision: _threadTopicDetail.revision };
  }
  function restoreThreadPage(saved) {
    if (saved?.revision !== (__S.sup.chat_revision || 0) || saved.entries.some(e => isPendingChatDelete(e.id))) return;
    const cached = new Set(__S.tdEntries.map(e => e.id));
    mergeTdEntries(saved.entries.filter(e => !cached.has(e.id)), saved.topic.entry_ids);
    _threadTopicDetail = { revision: saved.revision, topic: saved.topic };
    syncThreadTopicTail();
  }
  function mergeThreadPage(previous, result, direction) {
    const topic = result.topic;
    if (result.has_older == null) return topic;
    const ids = [...new Set([...(previous?.entry_ids || []), ...(topic.entry_ids || [])])];
    ids.sort((a, b) => entryIdNum(a) - entryIdNum(b));
    // An SSE update may have overtaken the HTTP response.
    const newer = entryIdNum(previous?.latest_id) > entryIdNum(topic.latest_id) ? previous : topic;
    return {
      ...newer,
      entry_ids: ids,
      parent_ids: { ...previous?.parent_ids, ...topic.parent_ids },
      worker_reports: { ...previous?.worker_reports, ...topic.worker_reports },
      has_older: direction === "after" ? previous.has_older : result.has_older,
      has_newer: (direction === "before" ? previous.has_newer : result.has_newer) || ids.at(-1) !== newer.latest_id,
    };
  }
  function syncThreadTopicTail() {
    const topic = activeThreadTopic();
    if (topic?.has_newer == null) return;
    const key = normalizeTopicKey(topic.topic);
    const matches = t => key && t.topic ? normalizeTopicKey(t.topic) === key
      : t.root_id === topic.root_id || t.entry_ids?.includes(topic.latest_id);
    const live = __S.sup.topics?.find(matches) || __S.sup.threads?.find(matches);
    const last = entryIdNum(topic.latest_id);
    if (!live || entryIdNum(live.latest_id) <= last) return;
    const next = {
      ...topic, latest_id: live.latest_id, latest_at: live.latest_at, latest_role: live.latest_role,
      ...(live.preview ? { preview: live.preview } : {}),
      has_newer: true,
    };
    // The snapshot can include a cold quoted root outside the live window.
    // Require overlap in both the topic and the contiguous chat tail.
    const byId = new Map((__S.sup.entries || []).map(e => [e.id, e]));
    const overlaps = live.entry_ids?.includes(topic.latest_id) && live.entry_ids.includes(live.latest_id)
      && (!__S.sup.earlier || byId.has(topic.latest_id));
    if (topic.totalUnknown || !overlaps) {
      _threadTopicDetail.topic = { ...next, totalUnknown: true };
      return;
    }
    const ids = [...new Set(live.entry_ids)].filter(id => entryIdNum(id) > last);
    ids.sort((a, b) => entryIdNum(a) - entryIdNum(b));
    next.total_count += ids.length;
    next.reply_count = next.total_count - 1;
    if (!topic.has_newer && ids.every(id => byId.has(id))) {
      next.has_newer = false;
      next.entry_ids = topic.entry_ids.concat(ids);
      next.parent_ids = { ...topic.parent_ids, ...live.parent_ids };
      next.worker_reports = { ...topic.worker_reports, ...live.worker_reports };
      mergeTdEntries(ids.map(id => byId.get(id)), next.entry_ids);
    }
    _threadTopicDetail.topic = next;
  }
  function threadCountText(th) {
    const n = th.list.length;
    if (th.totalUnknown || (!th.paged && (th.missingRoot || tdLoadingRoot || tdPageError === "initial")) || !(th.totalCount > 0)) {
      return tx("drawer.threadLoadedCount", "已加载 {n} 条", { n });
    }
    return tx("drawer.threadTotalCount", "共 {n} 条消息", { n: th.totalCount });
  }
  function threadPageStatus(direction) {
    const isBusy = tdPageBusy === direction || (direction === "initial" && tdLoadingRoot && tdManualInitialLoad);
    if (isBusy) {
      const label = direction === "before"
        ? tx("drawer.threadLoadingEarlier", "加载更早消息…")
        : direction === "after"
          ? tx("drawer.threadLoadingLater", "加载更晚消息…")
          : tx("common.loading", "加载中…");
      return {
        key: "__td_" + direction + "__",
        sig: ["busy", direction, label].join("|"),
        render: () => `<div class="td-page-status is-loading${direction === "after" ? " is-after" : ""}" data-td-page-status="${direction}" aria-busy="true"><span>${esc(label)}</span></div>`,
      };
    }
    if (tdPageError === direction) {
      const label = tx("common.loadFailed", "加载失败") + " · " + tx("common.retry", "重试");
      return {
        key: "__td_" + direction + "__",
        sig: ["error", direction, label].join("|"),
        render: () => `<div class="td-page-status is-error${direction === "after" ? " is-after" : ""}" data-td-page-status="${direction}" role="status" aria-live="polite"><button type="button" class="td-page-retry" data-td-page="${direction}">${esc(label)}</button></div>`,
      };
    }
    return null;
  }
  async function fetchThreadTopic(key, value, stillCurrent, direction = "") {
    if (!value) return null;
    const revision = __S.sup.chat_revision || 0;
    const ids = activeThreadTopic()?.entry_ids;
    const cursor = direction === "before" ? ids?.[0] : ids?.at(-1);
    const page = direction ? `&${direction}=${encodeURIComponent(cursor)}` : "";
    const result = await api(`/api/super/topics/view?${key}=${encodeURIComponent(value)}${page}`);
    if (!stillCurrent() || revision !== (__S.sup.chat_revision || 0) || !result?.topic?.root_id) return null;
    const prevRoot = _threadTopicDetail?.topic?.root_id || "";
    const topic = mergeThreadPage(direction ? activeThreadTopic() : null, result, direction);
    mergeTdEntries(result.entries, topic.entry_ids);
    _threadTopicDetail = { revision, topic };
    if (prevRoot && prevRoot !== topic.root_id) {
      for (const k of [...tdRootFetchTried]) {
        if (k.startsWith(prevRoot + "|")) tdRootFetchTried.delete(k);
      }
    }
    const matchTopic = Array.isArray(__S.sup?.topics) && __S.sup.topics.find((t) => t && t.root_id === topic.root_id);
    if (matchTopic && !topic.worker_links_trimmed) {
      if (topic.worker_links && typeof topic.worker_links === "object") {
        matchTopic.worker_links = { ...topic.worker_links, ...(matchTopic.worker_links || {}) };
      }
      if (Array.isArray(topic.workers) && topic.workers.length) {
        matchTopic.workers = Array.from(new Set([...topic.workers, ...(matchTopic.workers || [])]));
      }
      matchTopic.worker_links_trimmed = false;
    }
    syncThreadTopicTail();
    return activeThreadTopic();
  }
  async function loadThreadPage(direction, opts = {}) {
    const topic = activeThreadTopic();
    if (tdPageBusy || !topic || !(direction === "before" ? topic.has_older : topic.has_newer)) return false;
    if (opts.auto && (tdPageError === direction || tdPageNoProgress === direction)) return false;
    const seq = tdOpenSeq;
    const current = () => seq === tdOpenSeq && !!__S.activeThreadRoot;
    const prevIdsLen = Array.isArray(topic.entry_ids) ? topic.entry_ids.length : 0;
    const prevEdgeId = direction === "before" ? topic.entry_ids?.[0] : topic.entry_ids?.at(-1);
    if (opts.auto) {
      tdPageLastTriggerAt = performance.now();
    } else {
      tdPageAutoFillCount = 0;
      if (tdPageNoProgress === direction) tdPageNoProgress = "";
    }
    clearTdOpenFocus();
    cancelTdColdSlice();
    tdPageBusy = direction;
    if (tdPageError === direction) tdPageError = "";
    syncThreadDrawer({ preserveAnchor: true });
    let grew = false;
    try {
      const anchor = topic.entry_ids.includes(__S.activeThreadAnchor) ? __S.activeThreadAnchor : topic.entry_ids[0];
      const result = await fetchThreadTopic("entry", anchor, current, direction);
      if (!current()) return false;
      if (!result) {
        tdPageError = direction;
      } else {
        const nextIdsLen = Array.isArray(result.entry_ids) ? result.entry_ids.length : 0;
        const nextEdgeId = direction === "before" ? result.entry_ids?.[0] : result.entry_ids?.at(-1);
        grew = nextIdsLen > prevIdsLen || nextEdgeId !== prevEdgeId;
        if (!grew && (direction === "before" ? result.has_older : result.has_newer)) {
          tdPageNoProgress = direction;
        } else if (tdPageNoProgress === direction) {
          tdPageNoProgress = "";
        }
      }
    } catch {
      if (current()) tdPageError = direction;
    } finally {
      if (current()) {
        tdPageBusy = "";
        tdAutoStickUntil = 0;
        if (opts.auto) tdPageLastTriggerAt = performance.now();
        syncThreadDrawer({ preserveAnchor: true, prepend: direction === "before" && !tdPageError });
        if (!tdPageError && grew) scheduleTdAutoFillCheck(80);
      }
    }
    return grew;
  }
  function maybeAutoLoadThreadPage(opts = {}) {
    if (!__S.activeThreadRoot || !tdBodyEl || !tdDrawer || tdDrawer.hidden) return false;
    if (tdPageBusy || tdLoadingRoot || tdColdSlice) return false;
    if (typeof isLayoutGliding === "function" && isLayoutGliding()) return false;
    const ch = tdBodyEl.clientHeight || 0;
    if (!(ch > 0)) return false;
    const topic = activeThreadTopic();
    if (!topic || topic.has_older == null) return false;
    const now = performance.now();
    if (!opts.ignoreCooldown && tdPageLastTriggerAt && (now - tdPageLastTriggerAt) < TD_AUTO_PAGE_COOLDOWN_MS) {
      return false;
    }
    const sh = tdBodyEl.scrollHeight || 0;
    const maxRange = Math.max(0, sh - ch);
    const curTop = Math.max(0, tdBodyEl.scrollTop || 0);
    const distBottom = Math.max(0, maxRange - curTop);
    const edgePx = tdAutoPageEdgePx(maxRange);
    const canDir = (dir) => !!(
      (dir === "before" ? topic.has_older : topic.has_newer)
      && tdPageError !== dir
      && tdPageNoProgress !== dir
    );
    if (opts.shortFill) {
      if (maxRange > 24 || tdPageAutoFillCount >= TD_AUTO_FILL_MAX) return false;
      const dir = canDir("before") ? "before" : (canDir("after") ? "after" : "");
      if (!dir) return false;
      tdPageAutoFillCount++;
      loadThreadPage(dir, { auto: true });
      return true;
    }
    if (opts.direction === "before" || opts.direction === "after") {
      const dir = opts.direction;
      if (!canDir(dir)) return false;
      const near = dir === "before" ? curTop <= edgePx : distBottom <= edgePx;
      if (!near && maxRange > 24) return false;
      loadThreadPage(dir, { auto: true });
      return true;
    }
    const nearTop = curTop <= edgePx;
    const nearBottom = distBottom <= edgePx;
    if (!nearTop && !nearBottom) return false;
    const dir = opts.scrollDir != null ? opts.scrollDir : tdScrollDir;
    const wantBefore = nearTop && canDir("before") && (dir <= 0 || maxRange <= 24);
    const wantAfter = nearBottom && canDir("after") && (dir >= 0 || maxRange <= 24);
    if (wantBefore && wantAfter) {
      const pick = dir < 0 ? "before" : (dir > 0 ? "after" : (curTop <= distBottom ? "before" : "after"));
      loadThreadPage(pick, { auto: true });
      return true;
    }
    if (wantBefore) {
      loadThreadPage("before", { auto: true });
      return true;
    }
    if (wantAfter) {
      loadThreadPage("after", { auto: true });
      return true;
    }
    return false;
  }
  function scheduleTdAutoFillCheck(delayMs = 80) {
    if (tdPageShortTimer) clearTimeout(tdPageShortTimer);
    tdPageShortTimer = 0;
    if (!__S.activeThreadRoot || !tdBodyEl || !tdDrawer || tdDrawer.hidden) return;
    const topic = activeThreadTopic();
    if (!topic || topic.has_older == null || (!topic.has_older && !topic.has_newer)) return;
    if (tdPageAutoFillCount >= TD_AUTO_FILL_MAX) return;
    const seq = tdOpenSeq;
    tdPageShortTimer = setTimeout(() => {
      tdPageShortTimer = 0;
      if (seq !== tdOpenSeq || !__S.activeThreadRoot || !tdDrawer || tdDrawer.hidden) return;
      maybeAutoLoadThreadPage({ shortFill: true });
    }, delayMs);
  }
  async function ensureThreadRootLoaded(rootId, manual = false, latestId = "", opts = {}) {
    const attempt = rootId + "|" + latestId + "|" + (__S.sup.chat_revision || 0);
    if (!rootId || (tdLoadingRoot && tdLoadingRootFor === rootId) || (!manual && tdRootFetchTried.has(attempt))) return;
    tdRootFetchTried.add(attempt);
    const loadSeq = ++tdRootLoadSeq;
    const openSeq = tdOpenSeq;
    const reqAnchor = __S.activeThreadAnchor || rootId;
    const silent = !!opts.silent;
    const preserveFocusOnLoad = !!opts.preserveFocusOnLoad;
    const current = () => openSeq === tdOpenSeq && loadSeq === tdRootLoadSeq && __S.activeThreadRoot === rootId;
    const openFocusOnStart = activeTdOpenFocus(rootId);
    if (openFocusOnStart && openFocusOnStart.seq === openSeq) {
      openFocusOnStart.awaitingRootLoad = true;
    }
    if (!silent) {
      tdLoadingRoot = true;
      tdLoadingRootFor = rootId;
      tdManualInitialLoad = !!manual;
      tdPageError = "";
      if (opts.fromOpen) {
        const cold = tdColdSlice && tdColdSlice.seq === openSeq ? tdColdSlice : null;
        syncThreadDrawer({
          deferFocus: true,
          preserveAnchor: true,
          ...(cold ? { sliceStart: cold.start, sliceEnd: cold.end } : {}),
        });
      } else {
        syncThreadDrawer({ preserveAnchor: true });
      }
    }
    let fetched = null;
    try {
      fetched = await fetchThreadTopic("entry", reqAnchor, current);
    } catch (err) {
      tdRootFetchTried.delete(attempt);
      if (!silent && current() && err?.status !== 404) tdPageError = "initial";
    } finally {
      if (!fetched || openSeq !== tdOpenSeq || loadSeq !== tdRootLoadSeq) {
        tdRootFetchTried.delete(attempt);
      }
      if (loadSeq === tdRootLoadSeq) {
        if (!silent) {
          tdLoadingRoot = false;
          tdLoadingRootFor = "";
          tdManualInitialLoad = false;
        }
        if (openSeq === tdOpenSeq && __S.tdOpenFocus && __S.tdOpenFocus.seq === openSeq) {
          __S.tdOpenFocus.awaitingRootLoad = false;
          __S.tdOpenFocus.settleUntil = Math.max(__S.tdOpenFocus.settleUntil || 0, performance.now() + TD_OPEN_FOCUS_POST_LOAD_MS);
        }
        if (openSeq === tdOpenSeq && __S.activeThreadRoot === rootId) {
          cancelTdColdSlice();
          syncThreadDrawer({ fromRootLoad: true, preserveAnchor: manual || preserveFocusOnLoad });
          scheduleTdAutoFillCheck(80);
        }
      }
    }
  }
  function promoteThreadDrawerNodeInPlace(el, item) {
    if (!el || !item.canPromoteInPlace) return false;
    el.dataset.tdId = item.key;
    el.dataset.entryId = item.entryId || "";
    const top = el.querySelector?.(".td-node-top");
    if (!top) return false;
    if (item.at) {
      const when = top.querySelector?.(".td-when");
      const wt = sepTime(item.at), ft = fullTime(item.at);
      if (when) {
        if (when.textContent !== wt) when.textContent = wt;
        if (when.getAttribute?.("title") !== ft) when.setAttribute?.("title", ft);
      } else {
        const wEl = parseSuperNode(`<span class="td-when" title="${esc(ft)}">${esc(wt)}</span>`);
        const whoEl = top.querySelector?.(".td-who");
        if (wEl && whoEl && whoEl.parentNode === top) top.insertBefore(wEl, whoEl.nextSibling);
      }
    }
    const oldActs = top.querySelector?.(".td-node-acts");
    const actsHtml = item.renderActs ? item.renderActs() : "";
    if (actsHtml) {
      const newActs = parseSuperNode(actsHtml);
      if (newActs) {
        if (oldActs && oldActs.parentNode === top) top.replaceChild(newActs, oldActs);
        else top.appendChild(newActs);
      }
    } else if (oldActs && oldActs.parentNode === top) {
      top.removeChild(oldActs);
    }
    const contentEl = el.querySelector?.(".td-content");
    if (contentEl && item.msgState !== undefined) {
      const actsRef = top.querySelector?.(".td-node-acts") || null;
      const curTopPaw = top.querySelector?.(":scope > .silent-ack-slot");
      patchUserLeftPawSlotInPlace(top, curTopPaw, item.msgState, actsRef, { variant: "drawer" });
      const curBar = contentEl.querySelector?.(":scope > .mine-state-bar");
      patchUserBelowStateBarInPlace(contentEl, curBar, item.msgState, null);
      el.classList?.toggle?.("has-silent-ack", item.msgState?.kind === "silent_ack");
      const tdHasReact = !!(item.msgState && (item.msgState.kind === "reaction" || (item.msgState.kind === "silent_ack" && Array.isArray(item.msgState.reactions) && item.msgState.reactions.some((r) => !r.implicitSilentAck))));
      el.classList?.toggle?.("has-reaction", tdHasReact);
      el.classList?.toggle?.("has-msg-state", !!item.msgState && item.msgState.kind !== "silent_ack" && item.msgState.kind !== "reaction");
    }
    el._tdKey = item.key;
    el._tdSig = item.sig;
    return true;
  }
  function updateTdClapInPlace(el, item) {
    const btn = el.querySelector?.(".clap-btn[data-clap]");
    if (!btn) return false;
    applyClapBtnState(btn, item.claps);
    el._tdKey = item.key;
    el._tdSig = item.sig;
    return true;
  }
  function patchThreadDrawerCalicoInPlace(el, it) {
    if (!el || !it?.canPatchCalicoInPlace) return false;
    const textEl = el.querySelector?.(".td-text");
    if (!textEl) return false;
    const workersChanged = it.workersSig !== undefined && el._tdWorkersSig !== it.workersSig;
    if (workersChanged) {
      const beforeOptsEl = textEl.querySelector?.(":scope > .decision-wrap, :scope > .reply-opts, :scope > .reply-receipt, :scope > .reply-receipt-wrap") || null;
      patchMsgWorkersInPlace(textEl, it.attachedWorkers, beforeOptsEl);
      el._tdWorkersSig = it.workersSig;
    }
    const optsChanged = it.optsSig !== undefined
      ? el._tdOptsSig !== it.optsSig
      : (it.optsHtml !== undefined && el._tdOptsHtml !== it.optsHtml);
    if (optsChanged) {
      const nextOptsHtml = typeof it.renderOpts === "function" ? it.renderOpts() : it.optsHtml;
      const oldOpts = textEl.querySelector?.(":scope > .decision-wrap, :scope > .reply-opts, :scope > .reply-receipt, :scope > .reply-receipt-wrap")
        || textEl.querySelector?.(".decision-wrap, .reply-opts, .reply-receipt, .reply-receipt-wrap");
      if (nextOptsHtml) {
        const newOpts = parseSuperNode(nextOptsHtml);
        if (!newOpts) return false;
        const patched = patchDecisionWrapInPlace(oldOpts, newOpts);
        if (!patched) {
          if (oldOpts && oldOpts.parentNode === textEl) textEl.replaceChild(newOpts, oldOpts);
          else textEl.appendChild(newOpts);
        }
      } else if (oldOpts && oldOpts.parentNode === textEl) {
        textEl.removeChild(oldOpts);
      }
      if (it.optsSig !== undefined) el._tdOptsSig = it.optsSig;
      if (nextOptsHtml !== undefined) el._tdOptsHtml = nextOptsHtml;
    }
    const coBtn = el.querySelector?.(".td-copy-open") || textEl.querySelector?.(".reply-check-co .copy-open-btn");
    if (coBtn && it.copyOpenTarget) {
      applyCopyOpenBtnState(coBtn, !!it.copyOpenUsed, it.copyOpenTarget);
    }
    const whenEl = el.querySelector?.(".td-when");
    if (whenEl && it.at) {
      const nextWhen = sepTime(it.at);
      if (whenEl.textContent !== nextWhen) whenEl.textContent = nextWhen;
    }
    const topEl = el.querySelector?.(".td-node-top");
    if (topEl && it.groundingSig !== undefined) {
      const oldGrBtn = topEl.querySelector?.(":scope > .td-grounding-btn");
      const wantGrSig = it.groundingSig || "";
      if (!wantGrSig) {
        if (oldGrBtn && oldGrBtn.parentNode === topEl) topEl.removeChild(oldGrBtn);
      } else if (!oldGrBtn || oldGrBtn.parentNode !== topEl || (oldGrBtn.dataset?.groundingSig || "") !== wantGrSig) {
        if (oldGrBtn && oldGrBtn.parentNode === topEl
          && (oldGrBtn.dataset?.groundingVerify || "") === (it.entryId || "")
          && it.groundingEntry && typeof applyGroundingHintBtnState === "function"
          && applyGroundingHintBtnState(oldGrBtn, it.groundingEntry)) {
          // Updated in-place to preserve keyboard focus and CSS transitions.
        } else {
          const grHtml = it.groundingEntry && typeof renderGroundingHintBtnHtml === "function" ? renderGroundingHintBtnHtml(it.groundingEntry, "drawer") : "";
          const nextGr = grHtml ? parseSuperNode(grHtml) : null;
          if (nextGr) {
            if (oldGrBtn && oldGrBtn.parentNode === topEl) topEl.replaceChild(nextGr, oldGrBtn);
            else {
              const actsRef = topEl.querySelector?.(".td-node-acts") || null;
              topEl.insertBefore(nextGr, actsRef);
            }
          } else if (oldGrBtn && oldGrBtn.parentNode === topEl) {
            topEl.removeChild(oldGrBtn);
          }
        }
      }
    }
    el._tdSig = it.sig;
    el._tdKey = it.key;
    return true;
  }
  function patchThreadDrawerList(box, rootId, items) {
    const t0 = performance.now();
    const stats = box._tdPatchStats || (box._tdPatchStats = {
      renders: 0, fullRebuilds: 0, lastAdded: 0, lastUpdated: 0, lastRemoved: 0, lastReused: 0, lastMs: 0,
    });
    stats.renders++;
    let nodeMap = box._tdNodes;
    const prevRoot = box._tdRoot || "";
    const switchedRoot = !!(prevRoot && prevRoot !== rootId);
    const isSameAnchorUpgrade = switchedRoot && !!nodeMap && nodeMap.has(prevRoot) && items.some((it) => it.key === prevRoot);
    const isInitial = (switchedRoot && !isSameAnchorUpgrade) || !nodeMap || !nodeMap.size || !box.firstElementChild || items.length === 0;
    box._tdRoot = rootId || "";
    if (isInitial) {
      nodeMap = new Map();
      box._tdNodes = nodeMap;
      if (!items.length) {
        if (typeof disposeHtmlCardsIn === "function") disposeHtmlCardsIn(box);
        while (box.firstChild) box.removeChild(box.firstChild);
        stats.fullRebuilds++;
        stats.lastAdded = stats.lastUpdated = stats.lastRemoved = stats.lastReused = 0;
        stats.lastMs = performance.now() - t0;
        return { mutated: true, added: 0, updated: 0, removed: 0, reused: 0, fullRebuild: true, changedNodes: null };
      }
      const frag = document.createDocumentFragment();
      let parsed = null;
      if (items.length > 16) {
        __S._superPatchTpl.innerHTML = items.map((it) => it.render()).join("");
        const kids = [...__S._superPatchTpl.content.children];
        if (kids.length === items.length) parsed = kids;
        else __S._superPatchTpl.innerHTML = "";
      }
      for (let i = 0; i < items.length; i++) {
        const it = items[i], el = parsed ? parsed[i] : parseSuperNode(it.render());
        if (!el) continue;
        el._tdKey = it.key;
        el._tdSig = it.sig;
        if (it.msgSig !== undefined) el._tdMsgSig = it.msgSig;
        if (it.workersSig !== undefined) el._tdWorkersSig = it.workersSig;
        if (it.optsHtml !== undefined) el._tdOptsHtml = it.optsHtml;
        if (it.optsSig !== undefined) el._tdOptsSig = it.optsSig;
        nodeMap.set(it.key, el);
        frag.appendChild(el);
      }
      if (typeof disposeHtmlCardsIn === "function") disposeHtmlCardsIn(box);
      while (box.firstChild) box.removeChild(box.firstChild);
      box.appendChild(frag);
      stats.fullRebuilds++;
      stats.lastAdded = items.length;
      stats.lastUpdated = stats.lastRemoved = stats.lastReused = 0;
      stats.lastMs = performance.now() - t0;
      return { mutated: true, added: items.length, updated: 0, removed: 0, reused: 0, fullRebuild: true, changedNodes: null };
    }

    let added = 0, updated = 0, removed = 0, reused = 0, moved = 0;
    const changedNodes = [];
    const nextKeys = new Set();
    for (let i = 0; i < items.length; i++) {
      const k = items[i].key;
      nextKeys.add(k);
      if (!nodeMap.has(k) && promotedPendingKeys.has(k)) {
        const alias = promotedPendingKeys.get(k);
        if (alias && nodeMap.has(alias)) {
          const existing = nodeMap.get(alias);
          nodeMap.delete(alias);
          existing._tdKey = k;
          nodeMap.set(k, existing);
        }
      }
    }
    for (const [k, el] of nodeMap) {
      if (!nextKeys.has(k)) {
        disposeHtmlCardsIn(el);
        if (el.parentNode === box) box.removeChild(el);
        nodeMap.delete(k);
        removed++;
      }
    }

    let cursor = box.firstElementChild;
    let pendingFrag = null;
    const flushFrag = () => {
      if (!pendingFrag) return;
      if (cursor) box.insertBefore(pendingFrag, cursor);
      else box.appendChild(pendingFrag);
      pendingFrag = null;
    };

    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      let el = nodeMap.get(it.key);
      if (!el) {
        el = parseSuperNode(it.render());
        if (!el) continue;
        el._tdKey = it.key;
        el._tdSig = it.sig;
        if (it.msgSig !== undefined) el._tdMsgSig = it.msgSig;
        if (it.workersSig !== undefined) el._tdWorkersSig = it.workersSig;
        if (it.optsHtml !== undefined) el._tdOptsHtml = it.optsHtml;
        if (it.optsSig !== undefined) el._tdOptsSig = it.optsSig;
        nodeMap.set(it.key, el);
        if (!pendingFrag) pendingFrag = document.createDocumentFragment();
        pendingFrag.appendChild(el);
        changedNodes.push(el);
        added++;
        continue;
      }
      flushFrag();
      if (el._tdSig !== it.sig) {
        if (it.canPromoteInPlace && el._tdMsgSig && el._tdMsgSig === it.msgSig && promoteThreadDrawerNodeInPlace(el, it)) {
          changedNodes.push(el);
          updated++;
          reused++;
        } else if (it.canPatchClapInPlace && el._tdMsgSig && el._tdMsgSig === it.msgSig && updateTdClapInPlace(el, it)) {
          updated++;
          reused++;
        } else if (it.canPatchCalicoInPlace && el._tdMsgSig && el._tdMsgSig === it.msgSig && patchThreadDrawerCalicoInPlace(el, it)) {
          changedNodes.push(el);
          updated++;
          reused++;
        } else {
          const fresh = parseSuperNode(it.render());
          if (fresh) {
            fresh._tdKey = it.key;
            fresh._tdSig = it.sig;
            if (it.msgSig !== undefined) fresh._tdMsgSig = it.msgSig;
            if (it.workersSig !== undefined) fresh._tdWorkersSig = it.workersSig;
            if (it.optsHtml !== undefined) fresh._tdOptsHtml = it.optsHtml;
            if (it.optsSig !== undefined) fresh._tdOptsSig = it.optsSig;
            carryRichVisualState(el, fresh);
            disposeHtmlCardsIn(el);
            const wasCursor = el === cursor;
            if (el.parentNode === box) box.replaceChild(fresh, el);
            el = fresh;
            nodeMap.set(it.key, el);
            if (wasCursor) cursor = el;
            changedNodes.push(el);
            updated++;
          }
        }
      } else {
        reused++;
      }
      if (el === cursor) {
        cursor = el.nextElementSibling;
      } else {
        if (cursor) box.insertBefore(el, cursor);
        else box.appendChild(el);
        moved++;
      }
    }
    flushFrag();
    while (cursor) {
      const next = cursor.nextElementSibling;
      box.removeChild(cursor);
      cursor = next;
      removed++;
    }
    stats.lastAdded = added;
    stats.lastUpdated = updated;
    stats.lastRemoved = removed;
    stats.lastReused = reused;
    stats.lastMs = performance.now() - t0;
    return { mutated: added + updated + removed + moved > 0, added, updated, removed, reused, fullRebuild: false, changedNodes };
  }

  function resolveThreadWorkingState(th) {
    if (!th || !th.rootId) return null;
    if (__S.hydratedFromCache && !__S.liveSuperSynced) return null;
    if (__S.sup.paused) return null;
    const r = __S.sup.router || {};
    const authBlocked = !!((!r.alive || r.error?.held) && r.status !== "starting" && r.error?.code === "auth");
    const regionBlocked = !!(r.status !== "starting" && r.status !== "working" && r.error?.code === "region");
    if (authBlocked || regionBlocked || r.status === "dreaming" || r.status === "blocked") return null;

    const idSet = new Set();
    if (th.rootId) idSet.add(th.rootId);
    for (const id of th.entryIDs || []) { if (id) idSet.add(id); }
    for (const m of th.list || []) { if (m?.id) idSet.add(m.id); }

    const msMap = __S.sup.msg_states && typeof __S.sup.msg_states === "object" ? __S.sup.msg_states : {};
    let hasProcessing = false;
    let procRetrying = false;
    let procSince = "";
    let hasQueued = false;
    let queuedSince = "";
    for (const id of idSet) {
      const ms = msMap[id];
      if (!ms || !ms.state) continue;
      if (ms.state === "processing") {
        hasProcessing = true;
        if (ms.reason === "retrying") procRetrying = true;
        if (ms.since && (!procSince || toValidTs(ms.since) < toValidTs(procSince))) procSince = ms.since;
      } else if (ms.state === "queued" && ms.reason !== "paused" && ms.reason !== "auth") {
        hasQueued = true;
        if (ms.since && (!queuedSince || toValidTs(ms.since) < toValidTs(queuedSince))) queuedSince = ms.since;
      }
    }

    let hasLocalSend = false;
    let localSendAt = "";
    for (const p of __S.pendingSays || []) {
      if (!p) continue;
      const reId = p.re?.entry || "";
      const sameEntry = !!(reId && idSet.has(reId));
      const sameTopic = !!(th.topicKey && p.topic && normalizeTopicKey(p.topic) === th.topicKey);
      if (sameEntry || sameTopic) {
        hasLocalSend = true;
        if (p.at && (!localSendAt || toValidTs(p.at) < toValidTs(localSendAt))) localSendAt = p.at;
      }
    }

    const topicBusy = !!th.routerBusy;
    if (!hasProcessing && !topicBusy && !hasQueued && !hasLocalSend) return null;

    let busyTopicCount = 0;
    const seenBusyRoots = new Set();
    for (const t of [...(__S.sup.topics || []), ...(__S.sup.threads || [])]) {
      if (t?.root_id && t.router_busy && !seenBusyRoots.has(t.root_id)) {
        seenBusyRoots.add(t.root_id);
        busyTopicCount++;
      }
    }
    if ((hasProcessing || topicBusy) && !seenBusyRoots.has(th.rootId)) busyTopicCount++;

    const now = Date.now();
    if (isHubDisconnected()) {
      return {
        phase: "offline",
        offline: true,
        health: "",
        elapsedMs: 0,
        silentMs: 0,
        busyTopicCount,
      };
    }

    if (hasProcessing || topicBusy) {
      const fallbackSince = procSince || th.routerBusySince || "";
      const hInfo = resolveRouterHealthInfo(r, { now, fallbackSince, retrying: procRetrying });
      return {
        phase: "working",
        offline: false,
        busyTopicCount,
        ...hInfo,
      };
    }

    const waking = !r.alive || r.status === "starting";
    const startMs = toValidTs(queuedSince || localSendAt);
    return {
      phase: waking ? "waking" : "queued",
      offline: false,
      health: "active",
      elapsedMs: startMs > 0 ? Math.max(0, now - startMs) : 0,
      silentMs: 0,
      isRetrying: false,
      nudged: false,
      paneId: String(r.pane_id || "").trim(),
      busyTopicCount,
    };
  }
  function syncThreadWorkingRow(th, opts = null) {
    if (!tdWorkingEl) return false;
    const state = resolveThreadWorkingState(th);
    const wasHidden = !!tdWorkingEl.hidden;
    const wasAtBottom = !tdBodyEl
      || tdBodyEl.clientHeight <= 0
      || (tdBodyEl.scrollHeight - tdBodyEl.scrollTop - tdBodyEl.clientHeight <= AT_BOTTOM_PX + 24);
    if (!state) {
      if (!wasHidden || tdWorkingEl._tdWkSig) {
        clearThreadWorkingPhraseSwap(tdWorkingEl);
        tdWorkingEl.hidden = true;
        tdWorkingEl.innerHTML = "";
        tdWorkingEl._tdWkSig = "";
        tdWorkingEl.className = "td-working";
      }
      if (!(__S.superBusyShown?.health === "slow" || __S.superBusyShown?.health === "stuck")) {
        stopRouterHealthTick();
      }
      return false;
    }
    // Structural signature intentionally excludes elapsed/silent buckets and
    // rotating quip index so live timer ticks patch title/aria-label/phrase/meta
    // in place without rebuilding DOM nodes (preserving action buttons and GPU
    // paw animations).
    const structSig = [
      curLang(),
      identityProfile.rev,
      thinkingPhrasePrefSig(),
      state.phase,
      state.offline ? 1 : 0,
      state.health || "",
      state.isRetrying ? 1 : 0,
      state.nudged ? 1 : 0,
      state.paneId || "",
      state.busyTopicCount > 1 ? state.busyTopicCount : 0,
      __S.routerNudgeInFlight ? 1 : 0,
    ].join("|");
    if (structSig !== tdWorkingEl._tdWkSig || wasHidden) {
      clearThreadWorkingPhraseSwap(tdWorkingEl);
      tdWorkingEl._tdWkSig = structSig;
      const avHtml = `<span class="td-av calico" aria-hidden="true">${calicoAvatarImgHTML()}</span>`;
      const indicatorHtml = renderThreadWorkingIndicatorHTML(state);
      const toneCls = state.offline ? "offline" : (state.phase === "working" ? (state.health || "active") : state.phase);
      tdWorkingEl.className = `td-working is-${toneCls} is-inline`;
      tdWorkingEl.innerHTML = `<div class="td-rail">${avHtml}</div><div class="td-content">${indicatorHtml}</div>`;
      tdWorkingEl.hidden = false;
      if (opts?.allowAutoScroll && wasAtBottom && tdBodyEl) {
        setTdScrollTop(tdBodyEl.scrollHeight, 120);
      }
    } else {
      patchThreadWorkingIndicatorInPlace(tdWorkingEl, state, opts);
    }
    const needRotate = !state.offline && state.phase === "working" && state.health !== "slow" && state.health !== "stuck"
      && !__S.superWorkingRotateTimer && !prefersReducedMotion()
      && hasDistinctThinkingPhrases(resolveThinkingPhrasePool().items);
    const needHealthPoll = !state.offline && state.phase === "working" && (state.health === "slow" || state.health === "stuck");
    if (needRotate || needHealthPoll) {
      scheduleRouterHealthTick();
    } else if (state.offline || !(__S.superBusyShown?.health === "slow" || __S.superBusyShown?.health === "stuck")) {
      stopRouterHealthTick();
    }
    return true;
  }
  function refreshThreadWorkingLive(opts = null) {
    if (!__S.activeThreadRoot || !tdWorkingEl || tdWorkingEl.hidden) return false;
    const allEntries = allKnownEntries();
    const info = computeReplyThreads(allEntries);
    const th = resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
    if (!th) return false;
    return syncThreadWorkingRow(th, { allowAutoScroll: false, ...(opts || {}) });
  }

  function renderThreadDrawer(opts = {}) {
    if (!tdDrawer || !tdListEl) return;
    const allEntries = opts.allEntries || allKnownEntries();
    const info = opts.info || computeReplyThreads(allEntries);
    const page = activeThreadTopic();
    const th = page?.has_older != null ? info.allThreads.get(page.root_id) : resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
    if (th && th.rootId !== __S.activeThreadRoot) {
      if (__S.tdDraftRoot === __S.activeThreadRoot) {
        migrateThreadDraft(__S.activeThreadRoot, th.rootId);
        __S.tdDraftRoot = th.rootId;
      }
      if (__S.tdOpenFocus && __S.tdOpenFocus.rootId === __S.activeThreadRoot) __S.tdOpenFocus.rootId = th.rootId;
      __S.activeThreadRoot = th.rootId;
    }
    if (!th) {
      if (tdTopicRevisionReload && tdTopicRevisionReload.openSeq === tdOpenSeq) return;
      closeThreadDrawer({ rerender: false });
      return;
    }
    const prevCount = __S.tdLastCount;
    const sliceStart = Math.max(0, Math.min(th.list.length, Number(opts.sliceStart) || 0));
    const sliceEnd = opts.sliceEnd != null
      ? Math.max(sliceStart, Math.min(th.list.length, Number(opts.sliceEnd)))
      : th.list.length;
    if (sliceStart === 0 && sliceEnd === th.list.length && tdColdSlice && tdColdSlice.seq === tdOpenSeq) {
      cancelTdColdSlice();
    }
    const renderedCount = sliceEnd - sliceStart;
    const activeInlineDrawer = (() => {
      const f = getActiveInlineFocus();
      return f && f.inDrawer ? f : null;
    })();
    const openFocus = activeTdOpenFocus(th.rootId);
    const holdOpenFocus = !!(openFocus && !opts.scrollBottom && !__S.tdForceScroll && typeof opts.restoreScrollTop !== "number");
    const scrollBottom = !!opts.scrollBottom || __S.tdForceScroll || (
      !holdOpenFocus && !activeInlineDrawer && prevCount > 0 && renderedCount > prevCount && !opts.preserveAnchor
      && (tdBodyEl ? (tdBodyEl.scrollHeight - tdBodyEl.scrollTop - tdBodyEl.clientHeight <= AT_BOTTOM_PX + 20) : true)
    );
    __S.tdForceScroll = false;

    if (!opts.skipMeta) {
      const editingThisThread = !!(tdRenameState && tdRenameState.rootId === th.rootId);
      if (tdRenameState && !editingThisThread) {
        cancelThreadTitleRename({ skipSync: true });
      }
      if (!editingThisThread) {
        if (tdTitleEl) {
          if (tdTitleEl.textContent !== th.title) tdTitleEl.textContent = th.title;
          const nextFull = th.fullTitle || th.title;
          if (tdTitleEl.title !== nextFull) tdTitleEl.title = nextFull;
        }
        if (tdMetaEl) {
          const parts = [threadCountText(th)];
          if (th.missingRoot) parts.push(tx("drawer.threadHasEarlierRoot", "含更早起点"));
          if (th.branchCount > 0) parts.push(tx("drawer.threadBranches", "含 {n} 处分支", { n: th.branchCount }));
          tdMetaEl.classList?.remove?.("is-rename-err");
          tdMetaEl.textContent = parts.join(" · ");
        }
      }
      syncDrawerRenameHeaderUI(th);
      if (tdLocateRootBtn) {
        tdLocateRootBtn.hidden = !th.root?.id && !th.list[0]?.id;
      }
      renderThreadWorkers(th, !!opts.force);
    }

    const pendIds = typeof activeCardPendingIdSet === "function"
      ? activeCardPendingIdSet()
      : new Set(activePending().map((p) => p.id));
    const idxByKey = new Map();
    for (let i = 0; i < allEntries.length; i++) {
      const ek = entryKey(allEntries[i]);
      if (ek) idxByKey.set(ek, i);
    }
    const curDayStamp = dayBounds();
    const tdSlice = th.list.slice(sliceStart, sliceEnd);
    const tdMsgCtx = computeMsgStateContext(tdSlice, { inDrawer: true, atBottom: false });
    const tdWorkerByNameMap = getWorkerLookup().byName;
    const tdAttachedSpawns = computeSuperAttachedSpawns(allEntries, info, tdWorkerByNameMap);
    const tdWorkersByMsgKey = new Map();
    const tdWorkersSigByMsgKey = new Map();
    for (let i = 0; i < tdSlice.length; i++) {
      const m = tdSlice[i];
      if (!m || m.role !== "calico") continue;
      const mk = entryKey(m);
      if (!mk) continue;
      const list = resolveAttachedWorkerInfos(tdAttachedSpawns.byCalicoKey.get(mk), tdWorkerByNameMap);
      if (list.length) {
        tdWorkersByMsgKey.set(mk, list);
        tdWorkersSigByMsgKey.set(mk, list.map((w) => w.sig).join("\x1f"));
      }
    }
    const sig = JSON.stringify([
      th.rootId,
      sliceStart,
      sliceEnd,
      curDayStamp,
      curLang(),
      identityProfile.rev,
      tdMsgCtx.sig,
      th.missingRoot?.id || "",
      th.hasOlder, th.hasNewer, tdPageBusy, tdPageError,
      tdLoadingRoot ? 1 : 0,
      tdManualInitialLoad ? 1 : 0,
      canLoadOlder() ? 1 : 0,
      tdSlice.map((m) => {
        const k = entryKey(m);
        const idx = idxByKey.get(k) ?? -1;
        const hasOpts = Array.isArray(m.options) && m.options.some((o) => typeof o === "string" && o.trim());
        const hasPendingOpts = m.role === "calico" && !!m.id && (hasOpts || !!m.check) && idx >= 0 && entryPendingNow(allEntries, idx, m.id, pendIds, hasOpts);
        const picked = m.id ? pickedReplyOpts.get(m.id) : null;
        const srvPick = m.pick ? `${m.pick.state || ""}:${m.pick.text || ""}` : "";
        const filesSig = Array.isArray(m.files) && m.files.length ? m.files.join(",") : "";
        const coTarget = m.role === "calico" ? resolveCopyOpenTarget(m, info.byId) : null;
        const coUsed = !!(coTarget && isCopyOpenUsed(m.id));
        const hasCoCheck = !!(coTarget && isPureCheckEntry(m));
        const tdMsSig = msgStateSlotSig(resolveEntryMicroState(m, tdMsgCtx));
        const tdWkSig = m.role === "calico" ? (tdWorkersSigByMsgKey.get(k) || "") : "";
        const tdGrSig = m.role === "calico" ? entryGroundingSig(m) : "";
        return [k, m.id || "", m.role, m.text, m.source_label || "", m.source_url || "", m.source_handoff ? 1 : 0, m.no_copy_open ? 1 : 0, m.approval_action || "", coTarget ? `${coTarget.url}:${coTarget.handoff ? 1 : 0}:${coUsed ? 1 : 0}:${hasCoCheck ? 1 : 0}` : "", m.re?.entry || "", m.re?.excerpt ? `1:${m.re?.text || ""}` : (m.role === "user" && isStructuredExternalQuote(m.re) ? `ext:${m.re?.who || ""}:${m.re?.text || ""}` : ""), m.at || "", hasPendingOpts ? 1 : 0, picked ? `${picked.sending ? 1 : 0}:${picked.state || "picked"}:${picked.text}` : "", srvPick, m.id && m.id === __S.openInlineDecisionId ? 1 : 0, filesSig, m.role === "calico" && m.id ? effectiveClaps(m.id, m) : 0, tdMsSig, tdWkSig, tdGrSig];
      }),
    ]);
    let domChanged = false;
    if (sig !== __S.tdLastSig || opts.force) {
      domChanged = true;
      __S.tdLastSig = sig;
      __S.tdLastCount = renderedCount;
      const items = [];
      const topPageStatus = sliceStart === 0
        ? ((tdPageError === "initial" || (tdLoadingRoot && tdManualInitialLoad && !th.missingRoot))
          ? threadPageStatus("initial")
          : th.hasOlder ? threadPageStatus("before") : null)
        : null;
      if (topPageStatus) {
        items.push(topPageStatus);
      } else if (sliceStart === 0 && !th.hasOlder && th.missingRoot) {
        const statusText = tdLoadingRoot
          ? tx("drawer.threadLoadingOlder", "正在拉取更早的话题起点…")
        : canLoadOlder()
          ? tx("drawer.threadOlderInHist", "起点消息在更早的历史记录中")
          : tx("drawer.threadOlderOutWindow", "起点消息已超出当前历史窗口");
        const canLoad = !tdLoadingRoot && canLoadOlder();
        const mrId = th.missingRoot.id || "";
        const mrWho = quoteWhoLabel(th.missingRoot.who);
        const mrText = th.missingRoot.text || "";
        items.push({
          key: "__td_older__",
          sig: `${mrId}|${mrWho}|${mrText}|${statusText}|${tdLoadingRoot ? 1 : 0}|${canLoad ? 1 : 0}`,
          render: () => {
            const qHtml = mrText
              ? `<span class="td-older-snip"><b>${esc(mrWho || tx("calico.historyMsg", "历史消息"))}</b>${esc(plainLine(mrText))}</span>`
              : "";
            if (tdLoadingRoot) {
              return `<div class="td-page-status td-older is-loading" aria-busy="true"><span>${esc(statusText)}</span>${qHtml}</div>`;
            }
            if (canLoad) {
              const label = statusText + " · " + tx("drawer.threadLoadOlder", "加载更早起点");
              return `<div class="td-page-status td-older is-action"><button type="button" class="td-page-retry td-older-btn" data-td-load-older>${esc(label)}</button>${qHtml}</div>`;
            }
            return `<div class="td-page-status td-older"><span>${esc(statusText)}</span>${qHtml}</div>`;
          },
        });
      }
      for (let i = sliceStart; i < sliceEnd; i++) {
        const m = th.list[i];
        const k = entryKey(m);
        const isRoot = !th.missingRoot && !th.hasOlder && i === 0;
        const prevInThread = i > 0 ? th.list[i - 1] : null;
        const pid = info.parentOf(m);
        const isBranch = !isRoot && !!pid && !!prevInThread && pid !== entryKey(prevInThread);
        const parent = pid ? info.byId.get(pid) : null;
        const at = +new Date(m.at) || 0;
        const who = threadWhoLabel(m);
        const isWorkerReport = !!info.workerReportOf?.has(k);
        const hasExcerptQuote = !!(m.re && m.re.excerpt && m.re.text);
        const hasExternalQuote = !!(m.role === "user" && isStructuredExternalQuote(m.re));
        const hasRootQuote = !!(isRoot || isWorkerReport || hasExcerptQuote || hasExternalQuote) && !!(m.re && m.re.text);
        const entryIdx = idxByKey.get(k) ?? -1;
        const hasOpts = Array.isArray(m.options) && m.options.some((o) => typeof o === "string" && o.trim());
        const hasPendingOpts = m.role === "calico" && !!m.id && (hasOpts || !!m.check) && entryIdx >= 0 && entryPendingNow(allEntries, entryIdx, m.id, pendIds, hasOpts);
        const picked = m.id ? pickedReplyOpts.get(m.id) : null;
        const pickedSig = picked ? `${picked.sending ? 1 : 0}:${picked.state || "picked"}:${picked.text}` : "";
        const srvPickSig = m.pick ? `${m.pick.state || ""}:${m.pick.text || ""}` : "";
        const filesSig = Array.isArray(m.files) && m.files.length ? m.files.join(",") : "";
        const branchSig = isBranch && parent ? `${entryKey(parent)}|${parent.at || ""}|${threadWhoLabel(parent)}|${parent.text || ""}` : "";
        const rootQuoteWho = hasRootQuote ? (hasExternalQuote ? (m.re.who || "") : quoteWhoLabel(m.re.who)) : "";
        const rootQuoteSig = hasRootQuote ? `${m.re.excerpt ? 1 : 0}|${m.re.entry || ""}|${rootQuoteWho}|${m.re.text}` : "";
        const copyOpenTarget = m.role === "calico" ? resolveCopyOpenTarget(m, info.byId) : null;
        const copyOpenUsed = !!(copyOpenTarget && isCopyOpenUsed(m.id));
        const hasCoCheck = !!(copyOpenTarget && isPureCheckEntry(m));
        const copyOpenBaseSig = copyOpenTarget ? `${copyOpenTarget.url}|${copyOpenTarget.handoff ? 1 : 0}|${copyOpenTarget.label || ""}|${hasCoCheck ? 1 : 0}` : "";
        const avatarSig = m.role === "calico" ? `av:${identityProfile.rev}` : "";
        const msgSig = [
          m.role, who, m.text || "", m.source_label || "", m.source_url || "", m.source_handoff ? 1 : 0, copyOpenBaseSig, isRoot ? 1 : 0, isBranch ? 1 : 0,
          branchSig, rootQuoteSig, filesSig, avatarSig,
        ].join("\x1f");
        const tdOptsArg = hasCoCheck ? { inDrawer: true, copyOpenTarget, msgCtx: tdMsgCtx } : { inDrawer: true, msgCtx: tdMsgCtx };
        const optsSig = entryIdx >= 0 ? replyOptsSig(m, entryIdx, allEntries, pendIds, tdOptsArg) : "";
        const renderOpts = () => (entryIdx >= 0 ? replyOptsMarkup(m, entryIdx, allEntries, pendIds, tdOptsArg) : "");
        const attachedWorkers = m.role === "calico" ? (tdWorkersByMsgKey.get(k) || []) : [];
        const workersSig = m.role === "calico" ? (tdWorkersSigByMsgKey.get(k) || "") : "";
        const tdUserMs = m.role === "user" ? resolveEntryMicroState(m, tdMsgCtx) : null;
        const tdUserMsSig = msgStateSlotSig(tdUserMs);
        const tdGroundingSig = m.role === "calico" ? entryGroundingSig(m) : "";
        const itemSig = [
          k, m.id || "", at ? sepTime(at) : "", msgSig,
          hasPendingOpts ? 1 : 0, pickedSig, srvPickSig, m.id && m.id === __S.openInlineDecisionId ? 1 : 0,
          copyOpenUsed ? 1 : 0, optsSig, tdUserMsSig, workersSig, tdGroundingSig,
        ].join("\x1f");
        const renderActs = () => m.id
          ? `<div class="td-node-acts">
              ${copyOpenTarget && !hasCoCheck ? renderCopyOpenBtnHtml(m.id, copyOpenTarget, "drawer") : ""}
              <button type="button" class="td-act" data-td-reply="${esc(m.id)}" title="${esc(tx("drawer.threadReplyTitle", "回复这条（新建分支）"))}" aria-label="${esc(tx("drawer.threadReplyAria", "回复这条"))}">${ICON_TD_REPLY}<span>${esc(tx("drawer.threadReplyBtn", "回复"))}</span></button>
          ${m.role === "calico" ? `<button type="button" class="td-act" data-share="${esc(m.id)}" title="${esc(tx("share.btnTitle", "生成分享图"))}" aria-label="${esc(tx("share.btnTitle", "生成分享图"))}">${ICON_SHARE}<span>${esc(tx("share.btn", "分享图"))}</span></button>` : ""}
          <button type="button" class="td-act" data-td-locate="${esc(m.id)}" title="${esc(tx("drawer.threadLocateTitle", "在主聊天流中定位"))}" aria-label="${esc(tx("drawer.threadLocateTitle", "在主聊天流中定位"))}">${ICON_TD_LOCATE}<span>${esc(tx("drawer.threadLocateBtn", "定位"))}</span></button>
            </div>`
          : "";
        items.push({
          key: k,
          sig: itemSig,
          msgSig,
          entryId: m.id || "",
          at,
          attachedWorkers,
          workersSig,
          optsSig,
          renderOpts,
          copyOpenTarget,
          copyOpenUsed,
          groundingSig: tdGroundingSig,
          groundingEntry: m.role === "calico" ? m : null,
          msgState: m.role === "user" ? tdUserMs : undefined,
          canPromoteInPlace: m.role === "user",
          canPatchCalicoInPlace: m.role === "calico",
          renderActs,
          render: () => {
            const avHtml = m.role === "user"
              ? `<span class="td-av user" aria-hidden="true">${ICON_TD_USER}</span>`
              : `<span class="td-av calico" aria-hidden="true">${calicoAvatarImgHTML()}</span>`;
            const tagHtml = isRoot
              ? `<span class="td-tag">${esc(tx("drawer.threadStartTag", "起点"))}</span>`
              : isBranch
                ? `<span class="td-tag is-branch">${esc(tx("drawer.threadBranchTag", "分支"))}</span>`
                : "";
            const branchBreakHtml = isBranch
              ? `<div class="td-branch-break" aria-hidden="true"><span class="td-branch-node"></span><span class="td-branch-rule"></span></div>`
              : "";
            const branchRefHtml = isBranch && parent
              ? `<button type="button" class="td-branch-ref" data-jump-drawer="${esc(entryKey(parent))}" title="${esc(tx("drawer.threadBranchJumpTitle", "跳到分支来源消息"))}">` +
          `<span>${esc(tx("drawer.threadBranchRef", "↳ 回复 {at}{who}「{snip}」", { at: +new Date(parent.at) ? sepTime(+new Date(parent.at)) + " " : "", who: threadWhoLabel(parent), snip: threadSnippet(threadCleanText(parent), 24) }))}</span></button>`
              : "";
            const isRootTimerQuote = hasRootQuote && !hasExternalQuote && !hasExcerptQuote && typeof isTimerQuote === "function" && isTimerQuote(m.re);
            const rootTimerLabel = isRootTimerQuote && typeof cleanTimerQuotePreview === "function" ? cleanTimerQuotePreview(m.re.text || "") : "";
            const rootTimerTag = isRootTimerQuote ? tx("calico.timerTag", "定时巡检") : "";
            const rootQuoteFmt = hasRootQuote && !hasExternalQuote
              ? (isRootTimerQuote
                ? { plain: rootTimerLabel, html: esc(rootTimerLabel) }
                : hasExcerptQuote
                  ? { plain: formatExcerptQuotes(cleanSelectionQuoteText(m.re.text || "")), html: esc(formatExcerptQuotes(cleanSelectionQuoteText(m.re.text || ""))) }
                  : formatQuoteSnippet(m.re.text || "", m.re.entry ? (info.byId.get(m.re.entry) || null) : null))
              : null;
            const rootQuoteInner = hasRootQuote && !hasExternalQuote
              ? (isRootTimerQuote
                ? (rootTimerLabel ? `<span class="re-who">${esc(rootTimerTag)}</span><span class="re-snip">${esc(rootTimerLabel)}</span>` : `<span class="re-who">${esc(rootTimerTag)}</span>`)
                : `<span class="re-who">${esc(rootQuoteWho)}</span><span class="re-snip">${rootQuoteFmt.html}</span>`)
              : "";
            const rootQuoteTip = isRootTimerQuote
              ? (rootTimerLabel ? `${rootTimerTag} · ${rootTimerLabel}` : rootTimerTag)
              : (rootQuoteFmt?.plain || m.re?.text || "");
            const rootQuoteHtml = !hasRootQuote
              ? ""
              : hasExternalQuote
                ? renderExternalQuoteHtml(m.re, k ? `td:${k}` : "", m?.source_label || m?.via || "")
                : (hasExcerptQuote && m.re.entry
                  ? (info.byId.has(m.re.entry)
                    ? `<button type="button" class="re is-excerpt" data-jump-drawer="${esc(m.re.entry)}" title="${esc(rootQuoteTip)}">${rootQuoteInner}</button>`
                    : `<a class="re is-excerpt" href="#" data-goto="${esc(m.re.entry)}" title="${esc(rootQuoteTip)}">${rootQuoteInner}</a>`)
                  : `<div class="re${hasExcerptQuote ? " is-excerpt" : ""}${isRootTimerQuote ? " is-timer-quote" : ""}" title="${esc(rootQuoteTip)}">${rootQuoteInner}</div>`);
            const artifactsHtml = renderEntryArtifacts(m);
            const srcBadgeHtml = renderSourceBadgeHtml(m, "td-src-badge");
            const attachedWorkersHtml = m.role === "calico" ? renderAttachedWorkersHtml(attachedWorkers) : "";
            const optsHtml = m.role === "calico" ? renderOpts() : "";
            const tdUserPawHtml = tdUserMs ? renderUserLeftPawSlotHtml(tdUserMs, { entering: (tdUserMs.kind === "silent_ack" || tdUserMs.kind === "reaction") && isSilentAckEntering(m.id || ""), variant: "drawer" }) : "";
            const tdUserBarHtml = tdUserMs ? renderUserBelowStateBarHtml(tdUserMs) : "";
            const tdAckCls = tdUserMs?.kind === "silent_ack" ? " has-silent-ack" : "";
            const tdReactCls = tdUserMs && (tdUserMs.kind === "reaction" || (tdUserMs.kind === "silent_ack" && Array.isArray(tdUserMs.reactions) && tdUserMs.reactions.some((r) => !r.implicitSilentAck))) ? " has-reaction" : "";
            const tdMsCls = tdUserMs && tdUserMs.kind !== "silent_ack" && tdUserMs.kind !== "reaction" ? " has-msg-state" : "";
            const tdUserBody = m.role === "user" ? userText(m.text) : "";
            const bodyHtml = m.role === "user"
              ? `<div class="td-text td-user-text">${rootQuoteHtml}${tdUserBody || (hasExternalQuote ? `<span class="td-quote-only">${esc(tx("quote.onlyPlaceholder", "引用了以上消息"))}</span>` : "")}</div>`
              : `<div class="td-text msg assistant">${rootQuoteHtml}${renderCalicoBody(m.text, m.files, m.tone === "peer-note")}${artifactsHtml}${attachedWorkersHtml}${optsHtml}</div>`;
            return `<article class="td-node${isBranch ? " is-branch" : ""}${tdAckCls}${tdReactCls}${tdMsCls}" data-td-id="${esc(k)}" data-entry-id="${esc(m.id || "")}">
          ${branchBreakHtml}
          <div class="td-rail">${avHtml}</div>
          <div class="td-content">
            <div class="td-node-top">
              <span class="td-who">${esc(who)}</span>
              ${at ? `<span class="td-when" title="${esc(fullTime(at))}">${esc(sepTime(at))}</span>` : ""}
              ${tagHtml}
              ${m.role === "calico" ? renderGroundingHintBtnHtml(m, "drawer") : ""}
              ${tdUserPawHtml}
              ${renderActs()}
            </div>
            ${srcBadgeHtml}
            ${branchRefHtml}
            ${bodyHtml}
            ${tdUserBarHtml}
          </div>
        </article>`;
          },
        });
      }
      const botPageStatus = sliceEnd === th.list.length && th.hasNewer ? threadPageStatus("after") : null;
      if (botPageStatus) items.push(botPageStatus);
      const beforeHeight = opts.prepend && tdBodyEl ? tdBodyEl.scrollHeight : 0;
      const beforeTop = beforeHeight ? tdBodyEl.scrollTop : 0;
      const savedDrawerInlineFocus = captureInlineInputFocus(tdListEl);
      let tdChangedNodes = null;
      let prepAnchor = null, prepTop = 0;
      const pickTdAnchorNode = () => {
        const nodes = tdListEl.querySelectorAll?.(".td-node[data-td-id]");
        if (nodes && nodes.length && tdBodyEl && typeof tdBodyEl.getBoundingClientRect === "function") {
          const br = tdBodyEl.getBoundingClientRect();
          if (br && br.height > 0) {
            for (const n of nodes) {
              if (typeof n.getBoundingClientRect !== "function") continue;
              const nr = n.getBoundingClientRect();
              if (nr.bottom > br.top + 4) return n;
            }
          }
          return nodes[0];
        }
        return tdListEl.querySelector?.(".td-node[data-td-id]") || null;
      };
      if (canPatchSuperDom(tdListEl)) {
        // Preserve reading scroll position if older messages were prepended or top status toggled while scrolled down.
        const prevTdRoot = tdListEl._tdRoot || "";
        const sameOrUpgradedRoot = prevTdRoot === th.rootId || (!!prevTdRoot && !!tdListEl._tdNodes?.has(prevTdRoot) && items.some((it) => it.key === prevTdRoot));
        if (activeInlineDrawer?.entryId && tdBodyEl && sameOrUpgradedRoot) {
          const inlineNode = tdListEl.querySelector?.(`.td-node[data-entry-id="${CSS.escape(activeInlineDrawer.entryId)}"]`);
          if (inlineNode && typeof inlineNode.getBoundingClientRect === "function") {
            prepAnchor = inlineNode;
            prepTop = inlineNode.getBoundingClientRect().top;
          }
        }
        if (!prepAnchor && !scrollBottom && !holdOpenFocus && !opts.focusMsgId && typeof opts.restoreScrollTop !== "number"
          && tdBodyEl && sameOrUpgradedRoot && prevCount > 0) {
          const curFirst = tdListEl.querySelector?.(".td-node[data-td-id]");
          const firstKey = curFirst?.dataset?.tdId || "";
          const nextFirstNodeItem = items.find((it) => it.entryId);
          const prependingMsgs = renderedCount > prevCount && !!curFirst && !!firstKey && !!nextFirstNodeItem && nextFirstNodeItem.key !== firstKey;
          const hadTopStatus = !!tdListEl.firstElementChild?.classList?.contains?.("td-page-status");
          const willHaveTopStatus = items[0]?.key === "__td_before__" || items[0]?.key === "__td_initial__" || items[0]?.key === "__td_older__";
          const topStatusShifted = renderedCount === prevCount && hadTopStatus !== willHaveTopStatus && (tdBodyEl.scrollTop || 0) > 2;
          if (prependingMsgs || topStatusShifted) {
            const anchorNode = pickTdAnchorNode() || curFirst;
            if (anchorNode && typeof anchorNode.getBoundingClientRect === "function") {
              prepAnchor = anchorNode;
              prepTop = anchorNode.getBoundingClientRect().top;
            }
          }
        }
        const tdPatch = patchThreadDrawerList(tdListEl, th.rootId, items);
        if (!tdPatch.fullRebuild) {
          tdChangedNodes = tdPatch.changedNodes || [];
          for (const node of tdChangedNodes) observeRichVisuals(node);
        } else {
          observeRichVisuals(tdListEl);
        }
      } else {
        tdListEl.innerHTML = items.map((it) => it.render()).join("");
        observeRichVisuals(tdListEl);
      }
      if (savedDrawerInlineFocus) {
        restoreInlineInputFocus(tdListEl, savedDrawerInlineFocus);
      }
      if (tdChangedNodes === null) {
        hydrateRichContent(tdListEl);
      } else {
        hydrateRichNodes(tdListEl, tdChangedNodes);
      }
      if (prepAnchor?.isConnected && typeof prepAnchor.getBoundingClientRect === "function") {
        const delta = prepAnchor.getBoundingClientRect().top - prepTop;
        if (Math.abs(delta) > 0.5) {
          setTdScrollTop(tdBodyEl.scrollTop + delta, 120);
        } else if (beforeHeight && !activeInlineDrawer) {
          if (Math.abs(tdBodyEl.scrollTop - beforeTop) > 0.5) {
            markTdProgrammaticScroll(120, tdBodyEl.scrollTop);
            tdLastScrollTop = tdBodyEl.scrollTop;
            syncTdBottomState();
          } else if (tdBodyEl.scrollHeight > beforeHeight) {
            setTdScrollTop(beforeTop + tdBodyEl.scrollHeight - beforeHeight, 120);
          }
        }
      } else if (beforeHeight && !activeInlineDrawer) {
        setTdScrollTop(beforeTop + tdBodyEl.scrollHeight - beforeHeight, 120);
      }
    }
    syncThreadWorkingRow(th, {
      allowAutoScroll: !holdOpenFocus && !opts.focusMsgId && typeof opts.restoreScrollTop !== "number",
    });
    updateThreadTargetBanner(th, info.byId);
    syncThreadComposerHint();
    syncThreadSendBtn();
    if (__S.activeThreadRoot === th.rootId && !tdDrawer?.hidden && !document.hidden && !isWindowUnfocused() && !__S.updateReloadPassiveReadPaused && isUserRecentlyActive() && isTopicUnread(th)) {
      const tdAtBottom = scrollBottom || !tdBodyEl || tdBodyEl.clientHeight <= 0 || (tdBodyEl.scrollHeight - tdBodyEl.scrollTop - tdBodyEl.clientHeight <= AT_BOTTOM_PX + 24);
      if (tdAtBottom) markTopicRead(th, null, { entries: allEntries, threadInfo: info });
    }

    if (opts.deferFocus) {
      if (domChanged && holdOpenFocus && openFocus?.aligned && tdBodyEl
        && (tdBodyEl.scrollHeight !== openFocus.scrollHeight || tdBodyEl.clientHeight !== openFocus.clientHeight)) {
        focusNodeInDrawer(openFocus.msgId, { instant: true, scrollOnly: true });
      }
    } else {
      const runSeq = tdOpenSeq;
      const runRoot = th.rootId;
      const scheduleScroll = (fn) => {
        if (tdDrawer._scrollRAF && typeof cancelAnimationFrame === "function") {
          cancelAnimationFrame(tdDrawer._scrollRAF);
        }
        tdDrawer._scrollRAF = 0;
        const guarded = () => {
          tdDrawer._scrollRAF = 0;
          if (runSeq !== tdOpenSeq || __S.activeThreadRoot !== runRoot || tdDrawer.hidden) return;
          fn();
        };
        if (typeof requestAnimationFrame === "function") {
          tdDrawer._scrollRAF = requestAnimationFrame(guarded);
        } else {
          guarded();
        }
      };
      if (opts.focusMsgId) {
        scheduleScroll(() => focusNodeInDrawer(opts.focusMsgId, { instant: !!opts.instantFocus, urgentTone: opts.urgentTone || "" }));
      } else if (holdOpenFocus && openFocus) {
        const sizeShifted = !!(tdBodyEl && openFocus.aligned && (tdBodyEl.scrollHeight !== openFocus.scrollHeight || tdBodyEl.clientHeight !== openFocus.clientHeight));
        const needRefocus = domChanged || !!opts.fromRootLoad || !!opts.instantRefocus || sizeShifted || (!openFocus.aligned && !openFocus.scrolling && !tdDrawer._scrollRAF);
        if (needRefocus) {
          const focusTargetId = openFocus.msgId;
          const focusTone = openFocus.urgentTone || "";
          const refocusNow = (forceScroll) => {
            const curFocus = activeTdOpenFocus(runRoot);
            if (!curFocus || curFocus.msgId !== focusTargetId) return;
            const curShifted = !!(tdBodyEl && curFocus.aligned && (tdBodyEl.scrollHeight !== curFocus.scrollHeight || tdBodyEl.clientHeight !== curFocus.clientHeight));
            const shouldScroll = forceScroll || !curFocus.aligned || curShifted;
            const alreadyPulsed = !!curFocus.pulsed;
            const scrollOnly = alreadyPulsed || isLayoutGliding();
            if (!shouldScroll && scrollOnly) return;
            if (shouldScroll) {
              tdFocusSeq++;
              curFocus.scrolling = false;
            }
            focusNodeInDrawer(focusTargetId, {
              instant: true,
              skipScroll: !shouldScroll,
              scrollOnly,
              urgentTone: focusTone,
            });
          };
          if (opts.fromRootLoad || opts.instantRefocus || domChanged) {
            refocusNow(true);
          }
          scheduleScroll(() => refocusNow(false));
        }
      } else if (typeof opts.restoreScrollTop === "number" && tdBodyEl) {
        scheduleScroll(() => { setTdScrollTop(opts.restoreScrollTop, 120); });
      } else if (scrollBottom && tdBodyEl) {
        scheduleScroll(() => { setTdScrollTop(tdBodyEl.scrollHeight, 120); });
      }
    }
    if (!opts.fromRootLoad && !th.paged && prevCount > 0 && th.latest?.id && !info.byId.has(th.latest.id)) {
      ensureThreadRootLoaded(th.rootId, false, th.latest.id);
    }
  }
  function syncThreadDrawer(opts = {}) {
    if (!__S.activeThreadRoot) return;
    syncThreadTopicTail();
    renderThreadDrawer(opts);
  }
  function resetThreadPaging() {
    tdTopicRevisionReload = null;
    tdRootLoadSeq++;
    tdLoadingRoot = false;
    tdLoadingRootFor = "";
    tdManualInitialLoad = false;
    tdPageBusy = tdPageError = tdPageNoProgress = "";
    tdPageLastTriggerAt = 0;
    tdPageAutoFillCount = 0;
    tdLastScrollTop = 0;
    tdScrollDir = 0;
    cancelTdAutoPageTimers();
    tdAutoStickUntil = 0;
    tdRootFetchTried.clear();
    _threadTopicDetail = null;
    if (__S.tdEntries.length > TD_CACHE_MAX) __S.tdEntries = __S.tdEntries.slice(-TD_CACHE_MAX);
  }
  function openThreadDrawer(rootId, focusMsgId = "", anchorId = "", opts = {}) {
    if (!tdDrawer || !rootId) return;
    const myOpenSeq = ++tdOpenSeq;
    tdTopicRevisionReload = null;
    if (typeof __S.pendingTopicRenameAnchor !== "undefined") __S.pendingTopicRenameAnchor = null;
    const targetHint = focusMsgId || anchorId || "";
    const curLoadedPage = (!opts._loaded && !opts.restoring) ? activeThreadTopic() : null;
    const reuseLoadedPage = !!(
      curLoadedPage && curLoadedPage.has_older != null && __S.activeThreadRoot &&
      $("#app")?.classList?.contains("has-thread") && !tdDrawer.hidden &&
      (curLoadedPage.root_id === rootId || (targetHint && curLoadedPage.entry_ids?.includes(targetHint))) &&
      (!targetHint || (() => {
        const idx = curLoadedPage.entry_ids?.indexOf(targetHint) ?? -1;
        if (idx < 0) return false;
        const okBefore = !curLoadedPage.has_older || idx >= 5;
        const okAfter = !curLoadedPage.has_newer || (curLoadedPage.entry_ids.length - 1 - idx) >= 5;
        return okBefore && okAfter;
      })())
    );
    if (!opts._loaded && !reuseLoadedPage) resetThreadPaging();
    if (__S.replyTo?.mode === "supplement" && isSuperComposerEmpty()) setReply(null);
    cancelInitialAnchor();
    if (opts.restorePage) restoreThreadPage(opts.restorePage);
    const allEntries = allKnownEntries();
    const info = computeReplyThreads(allEntries);
    const targetId = focusMsgId || anchorId || (info.byId.has(rootId) && info.allThreads.get(rootId)?.latest.id) || rootId;
    const focusRoot = info.allMsgToRoot.get(targetId);
    const focusThread = info.allThreads.get(focusRoot);
    const resolved = focusThread && !focusThread.localOnly ? focusThread : resolveThread(info, rootId, targetId);
    const hasTarget = resolved?.list.some((m) => entryKey(m) === targetId || m.id === targetId);
    // Keep complete reply chains and short, already visible topics synchronous.
    const needsPage = !reuseLoadedPage && entryIdNum(targetId) > 0 && (!hasTarget || __S.anchorWin || (resolved.totalCount > 60 && (resolved.topic || __S.sup.earlier))
      || (resolved.localOnly && __S.sup.earlier && !__S.sup.entries?.some((e) => e.id === targetId)));
    // Back navigation must resolve synchronously. Refresh partial local data
    // after opening so a late response cannot pop or reopen another drawer.
    if (!opts._loaded && !opts.restoring && needsPage) {
      const canFallbackResolved = !!(resolved?.list.length && (hasTarget || !focusMsgId || focusMsgId === rootId));
      fetchThreadTopic("entry", targetId, () => myOpenSeq === tdOpenSeq).then((result) => {
        if (myOpenSeq !== tdOpenSeq) return;
        if (result) {
          const focus = focusMsgId || anchorId || (result.has_newer ? targetId : result.latest_id);
          openThreadDrawer(result.root_id, focus, targetId, { ...opts, _loaded: true });
        } else if (canFallbackResolved) {
          openThreadDrawer(rootId, focusMsgId, anchorId, { ...opts, _loaded: true });
        } else if (opts.fallbackTopic) {
          openTopicByTitle(opts.fallbackTopic, { fromSearch: !!opts.fromSearch });
        }
      }).catch((err) => {
        if (myOpenSeq !== tdOpenSeq) return;
        if (canFallbackResolved) {
          if (err?.status !== 404) tdPageError = "initial";
          openThreadDrawer(rootId, focusMsgId, anchorId, { ...opts, _loaded: true });
        } else if (opts.fallbackTopic) openTopicByTitle(opts.fallbackTopic, { fromSearch: !!opts.fromSearch });
        else if (err?.status !== 404) toast(err.message, "attn");
      });
      return;
    }
    if (!resolved?.list.length) return;
    const realRoot = resolved.rootId;
    const clearedTopicUnread = markTopicRead(resolved, null, { entries: allEntries, threadInfo: info, skipRender: true });
    const appEl = $("#app");
    const hadThread = !!appEl.classList.contains("has-thread");
    const wasAnyDrawer = isAnyRightDrawerOpen();
    const desktopMode = isDesktopDrawerViewport();
    if (desktopMode) {
      const ae = document.activeElement;
      if (ae && $("#v-calico")?.contains?.(ae) && typeof ae.blur === "function") ae.blur();
    }
    const closingNotesOverlay = !isWideNotesViewport() && __S.notesOpen;
    const prevOpenW = wasAnyDrawer ? (__S._drawerGlideState ? __S._drawerGlideState.targetW : __S._lastDrawerW) : 0;
    const sc = desktopMode && __S.view === "calico" ? viewScroller("calico") : null;
    const wasStickyBottom = !!(sc && !hadThread && !__S.anchorWin && ScrollController.isStickyBottom() && isCalicoNearBottom(sc));
    const anchorEntryId = (!hadThread && opts.mainAnchorId) ? opts.mainAnchorId : "";
    const preM = desktopMode ? captureDesktopDrawerMetrics(sc, { skipLockSnap: hadThread, anchorEntryId }) : null;
    const preSideW = preM ? preM.sideW : -1;
    const preGutter = preM ? preM.gutter : -1;
    const lockSnap = preM ? preM.lockSnap : null;
    const prevVisualShift = desktopMode ? captureCalicoVisualShift(wasAnyDrawer, prevOpenW, preSideW, preGutter) : 0;
    if (!desktopMode && __S._drawerGlideState) finishDrawerGlide(true);
    const targetNextW = desktopMode ? unifiedDrawerW(preSideW) : (_lastThreadW || __S._lastDrawerW || 432);
    const colWidthWillShrink = desktopMode && !hadThread && !wasAnyDrawer && !!sc && mainColWidthChangesForDrawer(targetNextW, preSideW, preGutter);
    if (!hadThread) {
      if (anchorEntryId && lockSnap && !lockSnap.atBottom && lockSnap.anchorId === anchorEntryId) {
        __S._threadMainPin = { entryId: anchorEntryId, wasStickyBottom };
        if (wasStickyBottom && colWidthWillShrink) ScrollController.releaseBottomStick({ cancelRAF: true });
      } else if (!wasAnyDrawer) {
        __S._threadMainPin = null;
      }
    }
    if (colWidthWillShrink && !opts.immediate) {
      parkOffscreenSuperRows(sc);
    }
    applyDrawerReturnOnOpen(opts);
    if (appEl.classList.contains("has-file")) closeFilePane({ immediate: true, switching: true });
    if (__S.activeWorkerKey) closeWorkerDrawer({ immediate: true, switching: true });
    if (closingNotesOverlay) {
      DrawerShell.clearNotesOverlay({ force: true, sync: true, immediate: true });
    }
    const closingSideOverlay = !desktopMode && __S.sideOverlayOpen && isOverlaySidebarViewport();
    if (closingSideOverlay) DrawerShell.setSidebarOverlay(false);
    clearTimeout(tdHideTimer);
    tdHideTimer = 0;
    if (tdDrawer) tdDrawer._sdHideTimer = 0;
    clearTimeout(tdFocusTimer);
    tdFocusTimer = 0;
    tdFocusSeq++;
    if (tdDrawer._scrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdDrawer._scrollRAF);
    }
    tdDrawer._scrollRAF = 0;
    cancelTdColdSlice();
    if (tdDrawer._fullRenderRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdDrawer._fullRenderRAF);
    }
    tdDrawer._fullRenderRAF = 0;
    const switched = __S.activeThreadRoot !== realRoot || __S.activeThreadAnchor !== targetId;
    showThreadDraft(resolved, info);
    __S.activeThreadRoot = realRoot;
    __S.activeThreadAnchor = anchorId || targetId;
    if (switched) {
      if (tdRenameState) cancelThreadTitleRename({ skipSync: true });
      hideTopicMergeBar("drawer");
      __S.tdLastSig = "";
      tdWorkersSig = "";
      __S.tdLastCount = 0;
      tdRootLoadSeq++;
      tdLoadingRoot = false;
      tdLoadingRootFor = "";
    }
    const hasRestore = typeof opts.restoreScrollTop === "number";
    __S.tdOpenFocus = (focusMsgId && !hasRestore)
      ? {
          seq: myOpenSeq,
          rootId: realRoot,
          msgId: focusMsgId,
          urgentTone: opts.urgentTone || "",
          aligned: false,
          pulsed: false,
          scrolling: false,
          awaitingRootLoad: false,
          scrollHeight: 0,
          clientHeight: 0,
          settleUntil: performance.now() + TD_OPEN_FOCUS_SETTLE_MS,
        }
      : null;
    applyThreadWidth(preSideW >= 0 ? preSideW : undefined);
    const nextW = _lastThreadW || __S._lastDrawerW || 432;
    const mobileSwap = !isDesktopDrawerViewport() && (!!opts.returnTo || !!opts.restoring || closingNotesOverlay || wasAnyDrawer);
    const reducedMotion = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const willDesktopGlide = desktopMode && !hadThread && !opts.immediate && !reducedMotion && typeof requestAnimationFrame === "function" && (!wasAnyDrawer || Math.abs(nextW - prevOpenW) > 1);
    const alreadyWarm = tdListEl?._tdRoot === realRoot && (tdListEl?.childElementCount || 0) >= resolved.list.length;
    let coldCap = 6;
    if (desktopMode && resolved.list.length > 4) {
      let sampleChars = 0;
      let hasTable = false;
      const sampleN = Math.min(6, resolved.list.length);
      for (let i = resolved.list.length - sampleN; i < resolved.list.length; i++) {
        const txt = resolved.list[i]?.text || "";
        sampleChars += txt.length;
        if (!hasTable && /(?:^|\n)\s*\|.+\|/.test(txt)) hasTable = true;
      }
      coldCap = (hasTable || (sampleChars / sampleN) >= 180) ? 4 : 6;
    }
    const coldSlice = (desktopMode ? willDesktopGlide : true) && !hadThread && !opts.immediate && !hasRestore && !alreadyWarm && resolved.list.length > coldCap;
    let initialSliceStart = 0;
    let initialSliceEnd = resolved.list.length;
    const focusIdx = focusMsgId ? resolved.list.findIndex((m) => entryKey(m) === focusMsgId || m.id === focusMsgId) : -1;
    // Disable off-screen content-visibility skipping for focused jumps and
    // bounded initial pages so frame 0 measures real heights without
    // mid-backfill collapse or post-paint expansion jumps.
    const wantFocusLayout = !hasRestore && (!!focusMsgId || resolved.list.length <= 80);
    if (tdListEl?.classList) {
      tdListEl.classList.toggle("is-focus-layout", wantFocusLayout);
    }
    const isMidFocus = focusIdx > 0 && focusIdx < resolved.list.length - 1;
    if (coldSlice) {
      if (isMidFocus) {
        const beforeCap = desktopMode ? 4 : 3;
        const afterCap = 4;
        initialSliceStart = Math.max(0, focusIdx - beforeCap);
        initialSliceEnd = Math.min(resolved.list.length, focusIdx + afterCap + 1);
      } else if (focusIdx === 0) {
        initialSliceStart = 0;
        initialSliceEnd = Math.min(resolved.list.length, coldCap);
      } else {
        initialSliceStart = Math.max(0, resolved.list.length - coldCap);
        initialSliceEnd = resolved.list.length;
      }
    }
    // Render the target topic synchronously BEFORE unhiding #thread-drawer or starting any transition,
    // so frame 0 can never expose stale title/messages/scroll from a previously viewed topic.
    if (willDesktopGlide && tdDrawer?.style) tdDrawer.style.width = Math.round(nextW) + "px";
    renderThreadDrawer({
      allEntries,
      info,
      focusMsgId,
      instantFocus: true,
      deferFocus: true,
      scrollBottom: !focusMsgId && !hasRestore,
      restoreScrollTop: hasRestore ? opts.restoreScrollTop : undefined,
      sliceStart: initialSliceStart,
      sliceEnd: initialSliceEnd,
      force: switched || !alreadyWarm,
    });
    const wasClosingOverlay = !desktopMode && !hadThread && !!tdDrawer && !tdDrawer.hidden;
    resetDrawerMotion(tdDrawer, { keepWillChange: wasClosingOverlay });
    if (!desktopMode && __S.rootVHSyncTimer) syncRootVHNow();
    else if (!desktopMode && __S.rootVHSyncPending) syncRootVHNow(true);
    const wasHidden = !!tdDrawer.hidden;
    if (wasHidden) tdDrawer.hidden = false;
    if ("inert" in tdDrawer) tdDrawer.inert = false;
    if (tdScrim) {
      clearMobileSheetOpen(tdScrim);
      tdScrim.classList.remove("is-dragging", "is-scrim-closing", "is-drag-dismissing");
      clearSheetDismissMotion(tdScrim);
      tdScrim.style.opacity = "";
      if (desktopMode) {
        tdScrim.hidden = true;
      } else {
        if (mobileSwap || closingSideOverlay) holdScrimImmediate(tdScrim);
        tdScrim.hidden = false;
      }
    }
    if (!desktopMode && !hadThread && !opts.immediate) {
      if (wasHidden && !mobileSwap) {
        playMobileSheetOpen(tdDrawer, closingSideOverlay ? null : tdScrim);
      } else if (!wasHidden && !mobileSwap) {
        playMobileSheetOpen(tdDrawer, closingSideOverlay ? null : tdScrim, { resume: true });
      } else {
        promoteSheetWillChange(tdDrawer, "transform", 340);
        if (tdScrim) promoteSheetWillChange(tdScrim, "opacity", 340);
      }
    }
    let preStaged = "";
    const threadStageKind = (!hadThread && !opts.immediate && desktopMode)
      ? (!wasAnyDrawer ? "open" : (nextW > prevOpenW + 1 ? "widen" : (nextW < prevOpenW - 1 ? "narrow" : "")))
      : "";
    if (threadStageKind) {
      preStaged = preStageDesktopDrawer(appEl, threadStageKind, wasAnyDrawer ? prevOpenW : 0, nextW);
    }
    tdDrawer.setAttribute("aria-hidden", "false");
    $("#v-calico")?.classList?.remove("is-main-focused");
    appEl.classList.add("has-thread");
    syncThreadWideUI();
    syncDrawerBackButtons();
    if (opts.focusInput !== false && !opts.restoring && shouldAutoFocusInput()) {
      focusThreadDrawerInput();
    }
    const closingWideNotes = desktopMode && __S.notesOpen && isWideNotesViewport();
    if (!closingNotesOverlay) {
      syncNotebookVisibility({ immediate: wasAnyDrawer || !!opts.immediate || closingWideNotes, deferShift: !hadThread && !opts.immediate && desktopMode, sideW: preSideW });
    }
    if (tdWorkersEl && !tdWorkersEl.hidden) tdWorkersEl._syncScrollFade?.();
    const snapTopicScroll = switched || !hadThread || !desktopMode || willDesktopGlide || !!opts.immediate;
    let pendingPostGlideFocus = (willDesktopGlide && focusMsgId && !hasRestore) ? focusMsgId : "";
    let focusAlreadyAligned = false;
    if (tdBodyEl) {
      if (hasRestore) {
        setTdScrollTop(opts.restoreScrollTop, 120);
      } else if (focusMsgId && snapTopicScroll) {
        if (focusIdx === 0 && !resolved.missingRoot && tdBodyEl.clientHeight > 0) {
          setTdScrollTop(0, 120);
          focusAlreadyAligned = true;
          if (__S.tdOpenFocus && __S.tdOpenFocus.seq === myOpenSeq) {
            __S.tdOpenFocus.aligned = true;
            __S.tdOpenFocus.scrollHeight = tdBodyEl.scrollHeight;
            __S.tdOpenFocus.clientHeight = tdBodyEl.clientHeight;
          }
        } else {
          focusAlreadyAligned = focusNodeInDrawer(focusMsgId, { instant: true, scrollOnly: true });
          if (coldSlice && isMidFocus && focusAlreadyAligned && tdBodyEl.clientHeight > 0 && typeof tdBodyEl.getBoundingClientRect === "function") {
            // Ensure frame 0 already has enough rows above/below a middle target to
            // avoid edge clamping that would later yank the target during backfill.
            for (let padPass = 0; padPass < 3; padPass++) {
              const targetNode = findThreadDrawerNode(focusMsgId);
              if (!targetNode || typeof targetNode.getBoundingClientRect !== "function") break;
              const ch = tdBodyEl.clientHeight;
              const br = tdBodyEl.getBoundingClientRect();
              const nr = targetNode.getBoundingClientRect();
              if (!(ch > 0) || !br || !nr) break;
              const idealRel = Math.max(16, (ch - nr.height) / 2);
              const curRel = nr.top - br.top;
              const maxTop = Math.max(0, tdBodyEl.scrollHeight - ch);
              const needAbove = initialSliceStart > 0 && tdBodyEl.scrollTop <= 1 && curRel < idealRel - 2;
              const needBelow = initialSliceEnd < resolved.list.length && tdBodyEl.scrollTop >= maxTop - 1 && curRel > idealRel + 2;
              if (!needAbove && !needBelow) break;
              if (needAbove) initialSliceStart = Math.max(0, initialSliceStart - 4);
              if (needBelow) initialSliceEnd = Math.min(resolved.list.length, initialSliceEnd + 4);
              renderThreadDrawer({
                allEntries,
                info,
                focusMsgId,
                instantFocus: true,
                deferFocus: true,
                sliceStart: initialSliceStart,
                sliceEnd: initialSliceEnd,
                skipMeta: true,
                force: false,
              });
              focusAlreadyAligned = focusNodeInDrawer(focusMsgId, { instant: true, scrollOnly: true });
              if (!focusAlreadyAligned) break;
            }
          }
          if (!focusAlreadyAligned && switched) {
            setTdScrollTop(0, 120);
          }
        }
      } else if (!focusMsgId) {
        setTdScrollTop(tdBodyEl.scrollHeight, 120);
      } else if (switched) {
        setTdScrollTop(0, 120);
      }
    }
    let glided = false;
    const onOpenPostGlide = () => {
      if (myOpenSeq === tdOpenSeq && __S.activeThreadRoot && !tdDrawer.hidden) {
        if (pendingPostGlideFocus) {
          const fid = pendingPostGlideFocus;
          pendingPostGlideFocus = "";
          const curFocus = activeTdOpenFocus(__S.activeThreadRoot);
          if (curFocus && curFocus.msgId === fid) {
            const sizeShifted = !!(tdBodyEl && curFocus.aligned && (tdBodyEl.scrollHeight !== curFocus.scrollHeight || tdBodyEl.clientHeight !== curFocus.clientHeight));
            const needScroll = !focusAlreadyAligned || !curFocus.aligned || sizeShifted;
            const ok = focusNodeInDrawer(fid, {
              instant: true,
              skipScroll: !needScroll,
              scrollOnly: !!curFocus.pulsed,
              urgentTone: curFocus.urgentTone || opts.urgentTone || "",
            });
            if (ok) focusAlreadyAligned = true;
          }
        }
        if (tdDrawer._postBackfill && tdColdSlice && tdColdSlice.seq === myOpenSeq) {
          const fn = tdDrawer._postBackfill;
          tdDrawer._postBackfill = null;
          fn();
        }
        if (thPopList) {
          const curEntries = allKnownEntries();
          renderCalicoThreadsMenu(computeReplyThreads(curEntries), curEntries);
        }
        scheduleTdAutoFillCheck(80);
      }
    };
    if (mobileSwap && !hadThread && !opts.immediate) {
      playMobileSheetSwap(tdDrawer, opts.restoring ? "return" : "drill");
    } else if (!hadThread && !opts.immediate && desktopMode) {
      if (!wasAnyDrawer) {
        glided = runDesktopDrawerGlide({
          kind: "open", drawerEl: tdDrawer, fromW: 0, toW: nextW, startOffset: prevVisualShift, lockSnap,
          sideW: preSideW, gutter: preGutter, onPostGlide: onOpenPostGlide,
        });
        if (!glided) playDrawerTransition(tdDrawer, false);
      } else {
        if (nextW > prevOpenW + 1) glided = runDesktopDrawerGlide({ kind: "widen", drawerEl: tdDrawer, fromW: prevOpenW, toW: nextW, lockSnap, sideW: preSideW, gutter: preGutter, onPostGlide: onOpenPostGlide });
        else if (nextW < prevOpenW - 1) glided = runDesktopDrawerGlide({ kind: "narrow", drawerEl: tdDrawer, fromW: prevOpenW, toW: nextW, lockSnap, sideW: preSideW, gutter: preGutter, onPostGlide: onOpenPostGlide });
        playDrawerTransition(tdDrawer, true);
      }
    }
    if (!glided && preStaged) clearPreStagedDesktopDrawer(appEl, preStaged);
    if (!glided && __S._parkedSuperRows.length) scheduleUnparkSuperRows(sc);
    if (desktopMode) {
      // Keep #super-working steadily mounted while side-by-side thread drawer opens
      // (CSS dims .viewer and silences shimmer); pause phrase rotation to keep the
      // recessed left stream calm without a display:none layout jump or post-close hitch (#t52718).
      stopSuperWorkingRotate();
    }
    clearTimeout(tdDrawer._markTimer);
    tdDrawer._markTimer = 0;
    if (desktopMode) {
      syncActiveThreadMarks(info, { skipMenu: glided });
    } else {
      if ($("#super-thread")?.querySelector?.(".in-active-thread")) {
        // Mobile bottom sheet covers #super-thread completely; only clear stale marks if resized from desktop.
        for (const n of $$("#super-thread .in-active-thread")) n.classList.remove("in-active-thread");
      }
      if (clearedTopicUnread) renderCalicoThreadsMenu(info, allEntries);
    }
    if (desktopMode && lockSnap && __S.view === "calico") {
      beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 240, skipInitialApply: glided });
    }
    if (willDesktopGlide && !glided && (initialSliceStart > 0 || initialSliceEnd < resolved.list.length)) {
      initialSliceStart = 0;
      initialSliceEnd = resolved.list.length;
      renderThreadDrawer({
        allEntries,
        info,
        focusMsgId,
        urgentTone: opts.urgentTone || "",
        instantFocus: true,
        deferFocus: true,
        scrollBottom: !focusMsgId && !hasRestore,
        restoreScrollTop: hasRestore ? opts.restoreScrollTop : undefined,
        sliceStart: 0,
        sliceEnd: resolved.list.length,
        force: false,
      });
      focusAlreadyAligned = false;
      if (__S.tdOpenFocus && __S.tdOpenFocus.seq === myOpenSeq) {
        __S.tdOpenFocus.aligned = false;
      }
    }
    if (!glided) {
      pendingPostGlideFocus = "";
      const runPostOpenFocus = () => {
        tdDrawer._scrollRAF = 0;
        if (myOpenSeq !== tdOpenSeq || !__S.activeThreadRoot || tdDrawer.hidden) return;
        if (focusMsgId && !hasRestore) {
          const curFocus = activeTdOpenFocus(__S.activeThreadRoot);
          if (!curFocus || curFocus.msgId !== focusMsgId) return;
          const sizeShifted = !!(tdBodyEl && curFocus.aligned && (tdBodyEl.scrollHeight !== curFocus.scrollHeight || tdBodyEl.clientHeight !== curFocus.clientHeight));
          const needScroll = !snapTopicScroll || !focusAlreadyAligned || !curFocus.aligned || sizeShifted;
          const ok = focusNodeInDrawer(focusMsgId, {
            instant: snapTopicScroll,
            skipScroll: !needScroll,
            scrollOnly: !!curFocus.pulsed,
            urgentTone: curFocus.urgentTone || opts.urgentTone || "",
          });
          if (ok) focusAlreadyAligned = true;
        } else if (hasRestore && tdBodyEl) {
          setTdScrollTop(opts.restoreScrollTop, 120);
        } else if (tdBodyEl) {
          setTdScrollTop(tdBodyEl.scrollHeight, 120);
        }
        scheduleTdAutoFillCheck(80);
      };
      if (typeof requestAnimationFrame === "function") {
        tdDrawer._scrollRAF = requestAnimationFrame(runPostOpenFocus);
      } else {
        runPostOpenFocus();
      }
    }
    if (initialSliceStart > 0 || initialSliceEnd < resolved.list.length) {
      tdColdSlice = { seq: myOpenSeq, start: initialSliceStart, end: initialSliceEnd, total: resolved.list.length };
      const mountNextChunk = () => {
        tdDrawer._fullRenderTimer = 0;
        if (!tdColdSlice || tdColdSlice.seq !== myOpenSeq || myOpenSeq !== tdOpenSeq || !__S.activeThreadRoot || tdDrawer.hidden || tdPageBusy) return;
        if (isLayoutGliding()) {
          tdDrawer._fullRenderTimer = setTimeout(mountNextChunk, 48);
          return;
        }
        const curEntries = allKnownEntries();
        const curInfo = computeReplyThreads(curEntries);
        const curPage = activeThreadTopic();
        const curTh = curPage?.has_older != null ? curInfo.allThreads.get(curPage.root_id) : resolveThread(curInfo, __S.activeThreadRoot, __S.activeThreadAnchor);
        if (!curTh) {
          cancelTdColdSlice();
          return;
        }
        if (curTh.list.length !== tdColdSlice.total) {
          cancelTdColdSlice();
          if (__S.tdOpenFocus && __S.tdOpenFocus.seq === myOpenSeq) {
            __S.tdOpenFocus.settleUntil = Math.max(__S.tdOpenFocus.settleUntil || 0, performance.now() + TD_OPEN_FOCUS_POST_LOAD_MS);
          }
          renderThreadDrawer({ allEntries: curEntries, info: curInfo, preserveAnchor: true, skipMeta: true, instantRefocus: true });
          return;
        }
        const stepSz = 4;
        if (tdColdSlice.end < curTh.list.length) {
          tdColdSlice.end = Math.min(curTh.list.length, tdColdSlice.end + stepSz);
        } else if (tdColdSlice.start > 0) {
          tdColdSlice.start = Math.max(0, tdColdSlice.start - stepSz);
        }
        const nextStart = tdColdSlice.start;
        const nextEnd = tdColdSlice.end;
        const finished = nextStart === 0 && nextEnd >= curTh.list.length;
        if (finished) {
          tdColdSlice = null;
          if (__S.tdOpenFocus && __S.tdOpenFocus.seq === myOpenSeq) {
            __S.tdOpenFocus.settleUntil = Math.max(__S.tdOpenFocus.settleUntil || 0, performance.now() + TD_OPEN_FOCUS_POST_LOAD_MS);
          }
        }
        renderThreadDrawer({
          allEntries: curEntries,
          info: curInfo,
          sliceStart: nextStart,
          sliceEnd: nextEnd,
          preserveAnchor: true,
          skipMeta: true,
          instantRefocus: true,
        });
        if (!finished && tdColdSlice && tdColdSlice.seq === myOpenSeq) {
          tdDrawer._fullRenderTimer = setTimeout(mountNextChunk, 48);
        } else if (finished) {
          scheduleTdAutoFillCheck(80);
        }
      };
      if (desktopMode && glided) {
        tdDrawer._postBackfill = mountNextChunk;
      } else {
        tdDrawer._fullRenderTimer = setTimeout(mountNextChunk, 290);
      }
    }
    const missingEntries = !!(needsPage || (__S.sup.earlier && entryIdNum(targetId) > 0) || resolved.missingRoot || resolved.entryIDs?.some((id) => !info.byId.has(id) && !isPendingChatDelete(id)));
    if (!opts._loaded && !resolved.paged && (missingEntries || resolved.workerLinksTrimmed)) {
      ensureThreadRootLoaded(__S.activeThreadRoot, false, resolved.latest?.id, {
        silent: !missingEntries,
        fromOpen: true,
        preserveFocusOnLoad: !!(focusMsgId && !hasRestore),
      });
    }
  }
  function closeThreadDrawer(opts = {}) {
    if (!tdDrawer) return;
    tdOpenSeq++;
    tdTopicRevisionReload = null;
    if (typeof __S.pendingTopicRenameAnchor !== "undefined") __S.pendingTopicRenameAnchor = null;
    const appEl = $("#app");
    const wasOpen = !!__S.activeThreadRoot || !tdDrawer.hidden;
    const hadThread = appEl.classList.contains("has-thread");
    const switching = !!opts.switching;
    const desktopMode = isDesktopDrawerViewport();
    const dismissAll = !!opts.dismissAll;
    if (!opts.immediate && !switching && !__S.activeThreadRoot && !hadThread && !tdDrawer.hidden && (tdDrawer.classList?.contains("is-closing") || tdDrawer.classList?.contains("is-sheet-closing"))) {
      return;
    }
    if (!switching && !opts.immediate && !dismissAll && !opts.skipReturnPop && __S.activeThreadRoot && __S.drawerReturnStack.length > 0) {
      if (popDrawerReturnStack()) return;
    }
    if (!switching && (dismissAll || opts.immediate)) {
      if (dismissAll) DrawerShell.clearNotesOverlay();
      clearDrawerReturnStack({ syncHistory: dismissAll });
    }
    const ae = document.activeElement;
    if (ae && tdDrawer.contains?.(ae) && typeof ae.blur === "function") ae.blur();
    const sc = desktopMode && wasOpen && !switching && __S.view === "calico" ? viewScroller("calico") : null;
    const mainPin = (!switching && hadThread) ? __S._threadMainPin : null;
    __S._threadMainPin = null;
    const closingW = _lastThreadW || __S._lastDrawerW || 432;
    const preM = desktopMode && !switching && hadThread
      ? captureDesktopDrawerMetrics(sc, { captureMine: true, anchorEntryId: mainPin?.entryId || "" })
      : null;
    const preSideW = preM ? preM.sideW : -1;
    const preGutter = preM ? preM.gutter : -1;
    const lockSnap = preM ? preM.lockSnap : (sc ? (__S.calicoLayoutLock?.snap || captureCalicoPos(sc)) : null);
    const startOffset = desktopMode && !switching && hadThread ? captureCalicoVisualShift(true, closingW, preSideW, preGutter) : 0;
    if (switching || opts.immediate) finishDrawerGlide(true);
    const dragMotion = tdDrawer._pendingDismissMotion || null;
    tdDrawer._pendingDismissMotion = null;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const desktopCloseAnim = !opts.immediate && !switching && !reduced && hadThread && desktopMode && !tdDrawer.hidden;
    const overlayCloseAnim = !opts.immediate && !switching && !reduced && !desktopMode && wasOpen && !tdDrawer.hidden;
    if (desktopCloseAnim && sc && mainColWidthChangesForDrawer(closingW, preSideW, preGutter)) {
      parkOffscreenSuperRows(sc);
    }
    clearTimeout(tdDrawer._markTimer);
    tdDrawer._markTimer = 0;
    cancelTdColdSlice();
    clearTdOpenFocus();
    tdWasAtBottom = false;
    if (tdDrawer._fullRenderRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdDrawer._fullRenderRAF);
    }
    tdDrawer._fullRenderRAF = 0;
    if (tdDrawer._scrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(tdDrawer._scrollRAF);
    }
    tdDrawer._scrollRAF = 0;
    clearTimeout(tdFocusTimer);
    tdFocusTimer = 0;
    tdFocusSeq++;
    tdSmoothScrolling = false;
    if (tdRenameState) cancelThreadTitleRename({ skipSync: true });
    hideTopicMergeBar("drawer");
    if (__S.activeThreadRoot) stashThreadReply();
    __S.activeThreadRoot = null;
    __S.activeThreadAnchor = "";
    stopRouterHealthTick();
    if (__S.view === "calico" && !document.hidden && (__S.superBusyShown?.health === "slow" || __S.superBusyShown?.health === "stuck")) {
      scheduleRouterHealthTick();
    }
    resetThreadPaging();
    __S.drawerReplyTarget = null;
    __S.drawerReplyExcerpt = "";
    __S.tdLastSig = "";
    tdWorkersSig = "";
    __S.tdLastCount = 0;
    tdRootLoadSeq++;
    tdLoadingRoot = false;
    tdLoadingRootFor = "";
    if (!overlayCloseAnim && !desktopCloseAnim && tdWorkersEl) { tdWorkersEl.hidden = true; tdWorkersEl.innerHTML = ""; }
    if (desktopCloseAnim) {
      resetDrawerMotion(tdDrawer);
      tdDrawer.style.setProperty("--drawer-close-w", closingW + "px");
      tdDrawer.classList.add("is-closing");
      if (appEl.classList.contains("thread-wide") || appEl.classList.contains("drawer-wide")) {
        tdDrawer.classList.add("is-closing-wide");
      }
    } else if (overlayCloseAnim) {
      resetDrawerMotion(tdDrawer, { keepWillChange: true });
      tdDrawer.classList.add("is-sheet-closing");
      promoteSheetWillChange(tdDrawer, "transform", 0);
    } else {
      resetDrawerMotion(tdDrawer);
    }
    if (tdScrim) {
      clearMobileSheetOpen(tdScrim);
      tdScrim.classList.remove("is-dragging", "is-scrim-closing", "is-drag-dismissing");
      clearSheetDismissMotion(tdScrim);
      tdScrim.style.opacity = "";
      if (overlayCloseAnim) {
        tdScrim.classList.add("is-scrim-closing");
        promoteSheetWillChange(tdScrim, "opacity", 0);
      } else clearSheetWillChange(tdScrim);
      if (desktopMode) tdScrim.hidden = true;
    }
    appEl.classList.remove("has-thread");
    appEl.classList.remove("thread-wide");
    if (!switching) syncAppDrawerClasses();
    else if (hadThread && desktopMode && __S.superWorkingTurnActive) scheduleSuperWorkingRotate();
    $("#v-calico")?.classList?.remove("is-main-focused");
    syncThreadWideUI();
    if (!switching) syncDrawerBackButtons();
    if (!switching) ensureDockedSidebarInteractive();
    if (!switching) syncNotebookVisibility({ immediate: !!opts.immediate, deferShift: desktopCloseAnim, fromDrawerClose: desktopCloseAnim, sideW: preSideW });
    tdDrawer.setAttribute("aria-hidden", "true");
    clearTimeout(tdHideTimer);
    tdHideTimer = 0;
    if (tdDrawer) tdDrawer._sdHideTimer = 0;
    const hideNow = () => {
      tdHideTimer = 0;
      if (tdDrawer) tdDrawer._sdHideTimer = 0;
      if (__S.activeThreadRoot || appEl.classList.contains("has-thread")) return;
      resetDrawerMotion(tdDrawer);
      tdDrawer.hidden = true;
      if ("inert" in tdDrawer) tdDrawer.inert = true;
      clearThreadDrawerDom();
      if (tdScrim) {
        tdScrim.classList.remove("is-dragging", "is-scrim-prep", "is-scrim-opening", "is-scrim-closing", "is-scrim-hold", "is-drag-dismissing");
        clearSheetDismissMotion(tdScrim);
        clearSheetWillChange(tdScrim);
        tdScrim.style.opacity = "";
        tdScrim.hidden = true;
      }
      if (!desktopMode && !switching) {
        reconcileMobileViewportAfterReturn();
        if (opts.rerender !== false && !flushPendingUnreadAnchor() && __S.unreadSepDirty && !__S.sessionUnreadMarkerId) {
          rerenderSuperKeepPos();
        }
      }
    };
    const postCloseSync = () => {
      if (__S.activeThreadRoot || appEl.classList.contains("has-thread")) return;
      if (wasOpen && !switching && opts.rerender !== false && __S.view === "calico") {
        syncActiveThreadMarks();
        if (hadThread && desktopMode) renderSuper();
      }
      if (mainPin?.wasStickyBottom && sc && __S.view === "calico" && !__S.anchorWin && isCalicoNearBottom(sc)) {
        ScrollController.setBottomStick(true);
      }
    };
    let glided = false;
    if (opts.immediate || switching || reduced) {
      hideNow();
    } else if (desktopCloseAnim) {
      const targetShift = __S.view === "calico" && $("#v-calico")?.classList?.contains("has-notes") && isWideNotesViewport()
        ? computeCalicoShiftPx(280, preSideW) : 0;
      glided = runDesktopDrawerGlide({
        kind: "close", drawerEl: tdDrawer, fromW: closingW, toW: 0, startOffset, targetShift, lockSnap,
        sideW: preSideW, gutter: preGutter, mineEls: preM?.mineEls || [],
        onDone: hideNow, onPostGlide: postCloseSync,
      });
      if (!glided) tdHideTimer = playDesktopDrawerClose(tdDrawer, hideNow);
    } else if (overlayCloseAnim) {
      tdHideTimer = playOverlaySheetClose(tdDrawer, tdScrim, hideNow, dragMotion);
    } else {
      hideNow();
    }
    if (!desktopMode && !switching) {
      if (isKbFlipActive()) clearKbFlip({ flushVH: true });
      reconcileMobileViewportAfterReturn();
    }
    if (desktopMode && lockSnap && __S.view === "calico") {
      beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 240, skipInitialApply: glided });
      if (!glided && mainPin?.wasStickyBottom && sc && !__S.anchorWin && isCalicoNearBottom(sc)) {
        ScrollController.setBottomStick(true);
      }
    }
    if (wasOpen && !switching && opts.rerender !== false && __S.view === "calico") {
      if (glided) {
        syncActiveThreadMarks(null, { skipMenu: true });
        if (thPopList) {
          for (const it of thPopList.querySelectorAll?.(".th-pop-item.active") || []) it.classList.remove("active");
        }
      } else {
        if (desktopMode || $("#super-thread")?.querySelector?.(".in-active-thread")) {
          syncActiveThreadMarks();
        }
        if (hadThread && desktopMode) {
          renderSuper();
        }
      }
    }
  }
  function locateFromDrawer(msgId) {
    if (!msgId) return;
    if (typeof flushParkedSuperRows === "function") flushParkedSuperRows();
    if (!isDesktopDrawerViewport() && __S.activeThreadRoot) closeThreadDrawer({ dismissAll: true });
    requestAnimationFrame(() => jumpToEntry(msgId));
  }

  if (tdDrawer) {
    const tdHandleBtn = $("#td-handle");
    const tdHeadEl = tdDrawer.querySelector(".td-head");
    tdWidenBtn?.addEventListener("click", (e) => {
      if (!isDesktopDrawerViewport() || !__S.activeThreadRoot) return;
      if (e?.detail > 0 && typeof tdWidenBtn.blur === "function") tdWidenBtn.blur();
      setThreadWide(!__S.threadWide, { fromToggle: true });
    });
    $("#v-calico")?.addEventListener("pointerdown", () => {
      if (isDesktopThreadSideBySide()) $("#v-calico")?.classList?.add("is-main-focused");
    });
    $("#v-calico")?.addEventListener("focusin", () => {
      if (isDesktopThreadSideBySide()) $("#v-calico")?.classList?.add("is-main-focused");
    });
    tdDrawer.addEventListener("pointerdown", () => {
      $("#v-calico")?.classList?.remove("is-main-focused");
    });
    tdDrawer.addEventListener("focusin", () => {
      $("#v-calico")?.classList?.remove("is-main-focused");
    });
    $("#v-calico")?.addEventListener("click", (e) => {
      if (!__S.activeThreadRoot || !__S.threadWide || !isDesktopDrawerViewport()) return;
      if (window.getSelection?.()?.toString()) return;
      if (e.target.closest?.("a, button, input, textarea, select, label, .composer, .d-head, .crew, .super-search, .pending-wrap, .msg, .event, .ask, .thumb")) return;
      setThreadWide(false);
    });
    let lastThreadResizeW = innerWidth;
    addEventListener("resize", () => {
      const wChanged = innerWidth !== lastThreadResizeW;
      lastThreadResizeW = innerWidth;
      if (!wChanged) return;
      finishDrawerGlide(true);
      if (__S.activeThreadRoot) applyThreadWidth();
      else syncThreadWideUI();
    }, { passive: true });
    tdCloseBtn?.addEventListener("click", () => closeThreadDrawer({ dismissAll: true }));
    tdScrim?.addEventListener("click", () => closeThreadDrawer({ dismissAll: true }));
    bindDrawerSheetDrag(
      tdDrawer,
      tdScrim,
      [tdHandleBtn, tdHeadEl],
      () => !!__S.activeThreadRoot && !isThreadTitleEditing(),
      () => {
        DrawerShell.clearNotesOverlay();
        closeThreadDrawer({ dismissAll: true });
      },
      { scrollAreas: [tdBodyEl] },
    );
    tdRenameBtn?.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      startThreadTitleRename();
    });
    const triggerDrawerTitleRename = (e) => {
      if (isThreadTitleEditing()) return;
      if (!tdTitleEl.classList?.contains?.("is-renameable")) return;
      const sel = typeof window.getSelection === "function" ? window.getSelection() : null;
      if (sel && !sel.isCollapsed && String(sel).trim().length > 0) return;
      e.preventDefault();
      startThreadTitleRename();
    };
    tdTitleEl?.addEventListener("click", triggerDrawerTitleRename);
    tdTitleEl?.addEventListener("dblclick", triggerDrawerTitleRename);
    if (tdRenameForm && tdTitleInput) {
      let tdComposing = false;
      tdTitleInput.addEventListener("compositionstart", () => { tdComposing = true; });
      tdTitleInput.addEventListener("compositionend", () => {
        tdComposing = false;
        if (tdRenameState) updateDrawerRenameFeedback(validateTopicRenameValue(tdTitleInput.value, tdRenameState.fromTopic));
      });
      tdTitleInput.addEventListener("input", () => {
        if (!tdRenameState) return;
        if (topicMergePending?.surface === "drawer") hideTopicMergeBar("drawer");
        updateDrawerRenameFeedback(validateTopicRenameValue(tdTitleInput.value, tdRenameState.fromTopic));
      });
      tdTitleInput.addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          e.stopPropagation();
          if (tdComposing || e.isComposing || e.keyCode === 229) return;
          if (!tdRenameState) return;
          submitTopicRename("drawer", { rootId: tdRenameState.rootId, fromTopic: tdRenameState.fromTopic }, tdTitleInput.value);
          return;
        }
        if (tdComposing || e.isComposing || e.keyCode === 229) return;
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          cancelThreadTitleRename({ restoreFocus: true });
        }
      });
      tdTitleInput.addEventListener("blur", () => {
        setTimeout(() => {
          if (!tdRenameState || topicRenameBusy) return;
          if (topicMergePending?.surface === "drawer") return;
          const ae = document.activeElement;
          if (ae && (tdRenameForm.contains?.(ae) || topicMergeHintEl?.contains?.(ae))) return;
          const curClean = cleanTopicSpacesJS(tdTitleInput.value);
          const from = tdRenameState.fromTopic || "";
          if (!curClean || (from && curClean === from)) {
            cancelThreadTitleRename();
            return;
          }
          submitTopicRename("drawer", { rootId: tdRenameState.rootId, fromTopic: from }, tdTitleInput.value, { fromBlur: true });
        }, 0);
      });
      tdRenameForm.addEventListener("submit", (e) => {
        e.preventDefault();
        e.stopPropagation();
        if (!tdRenameState) return;
        submitTopicRename("drawer", { rootId: tdRenameState.rootId, fromTopic: tdRenameState.fromTopic }, tdTitleInput.value);
      });
    }
    document.addEventListener("pointerdown", (e) => {
      if (!topicMergePending || topicRenameBusy) return;
      if (e.target?.closest?.(".topic-merge-hint, .td-rename-form, .th-inline-form")) return;
      if (topicMergePending.surface === "drawer") cancelThreadTitleRename();
      else cancelNotesTopicRename();
    }, true);
    tdWorkersEl?.addEventListener("click", (e) => {
      const a = e.target.closest("a.td-worker[data-td-worker]");
      if (!a || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
      if (__S.view !== "calico") return;
      e.preventDefault();
      const href = a.getAttribute?.("href") || "";
      const paneId = href.startsWith("#/p/") ? decodeURIComponent(href.slice(4)).trim() : "";
      const histId = href.startsWith("#/h/") ? decodeURIComponent(href.slice(4)).trim() : "";
      const ret = captureThreadReturnTo();
      openWorkerDrawer({ worker: a.dataset.tdWorker, paneId, histId, fromThreadRoot: __S.activeThreadRoot || "", ...(ret ? { returnTo: ret } : {}) });
    });
    tdLocateRootBtn?.addEventListener("click", () => {
      const info = computeReplyThreads(allKnownEntries());
      const th = resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
      const target = th?.root?.id || th?.list?.[0]?.id || "";
      if (target) locateFromDrawer(target);
    });
    tdTargetReset?.addEventListener("click", () => {
      __S.drawerReplyTarget = null;
      __S.drawerReplyExcerpt = "";
      const info = computeReplyThreads(allKnownEntries());
      const page = activeThreadTopic();
      const th = (page?.has_older != null && info.allThreads.get(page.root_id)) || resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
      if (th) updateThreadTargetBanner(th, info.byId);
      if (shouldAutoFocusInput()) tdInput?.focus({ preventScroll: true });
    });
    tdWorkingEl?.addEventListener("click", (e) => {
      const nudgeBtn = e.target?.closest?.("[data-router-nudge]");
      if (nudgeBtn) {
        e.preventDefault();
        e.stopPropagation();
        triggerRouterNudge();
        return;
      }
      const termLink = e.target?.closest?.("a[data-router-term]");
      if (termLink && !isDesktopDrawerViewport()) {
        closeThreadDrawer({ immediate: true, skipReturnPop: true });
      }
    });
    tdListEl?.addEventListener("click", (e) => {
      const tdDis = e.target.closest("[data-dismiss]");
      if (tdDis) { e.preventDefault(); e.stopPropagation(); dismissPending(tdDis.dataset.dismiss); return; }
      if (e.target.closest(".reply-ack[data-ack], .reply-ack-inline[data-ack], .reply-opt[data-opt], .rr-orig-opt[data-opt], [data-toggle-inline], [data-inline-send], [data-inline-attach], [data-inline-file-rm], [data-draft-img], [data-open-file], [data-superseded-goto]")) {
        handleQuickOptionClick(e, { scrollBottom: false, inDrawer: true });
        return;
      }
      const wkLink = e.target.closest('a[data-open-worker], a[href^="#/w/"], a[href^="#/p/"], a[href^="#/h/"]');
      if (wkLink && openWorkerFromLink(wkLink, e, __S.activeThreadRoot || "")) return;
      const pageBtn = e.target.closest("[data-td-page]");
      if (pageBtn) {
        e.preventDefault();
        if (pageBtn.dataset.tdPage === "initial") ensureThreadRootLoaded(__S.activeThreadRoot, true);
        else loadThreadPage(pageBtn.dataset.tdPage);
        return;
      }
      const loadBtn = e.target.closest("[data-td-load-older]");
      if (loadBtn) {
        e.preventDefault();
        ensureThreadRootLoaded(__S.activeThreadRoot, true);
        return;
      }
      const replyBtn = e.target.closest("[data-td-reply]");
      if (replyBtn) {
        e.preventDefault();
        const info = computeReplyThreads(allKnownEntries());
        const page = activeThreadTopic();
        const th = (page?.has_older != null && info.allThreads.get(page.root_id)) || resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
        if (!th) return;
        __S.drawerReplyTarget = replyBtn.dataset.tdReply;
        __S.drawerReplyExcerpt = "";
        updateThreadTargetBanner(th, info.byId);
        tdInput?.focus({ preventScroll: true });
        return;
      }
      const locBtn = e.target.closest("[data-td-locate]");
      if (locBtn) {
        e.preventDefault();
        locateFromDrawer(locBtn.dataset.tdLocate);
        return;
      }
      const jumpBtn = e.target.closest("[data-jump-drawer]");
      if (jumpBtn) {
        e.preventDefault();
        clearTdOpenFocus();
        focusNodeInDrawer(jumpBtn.dataset.jumpDrawer);
        return;
      }
      if (e.target.closest("a, button, input, textarea, select, label, form, .src-badge, .reply-inline, .decision-wrap, details, summary, .thumb, img, video, .att-video-card, .rv-card, .md-table-card, .mine-ack-pop, pre, code")) return;
      if (window.getSelection?.()?.toString()) return;
      const node = e.target.closest(".td-node[data-entry-id]");
      const eid = node?.dataset.entryId || "";
      if (eid) locateFromDrawer(eid);
    });
    tdListEl?.addEventListener("load", (e) => {
      if (e.target?.tagName !== "IMG" || !tdBodyEl) return;
      if (performance.now() < tdAutoStickUntil) {
        setTdScrollTop(tdBodyEl.scrollHeight, 120);
        return;
      }
      const openFocus = activeTdOpenFocus();
      if (openFocus && (!openFocus.aligned || tdBodyEl.scrollHeight !== openFocus.scrollHeight)) {
        focusNodeInDrawer(openFocus.msgId, {
          instant: true,
          scrollOnly: !!openFocus.pulsed || isLayoutGliding(),
          urgentTone: openFocus.urgentTone || "",
        });
      }
    }, true);
    if (tdBodyEl) {
      let tdPrevW = 0, tdPrevH = 0, tdGraceUntil = 0, tdTouchStartY = 0;
      const onTdUserInteract = () => {
        tdSmoothScrolling = false;
        clearTdOpenFocus();
        tdFocusSeq++;
        tdPageAutoFillCount = 0;
      };
      tdBodyEl.addEventListener("wheel", (e) => {
        onTdUserInteract();
        if (e.deltaY < 0) maybeAutoLoadThreadPage({ direction: "before" });
        else if (e.deltaY > 0) maybeAutoLoadThreadPage({ direction: "after" });
      }, { passive: true });
      tdBodyEl.addEventListener("touchstart", (e) => {
        tdTouchStartY = e.touches?.[0]?.clientY || 0;
        onTdUserInteract();
      }, { passive: true });
      tdBodyEl.addEventListener("touchmove", (e) => {
        const y = e.touches?.[0]?.clientY || 0;
        if (!tdTouchStartY || !y) return;
        if (y > tdTouchStartY + 12) maybeAutoLoadThreadPage({ direction: "before" });
        else if (y < tdTouchStartY - 12) maybeAutoLoadThreadPage({ direction: "after" });
      }, { passive: true });
      tdBodyEl.addEventListener("pointerdown", onTdUserInteract, { passive: true });
      tdBodyEl.addEventListener("keydown", (e) => {
        if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
        const tag = e.target?.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || e.target?.isContentEditable) return;
        if (e.key === "ArrowUp" || e.key === "PageUp" || e.key === "Home") {
          onTdUserInteract();
          maybeAutoLoadThreadPage({ direction: "before" });
        } else if (e.key === "ArrowDown" || e.key === "PageDown" || e.key === "End") {
          onTdUserInteract();
          maybeAutoLoadThreadPage({ direction: "after" });
        }
      });
      tdBodyEl.addEventListener("scroll", () => {
        const now = performance.now();
        if (tdSmoothScrolling || __S.tdOpenFocus?.scrolling) {
          markTdProgrammaticScroll(220, null);
        }
        const isProg = now < tdGraceUntil || tdSmoothScrolling || !!__S.tdOpenFocus?.scrolling
          || (now < tdProgScrollUntil && (tdLastProgTop === null || Math.abs((tdBodyEl.scrollTop || 0) - tdLastProgTop) <= 2));
        if (!isProg) clearTdOpenFocus();
        if (now < tdGraceUntil) return;
        const curTop = Math.max(0, tdBodyEl.scrollTop || 0);
        if (isProg) {
          tdLastScrollTop = curTop;
        } else {
          if (curTop < tdLastScrollTop - 1) tdScrollDir = -1;
          else if (curTop > tdLastScrollTop + 1) tdScrollDir = 1;
          tdLastScrollTop = curTop;
          tdPageAutoFillCount = 0;
          if (!tdPageScrollRAF) {
            const runAutoPage = () => {
              tdPageScrollRAF = 0;
              maybeAutoLoadThreadPage();
            };
            if (typeof requestAnimationFrame === "function") {
              let ranSync = false;
              const id = requestAnimationFrame(() => { ranSync = true; runAutoPage(); });
              if (!ranSync) tdPageScrollRAF = id;
            } else {
              runAutoPage();
            }
          }
        }
        syncTdBottomState();
        if (tdWasAtBottom && __S.activeThreadRoot && !document.hidden) {
          const curEntries = allKnownEntries();
          const curInfo = computeReplyThreads(curEntries);
          const curTh = curInfo.allThreads?.get(__S.activeThreadRoot);
          if (curTh && isTopicUnread(curTh)) markTopicRead(curTh, null, { entries: curEntries, threadInfo: curInfo });
        }
      }, { passive: true });
      if (typeof window !== "undefined" && "onscrollend" in window) {
        tdBodyEl.addEventListener("scrollend", () => {
          if (performance.now() < tdGraceUntil || tdSmoothScrolling || __S.tdOpenFocus?.scrolling) return;
          maybeAutoLoadThreadPage();
        }, { passive: true });
      }
      if (typeof ResizeObserver === "function") {
        new ResizeObserver(() => {
          if (isLayoutGliding() || !__S.activeThreadRoot || tdDrawer.hidden || tdBodyEl.clientHeight <= 0) return;
          const w = tdBodyEl.clientWidth, h = tdBodyEl.clientHeight;
          const firstMeasure = tdPrevW === 0 && tdPrevH === 0;
          const dimsChanged = w !== tdPrevW || h !== tdPrevH;
          tdPrevW = w; tdPrevH = h;
          const inlineFocus = getActiveInlineFocus();
          if (!firstMeasure && dimsChanged && inlineFocus && inlineFocus.inDrawer && inlineFocus.scroller === tdBodyEl) {
            tdGraceUntil = performance.now() + 180;
            ensureInlineCardVisible(tdBodyEl, inlineFocus.entryId, { inDrawer: true, instant: true });
            return;
          }
          const openFocus = activeTdOpenFocus();
          if (openFocus && (!openFocus.aligned || (!firstMeasure && dimsChanged))) {
            tdGraceUntil = performance.now() + 180;
            focusNodeInDrawer(openFocus.msgId, {
              instant: true,
              scrollOnly: !!openFocus.pulsed,
              urgentTone: openFocus.urgentTone || "",
            });
            return;
          }
          if (firstMeasure || !dimsChanged) return;
          if (tdWasAtBottom) {
            tdGraceUntil = performance.now() + 180;
            setTdScrollTop(tdBodyEl.scrollHeight, 180);
          }
        }).observe(tdBodyEl);
      }
    }
    if (tdComposer && tdInput) {
      tdComposerCtrl = bindComposer(tdComposer, tdInput, async (text, ctx) => {
        clearTdOpenFocus();
        __S.tdForceScroll = true;
        tdAutoStickUntil = performance.now() + 1200;
        const mainSc = __S.view === "calico" ? viewScroller("calico") : null;
        const commitRead = (!__S.anchorWin && isCalicoNearBottom(mainSc)) || computeUnreadInfo().count === 0;
        await sendSuper(text, ctx.targetRe, false, undefined, { scrollBottom: false, commitRead });
        if (tdBodyEl) requestAnimationFrame(() => { setTdScrollTop(tdBodyEl.scrollHeight, 120); });
      }, () => targetNow().machine, {
        scope: () => _tdDraftKey,
        fallbackToHubOnOffline: true,
        routerTyping: true,
        sendBtn: tdSendBtn,
        grow: growThreadInput,
        trim: true,
        syncSendBtn: syncThreadSendBtn,
        onDraftChange: (val) => {
          const draftKey = __S.activeThreadRoot || __S.tdDraftRoot;
          if (draftKey) setThreadDraft(draftKey, val);
        },
        onFilesChange: () => {
          if (!tdBodyEl || !tdDrawer || tdDrawer.hidden || !(tdBodyEl.clientHeight > 0)) return;
          if (activeTdOpenFocus()) return;
          if (tdBodyEl.scrollHeight - tdBodyEl.scrollTop - tdBodyEl.clientHeight <= AT_BOTTOM_PX + 24) {
            const seq = tdOpenSeq;
            requestAnimationFrame(() => {
              if (seq !== tdOpenSeq || !__S.activeThreadRoot || !tdDrawer || tdDrawer.hidden || activeTdOpenFocus()) return;
              setTdScrollTop(tdBodyEl.scrollHeight, 120);
            });
          }
        },
        beforeSend: () => {
          if (!__S.activeThreadRoot) return false;
          const info = computeReplyThreads(allKnownEntries());
          const page = activeThreadTopic();
          const th = page?.has_older != null ? info.allThreads.get(page.root_id) : resolveThread(info, __S.activeThreadRoot, __S.activeThreadAnchor);
          if (!th) return false;
          const realLatest = (th.latest?.id && info.byId.get(th.latest.id)) || (th.latest?.id ? th.latest : null);
          const fallbackLatest = realLatest || [...th.list].reverse().find((x) => x.id);
          const targetMsg = (__S.drawerReplyTarget && info.byId.get(__S.drawerReplyTarget)?.id)
            ? info.byId.get(__S.drawerReplyTarget)
            : fallbackLatest;
          if (!targetMsg?.id) return false;
          if (__S.replyTo?.mode === "supplement" && (__S.replyTo.entry === targetMsg.id || isSuperComposerEmpty())) setReply(null);
          const excerpt = cleanSelectionQuoteText(__S.drawerReplyExcerpt);
          const tdTopic = cleanTopicText(th.topic || resolveQuoteEntryTopic(targetMsg));
          const ctx = {
            targetRe: {
              entry: targetMsg.id,
              // Wire value, not the nickname: the hub matches re.who === "Calico".
              who: targetMsg.role === "user" ? tx("common.you", "你") : "Calico",
              text: excerpt || targetMsg.text,
              ...(excerpt ? { excerpt: true } : {}),
              ...(tdTopic ? { topic: tdTopic } : {}),
            },
            reply: { target: __S.drawerReplyTarget, excerpt: __S.drawerReplyExcerpt },
          };
          __S.drawerReplyTarget = null;
          __S.drawerReplyExcerpt = "";
          return ctx;
        },
        onParkedDraft: storeThreadDraft,
        onError: (ctx, key) => {
          if (__S.activeThreadRoot && key === _tdDraftKey) {
            __S.drawerReplyTarget = ctx.reply.target;
            __S.drawerReplyExcerpt = ctx.reply.excerpt;
          } else _tdReplies.set(key, ctx.reply); // sent from a topic left since
          if (__S.activeThreadRoot) syncThreadDrawer();
        },
      });
    }
    tdGripEl?.addEventListener("pointerdown", (e) => {
      if (!isDesktopDrawerViewport()) return;
      e.preventDefault();
      finishDrawerGlide(true);
      const grip = e.currentTarget;
      grip.setPointerCapture(e.pointerId);
      document.body.classList.add("dragging");
      const sc = __S.view === "calico" ? viewScroller("calico") : null;
      const dragSnap = sc ? captureCalicoPos(sc) : null;
      const max = threadDragMax();
      const startX = e.clientX;
      let moved = false;
      const move = (ev) => {
        if (!moved && Math.abs(ev.clientX - startX) < 2) return;
        moved = true;
        const nextW = Math.max(360, Math.min(Math.round(innerWidth - ev.clientX), max));
        setThreadW(nextW);
        if (dragSnap && sc && __S.view === "calico") applyCalicoPos(sc, dragSnap);
      };
      let ended = false;
      const up = () => {
        if (ended) return;
        ended = true;
        grip.removeEventListener("pointermove", move);
        grip.removeEventListener("pointerup", up);
        grip.removeEventListener("pointercancel", up);
        grip.removeEventListener("lostpointercapture", up);
        document.body.classList.remove("dragging");
        if (moved) {
          const finalW = _lastThreadW || parseInt(getComputedStyle(tdDrawer).getPropertyValue("--thread-w")) || drawerDefaultW();
          if (finalW >= drawerGripWideCut()) {
            setUnifiedDrawerWide(true);
          } else {
            setUnifiedDrawerWide(false);
            store.set("drawerW", finalW);
          }
          syncThreadWideUI();
        }
        if (dragSnap && sc && __S.view === "calico") applyCalicoPos(sc, dragSnap);
      };
      grip.addEventListener("pointermove", move);
      grip.addEventListener("pointerup", up, { once: true });
      grip.addEventListener("pointercancel", up, { once: true });
      grip.addEventListener("lostpointercapture", up, { once: true });
    });
    document.addEventListener("keydown", (e) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (e.isComposing || e.keyCode === 229) return;
      if (__S.superSearchOpen || document.querySelector("dialog[open]") || __S.pickOpen || __S.dirCtx) return;
      // Yield Escape to topmost sibling drawers (worker terminal or file preview).
      const workerOpen = !!(typeof __S.activeWorkerKey !== "undefined" && __S.activeWorkerKey && !$("#worker-drawer")?.hidden);
      const fileOpen = !!$("#app")?.classList?.contains?.("has-file");
      if (workerOpen || fileOpen) return;
      if (topicMergePending) {
        e.preventDefault();
        dismissTopicMergeBar({ restoreFocus: true });
        return;
      }
      if (isThreadTitleEditing()) {
        e.preventDefault();
        cancelThreadTitleRename({ restoreFocus: true });
        return;
      }
      if (__S.nbRenameState) {
        e.preventDefault();
        cancelNotesTopicRename({ restoreFocus: true });
        return;
      }
      if (!__S.activeThreadRoot || tdDrawer.hidden) return;
      e.preventDefault();
      closeThreadDrawer({ dismissAll: true });
    });
    syncThreadComposerHint();
    syncThreadSendBtn();
  }

