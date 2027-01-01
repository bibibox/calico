  // Personal chats read whole turns by log offset. While they reach the live tail
  // they use the stream's normal joined list. Further back, _reading is a separate
  // slice: no stream patch, echo, or kept tail ever takes its indexes for live ones.
  const CHAT_PAGE_LIMIT = 180; // a scrolling page and some context, soft for long turns and a selection
  function useChatPages(el, opts) {
    const card = sessCardOf(el);
    // A saved place can arrive before the overview. Try the bounded read first.
    return !!(el._reading || el._pages.log || card?.ov?.log || (opts?.from != null && !card?.ov));
  }

  function showChatTail(el) {
    el._earlierAhead?.abort();
    if (!el._reading) return;
    el._reading = null;
    el._earlierFailed = false;
    el._workSteps.clear();
    drawChatPage(el);
  }

  // A matching first live message alone cannot revive a rejected log.
  // Drop both its kept prefix and the one a later draw would cache again.
  function discardChatPages(el, message) {
    el._earlierAhead?.abort();
    el._earlierTerminal = true;
    el._pages.expired = message;
    el._pages.log = "";
    clearThreadEarlierCache(el._earlierIdentity);
    if (el._earlierIdentity) threadCache.delete(el._earlierIdentity);
    // Keep previously read steps on the visible tail. Pending reads
    // belong to the old map and must never leave a loading row behind.
    el._workSteps = new Map([...el._workSteps].filter(([, steps]) => steps));
    for (const turn of el._tlTurns || []) {
      for (const seg of turn.segments) if (seg.lazyWork) pickTlRow(el, seg.segKey, false);
    }
    el._reading = el._older = el._view = el._grp = null;
    el._olderEarlier = 0;
    el._sig = ""; // the loading rows may have opened since the last draw
    drawChatPage(el);
    toast(message, "attn", { key: "chat-page:" + el._pages.url });
  }

  // Sending wins even if a jump is waiting for a prefetch to abort.
  function followSentChat(th) {
    const card = sessCardOf(th);
    if (card) card.jumpSeq++;
    th._restore = null;
    showChatTail(th);
    stick(th, true);
  }

  // The live feed keeps its tail, notification count and composer current
  // without grouping or patching the historical DOM on every streamed token.
  function syncReadingTail(el) {
    const card = sessCardOf(el);
    pokeSessOverview(card);
    syncSessTurnCurSoon(card);
    if (el.id === "thread" && el._copyMsgs) syncPlan(readingPlan(el, resolveThreadLiveContext(el)), true);
  }
  function readingPlan(el, live) {
    return planCards(el, groupThreadMsgs(el._msgs, live), el._msgs, live);
  }
  function drawChatPage(el) {
    cancelThreadScrollPin(el);
    stopStreamBottomFollow(el);
    el._restore = null;
    el._skipAutoStick = true;
    try { el._redraw?.(); }
    finally { el._skipAutoStick = false; }
  }

  // An oversized turn has stable parts, each with its own DOM and reading
  // position. Leave the original message and turn ids intact for actions.
  function chatPageMessages(page) {
    const msgs = page.messages || [];
    if (!page.continued || !msgs.length) return msgs;
    const copy = msgs.slice();
    copy[0] = { ...copy[0], _partAt: page.earlier };
    return copy;
  }
  function chatBoundary(m) {
    return m._partAt ?? (m.kind === "user" ? turnAt(m) : -1);
  }

  // Retain the turn being read (including one that grew while the fetch ran)
  // and the reader's selection. Cut only at a user line or stable part.
  function chatPageCut(el, msgs, forward, added = 0) {
    if (msgs.length <= CHAT_PAGE_LIMIT) return -1;
    const sel = document.getSelection?.();
    if (sel && !sel.isCollapsed && sel.containsNode(el, true)) return -1;
    const sc = scroller(el), rect = sc.getBoundingClientRect();
    // Keep some of the old page too. The incoming messages have no DOM
    // yet, so a cut within them could never pass the visibility check.
    const keep = Math.max(120, added + 60);
    const i = forward
      ? msgs.findLastIndex((m, j) => j <= msgs.length - keep && chatBoundary(m) > 0)
      : msgs.findIndex((m, j) => j >= keep && chatBoundary(m) > 0);
    if (i <= 0) return -1;
    const node = findNodeByTurnId(el, msgs[i]._partAt ? "part-" + msgs[i]._partAt : msgs[i].turn_id);
    if (!node) return -1;
    const edge = node.getBoundingClientRect().top;
    return (forward ? edge < rect.top - sc.clientHeight : edge > rect.bottom + sc.clientHeight) ? i : -1;
  }

  function joinChatPage(el, r, dir) {
    const prev = el._reading;
    let msgs = chatPageMessages(r), earlier = r.earlier, later = r.later, base = -msgs.length;
    if (dir === "before") {
      const older = prev?.messages || el._older || [];
      base += prev?.base ?? -(older.prepended || 0);
      msgs = msgs.concat(older);
      later = prev?.later || el._liveEarlier;
      const cut = chatPageCut(el, msgs, false, r.messages.length);
      if (cut > 0) {
        later = chatBoundary(msgs[cut]);
        msgs.length = cut;
      }
    } else if (dir === "after") {
      earlier = prev.earlier;
      base = prev.base;
      msgs = prev.messages.concat(msgs);
      const cut = chatPageCut(el, msgs, true, r.messages.length);
      if (cut > 0) {
        earlier = chatBoundary(msgs[cut]);
        base += cut;
        msgs = msgs.slice(cut);
      }
    }
    setChatPage(el, msgs, earlier, later, base);
    if (dir === "at") drawChatPage(el);
    else redrawAroundAnchor(el, dir === "before");
    loadOpenWork(el);
  }

  // While following a busy chat the feed can move many more turns from
  // _msgs into _older without a single page request. Trim on those moves too.
  function trimChatTail(el) {
    const msgs = el._older, base = -(msgs.prepended || 0);
    if (msgs.length <= CHAT_PAGE_LIMIT) return;
    const start = chatPageCut(el, msgs, true);
    if (start > 0) {
      setChatPage(el, msgs.slice(start), chatBoundary(msgs[start]), el._liveEarlier, base + start);
    } else {
      const end = chatPageCut(el, msgs, false);
      if (end > 0) setChatPage(el, msgs.slice(0, end), el._olderEarlier, chatBoundary(msgs[end]), base);
    }
  }

  function setChatPage(el, msgs, earlier, later, base) {
    if (later === el._liveEarlier) {
      el._reading = null;
      el._older = msgs;
      el._older.prepended = -base;
      el._olderEarlier = earlier;
    } else {
      el._reading = { messages: msgs, earlier, later, base };
      el._older = null;
      el._olderEarlier = 0;
    }
    el._view = null;
    // A quiet feed can reconnect with a new base before any patch has
    // had a chance to save this joined page. Never cache a detached slice.
    if (el._older && el._earlierIdentity) keepThreadEarlier(el._earlierIdentity, threadMsgs(el), earlier, el._pages.log);
    if (el._workSteps.size) {
      const kept = new Set((el._reading?.messages || threadMsgs(el)).filter(m => m.kind === "work").map(m => m.block));
      for (const k of el._workSteps.keys()) if (!kept.has(k)) el._workSteps.delete(k);
    }
  }

  async function loadChatPage(el, opts) {
    if (!el._msgs || el._earlierTerminal) return;
    const source = el._pages, gen = el._earlierGen;
    const dir = opts?.from != null ? "at" : opts?.later ? "after" : "before";
    const ctrl = el._earlierAhead = new AbortController();
    if (dir === "at") el._seek = ctrl;
    el._loadingLater = dir === "after";
    el._loadingEarlier = true;
    el._earlierFailed = el._earlierLeaving = el._keepEmptyEarlierSlot = false;
    clearEarlierLoadTimers(el);
    const current = () => gen === el._earlierGen && !ctrl.signal.aborted;
    if (dir === "before") {
      el._earlierLoadingDelayTimer = setTimeout(() => {
        if (!current()) return;
        el._earlierLoadingVisual = true;
        syncEarlierRowPreservingScroll(el, "loading", { ready: true });
      }, WD_EARLIER_AUTO_DELAY_MS);
    }
    let r;
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        const stop = el._liveEarlier;
        const cursor = dir === "at" ? opts.from : dir === "after" ? el._reading.later : earlierCursor(el);
        if (dir !== "before" && (!stop || cursor >= stop)) {
          if (el._reading) showChatTail(el);
          return;
        }
        const log = source.log || sessCardOf(el)?.ov?.log;
        let url = source.url + "window=1&" + dir + "=" + cursor;
        if (dir !== "before") url += "&stop=" + stop;
        if (log) url += "&log=" + encodeURIComponent(log);
        const start = performance.now();
        r = await api(url, { signal: ctrl.signal });
        source.pageMs = performance.now() - start;
        if (dir !== "at") await touchScrollStill(el, ctrl.signal);
        if (!current() || el.offsetParent === null) return;
        // The live feed can slide its first turn during a read. Never join over a gap.
        if (dir === "before" ? cursor === earlierCursor(el) : stop === el._liveEarlier) break;
        r = null;
      }
    } catch (err) {
      if (!current()) return;
      el._earlierFailed = true;
      // An offset from another log is never retried against this one. A
      // transcript reset or reopening supplies a fresh overview and cursor.
      if (err?.code === "log_changed") return discardChatPages(el, err.message);
      if (err?.status === 404 || err?.code === "pane_agent_gone") el._earlierTerminal = true;
      if (el.offsetParent !== null) toast(err.message, "attn", { key: "chat-page:" + source.url });
      return;
    } finally {
      if (el._seek === ctrl) el._seek = null;
      if (gen === el._earlierGen) {
        el._loadingEarlier = el._loadingLater = false;
        el._earlierAhead = null;
        clearEarlierLoadTimers(el);
        syncEarlierRow(el);
      }
    }
    if (!r) return;
    if (!r.window) {
      // An older Hub ignores window. Never splice its plain response into
      // an already detached slice.
      if (!el._reading) return loadEarlierPage(el, opts);
      return;
    }
    if (r.log) source.log = r.log;
    if (r.messages?.length) joinChatPage(el, r, dir);
    else if (dir === "before" && !r.earlier) {
      if (el._reading) el._reading.earlier = 0;
      else {
        // A metadata-only prefix is exhausted, even if the stream's next
        // patch reports the same nonzero offset for its first message.
        el._older ||= [];
        el._olderEarlier = 0;
      }
      syncEarlierRowPreservingScroll(el, "none");
    }
  }
