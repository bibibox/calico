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
  // Drop both its kept prefix and the one a later draw would cache again,
  // then read the chat anew. Once: refused again right after, it says so
  // and waits to be reopened.
  function discardChatPages(el, message) {
    const { url, reread } = el._pages, last = el._reread;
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
    if (reread && el.offsetParent !== null && !(last?.url === url && Date.now() - last.at < 30000)) {
      el._reread = { url, at: Date.now() };
      // Nor is there a place in that log to go back to.
      const card = sessCardOf(el);
      if (card) card.restoring = null;
      chatPlaces.delete(el._placeKey);
      message = tx("thread.logReread", "会话记录有变化，已重新读取");
      void reread();
    }
    toast(message, "attn", { key: "chat-page:" + url });
  }

  // Offers the failed read again while its chat is still the one open. The
  // Hub out of reach keeps its own notice, one for all that run into it.
  function toastPageFailed(el, err, opts, key) {
    if (connToast(err.message)) return toast(err.message, "attn");
    const gen = el._earlierGen;
    toast(tx("thread.pageFailed", "消息没加载出来：{err}", { err: err.message }), "attn", { key, action: {
      label: tx("common.retry", "重试"),
      run: () => {
        if (gen !== el._earlierGen) return;
        el._earlierFailed = false;
        void (opts?.retry ? opts.retry() : loadEarlier(el, opts));
      },
    } });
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
    // A phone reads on to keep more around the reader (scheduleAutoLoadEarlier), so its cut may have to be
    // further off: at twice that, or the keyboard would have pages cut as it comes and read again as it goes.
    const phone = isCoarsePrimary(), room = (phone ? 2 * (forward ? CHAT_AHEAD : CHAT_BELOW) : 1) * sc.clientHeight;
    for (let i = forward ? msgs.length - keep : keep; i > 0 && i < msgs.length; i += forward ? -1 : 1) {
      if (!(chatBoundary(msgs[i]) > 0)) continue;
      const edge = findNodeByTurnId(el, msgs[i]._partAt ? "part-" + msgs[i]._partAt : msgs[i].turn_id)?.getBoundingClientRect().top;
      if (forward ? edge < rect.top - room : edge > rect.bottom + room) return i;
      if (!phone) return -1;
    }
    return -1;
  }

  function joinChatPage(el, r, dir, go) {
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
      // A phone may be scrolling. What is added below is fine then, what is cut above waits.
      const cut = isCoarsePrimary() ? -1 : chatPageCut(el, msgs, true, r.messages.length);
      if (cut > 0) {
        earlier = chatBoundary(msgs[cut]);
        base += cut;
        msgs = msgs.slice(cut);
      }
    }
    setChatPage(el, msgs, earlier, later, base);
    if (dir === "at") drawChatPage(el);
    else redrawAroundAnchor(el, dir === "before", go);
    loadOpenWork(el);
    if (dir === "after" && isCoarsePrimary()) trimChatAtRest(el);
  }

  // While following a busy chat the feed can move many more turns from
  // _msgs into _older without a single page request. Trim on those moves too.
  function trimChatTail(el) {
    const page = el._reading, msgs = page?.messages || el._older;
    if (!(msgs?.length > CHAT_PAGE_LIMIT)) return false;
    const base = page ? page.base : -(msgs.prepended || 0), later = page?.later || el._liveEarlier;
    const start = chatPageCut(el, msgs, true);
    if (start > 0) {
      setChatPage(el, msgs.slice(start), chatBoundary(msgs[start]), later, base + start);
      return true;
    }
    const end = chatPageCut(el, msgs, false);
    if (end > 0) setChatPage(el, msgs.slice(0, end), page ? page.earlier : el._olderEarlier, chatBoundary(msgs[end]), base);
    return end > 0;
  }
  // Cutting above moves what is read, which a phone takes only at rest, like a page joining there.
  async function trimChatAtRest(el) {
    if (el._trimming || !((el._reading?.messages || el._older)?.length > CHAT_PAGE_LIMIT)) return;
    el._trimming = true;
    const gen = el._earlierGen, go = await pageTurn(el, true);
    el._trimming = false;
    if (gen === el._earlierGen && scroller(el).clientHeight && trimChatTail(el)) redrawAroundAnchor(el, false, go);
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
    let r, go;
    try {
      for (let attempt = 0; attempt < 2; attempt++) {
        const stop = el._liveEarlier;
        const cursor = dir === "at" ? opts.from : dir === "after" ? el._reading?.later : earlierCursor(el);
        if (dir !== "before" && (!stop || !(cursor < stop))) {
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
        if (dir === "before") go = await pageTurn(el, false, ctrl.signal);
        if (!current() || el.offsetParent === null) return;
        if (go?.leave) break;
        // The live feed can slide its first turn during a read, and a phone cut what it follows.
        // Never join over a gap.
        if (dir === "before" ? cursor === earlierCursor(el) : stop === el._liveEarlier && (dir === "at" || cursor === el._reading?.later)) break;
        r = null;
      }
    } catch (err) {
      if (!current()) return;
      el._earlierFailed = opts?.quiet ? "quiet" : true;
      // An offset from another log is never retried against this one. Reading
      // the chat anew supplies a fresh overview and cursor. Any other failure,
      // a 404 too, may pass: the pane's agent can be back by the next try.
      if (err?.code === "log_changed") return discardChatPages(el, err.message);
      if (!opts?.quiet && el.offsetParent !== null) toastPageFailed(el, err, opts, "chat-page:" + source.url);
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
    if (go?.leave) return loadEarlier(el, { later: true });
    if (!r.window) {
      // An older Hub ignores window. Never splice its plain response into
      // an already detached slice.
      if (!el._reading) return loadEarlierPage(el, opts);
      return;
    }
    if (r.log) source.log = r.log;
    if (r.messages?.length) joinChatPage(el, r, dir, go);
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
