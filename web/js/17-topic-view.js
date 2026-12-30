  // ───────────────────────────── A topic shown in place of the main chat, and the bar that switches between them
  // activeThreadRoot is the topic shown, null the main chat. #super-thread draws either: renderSuper takes a topic's
  // messages from resolveFilteredSuperEntries. A topic not on the page yet is fetched first, the old view staying until
  // its messages are here (pendingTopicSwitch); tdOpenSeq tells an answer that comes too late.
  const [tsbEl, tcTrackEl, tcThumbEl, tcMainBtn, tcTodayBtn, tcMainSep, tcRecentSep, tsbRenameForm, tsbTitleInput, tsbRenameErrEl, tcCtxMenu, tcCtxList, tcCtxPinBtn, tcCtxRenameBtn, tcCtxSep, tcCtxCloseBtn] = [
    "topic-crumb", "tc-track", "tc-thumb", "tc-main-btn", "tc-today-btn", "tc-main-sep", "tc-recent-sep", "tsb-rename-form", "tsb-title-input", "tsb-rename-err", "tc-ctx-menu", "tc-ctx-list", "tc-ctx-pin", "tc-ctx-rename", "tc-ctx-sep", "tc-ctx-close",
  ].map((id) => $("#" + id));
  const TOPBAR_MAX_PINS = 4, TOPIC_RENAME_MAX_RUNES = 40, TD_AUTO_PAGE_COOLDOWN_MS = 350, TOPIC_SLICE_LRU_MAX = 8;
  const TOPIC_PENDING_SOFT_MS = 150, TOPIC_INIT_TAIL = 20, TOPIC_TAIL_STEP = 20;
  var _threadTopicDetail = null; // { revision, topic }: the pages of the shown topic the Hub answered, its messages in tdEntries
  var _topicFilterFallbackTopic = ""; // the shown topic's title as it was opened, while its thread isn't known
  var _topicFilterSavedMainPos = null, _topicSavedAnchorWin = null; // where the main chat was left
  var tdOpenSeq = 0, tdLoadingRoot = false, tdPageBusy = "", tdPageError = "", tdPageNoProgress = "", tdPageLastTriggerAt = 0;
  var _tdLoadLock = { rootSeq: 0, rootTriedKey: "", pageSeq: 0 }; // the tdOpenSeq each load in flight belongs to
  var tdTopicRevisionReload = null, tdTopicRevisionReloadGen = 0, pendingTopicSwitch = null;
  var _topicHiddenHead = 0; // earlier messages in memory not drawn yet; -1 until the first draw counts them
  var _topicSliceLRU = new Map(), _topicScrollPos = new Map(), _topicFilterHashSynced = false;
  var tsbRenameState = null, topicMergePending = null, topicMergeHintEl = null, topicRenameBusy = false, topicCloseBusy = false;
  var _stageRenameGen = 0, _notesRenameGen = 0, _tsbUiSig = "", _deferredMenuTimer = 0, _nbLoadingActive = false;
  const focusNS = (el) => el?.focus?.({ preventScroll: true });
  const stopEv = (e) => { e.preventDefault(); e.stopPropagation(); };
  const isEntryId = (id) => /^e\d+$/.test(id || "");
  const topicDisp = (v) => cleanTopicText(extractPinnedTopicDisplay(v));

  // ── Drafts: the main chat and every topic keep their own unsent text, files and message replied to.
  // A topic's draft goes by its title, an untitled thread's by its first message. Text and files are the composer's
  // (bindComposer's scopes), the message replied to is here, and the text is in storage too, for a reload.
  // _tdDraftRoots keeps a message of each draft's thread: once that message is in a thread of another title or first
  // message (renamed or merged, here or in another tab, or older messages loaded), the draft follows it.
  // ponytail: a topic has one stored draft, the last tab to write it wins; a draft per tab if two on one topic matter.
  const _tdReplies = new Map(); // key -> replyTo
  const _tdDraftRoots = new Map(); // key -> message ID; those with text are stored along with it
  // Read anew each time: other tabs keep theirs in the same place.
  function getThreadDraftMap() {
    return readDraftMapFromStore("draft.threads");
  }
  const topicDraftKeyOf = (th) => { const k = normalizeTopicKey(th.topic); return k ? "#" + k : th.rootId; };
  function storeSuperDraft(key, text) {
    if (key === MAIN_DRAFT) { setMainComposerDraft(text); return; }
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
  function keepSuperReply(key, re) {
    if (re) _tdReplies.set(key, re);
    else _tdReplies.delete(key);
  }
  // Stored with the text too, so that a reload finds the draft's thread.
  function setDraftRoot(key, id) {
    if (!id || _tdDraftRoots.get(key) === id) return;
    _tdDraftRoots.set(key, id);
    storeSuperDraft(key, getThreadDraftMap().get(key));
  }
  function hasParkedReply() { return [..._tdReplies.keys()].some((k) => k !== superDraftKey); } // in a view not shown now
  // A draft goes by another key from now on, along with any already there.
  function moveThreadDraft(from, to) {
    if (!from || !to || from === to) return;
    const map = getThreadDraftMap(), text = map.has(from) || superComposerCtrl.hasDraft(from), own = superComposerCtrl.textOf(from);
    for (const key of [to, from]) { // text in storage alone, since a reload
      let kept = key === MAIN_DRAFT ? getMainComposerDraft() : map.get(key);
      if (key === to && own && kept) { // another window may have moved the same one already
        if (kept === own.slice(0, 32768)) continue;
        if (kept.endsWith("\n" + own)) kept = kept.slice(0, -own.length - 1);
        else if (kept.startsWith(own + "\n")) kept = kept.slice(own.length + 1); // it had it parked
      }
      if (kept && !superComposerCtrl.hasDraft(key)) superComposerCtrl.putBack(key, kept);
    }
    for (const m of [_tdReplies, _tdDraftRoots]) {
      if (m.has(from) && !m.has(to)) m.set(to, m.get(from));
      m.delete(from);
    }
    if (superDraftKey === from) superDraftKey = to;
    superComposerCtrl.rekey(from, to);
    if (!text) return; // another tab may have stored a newer one under either
    if (superDraftKey === to) storeSuperDraft(to, superInputEl()?.value);
    storeSuperDraft(from, "");
  }
  // key's topic is gone: what was written for it goes to the view shown now, or to key to, not out of reach.
  function takeInGoneDraft(key, to = superDraftKey) {
    if (key === to) return;
    _tdReplies.delete(key);
    _tdDraftRoots.delete(key);
    moveThreadDraft(key, to);
  }
  // Shows the draft of topic th, or the main chat's for null, the one left kept as it was. For the topic already shown
  // it only follows a title or a first message that changed.
  function showSuperDraft(th, info) {
    if (replyTo?.mode === "supplement") cancelComposerReplyTarget(); // that text is a note for its card, kept there
    if (th) {
      for (const [k, id] of readDraftMapFromStore("draft.threads.roots")) {
        if (!superComposerCtrl.hasDraft(k)) _tdDraftRoots.set(k, id); // stored by another tab since, or before a reload
      }
      const moves = [];
      for (const [k, id] of _tdDraftRoots) {
        const now = id === th.rootId ? th : info.allThreads.get(info.allMsgToRoot.get(id));
        if (now && topicDraftKeyOf(now) !== k) moves.push([k, topicDraftKeyOf(now)]);
      }
      for (const [k] of moves) moveThreadDraft(k, "~" + k); // all off their keys first: one may go where another was
      for (const [k, to] of moves) moveThreadDraft("~" + k, to);
    }
    const key = th ? topicDraftKeyOf(th) : MAIN_DRAFT;
    if (th) {
      setDraftRoot(key, th.rootId);
      moveThreadDraft(th.rootId, key); // kept by its first message before drafts went by title
    }
    if (key === superDraftKey) return;
    keepSuperReply(superDraftKey, replyTo);
    superDraftKey = key;
    const r = _tdReplies.get(key); // its message may be on a page not loaded now; one deleted is gone from here (reconcileTopicView)
    const e = r && !isPendingChatDelete(r.entry) ? info?.byId.get(r.entry) || findChatEntryById(r.entry) || { id: r.entry, role: r.who === "Calico" ? "calico" : "user", text: r.text } : null;
    setReply(e, e ? { focus: false, mode: r.mode, topic: r.topic, ...(r.excerpt ? { excerptText: r.text } : {}) } : {});
    superComposerCtrl.syncScope();
    const inp = superInputEl(), saved = th ? getThreadDraftMap().get(key) : getMainComposerDraft();
    if (inp && !inp.value && saved) { inp.value = saved; $("#super-composer")?._syncComposerUI?.(); }
  }
  // The thread the composer writes to, null for the main chat. A topic on its way counts as soon as it is chosen: what
  // is typed until it is here is meant for it.
  function composerThread(info) {
    const sw = pendingTopicSwitch;
    if (sw) return (sw.rootId && resolveThread(info, sw.rootId, sw.rootId)) || { rootId: sw.rootId, topic: sw.fallbackTopic };
    return activeThreadRoot ? resolveActiveTopicThread(info) || { rootId: activeThreadRoot, topic: _topicFilterFallbackTopic } : null;
  }
  // What a message typed in a topic goes to, unless it quotes one: the topic's last message. Not a card still waiting for
  // an answer, which only a quote or a pick answers: then the topic's title alone, or an untitled thread's message before it.
  // A topic still on its way goes by its title, or its first message.
  function getActiveTopicSendContext() {
    if (pendingTopicSwitch) {
      const to = composerThread(computeReplyThreads(allKnownEntries())), topic = cleanTopicText(to.topic), id = !topic && isEntryId(to.rootId) ? to.rootId : "";
      return { topic, re: id ? { entry: id, who: "Calico", text: "" } : null, replyTo: id };
    }
    if (!activeThreadRoot) return null;
    const { th, entries } = resolveFilteredSuperEntries(allKnownEntries(), null, { full: true });
    const topic = cleanTopicText(th?.topic || _topicFilterFallbackTopic);
    const cards = activeCardPendingIdSet(), msgs = entries.filter((m) => m.id && m.role !== "event").reverse();
    if (th?.hasNewer && isEntryId(th.latest?.id) && !isPendingChatDelete(th.latest.id)) msgs.unshift(th.latest); // on a page not loaded
    const target = topic && cards.has(msgs[0]?.id) ? null : msgs.find((m) => !cards.has(m.id))
      || (isEntryId(th?.latest?.id) && !isPendingChatDelete(th.latest.id) ? th.latest : isEntryId(activeThreadRoot) ? { id: activeThreadRoot, role: "calico", text: "" } : null);
    // Wire value, not the nickname: the Hub matches re.who === "Calico".
    const re = target?.id ? { entry: target.id, who: target.role === "user" ? tx("common.you", "你") : "Calico", text: target.text || "", ...(topic ? { topic } : {}) } : null;
    return { topic, re, replyTo: target?.id || "" };
  }

  // ── Topics opened lately, their messages kept, so going back to one needs no request.
  function clearTopicSliceLRU() { _topicSliceLRU.clear(); }
  function tsLRUDel(rootId = "", topicKey = "") {
    const tk = normalizeTopicKey(topicKey);
    for (const [k, r] of [..._topicSliceLRU]) if ((rootId && k === rootId) || (tk && r.topicKey === tk)) _topicSliceLRU.delete(k);
  }
  function patchTopicSliceLRUEntry(id, patch) {
    for (const r of _topicSliceLRU.values()) {
      const i = r.entries.findIndex((e) => e?.id === id);
      if (i >= 0) { r.entries = r.entries.slice(); r.entries[i] = { ...r.entries[i], ...patch }; }
    }
  }
  function tsLRUSave(detail, entries) {
    const t = detail?.topic;
    if (!t?.root_id || !entries?.length) return;
    _topicSliceLRU.delete(t.root_id);
    _topicSliceLRU.set(t.root_id, { rootId: t.root_id, topicKey: normalizeTopicKey(t.topic || ""), revision: detail.revision, topic: { ...t }, entries: entries.slice() });
    while (_topicSliceLRU.size > TOPIC_SLICE_LRU_MAX) _topicSliceLRU.delete(_topicSliceLRU.keys().next().value);
  }
  function tsLRUSaveActive() {
    const t = activeThreadTopic();
    if (!t?.root_id) return;
    const ids = new Set(t.entry_ids || []), m = new Map();
    for (const e of [...tdEntries, ...(sup.entries || [])]) if (e?.id && (!ids.size || ids.has(e.id)) && !m.has(e.id)) m.set(e.id, e);
    tsLRUSave(_threadTopicDetail, [...m.values()]);
  }
  function tsLRUGet(rootId, fallbackTopic = "", focusMsgId = "") {
    if (!_topicSliceLRU.size) return null;
    const tk = normalizeTopicKey(fallbackTopic);
    const rec = (rootId && _topicSliceLRU.get(rootId)) || (tk && [..._topicSliceLRU.values()].find((r) => r.topicKey === tk)) || null;
    if (!rec) return null;
    if (rec.revision !== (sup.chat_revision || 0)) { _topicSliceLRU.delete(rec.rootId); return null; }
    const supById = new Map((sup.entries || []).map((e) => [e?.id, e]));
    if (isEntryId(focusMsgId) && !supById.has(focusMsgId) && !rec.entries.some((e) => e?.id === focusMsgId)) return null;
    const live = (sup.topics || []).find((t) => t && (t.root_id === rec.rootId || (rec.topicKey && normalizeTopicKey(t.topic) === rec.topicKey)))
      || (sup.threads || []).find((t) => t?.root_id === rec.rootId);
    // Messages since then have to be on the page, with no gap before them.
    if (live?.latest_id && entryIdNum(live.latest_id) > entryIdNum(rec.topic.latest_id)
      && !(live.entry_ids?.includes(rec.topic.latest_id) && live.entry_ids.includes(live.latest_id) && (!sup.earlier || supById.has(rec.topic.latest_id))
        && live.entry_ids.every((id) => entryIdNum(id) <= entryIdNum(rec.topic.latest_id) || supById.has(id)))) return null;
    _topicSliceLRU.delete(rec.rootId);
    _topicSliceLRU.set(rec.rootId, rec);
    return rec;
  }

  // ── The shown topic's pages
  function isTopicShown(th) {
    if (!activeThreadRoot || !th) return false;
    return th.rootId === activeThreadRoot || (!isEntryId(activeThreadRoot) && normalizeTopicKey(th.topic) === normalizeTopicKey(activeThreadRoot.slice(6)));
  }
  function activeThreadTopic() {
    return _threadTopicDetail && _threadTopicDetail.revision === (sup.chat_revision || 0) ? _threadTopicDetail.topic : null;
  }
  function resetTopicPaging() {
    _threadTopicDetail = null;
    tdLoadingRoot = false;
    tdPageBusy = tdPageError = tdPageNoProgress = "";
    _tdLoadLock = { rootSeq: 0, rootTriedKey: "", pageSeq: 0 };
    tdPageLastTriggerAt = 0;
  }
  // Loads begun before the last switch hold nothing up. Returns whether something shown changed.
  function releaseStaleTopicLoadLocks(opts = null) {
    let changed = false;
    if (tdLoadingRoot && _tdLoadLock.rootSeq !== tdOpenSeq) {
      tdLoadingRoot = false;
      _tdLoadLock.rootSeq = 0;
      tdRootFetchTried.delete(_tdLoadLock.rootTriedKey);
      _tdLoadLock.rootTriedKey = "";
      changed = true;
      if (opts?.restoreError && activeThreadRoot && !activeThreadTopic() && !tdPageError && hasTopicSliceMissing(resolveActiveTopicThread())) tdPageError = "before";
    }
    if (tdPageBusy && _tdLoadLock.pageSeq !== tdOpenSeq) {
      tdPageBusy = "";
      _tdLoadLock.pageSeq = 0;
      changed = true;
    }
    return changed;
  }
  function resolveActiveTopicThread(knownInfo = null) {
    return activeThreadRoot ? (resolveThread(knownInfo || computeReplyThreads(allKnownEntries()), activeThreadRoot, activeThreadAnchor || activeThreadRoot) || null) : null;
  }
  function mergeThreadPage(prev, res, dir) {
    const t = res.topic;
    if (res.has_older == null) return t;
    const ids = [...new Set([...(prev?.entry_ids || []), ...(t.entry_ids || [])])].sort((a, b) => entryIdNum(a) - entryIdNum(b));
    // An event may have overtaken the answer.
    const newer = entryIdNum(prev?.latest_id) > entryIdNum(t.latest_id) ? prev : t;
    const progress = t.progress || prev?.progress, artifacts = res.artifacts || prev?.artifacts;
    return {
      ...newer, entry_ids: ids,
      parent_ids: { ...prev?.parent_ids, ...t.parent_ids },
      worker_reports: { ...prev?.worker_reports, ...t.worker_reports },
      ...(progress ? { progress } : {}),
      ...(Array.isArray(artifacts) ? { artifacts } : {}),
      has_older: dir === "after" ? prev.has_older : res.has_older,
      has_newer: (dir === "before" ? prev.has_newer : res.has_newer) || (ids.length > 0 && !!newer.latest_id && ids.at(-1) !== newer.latest_id),
    };
  }
  // Takes the topic's new messages from the live snapshot, when it has them all; else the page says there are later ones.
  function syncThreadTopicTail() {
    const topic = activeThreadTopic();
    if (topic?.has_newer == null) return false;
    const key = normalizeTopicKey(topic.topic), last = entryIdNum(topic.latest_id);
    const match = (t) => key && t.topic ? normalizeTopicKey(t.topic) === key : (t.root_id === topic.root_id || t.entry_ids?.includes(topic.latest_id));
    const live = sup.topics?.find(match) || sup.threads?.find(match);
    if (!live || entryIdNum(live.latest_id) <= last) return false;
    const byId = new Map((sup.entries || []).map((e) => [e.id, e]));
    if (!isEntryId(topic.root_id) && !topic.entry_ids?.length && !last) return adoptFirstTopicMessages(topic, live, byId);
    const next = {
      ...topic, latest_id: live.latest_id, latest_at: live.latest_at, latest_role: live.latest_role,
      ...(live.preview ? { preview: live.preview } : {}), has_newer: true,
    };
    const liveIds = live.entry_ids || [], lastIdx = liveIds.indexOf(topic.latest_id);
    const ids = liveIds.includes(live.latest_id) ? [...new Set(liveIds)].filter((id) => entryIdNum(id) > last).sort((a, b) => entryIdNum(a) - entryIdNum(b)) : [];
    const allInSup = ids.length > 0 && ids.every((id) => byId.has(id));
    // A message just sent from here is the next one, even when the snapshot no longer reaches back to the last.
    const bridged = !topic.has_newer && allInSup && ((lastIdx >= 0 && (ids.length === 1 || lastIdx >= 2)) || ids.every((id) => promotedPendingKeys.has(id)));
    if (topic.totalUnknown || !ids.length || !((lastIdx >= 0 && (!sup.earlier || byId.has(topic.latest_id))) || bridged)) {
      _threadTopicDetail = { ..._threadTopicDetail, topic: { ...next, totalUnknown: true } };
      return true;
    }
    next.total_count += ids.length;
    next.reply_count = next.total_count - 1;
    if (!topic.has_newer && allInSup) {
      Object.assign(next, { has_newer: false, entry_ids: (topic.entry_ids || []).concat(ids), parent_ids: { ...topic.parent_ids, ...live.parent_ids }, worker_reports: { ...topic.worker_reports, ...live.worker_reports } });
      mergeTdEntries(ids.map((id) => byId.get(id)), next.entry_ids);
    }
    _threadTopicDetail = { ..._threadTopicDetail, topic: next };
    return true;
  }
  // A topic of workers alone has no message to go by, so it is shown under "topic:<title>"; its first messages give it one.
  function adoptFirstTopicMessages(topic, live, byId) {
    const prevRoot = topic.root_id, liveRoot = isEntryId(live.root_id) ? live.root_id : "";
    const ids = [...new Set(live.entry_ids?.length ? live.entry_ids : [live.root_id, live.latest_id])].filter(isEntryId).sort((a, b) => entryIdNum(a) - entryIdNum(b));
    const whole = ids.includes(live.latest_id) && ids.every((id) => byId.has(id)), total = Math.max(ids.length, live.total_count || 0);
    const next = {
      ...topic, ...live, root_id: liveRoot || (whole ? ids[0] : prevRoot),
      workers: [...new Set([...(topic.workers || []), ...(live.workers || [])])],
      worker_links: { ...topic.worker_links, ...live.worker_links },
      entry_ids: whole ? ids : [], total_count: total, reply_count: Math.max(0, total - 1),
      has_older: whole && !!(live.missing_root || total > ids.length || (liveRoot && !ids.includes(liveRoot))),
      has_newer: false, totalUnknown: !whole,
    };
    _threadTopicDetail = { ..._threadTopicDetail, topic: next };
    if (whole) { mergeTdEntries(ids.map((id) => byId.get(id)), ids); tdPageError = tdPageNoProgress = ""; }
    if (next.root_id === prevRoot) return true;
    tsLRUDel(prevRoot, topic.topic);
    if (activeThreadRoot !== prevRoot) return true;
    activeThreadRoot = next.root_id;
    migrateLastUnpinnedTopicRoot(prevRoot, next.root_id, next.topic);
    if (!isEntryId(activeThreadAnchor)) activeThreadAnchor = next.latest_id;
    if (next.topic) _topicFilterFallbackTopic = cleanTopicText(next.topic);
    syncTopicFilterHash(next.root_id);
    _tsbUiSig = "";
    _lastMarkedRoot = null;
    if (tsbRenameState?.rootId === prevRoot) tsbRenameState.rootId = next.root_id;
    for (const [k, id] of [..._tdDraftRoots]) if (id === prevRoot) setDraftRoot(k, next.root_id);
    const pos = _topicScrollPos.get(prevRoot);
    if (pos) { _topicScrollPos.delete(prevRoot); _topicScrollPos.set(next.root_id, { ...pos, rootId: next.root_id }); }
    for (const k of [...tdRootFetchTried]) if (k.startsWith(prevRoot + "|")) tdRootFetchTried.delete(k);
    return true;
  }
  function applyFetchedTopicResult(fetched) {
    if (!fetched?.topic?.root_id) return null;
    const { revision, topic, entries } = fetched, prevRoot = _threadTopicDetail?.topic?.root_id || "";
    if (prevRoot && prevRoot !== topic.root_id) {
      tsLRUSaveActive();
      tdEntries = [];
    }
    if ([prevRoot, activeThreadRoot].some((r) => r && r !== topic.root_id)) tdRootFetchTried.clear();
    mergeTdEntries(entries, topic.entry_ids);
    _threadTopicDetail = { revision, topic };
    const mt = !topic.worker_links_trimmed && sup.topics?.find((t) => t?.root_id === topic.root_id);
    if (mt?.worker_links_trimmed) {
      guessSuperRow("topics", mt, { worker_links: { ...topic.worker_links, ...mt.worker_links }, workers: [...new Set([...(topic.workers || []), ...(mt.workers || [])])], worker_links_trimmed: false });
    }
    syncThreadTopicTail();
    const cur = activeThreadTopic();
    if (cur) tsLRUSave({ revision, topic: cur }, tdEntries);
    return cur;
  }
  async function fetchThreadTopic(key, value, stillCurrent, direction = "", fetchOpts = null) {
    if (!value || (key === "entry" && !isEntryId(value))) return null;
    const revision = sup.chat_revision || 0, ids = activeThreadTopic()?.entry_ids;
    const cursor = direction === "before" ? ids?.[0] : ids?.at(-1);
    if (direction && !isEntryId(cursor)) return null;
    const page = direction ? `&${direction}=${encodeURIComponent(cursor)}` : fetchOpts?.tail ? "&tail=1" : "";
    const result = await api(`/api/super/topics/view?${key}=${encodeURIComponent(value)}${page}`);
    if (!stillCurrent() || revision !== (sup.chat_revision || 0) || !result?.topic?.root_id) return null;
    const fetched = { revision, topic: mergeThreadPage(direction ? activeThreadTopic() : null, result, direction), entries: result.entries || [] };
    if (!fetchOpts?.stageOnly) return applyFetchedTopicResult(fetched);
    ingestEntryFileMeta(fetched.entries);
    return fetched;
  }
  async function loadThreadPage(dir, opts = {}) {
    if (pendingTopicSwitch) return false;
    const topic = activeThreadTopic(), hasDir = (t) => !!(dir === "before" ? t?.has_older : t?.has_newer);
    if (!opts.auto && dir === "before" && !topic && activeThreadRoot && !tdPageBusy && !tdLoadingRoot) {
      tdPageError = "";
      return ensureTopicSliceLoaded(activeThreadRoot, "", activeThreadAnchor || activeThreadRoot, tdOpenSeq, { defaultBottom: true, forceFetch: true });
    }
    if (tdPageBusy || !hasDir(topic) || (opts.auto && (tdPageError === dir || tdPageNoProgress === dir))) return false;
    const seq = tdOpenSeq, startRoot = activeThreadRoot, cur = () => seq === tdOpenSeq && activeThreadRoot === startRoot && !pendingTopicSwitch;
    const edge = (t) => dir === "before" ? t?.entry_ids?.[0] : t?.entry_ids?.at(-1);
    const prevLen = topic.entry_ids?.length || 0, prevEdge = edge(topic);
    const target = [topic.entry_ids?.includes(activeThreadAnchor) ? activeThreadAnchor : "", topic.entry_ids?.[0], activeThreadRoot].find(isEntryId) || "";
    if (!isEntryId(prevEdge) || !target) {
      return isEntryId(topic.latest_id) && !tdLoadingRoot && ensureTopicSliceLoaded(activeThreadRoot, "", topic.latest_id, tdOpenSeq, { defaultBottom: true, forceFetch: !opts.auto });
    }
    if (opts.auto) tdPageLastTriggerAt = performance.now();
    else if (tdPageNoProgress === dir) tdPageNoProgress = "";
    const sc = view === "calico" ? viewScroller("calico") : null, snap = sc ? captureCalicoPos(sc) : null;
    tdPageBusy = dir;
    _tdLoadLock.pageSeq = seq;
    if (tdPageError === dir) tdPageError = "";
    if (view === "calico") renderSuper({ noEnterAnim: true, ...(snap ? { restore: snap, once: true } : {}) });
    let grew = false;
    try {
      const res = await fetchThreadTopic("entry", target, cur, dir);
      if (!cur()) return false;
      if (!res) tdPageError = dir;
      else {
        grew = (res.entry_ids?.length || 0) > prevLen || edge(res) !== prevEdge;
        tdPageNoProgress = !grew && hasDir(res) ? dir : tdPageNoProgress === dir ? "" : tdPageNoProgress;
      }
    } catch { if (cur()) tdPageError = dir; }
    finally {
      if (_tdLoadLock.pageSeq === seq) { tdPageBusy = ""; _tdLoadLock.pageSeq = 0; }
      if (cur()) {
        if (opts.auto) tdPageLastTriggerAt = performance.now();
        if (view === "calico") {
          const post = !sc ? snap : dir === "before" ? ScrollController.capturePrependAnchor(sc) : captureCalicoPos(sc);
          renderSuper({ noEnterAnim: true, earlierPrepend: dir === "before" && !tdPageError, ...(post ? { restore: post, once: true } : {}) });
        }
      } else if (activeThreadRoot && view === "calico") renderSuper({ noEnterAnim: true });
    }
    return grew;
  }
  // The scroller neared an end: draw messages already here, else fetch a page.
  function maybeAutoLoadTopicPage({ direction: dir } = {}) {
    if (!activeThreadRoot || view !== "calico" || pendingTopicSwitch || tdPageBusy || tdLoadingRoot || isLayoutGliding()) return false;
    const sc = viewScroller("calico"), ch = sc?.clientHeight || 0;
    if (!(ch > 0) || (tdPageLastTriggerAt && performance.now() - tdPageLastTriggerAt < TD_AUTO_PAGE_COOLDOWN_MS)) return false;
    const maxR = Math.max(0, sc.scrollHeight - ch), edge = Math.min(Math.max(360, Math.round(ch * 0.85)), Math.max(40, Math.floor(maxR * 0.45)));
    if ((dir === "before" ? sc.scrollTop : Math.max(0, maxR - sc.scrollTop)) > edge && maxR > 24) return false;
    if (dir === "before" && _topicHiddenHead > 0) {
      const snap = ScrollController.capturePrependAnchor(sc), preST = sc.scrollTop;
      _topicHiddenHead = Math.max(0, _topicHiddenHead - TOPIC_TAIL_STEP);
      tdPageLastTriggerAt = performance.now();
      renderSuper({ noEnterAnim: true, restore: snap, once: true });
      calicoLastST = sc.scrollTop;
      if (preST <= 80) ScrollController.recheckPrepend(sc, snap);
      return true;
    }
    const topic = activeThreadTopic();
    if (topic?.has_older == null || !(dir === "before" ? topic.has_older : topic.has_newer) || tdPageError === dir || tdPageNoProgress === dir) return false;
    loadThreadPage(dir, { auto: true });
    return true;
  }
  function hasTopicSliceMissing(th, focusMsgId = "") {
    if (!th) return true;
    if (th.localOnly) return false;
    const has = (id) => !isEntryId(id) || th.list.some((m) => m?.id === id);
    if (!th.list?.length) return !(th.paged && !(th.totalCount > 0) && !th.entryIDs?.length && !th.hasOlder && !th.hasNewer && !isEntryId(th.latest?.id) && !isEntryId(focusMsgId)); // a topic of workers alone
    return !!th.missingRoot || !!th.workerLinksTrimmed || ((th.totalCount || 0) > th.list.length && !th.paged)
      || th.list.length < new Set(th.entryIDs || []).size || !has(th.latest?.id) || !has(focusMsgId);
  }
  // Fetches what the shown topic lacks, its messages on the page staying up. Returns whether a request went out.
  function ensureTopicSliceLoaded(rootId, focusMsgId, anchorId, seq, opts = {}, knownInfo = null) {
    const th = resolveThread(knownInfo || computeReplyThreads(allKnownEntries()), rootId, anchorId || rootId);
    if (!hasTopicSliceMissing(th, focusMsgId) || opts._loaded || tdLoadingRoot || pendingTopicSwitch) return false;
    const fetchKey = [focusMsgId, anchorId, rootId].find(isEntryId) || "", triedKey = `${rootId}|${fetchKey || _topicFilterFallbackTopic}`;
    if ((!fetchKey && !_topicFilterFallbackTopic) || (!opts.forceFetch && tdRootFetchTried.has(triedKey))) return false;
    tdRootFetchTried.add(triedKey);
    let expectedRoot = rootId;
    const cur = () => seq === tdOpenSeq && activeThreadRoot === rootId && !pendingTopicSwitch;
    tdLoadingRoot = true;
    _tdLoadLock.rootSeq = seq;
    _tdLoadLock.rootTriedKey = triedKey;
    if (view === "calico") { flushParkedSuperRows(true); renderSuper({ noEnterAnim: true }); }
    (async () => {
      try {
        const fo = opts.defaultBottom && !focusMsgId ? { tail: true } : null;
        const fetched = fetchKey ? await fetchThreadTopic("entry", fetchKey, cur, "", fo) : await fetchThreadTopic("topic", _topicFilterFallbackTopic, cur, "", fo);
        if (cur() && fetched?.root_id) {
          const prevRoot = activeThreadRoot, topic = cleanTopicText(fetched.topic || _topicFilterFallbackTopic);
          if (fetched.root_id !== prevRoot) {
            activeThreadRoot = expectedRoot = fetched.root_id;
            if (!isEntryId(activeThreadAnchor)) activeThreadAnchor = fetched.latest_id || fetched.root_id;
            syncTopicFilterHash(activeThreadRoot);
          }
          if (fetched.root_id !== prevRoot && _recentMatches({ rootId: prevRoot, topic })) migrateLastUnpinnedTopicRoot(prevRoot, fetched.root_id, topic);
          else if (topic) rememberRecentUnpinnedTopic({ rootId: fetched.root_id, topic });
        } else if (cur() && !fetched) tdPageError = "before";
      } catch (err) {
        if (cur() && err?.status === 404 && !resolveActiveTopicThread()?.list?.length) { // a link to a topic that is gone
          leaveGoneTopic(_topicFilterFallbackTopic);
        } else if (cur()) tdPageError = "before";
      } finally {
        if (_tdLoadLock.rootSeq === seq) { tdLoadingRoot = false; _tdLoadLock.rootSeq = 0; _tdLoadLock.rootTriedKey = ""; }
        if (activeThreadRoot && view === "calico") {
          if (seq === tdOpenSeq && activeThreadRoot === expectedRoot) {
            syncTopicStageUI();
            const sc = !focusMsgId ? viewScroller("calico") : null, snap = sc && sc.scrollTop > 0 && !isCalicoNearBottom(sc) ? captureCalicoPos(sc) : null;
            renderSuper({ force: true, noEnterAnim: true, ...(focusMsgId ? {} : snap ? { restore: snap, once: true } : { scrollBottom: opts.defaultBottom !== false }) });
            if (focusMsgId) focusEntryInTopicStage(focusMsgId);
          } else renderSuper({ noEnterAnim: true });
        }
      }
    })();
    return true;
  }

  // ── What the message list draws for the shown topic (renderSuper)
  function resolveFilteredSuperEntries(knownEntries, knownThreadInfo, opts = null) {
    const synced = syncThreadTopicTail();
    const known = synced || !knownEntries ? allKnownEntries() : knownEntries;
    const info = !synced && knownThreadInfo ? knownThreadInfo : computeReplyThreads(known);
    const th = resolveActiveTopicThread(info), picked = new Map(), order = [];
    const push = (e) => { if (!e || (e.id && isPendingChatDelete(e.id))) return; const k = entryKey(e); if (k && !picked.has(k)) { picked.set(k, e); order.push(e); } };
    for (const e of (th?.list || [])) push(e);
    const tk = th?.topicKey || normalizeTopicKey(_topicFilterFallbackTopic), ids = new Set([...(th?.entryIDs || []), ...order.map((e) => e.id).filter(Boolean)]);
    for (const ps of pendingSays) {
      if ((tk && normalizeTopicKey(ps.topic) === tk) || (ps.re?.entry && (ids.has(ps.re.entry) || ps.re.entry === activeThreadRoot))) { push(ps); if (ps.id) ids.add(ps.id); }
    }
    // Untitled messages the topic's answer to.
    const minN0 = entryIdNum(order[0]?.id), curT = th?.topic || _topicFilterFallbackTopic;
    for (let i = 0; i < order.length; i++) {
      const pid = order[i].re?.entry, p = pid && !picked.has(pid) && !isPendingChatDelete(pid) ? info.byId.get(pid) : null;
      if (!p || (p.role !== "user" && p.role !== "calico") || isHiddenSuperEntry(p) || cleanTopicText(p.topic)) continue;
      const pn = entryIdNum(p.id);
      if (topicsConflict(info.allThreads.get(info.allMsgToRoot.get(pid))?.topic || "", curT) || (th?.hasOlder && minN0 > 0 && pn > 0 && pn < minN0)) continue;
      push(p);
      if (p.id) ids.add(p.id);
    }
    // The workers it started, within the messages shown.
    const wks = new Set(th?.workers || []), wBy = getWorkerLookup().byName, minN = entryIdNum(order[0]?.id), maxN = entryIdNum(order.at(-1)?.id);
    for (const e of known) {
      if (e?.role !== "event" || e.tone !== "spawn") continue;
      const ref = String(e.ref || "").trim(), w = ref ? wBy.get(ref) : null, en = entryIdNum(e.id);
      if (!((ref && wks.has(ref)) || (w?.origin_entry && ids.has(w.origin_entry)) || (tk && normalizeTopicKey(e.topic || w?.topic || "") === tk))) continue;
      if ((th?.hasOlder && minN > 0 && en > 0 && en < minN - 2) || (th?.hasNewer && maxN > 0 && en > 0 && en > maxN + 2)) continue;
      push(e);
    }
    order.sort((a, b) => {
      const na = entryIdNum(a.id), nb = entryIdNum(b.id);
      if (na > 0 && nb > 0 && na !== nb) return na - nb;
      return (!a.id && !!a._localId) - (!b.id && !!b._localId) || (toValidTs(a.at) || 0) - (toValidTs(b.at) || 0);
    });
    if (opts?.full) return { th, entries: order, memOlderCount: 0 };
    const missId = !pendingTopicSwitch && !tdLoadingRoot && !tdPageBusy && !th?.hasNewer && isEntryId(th?.latest?.id) && !picked.has(th.latest.id) ? th.latest.id : "";
    if (missId && !tdRootFetchTried.has(`${activeThreadRoot}|${missId}`)) {
      const s = tdOpenSeq, r = activeThreadRoot;
      Promise.resolve().then(() => { if (!pendingTopicSwitch && s === tdOpenSeq && activeThreadRoot === r) ensureTopicSliceLoaded(r, "", missId, s, { defaultBottom: true }); });
    }
    if (_topicHiddenHead < 0 || _topicHiddenHead > order.length) _topicHiddenHead = Math.max(0, order.length - TOPIC_INIT_TAIL);
    return { th, entries: _topicHiddenHead ? order.slice(_topicHiddenHead) : order, memOlderCount: _topicHiddenHead };
  }
  // The rows at either end that say a page is loading, or failed to.
  function getTopicSlicePageItems(th) {
    const row = (dir, error, label) => ({
      key: `__topic_page_${dir}__`, sig: `tp|${dir}|${error ? 1 : 0}|${label}`,
      render: () => `<div class="topic-slice-status is-${error ? "error" : "loading"}${dir === "after" ? " is-after" : ""}" data-topic-page-status="${dir}" ${error ? `role="status"><button type="button" class="topic-slice-retry" data-topic-page="${dir}">${esc(label)}</button>` : `aria-busy="true"><span>${esc(label)}</span>`}</div>`,
    });
    const err = tx("common.loadFailed", "加载失败") + " · " + tx("common.retry", "重试");
    return {
      beforeItems: tdPageBusy === "before" || (tdLoadingRoot && !th?.list?.length) ? [row("before", false, tx("drawer.threadLoadingEarlier", "加载更早消息…"))] : tdPageError === "before" ? [row("before", true, err)] : [],
      afterItems: tdPageBusy === "after" ? [row("after", false, tx("drawer.threadLoadingLater", "加载更晚消息…"))] : tdPageError === "after" ? [row("after", true, err)] : [],
    };
  }

  // ── Each view's place in its list
  function activeTopicKey(th) { return normalizeTopicKey(th?.topic || resolveActiveTopicThread()?.topic || _topicFilterFallbackTopic); }
  function saveViewScrollPos(sc) {
    if (!sc || sc.clientHeight <= 0 || view !== "calico") return null;
    let snap = captureCalicoPos(sc);
    const held = ScrollController.activeRestore();
    if (held?.anchorId && !held.unreadSep && !held.atBottom && !snap.anchorId && Math.abs(sc.scrollTop - (held.scrollTop ?? sc.scrollTop)) <= 2) snap = { ...held, scrollTop: sc.scrollTop };
    if (!activeThreadRoot) { _topicFilterSavedMainPos = snap; return snap; }
    const tk = activeTopicKey();
    for (const [k, v] of [..._topicScrollPos]) if (k === activeThreadRoot || (tk && v.topicKey === tk)) _topicScrollPos.delete(k);
    _topicScrollPos.set(activeThreadRoot, { rootId: activeThreadRoot, topicKey: tk, snap, hiddenHead: _topicHiddenHead });
    while (_topicScrollPos.size > 32) _topicScrollPos.delete(_topicScrollPos.keys().next().value);
    return snap;
  }
  function getSavedTopicScrollPos(rootId, fallbackTopic = "") {
    const tk = normalizeTopicKey(fallbackTopic);
    return _topicScrollPos.get(rootId) || (tk && [..._topicScrollPos.values()].find((r) => r.topicKey === tk)) || null;
  }
  const _savedAnchor = (rec) => (rec?.snap && !rec.snap.atBottom && isEntryId(rec.snap.anchorId) ? rec.snap.anchorId : "");
  // How many earlier messages stay undrawn so that the place to come back to is drawn.
  function _restoreHead(restoreTarget, savedHead, knownEntries, info) {
    const list = resolveFilteredSuperEntries(knownEntries, info, { full: true }).entries;
    const idx = list.findIndex((x) => x.id && x.id === restoreTarget.anchorId);
    if (idx < 0) return 0;
    const head = savedHead >= 0 ? Math.min(savedHead, list.length) : Math.max(0, list.length - TOPIC_INIT_TAIL);
    return idx < head ? Math.max(0, idx - 5) : head;
  }
  function isSameActiveTopicTarget(targetRootId, targetTopic = "") {
    if (!activeThreadRoot) return false;
    if (targetRootId === activeThreadRoot) return true;
    const curKey = activeTopicKey(), info = computeReplyThreads(allKnownEntries());
    return !!curKey && (normalizeTopicKey(targetTopic) === curKey || info.allThreads.get(info.allMsgToRoot.get(targetRootId))?.topicKey === curKey);
  }

  // ── Jumps to a message (jumpToEntry) while a topic is shown: within it if it is there, else say where it is.
  const _outsideRes = (rootId = "", topic = "", cnt = 0, staged = null) => ({
    status: "outside", otherTopic: rootId && (topic || cnt >= 2) ? { rootId, topic, ...(staged ? { staged } : {}) } : null,
  });
  function resolveTargetInActiveTopicSync(targetId) {
    const known = allKnownEntries(), info = computeReplyThreads(known), full = resolveFilteredSuperEntries(known, info, { full: true });
    const memIdx = full.entries.findIndex((x) => x.id === targetId);
    if (memIdx >= 0) {
      const sc = viewScroller("calico");
      if (_topicHiddenHead > memIdx) {
        const snap = sc ? ScrollController.capturePrependAnchor(sc) : null;
        _topicHiddenHead = Math.max(0, memIdx - 5);
        renderSuper({ force: true, noEnterAnim: true, ...(snap ? { restore: snap, once: true } : {}) });
      } else renderSuper({ noEnterAnim: true });
      return { status: "mounted" };
    }
    const curTh = full.th, curKey = normalizeTopicKey(curTh?.topic || _topicFilterFallbackTopic);
    const ent = info.byId.get(targetId) || null, rid = info.allMsgToRoot.get(targetId) || "", tTh = info.allThreads.get(rid);
    const tTopic = cleanTopicText(ent?.topic || tTh?.topic || ""), tKey = normalizeTopicKey(tTopic);
    if (rid && rid !== activeThreadRoot && !(curKey && curKey === tKey)) return _outsideRes(rid, tTopic, tTh?.totalCount || 0);
    return isEntryId(targetId) && (curTh?.hasOlder || curTh?.hasNewer || curTh?.missingRoot || !ent || (curTh?.totalCount || 0) > (curTh?.list?.length || 0))
      ? { status: "probe", curTh, curKey } : _outsideRes();
  }
  async function probeTargetInActiveTopicServer(targetId, curTh, curKey, isCanceled) {
    const seq = tdOpenSeq, stillCur = () => seq === tdOpenSeq && !!activeThreadRoot && !isCanceled();
    try {
      const staged = await fetchThreadTopic("entry", targetId, stillCur, "", { stageOnly: true });
      if (!stillCur()) return { status: "canceled" };
      const st = staged?.topic;
      if (st?.root_id) {
        const stKey = normalizeTopicKey(st.topic || "");
        if (st.root_id !== activeThreadRoot && !(curKey && curKey === stKey) && !st.entry_ids?.includes(activeThreadRoot) && !curTh?.entryIDs?.includes(st.root_id)) {
          return _outsideRes(st.root_id, st.topic || "", st.total_count || 0, staged);
        }
        tdEntries = [];
        applyFetchedTopicResult(staged);
        _topicHiddenHead = 0;
        if (st.root_id !== activeThreadRoot) {
          migrateLastUnpinnedTopicRoot(activeThreadRoot, st.root_id, st.topic);
          activeThreadRoot = st.root_id;
          syncTopicFilterHash(activeThreadRoot);
        }
        renderSuper({ force: true, noEnterAnim: true });
        return { status: "switched" };
      }
    } catch { if (!stillCur()) return { status: "canceled" }; }
    return _outsideRes();
  }
  function focusEntryInTopicStage(focusId) {
    const box = view === "calico" ? $("#super-thread") : null, id = CSS.escape(focusId);
    const target = box?.querySelector(`.msg[data-id="${id}"], .event[data-id="${id}"]`);
    if (!target) return false;
    ScrollController.releaseBottomStick({ cancelRAF: true });
    ScrollController.beginProgrammatic();
    markProgrammaticScroll(240);
    (target.closest(".say, .mine") || target).scrollIntoView({ block: "center", behavior: "auto" });
    ScrollController.rememberReadingPosition(box.parentElement);
    target.classList.add("flash", "is-flash-soft");
    flashEntry = { id: focusId, until: Date.now() + 1400, soft: true, sourceId: "" };
    setTimeout(() => target.classList.remove("flash", "is-flash-soft"), 1400);
    return true;
  }

  // ── Switching
  function openHashTopic(name, immediate = false) {
    const opts = { defaultBottom: true, skipHash: true, immediate };
    if (isEntryId(name)) openThreadDrawer(name, "", name, opts);
    else openTopicByTitle(name, opts);
  }
  // Signed in: the page drawn from the cache fetches what its topic lacks, or opens the one the cache didn't have.
  function resumeTopicAfterAuth() {
    syncTopicStageUI();
    if (activeThreadRoot) ensureTopicSliceLoaded(activeThreadRoot, "", activeThreadAnchor, tdOpenSeq, { defaultBottom: true });
    else if (todayOpen) openToday(todayDate, { skipHash: true });
    else if (location.hash.startsWith("#/calico?")) route();
  }
  // The address names the topic, so a reload, a link and Back all come to it; push: a new step in the history.
  function syncTopicFilterHash(rootId, push = false) {
    if (view !== "calico") { _topicFilterHashSynced = false; return; }
    const name = rootId && !isEntryId(rootId) ? cleanTopicText(activeThreadTopic()?.topic || _topicFilterFallbackTopic || rootId.slice(6)) || rootId : rootId;
    const target = name ? `#/calico?topic=${encodeURIComponent(name)}` : todayOpen ? todayHash() : "#/calico";
    if (location.hash !== target) (push ? pushHash : replaceHash)(target);
    _topicFilterHashSynced = !!name;
  }
  function setNbLoading(rootId = "", fallbackTopic = "") {
    if (_nbLoadingActive) for (const el of thPopList?.querySelectorAll(".th-pop-item.is-loading") || []) el.classList.remove("is-loading");
    _nbLoadingActive = false;
    if (!rootId && !fallbackTopic) return;
    const tk = normalizeTopicKey(fallbackTopic);
    for (const el of thPopList?.querySelectorAll(".th-pop-item[data-th-pick]") || []) {
      if ((rootId && el.dataset.thPick === rootId) || (tk && normalizeTopicKey(el.dataset.thTopic || "") === tk)) {
        el.classList.add("is-loading");
        _nbLoadingActive = true;
        return;
      }
    }
  }
  function syncNbActiveCls(rootId = "") {
    for (const el of thPopList?.querySelectorAll(".th-pop-item[data-th-pick]") || []) {
      const on = !!rootId && el.dataset.thPick === rootId;
      el.classList.toggle("active", on);
      el.closest(".th-row-wrap")?.classList.toggle("is-active", on);
    }
  }
  function scheduleDeferredThreadsMenuRender() {
    _deferredMenuTimer ||= setTimeout(() => { _deferredMenuTimer = 0; renderCalicoThreadsMenu(); }, 0);
  }
  // The view switched to slides in from the side its tab is on: else a topic looks like the main chat scrolled. As in Collie.
  const _tfShownTarget = () => (todayOpen ? { type: "today" } : activeThreadRoot ? { type: "topic", rootId: activeThreadRoot, topic: _topicFilterFallbackTopic } : { type: "main" });
  var _tfAnims = new Map();
  var _tfAltSeq = 0;
  function _tfResolveSlotIndex(target) {
    if (!target || target.type === "main") return 0;
    if (target.type === "today") return 1;
    const rootId = String(target.rootId || "").trim();
    const tk = typeof normalizeTopicKey === "function" ? normalizeTopicKey(target.topic || "") : String(target.topic || "").trim().toLowerCase();
    // 1. Prefer live #tc-track pill order when available (exact left-to-right visual order).
    const track = typeof tcTrackEl !== "undefined" ? tcTrackEl : null;
    if (track?.children?.length) {
      let idx = 0;
      let maxIdx = 1;
      for (const ch of track.children) {
        if (!ch || ch.hidden || !ch.classList?.contains?.("tc-seg-item")) continue;
        if (ch.classList.contains("tc-pin-item")) {
          const curIdx = Math.max(idx, 2);
          if (curIdx > maxIdx) maxIdx = curIdx;
          const chRoot = String(ch.dataset?.tcRoot || "").trim();
          const chTk = typeof normalizeTopicKey === "function" ? normalizeTopicKey(ch.dataset?.tcTopic || "") : String(ch.dataset?.tcTopic || "").trim().toLowerCase();
          if ((rootId && chRoot === rootId) || (tk && chTk && chTk === tk)) return curIdx;
          idx = curIdx + 1;
        } else if (ch === (typeof tcMainBtn !== "undefined" ? tcMainBtn : null)) {
          idx = Math.max(idx, 1);
        } else if (ch === (typeof tcTodayBtn !== "undefined" ? tcTodayBtn : null)) {
          idx = Math.max(idx, 2);
        } else {
          idx++;
        }
      }
      // Target not yet mounted in #tc-track (new/unpinned temp topic): always enters from the right.
      return Math.max(maxIdx + 1, idx, 2);
    }
    // 2. Fallback logical order: main (0) -> today (1) -> pinned (2..N) -> unpinned/new (100).
    if (typeof topbarPinnedItems === "function") {
      try {
        const pins = topbarPinnedItems();
        if (Array.isArray(pins)) {
          const pIdx = pins.findIndex((p) => (rootId && p?.rootId === rootId) || (tk && p?.topicKey === tk));
          if (pIdx >= 0) return 2 + pIdx;
        }
      } catch {}
    }
    return 100;
  }
  function _tfResolveDir(from, to) {
    if (!from || !to) return "";
    if (from.type === to.type) {
      if (from.type !== "topic") return "";
      const fr = String(from.rootId || "").trim(), tr = String(to.rootId || "").trim();
      if (fr && tr && fr === tr) return "";
    }
    const fromIdx = _tfResolveSlotIndex(from);
    const toIdx = _tfResolveSlotIndex(to);
    if (toIdx > fromIdx) return "next";
    if (toIdx < fromIdx) return "prev";
    if (from.type === "topic" && to.type === "topic") return "next";
    return "";
  }
  function cancelTfAnim(box = $("#super-thread")) {
    if (!box) return;
    const st = _tfAnims.get(box);
    if (st) {
      _tfAnims.delete(box);
      if (st.t) clearTimeout(st.t);
      if (st.onEnd) {
        box.removeEventListener?.("animationend", st.onEnd);
        box.removeEventListener?.("animationcancel", st.onEnd);
      }
    }
    box.classList?.remove?.("is-tf-prep", "is-tf-enter", "is-tf-next", "is-tf-prev", "is-tf-swap", "is-tf-exit");
    if (box.dataset) { delete box.dataset.tf; delete box.dataset.tfAlt; }
  }
  function playTfAnim(box, dir = "next", opts = null) {
    if (!box || (dir !== "next" && dir !== "prev")) return false;
    cancelTfAnim(box);
    if (opts?.immediate) return false;
    if (typeof gmLive === "function" && !gmLive()) return false;
    if (typeof isMobNavAnimating === "function" && isMobNavAnimating(box)) return false;
    const isMob = typeof narrow === "function" && narrow();
    const dur = isMob ? 190 : 200;
    const alt = (_tfAltSeq++ & 1) ? "1" : "0";
    if (box.dataset) {
      box.dataset.tf = dir;
      if (alt === "1") box.dataset.tfAlt = "1";
      else delete box.dataset.tfAlt;
    }
    box.classList?.add?.("is-tf-enter", dir === "prev" ? "is-tf-prev" : "is-tf-next");
    const animName = dir === "prev"
      ? (alt === "1" ? "tf-slide-prev-b" : "tf-slide-prev")
      : (alt === "1" ? "tf-slide-next-b" : "tf-slide-next");
    const st = { t: 0, onEnd: null, dir };
    st.onEnd = (ev) => {
      if (_tfAnims.get(box) !== st) return;
      if (ev && ev.target && ev.target !== box) return;
      if (ev?.animationName && ev.animationName !== animName) return;
      cancelTfAnim(box);
    };
    box.addEventListener?.("animationend", st.onEnd);
    box.addEventListener?.("animationcancel", st.onEnd);
    st.t = setTimeout(() => { if (_tfAnims.get(box) === st) cancelTfAnim(box); }, dur + 80);
    _tfAnims.set(box, st);
    return true;
  }
  function clearPendingTopicSwitch(opts) {
    const sw = pendingTopicSwitch;
    if (!sw) return;
    clearTimeout(sw.softTimer);
    pendingTopicSwitch = null;
    if (sw.triedKey) tdRootFetchTried.delete(sw.triedKey);
    let lockChanged = false;
    if (opts?.cancel) {
      tdOpenSeq++;
      lockChanged = releaseStaleTopicLoadLocks({ restoreError: true });
    }
    if (sw.skelEl) {
      const box = $("#super-thread");
      sw.skelEl.remove();
      box?.classList?.remove("is-tf-pending");
      if (sw.st >= 0 && box?.parentElement) {
        ScrollController.writeTop(box.parentElement, sw.st, { markMs: 240 }); // not a scroll of the human's
        ScrollController.rememberReadingPosition(box.parentElement); // the skeleton's was
      }
    }
    setNbLoading();
    if (opts) syncTopicStageUI(); // the composer is the shown view's again; else another topic takes over
    if ((lockChanged || ((opts?.resync || opts?.cancel) && sw.dirty)) && opts?.rerender !== false && view === "calico") renderSuper({ noEnterAnim: true });
    return sw.dirty;
  }
  // The human goes elsewhere while a topic is on its way: one that Back or a link had started left its address.
  function callOffTopicSwitch() {
    const sw = pendingTopicSwitch;
    clearPendingTopicSwitch({ cancel: true });
    if (sw?.skipHash) syncTopicFilterHash(activeThreadRoot || "");
  }
  // A topic is being fetched: nothing changes for a moment, then a skeleton covers the list. Returns whether it still matters.
  function armPendingTopicSwitch(seq, rootId, fallbackTopic, prev, meta = {}) {
    const sw = { seq, rootId, fallbackTopic, prevRoot: prev, st: -1, rawRootId: meta.rawRootId || rootId, focusMsgId: meta.focusMsgId || "", triedKey: meta.triedKey || "", skipHash: !!meta.skipHash, again: meta.again };
    pendingTopicSwitch = sw;
    ScrollController.beginProgrammatic(); // a jump still loading is called off
    setNbLoading(rootId, fallbackTopic);
    syncTopicStageUI();
    sw.softTimer = setTimeout(() => {
      if (pendingTopicSwitch !== sw || seq !== tdOpenSeq || view !== "calico" || $("#v-calico")?.classList?.contains("is-parked")) return;
      const box = $("#super-thread"), sk = mkTopicEl("div", "thread-skel tf-skel", "", { role: "status", "aria-busy": "true", "aria-label": tx("topic.loadingSlice", "正在加载话题消息…") });
      if (box.parentElement.clientHeight > 0) sw.st = box.parentElement.scrollTop;
      for (const g of [[28, 86, 72, 54], [38, 80, 48], [22, 68, 36]]) {
        const row = mkTopicEl("div", "tf-skel-g");
        g.forEach((w, i) => { const b = mkTopicEl("div", i ? "sk a" : "sk user"); b.style.width = w + "%"; row.append(b); });
        sk.append(row);
      }
      box.append(sw.skelEl = sk);
      box.classList.add("is-tf-pending");
    }, TOPIC_PENDING_SOFT_MS);
    return () => seq === tdOpenSeq && pendingTopicSwitch === sw;
  }
  // While a topic is shown its workers' rows stand out in the sidebar and the others step back.
  function syncSideTopic() {
    const on = view === "calico" && !!activeThreadRoot, names = new Set(), hrefs = new Set();
    let tone = "";
    if (on) {
      const th = resolveActiveTopicThread(), key = activeTopicKey(th), root = th?.rootId || activeThreadRoot;
      tone = topicDotTone(th?.topic || _topicFilterFallbackTopic || th?.title) || "0";
      for (const name of th?.workers || []) names.add(name);
      for (const [name, m] of computeWorkerThreadMap()) {
        if (m.threads.some((t) => t.rootId === root || (key && normalizeTopicKey(t.topic) === key))) names.add(name);
      }
      for (const name of names) { const a = getAgentByName().get(name); if (a) hrefs.add("#/p/" + encodeURIComponent(a.pane_id)); }
    }
    for (const nav of [$("#nav-calico"), $("#rail-calico")]) nav?.classList.toggle("is-topic-sub", on);
    for (const box of [$("#worker-list"), $("#live-list")]) {
      if (!box || (!on && !box.classList.contains("has-topic-focus"))) continue;
      box.classList.toggle("has-topic-focus", on);
      if (on) box.style.setProperty("--topic-dot", `var(--topic-dot-${tone})`);
      else box.style.removeProperty("--topic-dot");
      for (const a of box.querySelectorAll("a.worker-link, a.item")) a.classList.toggle("is-topic-match", names.has(a.dataset.openWorker) || hrefs.has(a.getAttribute("href")));
    }
  }
  function clearStageTransient() {
    closeTcCtxMenu();
    if (tsbRenameState) cancelStageTitleRename({ skipSync: true });
    if (topicMergePending?.surface === "stage") hideTopicMergeBar("stage");
    tdTopicRevisionReload = null;
    pendingTopicRenameAnchor = null;
  }
  function _resetTopicScroll() {
    ScrollController.cancelAnchors();
    ScrollController.releaseBottomStick({ cancelRAF: true });
    jumpReturnOrigin = null;
  }
  function commitTopicFilter(canonRoot, focusMsgId, anchorId, opts, info, prev) {
    const sc = view === "calico" ? viewScroller("calico") : null, departing = activeThreadRoot;
    const slideDir = opts.immediate ? "" : _tfResolveDir(_tfShownTarget(), { type: "topic", rootId: canonRoot, topic: cleanTopicText(opts.fallbackTopic || resolveThread(info, canonRoot, anchorId || focusMsgId || canonRoot)?.topic || "") });
    if (departing !== canonRoot) {
      saveViewScrollPos(sc);
      _resetTopicScroll();
      ScrollController.beginProgrammatic();
      if (!departing && anchorWin) { // the main chat showed an old part of its history: it comes back to it
        _topicSavedAnchorWin = anchorWin;
        anchorWin = null;
        olderMore = true; // the window's; there is more before the latest messages
        mergeTdEntries(_topicSavedAnchorWin.entries);
        invalidateEntryCaches();
        info = computeReplyThreads(allKnownEntries());
      }
    }
    clearStageTransient();
    const resolved = resolveThread(info, canonRoot, anchorId || focusMsgId || canonRoot);
    activeThreadRoot = canonRoot;
    activeThreadAnchor = anchorId || focusMsgId || resolved?.latest?.id || canonRoot;
    _topicFilterFallbackTopic = cleanTopicText(opts.fallbackTopic || resolved?.topic || "");
    rememberRecentUnpinnedTopic({ rootId: canonRoot, topic: _topicFilterFallbackTopic, info });
    const focus = focusMsgId && !opts.defaultBottom ? focusMsgId : "";
    const explicit = opts.restoreSnap || null;
    const saved = !focus && !explicit && !opts.ignoreSavedPos ? getSavedTopicScrollPos(canonRoot, _topicFilterFallbackTopic) : null;
    const restore = explicit || (saved?.snap && !saved.snap.atBottom ? saved.snap : null);
    _topicHiddenHead = focus ? 0 : restore ? _restoreHead(restore, saved?.hiddenHead ?? -1, allKnownEntries(), info) : -1;
    if (!opts.skipHash) syncTopicFilterHash(canonRoot, !opts.immediate && prev !== canonRoot);
    else _topicFilterHashSynced = location.hash.includes("topic=");
    if (resolved && !cachePreAuth) markTopicRead(resolved, null, { entries: allKnownEntries(), threadInfo: info, skipRender: true });
    showSuperDraft(resolved || { rootId: canonRoot, topic: _topicFilterFallbackTopic }, info);
    _tsbUiSig = "";
    syncTopicStageUI();
    syncActiveThreadMarks(info, { skipMenu: true });
    syncNbActiveCls(canonRoot);
    const deferMenu = !opts.immediate;
    if (view === "calico") {
      flushParkedSuperRows(true);
      const draw = (o) => renderSuper({ force: true, noEnterAnim: true, deferMenu, ...o });
      if (restore) draw({ restore });
      else if (focus) { draw(); if (!focusEntryInTopicStage(focus)) draw({ scrollBottom: true }); }
      else draw({ scrollBottom: true });
      if (slideDir) playTfAnim($("#super-thread"), slideDir);
      else cancelTfAnim();
    } else if (deferMenu) scheduleDeferredThreadsMenuRender();
    else renderCalicoThreadsMenu(info);
    if (opts.focusInput !== false && !opts.immediate && !superSearchOpen && shouldAutoFocusInput()) focusNS(superInputEl());
  }
  function commitStagedTopic(staged, focusMsgId, anchorFallback, fallbackTopic, opts, prev) {
    if (prev && prev !== staged.topic.root_id) tsLRUSaveActive();
    tdOpenSeq++;
    resetTopicPaging();
    tdEntries = [];
    const committed = applyFetchedTopicResult(staged);
    commitTopicFilter(committed?.root_id || staged.topic.root_id, focusMsgId, committed?.latest_id || anchorFallback, { ...opts, _loaded: true, fallbackTopic: fallbackTopic || committed?.topic || "" }, computeReplyThreads(allKnownEntries()), prev);
  }
  // Shows a topic. focusMsgId: the message to come to and flash; else its last ones, or where it was left.
  // opts: defaultBottom, fallbackTopic (its title, when its thread may not be on the page), ignoreSavedPos, restoreSnap,
  // skipHash, focusInput: false, immediate (the page is only now opening: no animation, load what is missing in place).
  function enterTopicFilter(rootId, focusMsgId = "", anchorId = "", opts = {}) {
    if (!rootId) return;
    const allowSaved = !focusMsgId && !opts.ignoreSavedPos && !opts.restoreSnap;
    if (pendingTopicSwitch && !opts.ignoreSavedPos && !opts.restoreSnap && !opts._loaded && !opts.forceFetch && !opts.immediate && view === "calico") {
      const sw = pendingTopicSwitch, swTk = normalizeTopicKey(sw.fallbackTopic);
      if ((sw.rootId === rootId || sw.rawRootId === rootId || (swTk && swTk === normalizeTopicKey(opts.fallbackTopic || ""))) && sw.focusMsgId === focusMsgId && sw.skipHash === !!opts.skipHash) return; // on its way
    }
    const undrawn = clearPendingTopicSwitch(); // what came under the last one's skeleton
    const prev = activeThreadRoot, seq = ++tdOpenSeq, fallbackTopic = cleanTopicText(opts.fallbackTopic || "");
    const lockChanged = releaseStaleTopicLoadLocks({ restoreError: true });
    const savedHint = allowSaved ? getSavedTopicScrollPos(rootId, fallbackTopic) : null;
    const lruRec = !opts._loaded && !opts.forceFetch ? tsLRUGet(rootId, fallbackTopic, focusMsgId || _savedAnchor(savedHint)) : null;
    if (lruRec) {
      if (!_threadTopicDetail || _threadTopicDetail.topic.root_id === lruRec.rootId) tdEntries = [];
      applyFetchedTopicResult({ revision: lruRec.revision, topic: { ...lruRec.topic }, entries: lruRec.entries });
    } else if (activeThreadTopic()) syncThreadTopicTail();
    const info = computeReplyThreads(allKnownEntries()), wantRoot = lruRec?.rootId || rootId;
    const focusRoot = focusMsgId ? info.allMsgToRoot.get(focusMsgId) : "";
    const resolved = (focusRoot && resolveThread(info, focusRoot, focusMsgId)) || resolveThread(info, wantRoot, anchorId || focusMsgId || wantRoot);
    const canonRoot = resolved?.rootId || wantRoot, effAnchor = anchorId || focusMsgId || resolved?.latest?.id || canonRoot;
    const effFallback = cleanTopicText(opts.fallbackTopic || resolved?.topic || "");
    const savedAnchorId = _savedAnchor(savedHint || (allowSaved ? getSavedTopicScrollPos(canonRoot, effFallback) : null));
    const fetchKey = [focusMsgId, savedAnchorId, effAnchor, canonRoot, rootId].find(isEntryId) || "", targetId = focusMsgId || savedAnchorId;
    const needFetch = !opts._loaded && !lruRec && !!(fetchKey || effFallback)
      && (!!opts.forceFetch || (isEntryId(targetId) && !info.byId.has(targetId) && (sup.earlier || !resolved)) || hasTopicSliceMissing(resolved, targetId));

    if (cachePreAuth && !resolved?.list?.length) return; // resumeTopicAfterAuth
    if (needFetch && view === "calico" && !opts.immediate) {
      const triedKey = `${canonRoot}|${fetchKey || effFallback}`, reqRev = sup.chat_revision || 0;
      tdRootFetchTried.add(triedKey);
      const stillCur = armPendingTopicSwitch(seq, canonRoot, effFallback, prev, { rawRootId: rootId, focusMsgId, triedKey, skipHash: opts.skipHash, again: () => enterTopicFilter(rootId, focusMsgId, anchorId, opts) });
      if (lockChanged || undrawn) pendingTopicSwitch.dirty = true;
      const fo = { stageOnly: true, tail: opts.defaultBottom !== false && !targetId };
      (fetchKey ? fetchThreadTopic("entry", fetchKey, stillCur, "", fo) : fetchThreadTopic("topic", effFallback, stillCur, "", fo)).then((staged) => {
        if (!stillCur()) return;
        if (staged) {
          clearPendingTopicSwitch();
          commitStagedTopic(staged, focusMsgId, effAnchor, effFallback, opts, prev);
          return;
        }
        clearPendingTopicSwitch({ resync: true });
        if ((sup.chat_revision || 0) !== reqRev && !(opts._revRetries >= 3)) { // topics changed meanwhile: ask again
          enterTopicFilter(rootId, focusMsgId, anchorId, { ...opts, _revRetries: (opts._revRetries || 0) + 1 });
        } else if (resolved?.list?.length) enterTopicPartly(canonRoot, focusMsgId, effAnchor, targetId, opts, prev);
      }).catch((err) => {
        if (!stillCur()) return;
        const key = superDraftKey;
        clearPendingTopicSwitch({ resync: true });
        if (err?.status === 404 && effFallback && fetchKey) {
          openTopicByTitle(effFallback, { fromSearch: !!opts.fromSearch, skipHash: !!opts.skipHash, ignoreSavedPos: fetchKey === savedAnchorId });
          return;
        }
        if (err?.status === 404) {
          takeInGoneDraft(key);
          if (clearLastUnpinnedTopicIfMatch({ rootId: canonRoot, topic: effFallback })) syncTopicStageUI();
        }
        syncTopicFilterHash(activeThreadRoot || ""); // Back or a link came here, or to one called off for this: the address goes back too
        if (activeThreadRoot && tdPageError) renderSuper({ noEnterAnim: true });
        if (err?.message) toast(err.message, "attn", err.toastOpts || null);
      });
      return;
    }

    let commitInfo = info;
    if (opts._loaded || lruRec || (activeThreadTopic()?.root_id === canonRoot && !needFetch)) {
      tdLoadingRoot = false;
      tdPageBusy = tdPageError = tdPageNoProgress = "";
      _tdLoadLock = { rootSeq: 0, rootTriedKey: "", pageSeq: 0 };
    } else {
      if (prev && prev !== canonRoot) {
        tsLRUSaveActive();
        tdRootFetchTried.clear();
      }
      resetTopicPaging();
      if (tdEntries.length) {
        tdEntries = [];
        invalidateEntryCaches();
        commitInfo = computeReplyThreads(allKnownEntries());
      }
    }
    commitTopicFilter(canonRoot, focusMsgId, effAnchor, opts, commitInfo, prev);
    if (needFetch && !cachePreAuth && !ensureTopicSliceLoaded(canonRoot, focusMsgId, effAnchor, seq, { ...opts, forceFetch: true }, commitInfo)
      && activeThreadRoot === canonRoot && !tdLoadingRoot && !tdPageError && hasTopicSliceMissing(resolveActiveTopicThread(commitInfo), focusMsgId)) {
      tdPageError = "before";
      if (view === "calico") renderSuper({ noEnterAnim: true });
    }
  }
  // Shows the end of a topic open at an older page of it. Returns whether it had to ask for it.
  function showTopicTail() {
    const t = activeThreadTopic();
    if (!t?.has_newer || pendingTopicSwitch) return false;
    enterTopicFilter(activeThreadRoot, "", isEntryId(t.latest_id) ? t.latest_id : "", { forceFetch: true, ignoreSavedPos: true, defaultBottom: true, skipHash: true, focusInput: false, fallbackTopic: t.topic });
    return true;
  }
  // The topic could not be fetched: show what the page has of it, with a way to try again.
  function enterTopicPartly(rootId, focusMsgId, anchorId, targetId, opts, prev) {
    if (prev && prev !== rootId) tsLRUSaveActive();
    resetTopicPaging();
    tdEntries = [];
    tdRootFetchTried.clear();
    invalidateEntryCaches();
    const info = computeReplyThreads(allKnownEntries()), th = resolveThread(info, rootId, anchorId);
    commitTopicFilter(rootId, focusMsgId, anchorId, opts, info, prev);
    if (!hasTopicSliceMissing(th, targetId)) return;
    tdPageError = "before";
    renderSuper({ noEnterAnim: true });
  }
  // Back to the main chat, where it was left. opts: skipHash, rerender: false (leaving the page), immediate,
  // skipRestoreMain (a jump follows), replace (the topic is gone: no step in the history).
  function exitTopicFilter(opts = {}) {
    const sw = pendingTopicSwitch;
    clearPendingTopicSwitch({ cancel: true });
    if (!activeThreadRoot) {
      if (sw?.skipHash && !opts.skipHash) syncTopicFilterHash("");
      return;
    }
    const slideDir = opts.immediate ? "" : _tfResolveDir(_tfShownTarget(), { type: "main" });
    saveViewScrollPos(view === "calico" ? viewScroller("calico") : null);
    tsLRUSaveActive();
    tdOpenSeq++;
    clearStageTransient();
    _resetTopicScroll();
    flashEntry = { id: "", until: 0, soft: false, sourceId: "" };
    activeThreadRoot = null;
    activeThreadAnchor = _topicFilterFallbackTopic = "";
    _topicHiddenHead = 0;
    resetTopicPaging();
    tdEntries = [];
    tdRootFetchTried.clear();
    if (_topicSavedAnchorWin && !opts.skipRestoreMain) {
      anchorWin = _topicSavedAnchorWin;
      olderMore = anchorWin.hasOlder;
    }
    _topicSavedAnchorWin = null;
    invalidateEntryCaches();
    _topicInfoCache = _topicRenderKeyCache = null;
    _tsbUiSig = "";
    if (!opts.skipHash) syncTopicFilterHash("", !opts.replace);
    else _topicFilterHashSynced = false;
    showSuperDraft(null);
    syncTopicStageUI();
    const savedMain = _topicFilterSavedMainPos, atEnd = !savedMain || savedMain.atBottom;
    _topicFilterSavedMainPos = null;
    syncActiveThreadMarks(computeReplyThreads(allKnownEntries()), { skipMenu: true });
    syncNbActiveCls("");
    if (opts.rerender === false || view !== "calico") {
      cancelTfAnim();
      scheduleDeferredThreadsMenuRender();
      return;
    }
    flushParkedSuperRows(true);
    if (!opts.skipRestoreMain) ScrollController.beginProgrammatic(); // a jump still loading is called off
    if (atEnd && !opts.skipRestoreMain) { // it was at its end: the messages missed since come first, as on opening the page
      unreadAnchorApplied = false;
      sessionUnreadMarkerId = preservedUpdateUnreadMarkerId || "";
    }
    renderSuper({ force: true, noEnterAnim: true, deferMenu: !opts.immediate, ...(opts.skipRestoreMain ? {} : atEnd ? { unreadAnchor: true, opened: true } : { restore: savedMain }) });
    markProgrammaticScroll(); // the composer's other draft may change its height, and the browser scroll the list for it
    if (slideDir) playTfAnim($("#super-thread"), slideDir);
    else cancelTfAnim();
  }
  function openThreadDrawer(rootId, focusMsgId = "", anchorId = "", opts = {}) { return enterTopicFilter(rootId, focusMsgId, anchorId, opts); }
  function closeThreadDrawer(opts = {}) { return exitTopicFilter(opts); }
  async function openTopicByTitle(rawTopic, opts = {}) {
    const topic = topicDisp(rawTopic);
    if (!topic) return;
    const undrawn = clearPendingTopicSwitch();
    const closeSearch = () => { if (superSearchOpen) closeSuperSearchFn?.(false); };
    const savedRec = !opts.ignoreSavedPos ? getSavedTopicScrollPos("", topic) : null, savedAnchorId = _savedAnchor(savedRec), tk = normalizeTopicKey(topic);
    const here = tsLRUGet("", topic, savedAnchorId)?.topic || (opts.immediate ? [...(sup.topics || []), ...(sup.threads || [])].find((t) => t?.root_id && normalizeTopicKey(t.topic) === tk) || { root_id: `topic:${topic}` } : null);
    if (here) {
      closeSearch();
      if (!isWideNotesViewport()) DrawerShell.clearNotesOverlay({ sync: true, immediate: !!opts.immediate });
      enterTopicFilter(here.root_id, "", here.latest_id || here.root_id, { defaultBottom: true, fallbackTopic: topic, skipHash: !!opts.skipHash, immediate: !!opts.immediate });
      return;
    }
    const seq = ++tdOpenSeq, prev = activeThreadRoot, lockChanged = releaseStaleTopicLoadLocks({ restoreError: true });
    const stillCur = armPendingTopicSwitch(seq, "", topic, prev, { skipHash: opts.skipHash, again: () => openTopicByTitle(rawTopic, opts) }), reqRev = sup.chat_revision || 0;
    if (lockChanged || undrawn) pendingTopicSwitch.dirty = true;
    try {
      let staged = null;
      if (savedAnchorId) {
        try { staged = await fetchThreadTopic("entry", savedAnchorId, stillCur, "", { stageOnly: true }); }
        catch (err) { if (!stillCur()) return; if (err?.status !== 404) throw err; _topicScrollPos.delete(savedRec.rootId); }
      }
      staged ||= await fetchThreadTopic("topic", topic, stillCur, "", { tail: true, stageOnly: true });
      if (!stillCur()) return;
      clearPendingTopicSwitch(staged ? undefined : { resync: true });
      if (!staged && (sup.chat_revision || 0) !== reqRev && !(opts._revRetries >= 3)) { // topics changed meanwhile: ask again
        openTopicByTitle(rawTopic, { ...opts, _revRetries: (opts._revRetries || 0) + 1 });
        return;
      }
      if (!staged) { if (activeThreadRoot && tdPageError) renderSuper({ noEnterAnim: true }); return; }
      closeSearch();
      if (!isWideNotesViewport()) DrawerShell.clearNotesOverlay({ sync: true });
      commitStagedTopic(staged, "", staged.topic.latest_id, topic, { defaultBottom: true, skipHash: !!opts.skipHash }, prev);
    } catch (err) {
      if (!stillCur()) return;
      const key = superDraftKey;
      clearPendingTopicSwitch({ resync: true });
      if (err?.status === 404) takeInGoneDraft(key);
      if (activeThreadRoot && tdPageError) renderSuper({ noEnterAnim: true });
      closeSearch();
      syncTopicFilterHash(activeThreadRoot || "");
      if (err?.status === 404 && clearLastUnpinnedTopicIfMatch({ topic })) syncTopicStageUI();
      if (err?.status === 404) topicNotFound(topic, !opts.fromSearch && isTopicRowPinned({ topic, topicKey: tk }));
      else toast(err.message, "attn", err.toastOpts || null);
    }
  }
  // topic: "" when its messages were just deleted, which needs no telling.
  function leaveGoneTopic(topic) {
    const key = superDraftKey;
    clearLastUnpinnedTopicIfMatch({ rootId: activeThreadRoot, topic });
    topicNotFound(topic);
    exitTopicFilter({ replace: true });
    takeInGoneDraft(key);
  }
  function topicNotFound(topic, pinned = false) {
    if (!topic) return;
    toast(pinned ? tx("notes.pinnedTopicNotFound", "未找到「{topic}」的历史对话，可点击图钉取消置顶", { topic }) : tx("search.topicNotFound", "未找到「{topic}」的历史对话", { topic }), "attn");
  }
  // A click on a `[label](#e12)` citation. The composer's # cites a topic by its title and its latest message
  // (rankTopicCiteCandidates): labelled so, it opens the topic at that message; any other goes to the message (jumpToEntry).
  async function followCite(label, id, opts) {
    let th = null, staged = null;
    if (isEntryId(id)) {
      const info = computeReplyThreads(allKnownEntries());
      th = info.allThreads.get(info.allMsgToRoot.get(id));
      if (!th) { // not on the page: the Hub knows its topic
        const seq = tdOpenSeq, jumps = ScrollController.progSeq, cur = () => seq === tdOpenSeq && jumps === ScrollController.progSeq;
        try { staged = await fetchThreadTopic("entry", id, cur, "", { stageOnly: true }); } catch {}
        if (!cur()) return;
      }
    }
    const t = staged?.topic, topic = cleanTopicText(th ? th.topic : t?.topic), title = topic || (((th ? th.totalCount : t?.total_count) || 0) > 1 ? th?.title || t?.title : "");
    const rootId = th?.rootId || t?.root_id || "";
    if (!rootId || !title || clipCiteLabel(title) !== label || isSameActiveTopicTarget(rootId, topic)) jumpToEntry(id, opts);
    else if (staged && view === "calico") commitStagedTopic(staged, id, id, topic, {}, activeThreadRoot);
    else openThreadFromAnywhere(rootId, id, { fallbackTopic: topic });
  }
  function openTopicFromSearch(item) {
    if (!item) return;
    const topic = cleanTopicText(item.topic || item.title || ""), rootId = String(item.rootId || "").trim(), eid = String(item.entryId || "").trim();
    const extra = { fallbackTopic: topic, fromSearch: true };
    if (item.local && rootId) { const fid = String(item.focusId || item.latestId || rootId).trim(); enterTopicFilter(rootId, fid, String(item.latestId || fid).trim(), extra); }
    else if (isEntryId(eid)) enterTopicFilter(eid, eid, eid, extra);
    else if (topic) openTopicByTitle(topic, { fromSearch: true });
  }
  // A new chat_revision: messages were deleted, or topics renamed or merged. The shown topic goes on where its messages are
  // now. hint: a rename from this page (pendingTopicRenameAnchor); rows: its messages from before.
  function reconcileTopicView(s, { hasDeletes, contiguous, gone, hint, rows }) {
    pendingTopicRenameAnchor = null;
    if (_topicSavedAnchorWin) _topicSavedAnchorWin = _topicFilterSavedMainPos = null; // not kept up with, nor the place in it
    for (const [k, r] of [..._tdReplies]) if (gone.has(r.entry)) _tdReplies.delete(k);
    tdRootFetchTried.clear(); // tried for the old revision
    const rev = s.chat_revision || 0, groups = [...(s.topics || []), ...(s.threads || [])];
    const rootOf = (is) => groups.find((g) => g?.root_id && is(g))?.root_id || "";
    const holding = (id) => rootOf((g) => g.root_id === id || g.entry_ids?.includes(id)), titled = (t) => { const k = normalizeTopicKey(t); return k ? rootOf((g) => normalizeTopicKey(g.topic) === k) : ""; };
    // Where the workers of a topic with no message have gone, all of them, under a title it was given elsewhere.
    const movedTo = (key) => {
      const names = new Set((sup.workers || []).filter((w) => normalizeTopicKey(w.topic) === key).map((w) => w.name)), now = (s.workers || []).filter((w) => names.has(w.name));
      return now.some((w) => normalizeTopicKey(w.topic) === key) ? "" : cleanTopicText(now[0]?.topic);
    };
    for (const [key, id] of [..._tdDraftRoots]) { // the drafts this page holds; one in storage alone may be another window's
      if (key !== superDraftKey && !superComposerCtrl.hasDraft(key) && !_tdReplies.has(key)) continue;
      const to = !isEntryId(id) && !titled(key.slice(1)) && movedTo(key.slice(1));
      if (to) moveThreadDraft(key, "#" + normalizeTopicKey(to));
      if (key === superDraftKey || !gone.has(id)) continue;
      const was = [...(sup.topics || []), ...(sup.threads || [])].find((g) => g?.root_id === id || g?.entry_ids?.includes(id));
      const left = (key[0] === "#" && titled(key.slice(1))) || (was?.entry_ids || []).map(holding).find(Boolean);
      if (!left) { takeInGoneDraft(key, MAIN_DRAFT); continue; }
      if (key[0] !== "#") moveThreadDraft(key, left);
      setDraftRoot(key[0] === "#" ? key : left, left);
    }
    if (!activeThreadRoot) return;
    const prev = _threadTopicDetail?.revision === (sup.chat_revision || 0) ? _threadTopicDetail.topic : null;
    const title = _topicFilterFallbackTopic || prev?.topic || "";
    if (hasDeletes && contiguous && !gone.has(activeThreadRoot)) {
      const ids = (prev?.entry_ids || []).filter((id) => !gone.has(id)), removed = (prev?.entry_ids?.length || 0) - ids.length;
      if (!prev) return;
      if (ids.length) {
        const kept = (o) => Object.fromEntries(Object.entries(o || {}).filter(([k, v]) => !gone.has(k) && !gone.has(v)));
        const latest = !gone.has(prev.latest_id) ? prev.latest_id : groups.find((g) => g?.root_id === prev.root_id)?.latest_id || ids.at(-1), total = Math.max(ids.length, prev.total_count - removed);
        if (gone.has(activeThreadAnchor)) activeThreadAnchor = latest;
        _threadTopicDetail = { revision: rev, topic: { ...prev, entry_ids: ids, latest_id: latest, total_count: total, reply_count: total - 1, parent_ids: kept(prev.parent_ids), worker_reports: kept(prev.worker_reports) } };
        return;
      }
    }
    const mine = hint && ([activeThreadRoot, activeThreadAnchor].includes(hint.oldRootId) || hint.newRootId === activeThreadRoot) ? hint : null;
    const live = !mine && !hasDeletes && prev && groups.find((g) => g?.root_id === prev.root_id);
    if (live && normalizeTopicKey(live.topic) === normalizeTopicKey(prev.topic) && live.total_count === prev.total_count) { // another topic's change
      tdEntries = rows;
      _threadTopicDetail = { revision: rev, topic: prev };
      return;
    }
    const moved = !mine && !isEntryId(activeThreadRoot) && movedTo(normalizeTopicKey(title));
    const next = (mine && (rootOf((g) => g.root_id === mine.newRootId) || titled(mine.to))) || (!gone.has(activeThreadRoot) && holding(activeThreadRoot)) || (!gone.has(activeThreadAnchor) && holding(activeThreadAnchor)) || titled(title);
    if (next) reconcileThreadDrawerAfterTopicRevision(next, "", rev);
    else reconcileThreadDrawerAfterTopicRevision(mine?.newRootId || activeThreadRoot, mine?.to || moved || title, rev, hasDeletes);
  }
  // Goes on under nextRoot, its pages fetched anew; reloadTopic: looked up by that title.
  function reconcileThreadDrawerAfterTopicRevision(nextRoot, reloadTopic = "", expectedRev = 0, deleted = false) {
    const next = pendingTopicSwitch; // another topic on its way: asked for again, under the new revision
    clearPendingTopicSwitch();
    tdOpenSeq++;
    releaseStaleTopicLoadLocks();
    clearTopicSliceLRU();
    _tsbUiSig = "";
    if (nextRoot) {
      if (nextRoot !== activeThreadRoot) migrateLastUnpinnedTopicRoot(activeThreadRoot, nextRoot, reloadTopic);
      activeThreadRoot = activeThreadAnchor = nextRoot;
      if (!next?.skipHash) syncTopicFilterHash(nextRoot); // Back or a link: the address is the other topic's already
    }
    if (reloadTopic) _topicFilterFallbackTopic = cleanTopicText(reloadTopic);
    resetTopicPaging();
    tdRootFetchTried.clear();
    _lastMarkedRoot = null;
    const seq = tdOpenSeq, gen = ++tdTopicRevisionReloadGen, targetRoot = activeThreadRoot;
    if (!targetRoot) return;
    tdTopicRevisionReload = { openSeq: seq, gen };
    const cur = () => tdTopicRevisionReload?.gen === gen && seq === tdOpenSeq && activeThreadRoot === targetRoot;
    // Later: the caller is still putting the new snapshot in place, and the request goes by its revision.
    Promise.resolve().then(() => {
      if (!cur()) return;
      if (expectedRev && (sup.chat_revision || 0) !== expectedRev) { tdTopicRevisionReload = null; return; }
      if (!reloadTopic) {
        tdTopicRevisionReload = null;
        if (hasTopicSliceMissing(resolveActiveTopicThread()) && !ensureTopicSliceLoaded(targetRoot, "", activeThreadAnchor || targetRoot, seq, { defaultBottom: true, forceFetch: true }) && !tdLoadingRoot) {
          tdPageError = "before";
          if (view === "calico") renderSuper({ noEnterAnim: true });
        }
        return;
      }
      fetchThreadTopic("topic", reloadTopic, cur, "", { tail: true }).then((fetched) => {
        if (!cur()) return;
        if (!fetched) throw new Error("stale");
        tdTopicRevisionReload = null;
        if (fetched.root_id !== activeThreadRoot) {
          migrateLastUnpinnedTopicRoot(activeThreadRoot, fetched.root_id, fetched.topic || reloadTopic);
          activeThreadRoot = fetched.root_id;
          activeThreadAnchor = fetched.latest_id || fetched.root_id;
          syncTopicFilterHash(activeThreadRoot);
        }
        syncTopicStageUI();
        if (view === "calico") renderSuper({ force: true, noEnterAnim: true });
      }).catch((err) => {
        if (!cur()) return;
        tdTopicRevisionReload = null;
        if (err?.status === 404) { leaveGoneTopic(deleted ? "" : reloadTopic); return; }
        tdPageError = "before";
        if (view === "calico") renderSuper({ noEnterAnim: true });
      });
    });
    if (next) Promise.resolve().then(() => { if (seq === tdOpenSeq) next.again(); });
  }

  // ── Pin, close, rename and merge
  const _topicPinChainByKey = new Map();
  var _topicPinOrderChain = Promise.resolve();
  const _refreshPinsUI = () => { invalidateCalicoThreadsMenu({ keepDomSig: true }); renderCalicoThreadsMenu(); };
  async function toggleTopicPin(pinKey, rootId = "", topic = "", title = "") {
    const cleanTopic = topicDisp(topic), canonKey = normalizePinnedTopicKey(cleanTopic);
    if (!cleanTopic || !canonKey) return;
    const cleanRootId = String(rootId || "").trim();
    const fakeTh = { rootId: cleanRootId, topic: cleanTopic, topicKey: normalizeTopicKey(cleanTopic), _pinKey: String(pinKey || "").trim() || canonKey };
    const cands = topicCandidatePinKeys(fakeTh), nextPinned = !isTopicRowPinned(fakeTh), opSeq = ++_topicPinSeq;
    for (const [lk, lv] of [...pinnedTopicsLocal]) if (lk === canonKey || cands.some((ck) => lv.keys.includes(ck))) pinnedTopicsLocal.delete(lk);
    const keys = cands.length ? cands : [canonKey], rec = { key: canonKey, root_id: cleanRootId, topic: cleanTopic };
    pinnedTopicsLocal.set(canonKey, { canonKey, pinned: nextPinned, seq: opSeq, inflight: true, keys, rootId: cleanRootId, topic: cleanTopic });
    // Unpinned while it is shown, it goes on as the topic last shown.
    const active = !!activeThreadRoot && (cleanRootId === activeThreadRoot || activeTopicKey() === normalizeTopicKey(cleanTopic));
    if (!nextPinned && active) rememberRecentUnpinnedTopic({ rootId: activeThreadRoot, topic: cleanTopic });
    else clearLastUnpinnedTopicIfMatch({ rootId: cleanRootId, topic: cleanTopic });
    const refresh = () => { syncPinnedTopicsFallbackFromState(); _refreshPinsUI(); };
    const dropLoc = () => { if (pinnedTopicsLocal.get(canonKey)?.seq === opSeq) pinnedTopicsLocal.delete(canonKey); };
    const settle = () => { const ok = opSeq >= (_topicPinSettledSeq.get(canonKey) || 0); if (ok) _topicPinSettledSeq.set(canonKey, opSeq); return ok; };
    refresh();
    const disp = cleanTopicText(title) || cleanTopic;
    toast(nextPinned ? tx("notes.topicPinnedToast", "已置顶「{title}」", { title: disp }) : tx("notes.topicUnpinnedToast", "已取消置顶「{title}」", { title: disp }));
    const chain = (_topicPinChainByKey.get(canonKey) || Promise.resolve()).catch(() => {}).then(async () => {
      if (pinnedTopicsLocal.get(canonKey)?.seq !== opSeq) return;
      try {
        const res = await api("/api/super/topics/pin", { body: { ...rec, pinned: nextPinned } }), isLatest = settle();
        if (Array.isArray(res?.pinned_topics)) {
          serverHasPinnedTopics = true;
          markPinnedTopicsMigrated();
          if (opSeq >= _topicPinAppliedSeq) { _topicPinAppliedSeq = opSeq; sup.pinned_topics = res.pinned_topics.slice(); }
          else if (isLatest) applySingleTopicPinToServerList(keys, cleanTopic, nextPinned);
        } else if (isLatest && serverHasPinnedTopics) applySingleTopicPinToServerList(keys, cleanTopic, nextPinned);
        else if (isLatest) applySingleTopicPinToCommittedFallback(keys, rec, nextPinned);
        dropLoc();
        refresh();
      } catch (err) {
        dropLoc();
        if ([404, 405, 501].includes(err?.status) && settle()) applySingleTopicPinToCommittedFallback(keys, rec, nextPinned);
        else if (err?.message) toast(err.message, "attn");
        refresh();
      }
    });
    _topicPinChainByKey.set(canonKey, chain);
    try { await chain; } finally { if (_topicPinChainByKey.get(canonKey) === chain) _topicPinChainByKey.delete(canonKey); }
  }
  // The pinned topics in the order they were dragged into; pins not among orderedTopics keep their places after them.
  function reorderPinnedTopics(orderedTopics) {
    const opSeq = ++_topicPinSeq, order = applyPinnedTopicsOrderLocal(orderedTopics);
    if (!order) return;
    _refreshPinsUI();
    return _topicPinOrderChain = _topicPinOrderChain.then(async () => {
      try {
        const res = await api("/api/super/topics/pin", { body: { order } });
        if (!Array.isArray(res?.pinned_topics) || opSeq < _topicPinAppliedSeq) return;
        serverHasPinnedTopics = true;
        markPinnedTopicsMigrated();
        _topicPinAppliedSeq = opSeq;
        sup.pinned_topics = res.pinned_topics.slice();
        syncPinnedTopicsFallbackFromState();
        _refreshPinsUI();
      } catch (err) { if (err?.message) toast(err.message, "attn", err.toastOpts || null); }
    });
  }
  async function toggleTopicClosed(rawTopic, wantClosed) {
    const topic = cleanTopicText(rawTopic), closed = !!wantClosed, tk = normalizeTopicKey(topic);
    if (!topic || topicCloseBusy) return false;
    topicCloseBusy = true;
    try {
      await api("/api/super/topics/close", { body: { topic, closed } });
      for (const k of ["topics", "threads"]) sup[k] = (sup[k] || []).map((t) => (t && normalizeTopicKey(t.topic) === tk ? { ...t, closed } : t));
      if (_threadTopicDetail && normalizeTopicKey(_threadTopicDetail.topic.topic) === tk) _threadTopicDetail = { ..._threadTopicDetail, topic: { ..._threadTopicDetail.topic, closed } };
      tsLRUDel("", topic);
      if (closed) clearLastUnpinnedTopicIfMatch({ topic });
      _topicInfoCache = _topicRenderKeyCache = null;
      _refreshPinsUI();
      toast(closed ? tx("topic.closedToast", "已结束「{topic}」", { topic }) : tx("topic.reopenedToast", "已重新打开「{topic}」", { topic }));
      return true;
    } catch (err) {
      toast(err?.code === "active_work" ? tx("topic.closeBlockedToast", "当前话题还有进行中的任务，暂时不能结束") : err?.message || tx("topic.closeFailedToast", "操作失败，请重试"), "attn", err?.toastOpts || null);
      return false;
    } finally { topicCloseBusy = false; }
  }

  function cleanTopicSpacesJS(raw) { return String(raw || "").replace(/[\r\n\t]+/g, " ").replace(/[\u0000-\u001F\u007F-\u009F]/g, "").replace(/\s+/g, " ").trim(); }
  function validateTopicRenameValue(raw, fromTopic = "") {
    const value = cleanTopicSpacesJS(raw), count = Array.from(value).length;
    if (!value) return { ok: false, noop: false, value: "", reason: "empty", message: tx("topic.errEmpty", "话题名不能为空") };
    if (fromTopic && (String(raw || "").trim() === fromTopic || value === fromTopic)) return { ok: true, noop: true, value: fromTopic, reason: "", message: "" };
    if (count > TOPIC_RENAME_MAX_RUNES) return { ok: false, noop: false, value, reason: "too_long", message: tx("topic.errTooLong", "最多 {max} 个字符（当前 {n}）", { max: TOPIC_RENAME_MAX_RUNES, n: count }) };
    return { ok: true, noop: false, value, reason: "", message: "" };
  }
  function isTopicRenameOrMergeActive() { return !!(topicMergePending || tsbRenameState || nbRenameState || isTcCtxOpen()); }
  function hideTopicMergeBar(surface = "all") {
    if (surface !== "all" && topicMergePending?.surface !== surface) return;
    topicMergeHintEl?.remove();
    topicMergeHintEl = topicMergePending = null;
  }
  function mkTopicEl(tag, cls, txt, attrs) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (txt) n.textContent = txt;
    for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, v);
    return n;
  }
  // The title is another topic's already: asks whether to merge into it, under the title being edited (surface "stage": the bar's).
  function showTopicMergeBar(surface, ctx, rawInput, data) {
    hideTopicMergeBar("all");
    const to = cleanTopicText(data?.merge_target || data?.to || rawInput || "");
    const el = mkTopicEl("div", surface === "notes" ? "topic-merge-hint is-notes" : "topic-merge-hint", "", { role: "alert", "aria-live": "polite", "data-no-sheet-pull": "" });
    const acts = mkTopicEl("span", "tmh-acts");
    const confirmBtn = mkTopicEl("button", "tmh-act is-confirm", tx("topic.mergeConfirm", "合并"), { type: "button", "data-merge-confirm": "1" });
    const cancelBtn = mkTopicEl("button", "tmh-act is-cancel", tx("common.cancel", "取消"), { type: "button", "data-merge-cancel": "1" });
    acts.append(confirmBtn, mkTopicEl("span", "tmh-sep", "·", { "aria-hidden": "true" }), cancelBtn);
    el.append(mkTopicEl("span", "tmh-text", tx("topic.mergeHintInline", "「{target}」已存在，是否合并？", { target: to })), acts);
    confirmBtn.addEventListener("click", (e) => { stopEv(e); if (topicMergePending?.el === el) submitTopicRename(surface, ctx, to, { allowMerge: true }); });
    cancelBtn.addEventListener("click", (e) => { stopEv(e); (surface === "stage" ? cancelStageTitleRename : cancelNotesTopicRename)(); });
    if (surface === "stage") tsbRenameErrEl.after(el);
    else if (nbRenameState?.wrap?.isConnected) nbRenameState.wrap.after(el);
    else thPopList.prepend(el);
    topicMergeHintEl = el;
    topicMergePending = { surface, ctx, rawInput, to, data, el, confirmBtn, cancelBtn };
  }
  function dismissTopicMergeBar(opts = {}) {
    const prev = topicMergePending;
    hideTopicMergeBar("all");
    if (opts.restoreFocus && prev) focusNS(prev.surface === "stage" ? tsbTitleInput : nbRenameState?.input);
  }
  function applyOptimisticTopicRenameLocal(ctx, nextTopic, res) {
    const from = String(ctx.fromTopic || ""), to = cleanTopicText(res?.to || nextTopic || "");
    if (!to) return;
    const eSet = new Set(ctx.entryIDs || []), wSet = new Set(ctx.workers || []), renamed = (t) => ({ ...t, topic: to, title: to, full_title: to });
    const swap = (k, hit, change) => { sup[k] = (sup[k] || []).map((x) => (x && hit(x) ? change(x) : x)); }; // rows are shared with the event stream
    swap("entries", (e) => (from ? e.topic === from : eSet.has(e.id)), (e) => ({ ...e, topic: to }));
    swap("workers", (w) => (from ? w.topic === from : wSet.has(w.name)), (w) => ({ ...w, topic: to }));
    for (const k of ["topics", "threads"]) swap(k, (t) => (from ? t.topic === from : t.root_id === ctx.rootId || t.entry_ids?.some((id) => eSet.has(id))), renamed);
    if (from && Array.isArray(sup.pinned_topics)) {
      const seen = new Set(), fk = normalizeTopicKey(from);
      sup.pinned_topics = sup.pinned_topics.map((p) => { const d = topicDisp(p); return normalizeTopicKey(d) === fk ? to : d; })
        .filter((d) => { const k = normalizeTopicKey(d); return k && !seen.has(k) && seen.add(k); });
      syncPinnedTopicsFallbackFromState();
    }
    stickyRenderedQuotes.clear();
    invalidateEntryCaches();
    tsLRUDel(ctx.rootId || "", from);
    tsLRUDel("", to);
    const fromKey = normalizeTopicKey(from);
    for (const rec of _topicScrollPos.values()) if (rec.rootId === ctx.rootId || (fromKey && rec.topicKey === fromKey)) rec.topicKey = normalizeTopicKey(to);
    _topicInfoCache = _topicRenderKeyCache = null;
    _tsbUiSig = "";
    syncReplyDraftTopic(sup);
    invalidateCalicoThreadsMenu();
  }
  function updateStageRenameFeedback(v, serverErr = "", opts = {}) {
    if (!tsbRenameState) return;
    const msg = serverErr || (!v.ok && (v.reason !== "empty" || opts.showEmptyErr) ? v.message : "");
    tsbRenameErrEl.textContent = msg;
    tsbRenameErrEl.hidden = !msg;
    tsbRenameForm.classList.toggle("is-invalid", !!msg);
    if (msg) tsbTitleInput.setAttribute("aria-invalid", "true");
    else tsbTitleInput.removeAttribute("aria-invalid");
  }
  function wireTopicRenameInput(input, form, { surface, getCtx, isActive, onInput, onCancel }) {
    const ime = trackIME(input);
    input.addEventListener("input", () => { if (!isActive()) return; hideTopicMergeBar(surface); onInput?.(); });
    input.addEventListener("keydown", (ev) => {
      ev.stopPropagation(); // typing here is no shortcut elsewhere
      if ((ev.key !== "Enter" && ev.key !== "Escape") || isIMEComposing(ev, ime)) return;
      ev.preventDefault();
      if (ev.key === "Escape") onCancel({ restoreFocus: true });
      else if (!ev.repeat && isActive() && !isPostCompositionSafariEnter(ev, ime)) submitTopicRename(surface, getCtx(), input.value);
    });
    input.addEventListener("blur", () => setTimeout(() => {
      if (!isActive() || topicRenameBusy || topicMergePending?.surface === surface || form.contains(document.activeElement)) return;
      submitTopicRename(surface, getCtx(), input.value, { fromBlur: true });
    }, 0));
    form.addEventListener("submit", (ev) => { stopEv(ev); if (!ime.composing && isActive()) submitTopicRename(surface, getCtx(), input.value); });
  }
  // Edits a topic's title in its tab. target: what the tab's menu was opened on.
  function startStageTitleRename(target, opts = {}) {
    const rootId = target?.rootId || "", fromTopic = target?.topic || "";
    if (topicRenameBusy || (!fromTopic && !isEntryId(rootId))) return;
    closeTcCtxMenu();
    if (nbRenameState) cancelNotesTopicRename();
    hideTopicMergeBar("all");
    const val = opts.initialValue ?? fromTopic;
    tsbRenameState = { gen: ++_stageRenameGen, key: target.key, rootId, fromTopic, topicKey: normalizeTopicKey(fromTopic) };
    tsbTitleInput.value = val;
    tsbTitleInput.placeholder = fromTopic ? tx("topic.renamePlaceholder", "输入新话题名") : tx("topic.unnamedPlaceholder", "输入话题名");
    updateStageRenameFeedback({ ok: true });
    _tsbUiSig = "";
    syncTopicStageUI();
    tsbRenameForm.scrollIntoView({ block: "nearest", inline: "nearest" });
    focusNS(tsbTitleInput);
    if (val) tsbTitleInput.select();
  }
  function cancelStageTitleRename(opts = {}) {
    const prev = tsbRenameState;
    if (!prev) return;
    updateStageRenameFeedback({ ok: true });
    tsbRenameState = null;
    _stageRenameGen++;
    if (!opts.keepMergeBar) hideTopicMergeBar("stage");
    _tsbUiSig = "";
    if (!opts.skipSync) syncTopicStageUI();
    if (opts.restoreFocus) focusNS(findTopicTab(prev) || tcTrackEl.querySelector(".tc-seg-item.is-selected"));
  }
  function startNotesTopicRename(btn, opts = {}) {
    const wrap = !topicRenameBusy ? btn?.closest?.(".th-row-wrap") : null;
    if (!wrap) return;
    cancelStageTitleRename();
    cancelNotesTopicRename();
    hideTopicMergeBar("all");
    const rootId = String(btn.dataset.thRenameRoot || "").trim(), fromTopic = cleanTopicText(btn.dataset.thRenameTopic || ""), val = opts.initialValue ?? fromTopic;
    const itemBtn = wrap.querySelector(".th-pop-item"), prevTabIndex = itemBtn?.getAttribute("tabindex") ?? null;
    itemBtn?.setAttribute("tabindex", "-1");
    itemBtn?.setAttribute("aria-hidden", "true");
    const form = mkTopicEl("form", "th-inline-form"), input = mkTopicEl("input", "th-inline-input", "", { "aria-label": fromTopic ? tx("topic.renameInputAria", "话题名称") : tx("topic.nameAria", "命名此话题") });
    Object.assign(input, { type: "text", maxLength: TOPIC_RENAME_MAX_RUNES, autocomplete: "off", spellcheck: false, enterKeyHint: "done", value: val, placeholder: fromTopic ? tx("topic.renamePlaceholderShort", "新话题名…") : tx("topic.unnamedPlaceholderShort", "输入话题名…") });
    form.append(input);
    wrap.classList.add("is-renaming");
    wrap.append(form);
    nbRenameState = { gen: ++_notesRenameGen, rootId, fromTopic, wrap, form, input, itemBtn, prevTabIndex };
    wireTopicRenameInput(input, form, { surface: "notes", getCtx: () => ({ rootId, fromTopic }), isActive: () => nbRenameState?.input === input, onCancel: cancelNotesTopicRename });
    focusNS(input);
    if (val) input.select();
  }
  function cancelNotesTopicRename(opts = {}) {
    const st = nbRenameState;
    if (!st) return;
    nbRenameState = null;
    _notesRenameGen++;
    if (!opts.keepMergeBar) hideTopicMergeBar("notes");
    st.form.remove();
    st.wrap.classList.remove("is-renaming");
    st.itemBtn?.removeAttribute("aria-hidden");
    if (st.prevTabIndex === null) st.itemBtn?.removeAttribute("tabindex");
    else st.itemBtn?.setAttribute("tabindex", st.prevTabIndex);
    invalidateCalicoThreadsMenu();
    renderCalicoThreadsMenu();
    if (opts.restoreFocus && st.rootId) focusNS(thPopList.querySelector(`[data-th-rename][data-th-rename-root="${CSS.escape(st.rootId)}"]`));
  }
  async function submitTopicRename(surface, ctx, rawInput, opts = {}) {
    if (topicRenameBusy) return false;
    const fromTopic = cleanTopicText(ctx?.fromTopic || ""), v = validateTopicRenameValue(rawInput, fromTopic), isStage = surface === "stage";
    const cancel = isStage ? cancelStageTitleRename : cancelNotesTopicRename, gen = isStage ? tsbRenameState?.gen : nbRenameState?.gen;
    const owns = () => (isStage ? tsbRenameState : nbRenameState)?.gen === gen; // the same edit is still open
    const fail = (msg, toastOpts = null) => {
      if (isStage && owns()) updateStageRenameFeedback(v, msg, { showEmptyErr: true });
      else {
        toast(msg || v.message, "attn", toastOpts);
        if (opts.fromBlur && owns()) cancel();
      }
      return false;
    };
    if (v.noop || (opts.fromBlur && v.reason === "empty")) { cancel({ restoreFocus: !opts.fromBlur }); return true; }
    if (!v.ok) return fail("");
    const rootId = String(ctx.rootId || "").trim();
    if (!fromTopic && !isEntryId(rootId)) return fail(tx("topic.errNoPersistedEntries", "消息尚未落盘，请稍后再命名"));
    topicRenameBusy = true;
    if (topicMergePending) topicMergePending.confirmBtn.disabled = true;
    let anchor = null;
    try {
      let body = { from: fromTopic, to: v.value }, entryIDs = [], workers = [];
      if (!fromTopic) {
        const th = resolveThread(computeReplyThreads(allKnownEntries()), rootId, rootId);
        entryIDs = th ? th.entryIDs.filter(isEntryId) : [rootId];
        workers = Object.entries(th?.workerLinks || {}).filter(([n, l]) => n && l?.owns).map(([n]) => n);
        body = { thread_root: rootId, to: v.value };
      }
      if (!opts.allowMerge) body.reject_merge = true;
      // Whether it is the topic shown, known before an event or the change below rewrites its messages; only then does a
      // new snapshot follow this rename (reconcileChatDeletion).
      const shown = !!activeThreadRoot && (activeThreadRoot === rootId || (!!fromTopic && activeTopicKey() === normalizeTopicKey(fromTopic)));
      const oldRootId = shown ? activeThreadRoot : rootId, seq = tdOpenSeq;
      if (shown) pendingTopicRenameAnchor = anchor = { oldRootId, to: v.value, newRootId: "", at: Date.now() };
      const res = await api("/api/super/topics/organize", { body }), to = cleanTopicText(res?.to || v.value), nextRoot = String(res?.root_id || rootId).trim();
      if (anchor && pendingTopicRenameAnchor === anchor) pendingTopicRenameAnchor = { oldRootId, to, newRootId: nextRoot, at: Date.now() };
      moveThreadDraft(fromTopic ? "#" + normalizeTopicKey(fromTopic) : rootId, "#" + normalizeTopicKey(to));
      if (owns()) { hideTopicMergeBar("all"); cancel({ skipSync: true }); }
      const wasRecent = _recentMatches({ rootId: oldRootId, topic: fromTopic });
      applyOptimisticTopicRenameLocal({ rootId, fromTopic, entryIDs, workers }, to, res);
      if (wasRecent) migrateLastUnpinnedTopicRoot(lastUnpinnedTopicRoot, nextRoot || oldRootId, to);
      let reload = false;
      if (shown && activeThreadRoot && seq === tdOpenSeq) {
        if (nextRoot && nextRoot !== activeThreadRoot) { activeThreadRoot = activeThreadAnchor = nextRoot; syncTopicFilterHash(nextRoot); }
        _topicFilterFallbackTopic = to;
        resetTopicPaging();
        tdRootFetchTried.clear();
        _lastMarkedRoot = null;
        reload = hasTopicSliceMissing(resolveActiveTopicThread());
      }
      renderCalicoThreadsMenu();
      syncTopicStageUI();
      if (reload) reconcileThreadDrawerAfterTopicRevision(activeThreadRoot, to);
      else if (view === "calico") renderSuper({ force: true, noEnterAnim: true });
      toast(opts.allowMerge || res?.merge_target ? tx("topic.mergedToast", "已合并到「{to}」", { to }) : fromTopic ? tx("topic.renamedToast", "已重命名为「{to}」", { to }) : tx("topic.namedToast", "已命名为「{to}」", { to }));
      return true;
    } catch (err) {
      if (anchor && pendingTopicRenameAnchor === anchor) pendingTopicRenameAnchor = null;
      if (err?.code === "merge_conflict" && err.data) {
        if (owns()) showTopicMergeBar(surface, { rootId, fromTopic }, rawInput, err.data);
        return false;
      }
      return fail(err?.message || tx("topic.renameFailed", "重命名失败，请重试"), err?.toastOpts || null);
    } finally {
      topicRenameBusy = false;
      if (topicMergePending) topicMergePending.confirmBtn.disabled = false;
    }
  }

  // ── The topic last opened that has no tab among the pinned ones: it keeps one after them, on this device. As in Collie.
  const LAST_UNPINNED_TOPIC_KEY = "calico.lastUnpinnedTopicRoot";
  const LAST_UNPINNED_TOPIC_META_KEY = "calico.lastUnpinnedTopicMeta";
  const ICON_TC_RECENT = '<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.5"/><path d="M8 4.8v3.3l2.1 1.3"/></svg>';
  var lastUnpinnedTopicRoot = (() => {
    try { return String((typeof localStorage !== "undefined" ? localStorage.getItem(LAST_UNPINNED_TOPIC_KEY) : "") || "").trim(); }
    catch { return ""; }
  })();
  function _normLastUnpinnedTopicMeta(raw, fallbackRoot = "") {
    if (!raw || typeof raw !== "object") return null;
    const topic = cleanTopicText(raw.topic || "");
    if (!topic) return null;
    const rootId = String(raw.rootId || fallbackRoot || "").trim();
    const title = cleanNotebookTitle(raw.title || "") || cleanTopicText(raw.title || "") || topic;
    const latestId = String(raw.latestId || rootId || "").trim();
    return { rootId, topic, title, latestId, offWindow: !!raw.offWindow };
  }
  var lastUnpinnedTopicMeta = (() => {
    if (!lastUnpinnedTopicRoot) return null;
    try {
      const raw = typeof localStorage !== "undefined" ? localStorage.getItem(LAST_UNPINNED_TOPIC_META_KEY) : "";
      if (!raw) return null;
      const parsed = _normLastUnpinnedTopicMeta(JSON.parse(raw), lastUnpinnedTopicRoot);
      return parsed && (!parsed.rootId || parsed.rootId === lastUnpinnedTopicRoot) ? parsed : null;
    } catch { return null; }
  })();
  function getLastUnpinnedTopicRoot() { return lastUnpinnedTopicRoot; }
  function getLastUnpinnedTopicMeta() { return lastUnpinnedTopicMeta ? { ...lastUnpinnedTopicMeta } : null; }
  function _sameRecentMeta(a, b) {
    if (!a && !b) return true;
    if (!a || !b) return false;
    return a.rootId === b.rootId && a.topic === b.topic && a.title === b.title && a.latestId === b.latestId && !!a.offWindow === !!b.offWindow;
  }
  function _saveLastUnpinnedTopicRoot(rootId, meta = undefined) {
    const next = String(rootId || "").trim();
    const nextMeta = next
      ? (meta === undefined
        ? (lastUnpinnedTopicMeta && lastUnpinnedTopicMeta.rootId === next ? lastUnpinnedTopicMeta : null)
        : _normLastUnpinnedTopicMeta(meta, next))
      : null;
    if (next === lastUnpinnedTopicRoot && _sameRecentMeta(nextMeta, lastUnpinnedTopicMeta)) return false;
    lastUnpinnedTopicRoot = next;
    lastUnpinnedTopicMeta = nextMeta;
    try {
      if (typeof localStorage !== "undefined") {
        if (next) {
          localStorage.setItem(LAST_UNPINNED_TOPIC_KEY, next);
          if (nextMeta) localStorage.setItem(LAST_UNPINNED_TOPIC_META_KEY, JSON.stringify(nextMeta));
          else localStorage.removeItem(LAST_UNPINNED_TOPIC_META_KEY);
        } else {
          localStorage.removeItem(LAST_UNPINNED_TOPIC_KEY);
          localStorage.removeItem(LAST_UNPINNED_TOPIC_META_KEY);
        }
      }
    } catch {}
    if (typeof scheduleSnapCacheWrite === "function") scheduleSnapCacheWrite();
    return true;
  }
  function restoreLastUnpinnedTopicRoot(rootId, meta = undefined) { return _saveLastUnpinnedTopicRoot(rootId, meta); }
  const _recentGroups = () => {
    const out = [...(sup?.topics || []), ...(sup?.threads || [])];
    const at = typeof activeThreadTopic === "function" ? activeThreadTopic() : null;
    if (at?.root_id) out.push(at);
    return out;
  };
  function _isInShownTopPins(rootId, topicKey, topPins = null) {
    const pins = Array.isArray(topPins)
      ? topPins
      : (typeof collectTopbarPinnedTopics === "function" && typeof collectNotebookTopicRows === "function"
        ? collectTopbarPinnedTopics(collectNotebookTopicRows().allRows)
        : []);
    return pins.some((p) => (rootId && p.rootId === rootId) || (topicKey && p.topicKey === topicKey));
  }
  function rememberRecentUnpinnedTopic(ctx = {}) {
    const rid = String(ctx.rootId || "").trim(), reId = String(ctx.reEntry || "").trim();
    const rawTopic = cleanTopicText(ctx.topic || (/^topic:/i.test(rid) ? rid.slice(6) : "")), tk = normalizeTopicKey(rawTopic);
    const supTopics = Array.isArray(sup?.topics) ? sup.topics : [];
    const supThreads = Array.isArray(sup?.threads) ? sup.threads : [];
    const at = typeof activeThreadTopic === "function" ? activeThreadTopic() : null;
    const findIn = (arr) => (rid && arr.find((g) => g && (g.root_id === rid || g.entry_ids?.includes?.(rid))))
      || (tk && arr.find((g) => g && normalizeTopicKey(g.topic || "") === tk))
      || (reId && arr.find((g) => g && (g.root_id === reId || g.latest_id === reId || g.entry_ids?.includes?.(reId))))
      || null;
    // Prefer sup.topics over activeThreadTopic() so a cross-window historical root_id aligns with the live sup.topics row.
    let supHit = findIn(supTopics);
    let hit = supHit || findIn(supThreads) || (at?.root_id ? findIn([at]) : null);
    if (!hit && reId) {
      const thInfo = ctx.info || (typeof computeReplyThreads === "function" ? computeReplyThreads(allKnownEntries()) : null);
      const mr = thInfo?.allMsgToRoot?.get?.(reId) || "";
      if (mr) {
        supHit = supTopics.find((g) => g && g.root_id === mr) || null;
        hit = supHit || supThreads.find((g) => g && g.root_id === mr) || thInfo?.allThreads?.get?.(mr) || null;
      }
    }
    const effRoot = String(supHit?.root_id || hit?.root_id || hit?.rootId || rid || "").trim();
    const effTopic = cleanTopicText(supHit?.topic || hit?.topic || rawTopic || ""), effTk = normalizeTopicKey(effTopic);
    if (!effRoot || !effTopic || supHit?.closed || hit?.closed || _isTopicClosedByKey(effTk) || _isInShownTopPins(effRoot, effTk)) return false;
    const effTitle = cleanNotebookTitle(supHit?.title || hit?.title || "") || cleanTopicText(supHit?.title || hit?.title || "") || effTopic;
    const effLatest = String(supHit?.latest_id || hit?.latest_id || hit?.latest?.id || effRoot).trim();
    return _saveLastUnpinnedTopicRoot(effRoot, {
      rootId: effRoot,
      topic: effTopic,
      title: effTitle,
      latestId: effLatest,
      offWindow: !supHit,
    });
  }
  function _recentMatches(ctx = {}) {
    if (!lastUnpinnedTopicRoot) return false;
    const rid = String(ctx.rootId || "").trim(), tk = normalizeTopicKey(ctx.topic || "");
    if (rid && rid === lastUnpinnedTopicRoot) return true;
    if (!tk) return false;
    if (/^topic:/i.test(lastUnpinnedTopicRoot) && normalizeTopicKey(lastUnpinnedTopicRoot.slice(6)) === tk) return true;
    if (lastUnpinnedTopicMeta?.topic && normalizeTopicKey(lastUnpinnedTopicMeta.topic) === tk) return true;
    const hit = _recentGroups().find((g) => g && g.root_id === lastUnpinnedTopicRoot);
    return !!(hit && normalizeTopicKey(hit.topic || "") === tk);
  }
  function clearLastUnpinnedTopicIfMatch(ctx = {}) { return _recentMatches(ctx) ? _saveLastUnpinnedTopicRoot("") : false; }
  function migrateLastUnpinnedTopicRoot(fromRoot, toRoot, nextTopic = "") {
    const from = String(fromRoot || "").trim(), to = String(toRoot || "").trim();
    if (!lastUnpinnedTopicRoot || !from) return false;
    const cleanNext = cleanTopicText(nextTopic || ""), tk = normalizeTopicKey(cleanNext);
    const matched = lastUnpinnedTopicRoot === from || (!!tk && _recentMatches({ rootId: from, topic: cleanNext }));
    if (!matched) return false;
    if (cleanNext && (_isInShownTopPins(to || from, tk) || _isTopicClosedByKey(tk))) return _saveLastUnpinnedTopicRoot("");
    if (!to) return false;
    const supTopics = Array.isArray(sup?.topics) ? sup.topics : [];
    const supHit = supTopics.find((g) => g && (g.root_id === to || (tk && normalizeTopicKey(g.topic || "") === tk))) || null;
    const effRoot = String(supHit?.root_id || to).trim();
    const effTopic = cleanTopicText(supHit?.topic || cleanNext || lastUnpinnedTopicMeta?.topic || "");
    const effTitle = cleanNotebookTitle(supHit?.title || "") || cleanTopicText(supHit?.title || "") || (cleanNext || lastUnpinnedTopicMeta?.title || effTopic);
    const effLatest = String(supHit?.latest_id || lastUnpinnedTopicMeta?.latestId || effRoot).trim();
    return _saveLastUnpinnedTopicRoot(effRoot, effTopic ? {
      rootId: effRoot,
      topic: effTopic,
      title: effTitle || effTopic,
      latestId: effLatest,
      offWindow: !supHit && !!lastUnpinnedTopicMeta?.offWindow,
    } : null);
  }
  function _isTopicClosedByKey(tk) {
    if (!tk) return false;
    for (const arr of [sup?.topics, sup?.threads]) if (Array.isArray(arr)) for (const x of arr) if (x && normalizeTopicKey(x.topic) === tk) return !!x.closed;
    const at = typeof activeThreadTopic === "function" ? activeThreadTopic() : null;
    return !!(at && normalizeTopicKey(at.topic) === tk && at.closed);
  }
  function resolveRecentUnpinnedTopicItem(nbData, topPins, canPrune = false) {
    if (!lastUnpinnedTopicRoot) return null;
    if (typeof isPendingChatDelete === "function" && isPendingChatDelete(lastUnpinnedTopicRoot)) {
      _saveLastUnpinnedTopicRoot("");
      return null;
    }
    const rows = nbData?.allRows || [];
    const meta = lastUnpinnedTopicMeta && (!lastUnpinnedTopicMeta.rootId || lastUnpinnedTopicMeta.rootId === lastUnpinnedTopicRoot)
      ? lastUnpinnedTopicMeta
      : null;
    const metaTk = normalizeTopicKey(meta?.topic || (/^topic:/i.test(lastUnpinnedTopicRoot) ? lastUnpinnedTopicRoot.slice(6) : ""));
    let row = rows.find((r) => r?.th?.rootId === lastUnpinnedTopicRoot) || null;
    if (!row && metaTk) {
      row = rows.find((r) => r?.th?.topicKey === metaTk) || null;
    }
    if (row) {
      const th = row.th || {}, topic = cleanTopicText(th.topic || ""), topicKey = normalizeTopicKey(topic), rootId = String(th.rootId || "").trim();
      const inTopPins = Array.isArray(topPins) && topPins.some((p) => (rootId && p.rootId === rootId) || (topicKey && p.topicKey === topicKey));
      if (!topic || row.isClosed || inTopPins) {
        if (canPrune) _saveLastUnpinnedTopicRoot("");
        return null;
      }
      const title = cleanNotebookTitle(th.title) || cleanTopicText(th.title) || topic || tx("drawer.threadTitle");
      const latestId = String(th.latest?.id || rootId || "").trim();
      const inSupTopics = Array.isArray(sup?.topics) && sup.topics.some((t) => t && (t.root_id === rootId || (topicKey && normalizeTopicKey(t.topic || "") === topicKey)));
      const nextOffWindow = !inSupTopics;
      if (rootId && (rootId !== lastUnpinnedTopicRoot || !meta || meta.topic !== topic || meta.title !== title || meta.offWindow !== nextOffWindow)) {
        _saveLastUnpinnedTopicRoot(rootId, { rootId, topic, title, latestId, offWindow: nextOffWindow });
      }
      return {
        key: rootId ? `r:${rootId}` : `t:${topicKey}`,
        rootId,
        latestId,
        topic,
        topicKey,
        title,
        status: topbarTopicStatus(row),
        isTemp: true,
        isRecent: true,
        isPinned: !!row.isPinned,
        isSelected: false,
      };
    }
    // Check quiet historical threads in sup.threads before considering off-window metadata fallback.
    const supThreads = Array.isArray(sup?.threads) ? sup.threads : [];
    const thMatch = supThreads.find((t) => t && (t.root_id === lastUnpinnedTopicRoot || (metaTk && normalizeTopicKey(t.topic || "") === metaTk))) || null;
    if (thMatch) {
      const topic = cleanTopicText(thMatch.topic || meta?.topic || ""), topicKey = normalizeTopicKey(topic), rootId = String(thMatch.root_id || lastUnpinnedTopicRoot || "").trim();
      const inTopPins = Array.isArray(topPins) && topPins.some((p) => (rootId && p.rootId === rootId) || (topicKey && p.topicKey === topicKey));
      if (!topic || thMatch.closed || _isTopicClosedByKey(topicKey) || inTopPins) {
        if (canPrune) _saveLastUnpinnedTopicRoot("");
        return null;
      }
      const title = cleanNotebookTitle(thMatch.title || "") || cleanTopicText(thMatch.title || "") || topic || tx("drawer.threadTitle");
      const latestId = String(thMatch.latest_id || rootId || "").trim();
      if (rootId && (rootId !== lastUnpinnedTopicRoot || !meta || meta.topic !== topic || meta.title !== title)) {
        _saveLastUnpinnedTopicRoot(rootId, { rootId, topic, title, latestId, offWindow: true });
      }
      return {
        key: rootId ? `r:${rootId}` : `t:${topicKey}`,
        rootId,
        latestId,
        topic,
        topicKey,
        title,
        status: "idle",
        isTemp: true,
        isRecent: true,
        isPinned: isTopicRowPinned({ rootId, topic, topicKey }),
        isSelected: false,
      };
    }
    // Preserve off-window (>24h / >200-entry) historical topics not shown in top 4 pins via lightweight metadata unless closed/deleted.
    if (meta?.topic && (meta.offWindow || !!sup?.earlier)) {
      const topic = cleanTopicText(meta.topic), topicKey = normalizeTopicKey(topic), rootId = lastUnpinnedTopicRoot;
      const inTopPins = Array.isArray(topPins) && topPins.some((p) => (rootId && p.rootId === rootId) || (topicKey && p.topicKey === topicKey));
      if (!topic || _isTopicClosedByKey(topicKey) || inTopPins) {
        if (canPrune) _saveLastUnpinnedTopicRoot("");
        return null;
      }
      return {
        key: rootId ? `r:${rootId}` : `t:${topicKey}`,
        rootId,
        latestId: String(meta.latestId || rootId || "").trim(),
        topic,
        topicKey,
        title: meta.title || topic || tx("drawer.threadTitle"),
        status: "idle",
        isTemp: true,
        isRecent: true,
        isPinned: isTopicRowPinned({ rootId, topic, topicKey }),
        isSelected: false,
      };
    }
    if (canPrune) _saveLastUnpinnedTopicRoot("");
    return null;
  }

  // ── The bar: the main chat, then the pinned topics, then the topic shown if it isn't one of them, else the one last opened.
  const _tcAnims = new Map();
  var _tcDrag = null, _tcNoClickUntil = 0;
  const topbarTopicStatus = (r) => (r.isClosed ? "idle" : r.hasBlockedWorker || r.pending ? "attn" : r.hasActiveWorker || r.hasCalicoBusy ? "running" : r.unread ? "attn" : "idle");
  function topicTab(r) {
    const th = r.th, topic = cleanTopicText(th.topic || (th._pinKey ? th.title : "")), rootId = th.rootId || "";
    return { key: rootId ? `r:${rootId}` : `t:${normalizeTopicKey(topic)}`, rootId, latestId: th.latest?.id || rootId, topic, topicKey: normalizeTopicKey(topic), title: cleanNotebookTitle(th.title) || topic || tx("drawer.threadTitle", "话题线"), status: topbarTopicStatus(r) };
  }
  const sameTopicTab = (it, st) => it.key === st.key || (!!st.rootId && it.rootId === st.rootId) || (!!st.topicKey && normalizeTopicKey(it.topic) === st.topicKey);
  const findTopicTab = (st) => [...tcTrackEl.querySelectorAll(".tc-pin-item")].find((b) => sameTopicTab({ key: b.dataset.tcKey, rootId: b.dataset.tcRoot, topic: b.dataset.tcTopic }, st));
  function collectTopbarPinnedTopics(rows) {
    const order = computeEffectivePinnedTopicsRecords().map((p) => extractPinnedTopicKeys(p)), seen = new Set();
    const rank = (r) => { const keys = topicCandidatePinKeys(r.th), i = order.findIndex((ks) => ks.some((k) => keys.includes(k))); return i < 0 ? order.length : i; };
    return rows.filter((r) => r.isPinned && !r.isClosed).map((r) => [rank(r), r]).sort((a, b) => a[0] - b[0]).map(([, r]) => topicTab(r))
      .filter((it) => { const k = normalizeTopicKey(it.topic) || it.rootId; return !seen.has(k) && seen.add(k); }).slice(0, TOPBAR_MAX_PINS);
  }
  // Brings the bar, the composer's placeholder and its draft in line with the topic shown. rows: the notebook's
  // (collectNotebookTopicRows), when its caller has them.
  function syncTopicStageUI(rows = null) {
    const active = !!activeThreadRoot, today = syncTodayPane(), input = $("#super-input"), gated = input?.dataset?.onbGated === "1" || !!cachePreAuth;
    const pinned = pinnedTopicsLocal.size || sup.pinned_topics?.length || (!serverHasPinnedTopics && loadPinnedTopicsFallback().length);
    rows ||= active || pinned || lastUnpinnedTopicRoot ? collectNotebookTopicRows().allRows : [];
    const items = pinned ? collectTopbarPinnedTopics(rows) : [];
    const known = liveSuperSynced || (booted && !hydratedFromCache && !!(sup.chat_revision || sup.topics?.length || sup.entries?.length)); // else a topic not here may just not have come yet
    const recent = resolveRecentUnpinnedTopicItem({ allRows: rows }, items, !gated && known);
    const info = active || pendingTopicSwitch ? computeReplyThreads(allKnownEntries()) : null, to = composerThread(info), title = cleanTopicText(to?.topic);
    if (superDraftKey !== (to ? topicDraftKeyOf(to) : MAIN_DRAFT)) showSuperDraft(to, info); // also when renamed, or its first message changed
    if (active) {
      const th = resolveActiveTopicThread(info), key = activeTopicKey(th);
      let cur = items.find((it) => it.rootId === activeThreadRoot || (key && normalizeTopicKey(it.topic) === key));
      if (!cur) {
        const r = rows.find((x) => x.th.rootId === activeThreadRoot || (key && x.th.topicKey === key)) || { th: th || { rootId: activeThreadRoot, topic: _topicFilterFallbackTopic, title: _topicFilterFallbackTopic } };
        const tab = topicTab(r), isPinned = !!r.isPinned && !r.isClosed, isRecent = isPinned || _recentMatches({ rootId: activeThreadRoot, topic: tab.topic }); // pinned: one too many for the bar
        items.push(cur = { ...tab, key: (isRecent && !isPinned && recent?.key) || `r:${activeThreadRoot}`, rootId: activeThreadRoot, isTemp: true, isRecent, isPinned });
      }
      cur.isSelected = true;
    }
    if (recent && !items.some((it) => it.isTemp)) items.push(recent);
    const renamed = tsbRenameState && items.find((it) => sameTopicTab(it, tsbRenameState));
    if (tsbRenameState && !renamed) cancelStageTitleRename({ skipSync: true }); // its tab is gone: closed, unpinned or merged elsewhere
    const sig = JSON.stringify([active, today, gated, curLang(), items, renamed?.key || "", !!to, title]);
    if (sig === _tsbUiSig) return;
    _tsbUiSig = sig;
    $("#v-calico")?.classList?.toggle("is-topic-filtered", active);
    syncSideTopic();
    if (input && !gated) {
      superInputEl().placeholder = !to ? tx("calico.inputPlaceholder", "告诉 Calico 你要做什么…") : title ? tx("topic.inputPh", "在「{topic}」里说…", { topic: title }) : tx("topic.inputPhUnnamed", "在此话题里说…");
    }
    const wasHidden = tsbEl.hidden;
    tsbEl.hidden = gated;
    syncTopbarPinnedDom(items, !active && !today, renamed, wasHidden || tsbEl.hidden);
  }
  function animateTab(el, frames, duration, done) {
    _tcAnims.get(el)?.cancel();
    const a = el.animate(frames, { duration, easing: "cubic-bezier(0.22, 1, 0.36, 1)" });
    _tcAnims.set(el, a);
    a.onfinish = a.oncancel = () => { if (_tcAnims.get(el) === a) _tcAnims.delete(el); done?.(); };
  }
  // The topics scroll under the two fixed tabs, however wide those are: only a topic's tab has to be brought into sight.
  function fitTopicBar() {
    const main = tcMainBtn.offsetWidth;
    tcTrackEl.style.setProperty("--tc-main", `${main + 3}px`);
    tcTrackEl.style.setProperty("--tc-fixed", `${main + tcTodayBtn.offsetWidth + 9}px`);
    if (tcTrackEl.scrollWidth > tcTrackEl.clientWidth + 1) tcTrackEl.querySelector(".tc-pin-item.is-selected:not([hidden])")?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }
  if (tcMainBtn && typeof ResizeObserver === "function") { // drawn while another page shows, they have no width yet
    const ro = new ResizeObserver(fitTopicBar);
    for (const b of [tcMainBtn, tcTodayBtn]) ro.observe(b);
  }
  function syncTopbarPinnedDom(items, mainSelected, renamed, still) {
    const tabs = () => [...tcTrackEl.querySelectorAll(".tc-seg-item:not([hidden]), .tc-sep:not([hidden])")], selected = () => tcTrackEl.querySelector(".tc-seg-item.is-selected:not([hidden])");
    const anim = !still && !renamed && !_tcDrag?.started && gmLive(), before = anim ? new Map(tabs().map((el) => [el, el.getBoundingClientRect().left])) : null;
    const prevSel = selected(), prevAt = anim && prevSel ? [prevSel.offsetLeft, prevSel.offsetWidth] : null;
    tcMainBtn.classList.toggle("is-selected", mainSelected);
    tcMainBtn.setAttribute("aria-pressed", String(mainSelected));
    tcTodayBtn.classList.toggle("is-selected", todayOpen);
    tcTodayBtn.setAttribute("aria-pressed", String(todayOpen));
    tcMainSep.hidden = !items.length;
    const had = new Map([...tcTrackEl.querySelectorAll(".tc-pin-item")].map((b) => [b.dataset.tcKey, b])), fresh = [];
    const nodes = items.map((it) => {
      let b = had.get(it.key);
      if (!b) {
        const lbl = mkTopicEl("span", "tc-pin-lbl");
        b = mkTopicEl("button", "", "", { type: "button" });
        b._parts = [mkTopicEl("span", "", "", { "aria-hidden": "true" }), lbl, mkTopicEl("span", "tc-pin-txt"), mkTopicEl("span", "tc-recent-ico", "", { "aria-hidden": "true" })];
        b._parts[3].innerHTML = ICON_TC_RECENT;
        lbl.appendChild(b._parts[2]);
        for (const el of [b._parts[0], b._parts[3], lbl]) b.appendChild(el);
        fresh.push(b);
      }
      had.delete(it.key);
      const [dot, lbl, txt, ico] = b._parts, clock = !!it.isRecent && !it.isPinned;
      b.className = `tc-seg-item tc-pin-item${it.isSelected ? " is-selected" : ""}${it.isTemp ? " is-temp" : ""}${it.isRecent ? " is-recent" : ""}`;
      Object.assign(b.dataset, { tcKey: it.key, tcRoot: it.rootId, tcTopic: it.topic, tcLatest: it.latestId, tcStatus: it.status, tcTitle: it.title });
      b.setAttribute("aria-pressed", String(!!it.isSelected));
      b.title = clock ? tx("topic.recentSlotTitle", "最近打开 · {title}", { title: it.title }) : it.title;
      if (clock) b.setAttribute("aria-description", tx("topic.recentSlotHint", "最近打开的未置顶话题"));
      else b.removeAttribute("aria-description");
      ico.hidden = !clock;
      b.hidden = it === renamed;
      dot.className = `tc-pin-dot is-${it.status}`;
      dot.hidden = it.status === "idle";
      if (lbl.dataset.lbl !== it.title) { lbl.dataset.lbl = it.title; txt.textContent = it.title; }
      return b;
    });
    for (const b of had.values()) b.remove();
    tsbRenameForm.hidden = !renamed;
    if (!renamed && tsbRenameForm.parentNode !== tsbEl) tsbEl.append(tsbRenameForm);
    // The title being edited stays put, the tabs go around it: moved, it would lose the focus and what an IME is composing.
    let ref = null;
    const order = nodes.flatMap((b) => (b.hidden ? [tsbRenameForm, b] : [b])), at = items.findIndex((it) => it.isRecent);
    tcRecentSep.hidden = at < 1; // alone, the line after Today is enough
    if (at > 0) order.splice(order.indexOf(nodes[at]) - (nodes[at].hidden ? 1 : 0), 0, tcRecentSep);
    for (const el of order.reverse()) {
      const here = el.parentNode === tcTrackEl;
      if (!here || (el.nextSibling !== ref && el !== tsbRenameForm)) here && tcTrackEl.moveBefore ? tcTrackEl.moveBefore(el, ref) : tcTrackEl.insertBefore(el, ref);
      ref = el;
    }
    fitTopicBar();
    const sel = selected();
    if (!anim) return;
    let moved = false;
    for (const el of tabs()) {
      const dx = before.has(el) ? before.get(el) - el.getBoundingClientRect().left : 0;
      if (Math.abs(dx) >= 1 && Math.abs(dx) <= 600) { moved = true; animateTab(el, [{ transform: `translate3d(${dx.toFixed(1)}px, 0, 0)` }, { transform: "none" }], 190); }
    }
    for (const el of fresh) animateTab(el, [{ opacity: 0, transform: "scale(0.96)" }, { opacity: 1, transform: "none" }], 170);
    if (moved || !prevAt || !sel || sel === prevSel || !prevSel.isConnected || !(sel.offsetWidth > 0)) return;
    // The highlight glides from the tab left to the one shown.
    tcThumbEl.hidden = false;
    Object.assign(tcThumbEl.style, { left: `${sel.offsetLeft}px`, width: `${sel.offsetWidth}px` });
    tcTrackEl.classList.add("is-gliding");
    animateTab(tcThumbEl, [{ transform: `translate3d(${(prevAt[0] - sel.offsetLeft).toFixed(1)}px, 0, 0) scaleX(${(prevAt[1] / sel.offsetWidth).toFixed(4)})` }, { transform: "none" }], 190, () => {
      if (_tcAnims.has(tcThumbEl)) return; // another glide took over
      tcThumbEl.hidden = true;
      tcTrackEl.classList.remove("is-gliding");
    });
  }

  // The room for the tabs changes with the drawers and the notebook beside them: the one shown stays in sight.
  if (typeof ResizeObserver === "function") new ResizeObserver(() => tcTrackEl.querySelector(".tc-pin-item.is-selected")?.scrollIntoView({ block: "nearest", inline: "nearest" })).observe(tcTrackEl);

  // A mouse wheel moves the tabs along when they do not all fit. As in Collie.
  tcTrackEl?.addEventListener?.("wheel", (e) => {
    if (!e || tcTrackEl.scrollWidth <= tcTrackEl.clientWidth + 1) return;
    if (Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return;
    tcTrackEl.scrollLeft += e.deltaY;
    e.preventDefault?.();
  }, { passive: false });

  // A tab's menu: right click, or the menu key or arrow down on it.
  let _tcCtxTarget = null;
  const isTcCtxOpen = () => !!_tcCtxTarget;
  function closeTcCtxMenu(opts = {}) {
    if (!_tcCtxTarget) return;
    const { opener } = _tcCtxTarget;
    _tcCtxTarget = null;
    tcCtxMenu.hidePopover();
    if (opts.restoreFocus) focusNS(opener);
  }
  function openTcCtxMenu(btn, x, y) {
    const topic = topicDisp(btn.dataset.tcTopic), rootId = btn.dataset.tcRoot, topicKey = normalizeTopicKey(topic);
    if (!topic && !isEntryId(rootId)) return;
    const row = (sup.topics || []).find((t) => t && ((topicKey && normalizeTopicKey(t.topic) === topicKey) || t.root_id === rootId)) || (activeThreadRoot === rootId ? activeThreadTopic() : null);
    const closed = !!row?.closed, pinned = !!topic && isTopicRowPinned({ rootId, topic, topicKey });
    _tcCtxTarget = { key: btn.dataset.tcKey, rootId, topic, title: btn.dataset.tcTitle, closed, opener: btn };
    tcCtxPinBtn.textContent = pinned ? tx("notes.unpinTopic", "取消置顶话题") : tx("notes.pinTopic", "置顶话题");
    tcCtxRenameBtn.textContent = topic ? tx("topic.renameTitle", "重命名话题") : tx("topic.nameTitle", "命名此话题");
    tcCtxCloseBtn.textContent = closed ? tx("topic.reopenAction", "重新打开话题") : tx("topic.closeAction", "结束话题");
    tcCtxPinBtn.hidden = tcCtxCloseBtn.hidden = tcCtxSep.hidden = !topic;
    tcCtxRenameBtn.disabled = topicRenameBusy;
    tcCtxCloseBtn.disabled = topicCloseBusy;
    if (!tcCtxMenu.matches(":popover-open")) tcCtxMenu.showPopover();
    const r = btn.getBoundingClientRect(), at = (v, max) => `${Math.round(Math.max(8, Math.min(v, max - 8)))}px`;
    tcCtxMenu.style.left = at(x || r.left, innerWidth - tcCtxMenu.offsetWidth);
    tcCtxMenu.style.top = at(y || r.bottom + 6, innerHeight - tcCtxMenu.offsetHeight);
    focusNS(tcCtxList.querySelector("button:not([hidden]):not(:disabled)"));
  }
  const onCtxAct = (btn, act) => btn?.addEventListener("click", (e) => { stopEv(e); const t = _tcCtxTarget; closeTcCtxMenu(); if (t) act(t); });
  onCtxAct(tcCtxPinBtn, (t) => toggleTopicPin(normalizePinnedTopicKey(t.topic), t.rootId, t.topic, t.title));
  onCtxAct(tcCtxRenameBtn, (t) => startStageTitleRename(t));
  onCtxAct(tcCtxCloseBtn, (t) => toggleTopicClosed(t.topic, !t.closed));
  tcCtxList?.addEventListener("keydown", (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const items = [...tcCtxList.querySelectorAll("button:not([hidden]):not(:disabled)")];
    focusNS(items[(items.indexOf(document.activeElement) + step + items.length) % items.length]);
  });

  tsbEl?.addEventListener("click", (e) => {
    if (performance.now() < _tcNoClickUntil) { stopEv(e); return; }
    if (e.target.closest(".tc-main-item")) { (todayOpen ? closeToday : exitTopicFilter)(); return; }
    if (e.target.closest(".tc-today-item")) { openToday(); return; }
    const b = e.target.closest(".tc-pin-item");
    if (!b) return;
    if (b.classList.contains("is-selected")) { callOffTopicSwitch(); return; } // another was on its way
    const { tcRoot: root, tcTopic: topic, tcLatest: latest } = b.dataset;
    if (root) enterTopicFilter(root, "", latest || root, { defaultBottom: true, fallbackTopic: topic });
    else openTopicByTitle(topic);
  });
  tsbEl?.addEventListener("contextmenu", (e) => {
    const b = e.target.closest(".tc-pin-item");
    if (b) { stopEv(e); openTcCtxMenu(b, e.clientX, e.clientY); }
  });
  tsbEl?.addEventListener("keydown", (e) => {
    const b = e.target.closest(".tc-pin-item");
    if (b && (e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey) || e.key === "ArrowDown")) { stopEv(e); openTcCtxMenu(b); }
  });
  // Pinned tabs are dragged into another order.
  tsbEl?.addEventListener("pointerdown", (e) => {
    const item = e.target.closest(".tc-pin-item:not(.is-temp)");
    if (!item || e.button !== 0 || e.pointerType === "touch" || tsbRenameState) return;
    const slots = [...tcTrackEl.querySelectorAll(".tc-pin-item:not(.is-temp)")], from = slots.indexOf(item);
    if (slots.length > 1) _tcDrag = { id: e.pointerId, item, x: e.clientX, started: false, slots, rects: slots.map((el) => el.getBoundingClientRect()), from, to: from };
  });
  document.addEventListener("pointermove", (e) => {
    const d = _tcDrag;
    if (!d || e.pointerId !== d.id) return;
    const dx = e.clientX - d.x;
    if (!d.started) {
      if (Math.abs(dx) < 6) return;
      d.started = true;
      closeTcCtxMenu();
      try { d.item.setPointerCapture(d.id); } catch {}
      document.documentElement.classList.add("tc-dragging");
      d.item.classList.add("is-dragging");
    }
    const { rects, from } = d, w = rects[from].width + (rects[1].left - rects[0].right);
    const mid = rects[from].left + rects[from].width / 2 + dx;
    d.to = rects.reduce((to, r, i) => (i < from && mid < r.left + r.width / 2 ? Math.min(to, i) : i > from && mid > r.left + r.width / 2 ? Math.max(to, i) : to), from);
    d.item.style.translate = `${Math.round(dx)}px 0`;
    d.slots.forEach((el, i) => { if (i !== from) el.style.translate = i > from && i <= d.to ? `${-w}px 0` : i < from && i >= d.to ? `${w}px 0` : ""; });
  });
  function endTopicTabDrag(commit) {
    const d = _tcDrag;
    _tcDrag = null;
    if (!d?.started) return;
    _tcNoClickUntil = performance.now() + 260;
    document.documentElement.classList.remove("tc-dragging");
    d.item.classList.remove("is-dragging");
    for (const el of d.slots) el.style.translate = "";
    if (!commit || d.to === d.from) return;
    const next = d.slots.slice();
    next.splice(d.to, 0, ...next.splice(d.from, 1));
    reorderPinnedTopics(next.map((el) => el.dataset.tcTopic));
  }
  document.addEventListener("pointerup", (e) => { if (_tcDrag?.id === e.pointerId) endTopicTabDrag(true); });
  document.addEventListener("pointercancel", (e) => { if (_tcDrag?.id === e.pointerId) endTopicTabDrag(false); });
  addEventListener("blur", () => endTopicTabDrag(false));

  if (tsbTitleInput) wireTopicRenameInput(tsbTitleInput, tsbRenameForm, {
    surface: "stage", getCtx: () => tsbRenameState, isActive: () => !!tsbRenameState,
    onInput: () => updateStageRenameFeedback(validateTopicRenameValue(tsbTitleInput.value, tsbRenameState.fromTopic)),
    onCancel: cancelStageTitleRename,
  });
  document.addEventListener("pointerdown", (e) => {
    if (_tcCtxTarget && !tcCtxMenu.contains(e.target)) closeTcCtxMenu();
    const m = topicMergePending;
    if (m && !topicRenameBusy && !m.el.contains(e.target) && !(m.surface === "stage" ? tsbRenameForm : nbRenameState?.form)?.contains(e.target)) (m.surface === "stage" ? cancelStageTitleRename : cancelNotesTopicRename)();
  }, true);
  $("#super-thread")?.addEventListener("click", (e) => {
    const dir = activeThreadRoot && e.target.closest?.("[data-topic-page]")?.dataset.topicPage;
    if (dir) { stopEv(e); loadThreadPage(dir); }
  });
  // Escape: what is open over the topic first, then back to the main chat, or to Today; typed text is no reason to stay, it is kept.
  const isFreeEscape = (e) => e.key === "Escape" && !e.defaultPrevented && !e.isComposing && e.keyCode !== 229;
  document.addEventListener("keydown", (e) => {
    if (!isFreeEscape(e)) return;
    if (_tcDrag?.started) { e.preventDefault(); endTopicTabDrag(false); return; }
    const close = isTcCtxOpen() ? closeTcCtxMenu : topicMergePending ? dismissTopicMergeBar : tsbRenameState ? cancelStageTitleRename : nbRenameState ? cancelNotesTopicRename : null;
    if (close) { e.preventDefault(); close({ restoreFocus: true }); }
  });
  // On the window: whatever else closes at an Escape is a listener of the document, and says so (preventDefault).
  addEventListener("keydown", (e) => {
    if (!isFreeEscape(e) || view !== "calico" || (!activeThreadRoot && !pendingTopicSwitch && !todayOpen)) return;
    const ae = document.activeElement;
    if (ae && (/^(INPUT|TEXTAREA|SELECT)$/.test(ae.tagName) || ae.isContentEditable) && !inputHasFocus(superInputEl())) return;
    if (document.querySelector("dialog[open], [popover]:popover-open:not(#toasts, #proj-undo)") || superSearchOpen || pickOpen || dirCtx || chpOpen || pendingOpen || sideOverlayOpen || openInlineDecisionId
      || isSuperCiteSuggestOpen() || (notesOpen && !isWideNotesViewport()) || isAnyRightDrawerOpen()) return;
    e.preventDefault();
    if (todayOpen) closeToday();
    else if (_todayPlace?.root === activeThreadRoot) openToday(_todayPlace.date); // opened from there
    else exitTopicFilter();
  });
