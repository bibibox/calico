  // ───────────────────────────── the card beside a personal chat
  // A herdr agent's chat (#thread) and a session outside herdr (#x-thread) each keep one, shown on wide
  // screens where the chat sits where the main chat does beside its notebook card (CSS decides when).
  // It lists the messages I sent over the whole log, as the hub reads it (chat_overview.go), to jump back to, and
  // under them the background commands, each opened read-only in the worker drawer. Its sub-agents have
  // a card of their own below it (12i).
  const SESS_OVERVIEW_EVERY_MS = 2000;
  function mountSessCard(root, thread) {
    if (!root || !thread) return null;
    root.innerHTML = '<section class="sc-sec sc-mine"><h3 class="sc-title"><span class="sc-label"></span><span class="sc-meta"></span></h3><ol class="sc-list"></ol><p class="sc-empty" hidden></p></section>'
      + '<section class="sc-sec sc-cmds" hidden><h3 class="sc-title"><span class="sc-cmds-label"></span><span class="sc-cmds-meta"></span></h3><ol class="sc-list sc-cmds-list"></ol></section>';
    const q = (s) => root.querySelector(s);
    const rail = root.parentElement, box = rail?.parentElement; // the rail, in its chat's view
    const card = {
      root, rail, thread, label: q(".sc-label"), meta: q(".sc-meta"), list: q(".sc-list"), empty: q(".sc-empty"),
      cmds: q(".sc-cmds"), cmdsLabel: q(".sc-cmds-label"), cmdsMeta: q(".sc-cmds-meta"), cmdsList: q(".sc-cmds-list"),
      open: {}, tickTimer: 0,
      ov: null, ovV: "", ovURL: "", ovDone: false, ovGen: 0, ovTimer: 0, ovBusy: null, ovAgain: false, ovFailed: false, ovBackoff: 0, ovState: "idle", listSig: "", cur: "", curRAF: 0, jumpSeq: 0, jump: null,
    };
    if (!card.list) return null;
    card.list.addEventListener("click", (e) => {
      const b = e.target.closest?.(".sc-turn");
      if (b) jumpToSessTurn(card, b.dataset.turn || "");
    });
    card.cmdsList?.addEventListener("click", (e) => {
      const b = e.target.closest?.("button");
      if (b?.dataset.cmd) openSessSub(card, b.dataset.cmd, "cmd");
      else if (b) {
        card.open.cmds = !card.open.cmds;
        renderSessCmds(card);
        tickSess(card);
        card.cmdsList.querySelector(".sc-fold")?.focus({ preventScroll: true });
      }
    });
    mountGraph(card);
    if (typeof ResizeObserver === "function") new ResizeObserver(() => showSessCur(card)).observe(card.list); // the sub-agents took some of its room
    // A sub-agent's card in the chat opens it too (the button shows where the card lists sub-agents), as does a
    // message sent to one (data-open-sub-id).
    thread.addEventListener?.("click", (e) => {
      if (e.target.closest?.("[data-running]")) return openSessRunning(card);
      const b = e.target.closest?.("[data-open-sub], [data-open-sub-id]");
      if (!b) return;
      e.preventDefault();
      openSessSub(card, b.dataset.openSubId || card.ov?.subagents?.find((s) => s.call === b.dataset.openSub)?.id || "");
    });
    thread.addEventListener?.("keydown", (e) => {
      if ((e.key === "Enter" || e.key === " ") && e.target.dataset?.openSubId) { e.preventDefault(); e.target.click(); }
    });
    // Just below the chat's header, however tall its title and status make it.
    const head = box?.querySelector?.(":scope > .d-head");
    if (head && typeof ResizeObserver === "function") {
      new ResizeObserver(() => rail.style.setProperty("--sc-top", head.offsetHeight + 6 + "px")).observe(head);
    }
    if (thread.closest) {
      const sc = scroller(thread);
      sc.addEventListener("scroll", () => syncSessTurnCurSoon(card), { passive: true });
      // Scrolling the chat by hand (the keys the chat's own follow gives way to): a jump still reading its
      // page gives way. A sideways wheel, as over a wide table, is no scroll of the chat.
      const giveWay = () => { card.jumpSeq++; thread._seek?.abort(); thread._restore = null; };
      sc.addEventListener("wheel", (e) => { if (e.deltaY) giveWay(); }, { passive: true });
      sc.addEventListener("touchmove", giveWay, { passive: true });
      sc.addEventListener("pointerdown", giveWay, { passive: true }); // its scrollbar dragged
      sc.addEventListener("keydown", (e) => {
        if (["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(e.key)) giveWay();
      }, { passive: true });
      card.jump = box?.querySelector?.(".chat-jump > .super-jump");
      card.jumpBadge = card.jump?.querySelector(".sj-badge");
      card.jump?.addEventListener("click", () => { giveWay(); if (thread._reading) showChatTail(thread); stick(thread, true); syncSessTurnCurSoon(card); });
      // The chat's length also changes with no scroll or draw: a run folded or opened, the window resized.
      thread.addEventListener?.("transitionend", () => syncChatJump(card));
      if (typeof ResizeObserver === "function") new ResizeObserver(() => syncChatJump(card)).observe(sc);
    }
    return card;
  }
  const sessCards = [mountSessCard($("#d-card"), $("#thread")), mountSessCard($("#x-card"), $("#x-thread"))].filter(Boolean);
  function sessCardOf(el) { return sessCards.find((c) => c.thread === el) || null; }
  // One place per conversation in this tab. A pane and its off-duty log share the sid.
  // Keep only coordinates, never the old DOM (or the full messages).
  // A deep link can open before the sidebar has named its conversation.
  function chatPlaceKey(key) {
    if (key.startsWith("x:")) return extDraftScope(key.slice(2));
    if (key.startsWith("p:")) return paneSid(key.slice(2)) || key;
    return canonSid(key);
  }
  function openChatPlace(th, page, land = page === "p:" + paneLands) {
    if (land) paneLands = "";
    th._placeKey = chatPlaceKey(page);
    const place = chatPlaces.get(th._placeKey) || chatPlaces.get(page);
    if (place && page !== th._placeKey) { // named since it was left: one place still
      chatPlaces.delete(page);
      chatPlaces.set(th._placeKey, place);
    }
    th._expandedPromptKeys = place?.expanded || null;
    th._restore = land ? chatLanding() : place && !place.atBottom ? place : null;
    th._landedAt = -1;
  }
  // I come to a finish not read yet (01's cameToFinish): the chat starts at that reply, over the place it was left at. It
  // keeps to its end till its live view has the reply, and stays there when the reply fits on the screen.
  const chatLanding = () => ({ land: true, atBottom: true, by: Date.now() + 15000 });
  function landChat(pane) {
    const th = $("#thread");
    if (th._chatView?.pane !== pane) { if (curMode() === "chat") paneLands = pane; return; } // once it opens
    if (!nearBottom(th) && !th._streamFollowBottom) return; // back to what I was reading further up
    th._restore = chatLanding();
    landOnReply(th);
  }
  // Once the open connection's patch is in (seq) and its status says the turn is over: the hub sends what the log holds
  // first. A reply still being typed out is shown whole, to be measured.
  function landOnReply(th) {
    const f = th._chatView?.feed, land = th._restore;
    if (!land?.land) return;
    if (Date.now() > land.by) { th._restore = null; return; }
    if (!f?.seq || f.es?.readyState !== esOpenState() || !["done", "idle"].includes(f.live?.status)) return;
    flushChatDraw(th);
    if (flushThreadStreamPacer(th, { skipScroll: true })) th._redraw?.();
    th._restore = null;
    const node = closingReplyNode(th);
    if (!node) return;
    const sc = scroller(th), relTop = 12;
    cancelThreadScrollPin(th);
    stopStreamBottomFollow(th);
    markProgrammaticScroll(160);
    sc.scrollTop += node.getBoundingClientRect().top - sc.getBoundingClientRect().top - relTop;
    th._landedAt = sc.scrollHeight - sc.scrollTop - sc.clientHeight > 2 ? sc.scrollTop : -1;
    armThreadAnchorPin(th, { anchors: [{ node, relTop }] }); // what loads late in the reply moves it no further
    if (isCoarsePrimary()) scheduleAutoLoadEarlier(th); // it waited for this
  }
  // Still where it landed: near the end maybe, yet not following it.
  function chatLanded(th) { return scroller(th).scrollTop === th._landedAt; }
  // Where the last turn's closing reply starts, its pieces in a row as one. None when the turn ends in something else
  // to see (a question, an error), which is at the end.
  function closingReplyNode(th) {
    const segs = th._grp?.turns.at(-1)?.segments || [];
    let at = segs.findLastIndex((s) => s.kind !== "steps" && s.kind !== "compaction");
    if (segs[at]?.kind !== "reply") return null;
    while (segs[at - 1]?.kind === "reply") at--;
    const nth = segs.slice(0, at).filter((s) => s.kind === "reply" || s.kind === "interim").length;
    return getThreadTurnNodes(th).at(-1)?.querySelector(`:scope > [data-seg-key="rep:${nth}"]`) || null;
  }
  function saveChatPlace(th, sc, place) {
    const card = sessCardOf(th);
    if (th._reading) place.atBottom = false;
    if (!th._placeKey || th._restore || !th._turnIds?.length || (card && card.restoring === card.jumpSeq)) return null;
    if (th._msgs && th._chatView?.hasCurrentRun?.() === false) return null;
    if (!place.atBottom && !place.turnId) {
      const sr = sc.getBoundingClientRect();
      const visible = (n) => n.getBoundingClientRect().bottom > sr.top + 4;
      const turn = getThreadTurnNodes(th).find(visible);
      if (!turn) return null;
      const kids = Array.from(turn.children), i = kids.findIndex(visible);
      // Copy and fork bars move with the message just above them.
      const seg = (kids[i]?.dataset.segKey?.startsWith("acts:") ? kids[i - 1] : kids[i]) || turn;
      const rect = seg.getBoundingClientRect();
      place.turnId = turn.dataset.turnId;
      place.anchorKey = seg.dataset.anchorKey;
      place.relTop = rect.top - sr.top;
      // Seek straight to the visible line even if a single turn has grown
      // by many pages or the agent has appended to this paragraph.
      const line = Number(/:@(\d+)/.exec(place.anchorKey)?.[1]);
      if (line) {
        place.at = line;
        if (seg.dataset.capsule) place.cutWork = line;
      } else {
        // A user, a card, or an older hub. A segment number restarts at
        // each cut, so prefer a paragraph anchor on a partial turn.
        const group = th._grp?.turns.find(t => t.id === place.turnId);
        const msg = group?.user?.msg || group?.rawItems?.[0]?.msg;
        if (place.anchorKey) place.partOf = msg?.turn_id;
        if (!group || group.user || !place.anchorKey) place.segKey = seg.dataset.segKey;
        const at = msg?._partAt ?? (group && !group.user ? earlierCursor(th) : turnAt(msg));
        if (at >= 0) place.at = at;
        if (seg.dataset.capsule && !group?.user && group?.segments[0]?.segKey === seg.dataset.capsule) place.cutWork = at;
      }
      const block = pickCalicoAnchorBlock(seg, sr, rect);
      if (block) Object.assign(place, { blockPath: block.blockPath, blockTag: block.blockTag, blockOffset: block.blockOffset });
    }
    place.expanded = th._expandedPromptKeys;
    th._placeKey = chatPlaceKey(th._placeKey);
    chatPlaces.set(th._placeKey, place);
    return place;
  }
  function restoreChatPlace(card, place) {
    const th = card.thread;
    // A cached tail may be shorter than the live read. Only the latter can load earlier pages.
    if (th._msgs) {
      th._restore = null;
      if (place.at != null && place.at < earlierCursor(th)) {
        void jumpToSessTurn(card, place.turnId, place.at, "", place);
        return;
      }
    }
    applyChatPlace(th, place, chatPlaceNode(th, place));
  }
  function chatPlaceNode(th, place) {
    if (place.anchorKey) {
      // Line anchors are log-wide. For older, text-based anchors prefer
      // the original turn unless its id disappeared in a folded repeat.
      const groups = th._grp?.turns || [];
      const same = place.partOf && groups.filter(g => (g.user?.msg || g.rawItems[0]?.msg)?.turn_id === place.partOf);
      const exact = findNodeByAnchorKey(th, place.anchorKey, same?.length ? same : null);
      if (exact) return exact;
      // A clipped run of tools may now be the middle of a longer run.
      if (place.cutWork != null) {
        for (const g of groups) {
          const run = g.segments.find(s => s.work?.last_line >= place.cutWork && (s.line || 0) <= place.cutWork);
          if (run) return Array.from(findNodeByTurnId(th, g.id)?.children || []).find(n => n.dataset.capsule === run.segKey);
        }
      }
      if (!place.segKey) return;
    }
    // A still-growing reply may have changed its text. Its number is
    // meaningful only when the beginning of that turn is still here.
    if (th._msgs && place.at != null && place.at < earlierCursor(th)) return;
    const turn = findNodeByTurnId(th, place.turnId);
    return turn && place.segKey ? Array.from(turn.children).find(n => n.dataset.segKey === place.segKey) : turn;
  }
  function applyChatPlace(th, place, seg) {
    const sc = scroller(th);
    cancelThreadScrollPin(th);
    stopStreamBottomFollow(th);
    markProgrammaticScroll(120);
    if (!seg) { sc.scrollTop = place.scrollTop; return; }
    const block = resolveCalicoAnchorBlock(seg, place);
    const node = block || seg, relTop = block ? place.blockOffset : place.relTop;
    const top = sc.scrollTop + node.getBoundingClientRect().top - sc.getBoundingClientRect().top - relTop;
    sc.scrollTop = top;
    armThreadAnchorPin(th, { anchors: [{ node, relTop }] });
    return th._reading && top > sc.scrollTop + 1;
  }
  // The chat stops showing what it showed (another pane, a fresh stream, a startup note, raw terminal
  // text): the card forgets its list until the chat draws a log again. So does the chat its stream's plan,
  // which a pane's chat keeps for that pane's worker drawer (keepThreadPlan), never for the next pane.
  function clearSessCard(card) {
    if (!card) return;
    card.thread._serverPlan = null;
    sessHold(card, true); // nothing read again for it, till it draws a log
    card.preview = null;
    card.ov = null; card.ovV = ""; card.cur = ""; card.jumped = null; card.raw = false;
    card.open = {}; forgetGraph(card);
    if (card.jump) card.jump.hidden = true; // till a draw finds the chat off its end
    card.jumpLast = null;
    renderSessOverview(card);
  }
  // The chat shows raw terminal text, not a log: no list beside it till it draws a log again. Its read
  // stays on its way, so the list is there the moment it does.
  function setSessCardRaw(card, raw) {
    if (!card || !!card.raw === raw) return;
    card.raw = raw;
    renderSessOverview(card);
  }
  // The chat now reads this log; url is where its list comes from. done: a finished log (history), read once here: its
  // draws (a page, a run opened) change nothing to read again; a function for one that may end or go on (an
  // outside session, by whether it is listed live).
  function openSessCard(card, url, done = false) {
    if (!card) return;
    card.ovDone = done;
    card.endedSeen = sessEnded(card); // as this session stands now, for its listing to tell a change (syncSessCardEnded)
    if (url !== card.ovURL || card.ovLogin !== loginSeq) {
      sessHold(card, true);
      if (card.ovLogin !== loginSeq) { card.ovCache = new Map(); card.ovLogin = loginSeq; }
      // History may have drawn its cached tail before it knew the URL. Only preview a
      // cache from a log already seen on this sign-in and link (dropHubThreads).
      if (card.ovURL || !card.ovCache.has(url)) card.preview = null;
      card.ovURL = url || "";
      card.ovBackoff = 0;
      card.ov = null; card.ovV = ""; card.cur = ""; card.jumped = null; card.ovFailed = false; card.raw = false;
      card.open = {}; forgetGraph(card);
      renderSessOverview(card);
    }
    card.ovState = "idle"; // opened: neither paused nor gone any more
    void fetchSessOverview(card);
  }
  function sessEnded(card) {
    return typeof card?.ovDone === "function" ? !!card.ovDone() : !!card?.ovDone;
  }
  // Its reads: one scheduler per card, owning the one poll pending (ovTimer), the read on its way (ovBusy, its
  // generation) with at most one more asked meanwhile (ovAgain), the backoff (ovBackoff, ms) and its state
  // (ovState): idle (nothing pending), polling (a poll pending), paused (this browser logged out) or gone (the
  // log is gone), neither reading again till openSessCard opens the chat anew.
  //   a read that lands: the backoff reset; the one asked meanwhile at once, else again in 2 s while anything
  //     listed runs (a finished log, read once, never), else idle: a new one comes as a message in the chat,
  //     whose draw reads again;
  //   one that fails (err.transient, a gateway's 401 among them, or any failure but these): again in 4, 8,
  //     16, then 30 s, the one asked meanwhile riding on it; logged out (a 401 no gateway's): paused; the log
  //     gone (404/410): gone; nothing pending either way; no agent in the pane (pane_agent_gone), as while one
  //     just launched starts: idle, read again as the chat draws, in 2 s if it drew meanwhile;
  //   another log (openSessCard), the chat no longer shown (clearSessCard, leaving it) or the session ended
  //     (syncSessCardEnded): nothing pending; another log reads anew, its own backoff and generation.
  function sessHold(card, leave = false) {
    if (leave) { card.ovGen++; card.ovRead?.abort(); }
    clearTimeout(card.ovTimer);
    card.ovTimer = 0; card.ovAgain = false;
    if (card.ovState === "polling") card.ovState = "idle";
  }
  function sessPollIn(card, ms) {
    clearTimeout(card.ovTimer);
    card.ovState = "polling";
    card.ovTimer = setTimeout(() => { card.ovTimer = 0; void fetchSessOverview(card); }, ms);
  }
  function sessStopped(card) {
    return card.ovState === "paused" || card.ovState === "gone";
  }
  function sessRunning(card) {
    return [...(card.ov?.subagents || []), ...(card.ov?.commands || [])].some((s) => s.status === "running");
  }
  // The chat drew: read again soon, once the read on its way is back; a finished log never.
  function pokeSessOverview(card) {
    if (!card?.ovURL || card.thread._opening?.local || sessStopped(card) || sessEnded(card)) return;
    if (card.ovBusy === card.ovGen) card.ovAgain = true;
    else if (!card.ovTimer) sessPollIn(card, SESS_OVERVIEW_EVERY_MS);
  }
  async function fetchSessOverview(card) {
    const url = card.ovURL, gen = card.ovGen;
    if (!url || sessStopped(card) || card.ovLogin !== loginSeq) return;
    if (card.ovBusy === gen) { card.ovAgain = true; return; }
    card.ovBusy = gen; card.ovAgain = false;
    // Only the Hub can confirm a previous visit's list: even the same pane may now read another log.
    const cache = card.ovCache, prev = cache.get(url);
    const pages = card.thread._pages, log = pages?.log;
    card.ovRead = new AbortController();
    let r = null, err = null;
    try {
      const v = card.ovV || prev?.v || "";
      const query = "v=" + encodeURIComponent(v) + (log ? "&log=" + encodeURIComponent(log) : "");
      r = await api(url + (url.includes("?") ? "&" : "?") + query, { signal: card.ovRead.signal });
    } catch (e) { // an older computer, a session kept in a database, one gone: no list to show
      err = e || {};
    }
    if (card.ovBusy === gen) card.ovBusy = null;
    if (gen !== card.ovGen || card.ovLogin !== loginSeq) return; // a read for a log left behind neither blocks the new one nor lands
    // Both a new turn and a longer reply extend the verified prefix. A
    // page read may already have renewed it while the overview was away.
    if (log && pages === card.thread._pages && log === pages.log) {
      if (err?.code === "log_changed") {
        discardChatPages(card.thread, err.message);
        if (gen !== card.ovGen) return; // the chat is being read anew, this list with it
      } else if (r?.log && r.log !== log) {
        pages.log = r.log;
        const kept = getThreadEarlierCache(card.thread._earlierIdentity);
        if (kept?.log === log) kept.log = r.log;
      }
    }
    if (r?.same && prev?.v === r.v) {
      if (r.log) prev.log = r.log;
      if (!card.ov) r = prev;
    }
    const again = card.ovAgain;
    sessHold(card);
    if (err?.status === 401 && !err.transient) { card.ovState = "paused"; return; }
    if (!r !== card.ovFailed || (r && !r.same)) {
      card.ovFailed = !r;
      if (r && !r.same) {
        card.ov = r; card.ovV = r.v || "";
        cache.delete(url);
        if (r.v) cache.set(url, r);
        while (cache.size > 12) cache.delete(cache.keys().next().value);
      }
      renderSessOverview(card);
      if (r) echoListed();
    }
    if (err?.status === 404 || err?.status === 410) {
      const noAgent = err.code === "pane_agent_gone";
      card.ovState = noAgent ? "idle" : "gone"; card.ovBackoff = 0;
      if (noAgent && again) sessPollIn(card, SESS_OVERVIEW_EVERY_MS);
      return;
    }
    const ended = sessEnded(card); // a read landing once its session ended starts nothing more, its list in or not
    if (!r) {
      card.ovBackoff = Math.min(Math.max(card.ovBackoff * 2, 2 * SESS_OVERVIEW_EVERY_MS), 30000);
      if (!ended) sessPollIn(card, card.ovBackoff);
      return;
    }
    card.ovBackoff = 0;
    syncSessSubDrawer(card); // the drawer showing one of its sub-agents or commands follows it
    if (!card.tickTimer) tickSess(card);
    if (again && !ended) void fetchSessOverview(card);
    else if (!ended && sessRunning(card)) sessPollIn(card, SESS_OVERVIEW_EVERY_MS);
  }

  // A message's first line as the chat would show it (the hub lists my messages only, never a compaction or a retry).
  function sessTurnLabel(text) {
    const parts = parseUserParts(text);
    if (!parts.bodyRaw && parts.imgs.length) return tx("calico.imageMsg", "图片消息");
    return firstCleanThreadLine(parts.bodyRaw || text) || "";
  }
  // Shown with its heading as soon as the chat reads a log. While either read
  // is on its way, list only turns already drawn, including a cached tail.
  // A page back needs the first live cursor, so the whole list waits for it too. Hidden where the
  // hub keeps no list for the chat, or the chat shows raw terminal text. Cheap when nothing changed:
  // drawThread asks on every draw.
  function renderSessOverview(card, msgs) {
    const ov = card.ov, th = card.thread, previous = card.preview;
    if (th._opening || (ov && th._msgs)) card.preview = null;
    else if (msgs) {
      const seen = th._msgs || !card.ovURL || card.ovCache.has(card.ovURL);
      const mine = seen && (th.id !== "thread" || showsPaneRun(th)) ? msgs.filter((m) => m?.kind === "user" && m.turn_id) : [];
      if (mine.length !== previous?.length || mine.some((m, i) => m !== previous[i])) card.preview = mine;
    }
    const preview = card.preview?.length ? card.preview : null;
    // The overview can lag behind the first turn. Its link always points to the
    // turn currently rendered, even if the server already assigned a different id.
    const first = th._opening?.msg || (!preview && !ov?.turns?.length && th.id === "thread" && th._msgs?.[0]?.first && th._msgs[0]);
    const ready = first || preview ? 2 : th._msgs ? (th._msgs.length || th._older?.length ? 2 : 1) : 0;
    const subs = ov?.subagents || [];
    const live = subs.length && th._live?.();
    card.mainAwake = !!live && (liveTurnOpen(live) || live.isFailed || (th.id === "x-thread" && !live.isEnded));
    const sig = [curLang(), new Date().toDateString(), card.ovGen, card.ovV, !!ov, ready, sessEnded(card), card.mainAwake].join("|");
    card.root.hidden = (!first && (!card.ovURL || (card.ovFailed && !card.ov))) || !!card.raw;
    settleSessCalls(card, subs); // on every draw: the messages it brought may hold a call finished meanwhile
    if (sig === card.listSig && first === card.first && previous === card.preview && card.root.hidden === card.wasHidden) return;
    card.wasHidden = card.root.hidden;
    card.first = first;
    card.listSig = sig;
    if (th.id === "thread") redrawOnLiveChange(th); // what runs behind the chat shows in it too
    const rows = first ? [first] : preview || ov?.turns || [];
    const listed = rows.map((t) => {
      let text = t.replies?.map((r) => r.answer).join("、") || t.text || "";
      if (preview && text.length > 100) { // the Hub clips to 300 UTF-8 bytes (overviewTurnText)
        const { read } = new TextEncoder().encodeInto(text, new Uint8Array(300));
        if (read < text.length) text = text.slice(0, read) + " …";
      }
      return { id: t.turn_id || t.id, started_at: t.started_at, label: sessTurnLabel(text) };
    }).filter((t) => t.label);
    const turns = ready === 2 ? listed : [];
    card.thread.classList?.toggle("has-subagents", subs.length > 0); // its sub-agent cards in the chat open them too
    card.root.style.setProperty("--n", turns.length); // with --c, how tall the card stays: drawGraph scrolls to the end by it
    renderSessCmds(card);
    drawGraph(card);
    tickSess(card);
    setText(card.label, tx("sess.turns", "我的消息"));
    setText(card.meta, turns.length ? String(turns.length) : "");
    card.empty.hidden = !ov || listed.length > 0; // a fresh pane has no log, so no messages, to draw
    setText(card.empty, tx("sess.empty", "发出的消息会列在这里，点一下可以跳回去"));
    const html = turns.map((t) => {
      const when = formatCalendarTimeCompact(t.started_at);
      const time = when ? `<span class="sc-turn-time" aria-hidden="true">${esc(when)}</span>` : "";
      return `<li><button type="button" class="sc-turn" data-turn="${esc(t.id)}" title="${esc(t.label)}"><span class="sc-turn-label">${esc(t.label)}</span>${time}</button></li>`;
    }).join("");
    if (html === card.listHTML) return; // while an agent runs this is read every 2 s: the list stays as I scrolled it
    card.list.innerHTML = card.listHTML = html;
    card.rows = null;
    card.cur = "";
    if (!turns.length) return;
    card.list.scrollTop = card.list.scrollHeight; // the latest in view, till the chat says which one I read
    syncSessTurnCur(card);
  }

  // Whether a sub-agent or a command still stands out: running (not on a log that has ended), or ended badly since my
  // last message. The rest are over.
  function sessStandsOut(card, s) {
    return !sessEnded(card) && (s.status === "running" || s.status === "error" && (s.changed_at || 0) >= (card.ov?.turns?.at(-1)?.started_at || 0));
  }
  const SC_ICONS = {
    done: '<path d="M3 7.4 5.8 10 11 4.2"/>', error: '<path d="m4 4 6 6m0-6-6 6"/>', stopped: '<rect x="4" y="4" width="6" height="6" rx="1"/>',
    running: '<path d="M7 1.8A5.2 5.2 0 1 1 1.8 7"/>', fold: '<path d="m5.2 3.4 3.6 3.6-3.6 3.6"/>',
  };
  function scIcon(k) {
    return SC_ICONS[k] ? `<svg class="sc-ico" viewBox="0 0 14 14" aria-hidden="true">${SC_ICONS[k]}</svg>` : "";
  }
  // Its background commands: those that stand out, then the rest in a row that unfolds them (one alone is its own row,
  // taking no more). Each: what it does, and how long it has run (tickSess), its exit code, or when it ended.
  function renderSessCmds(card) {
    const cmds = card.ov?.commands || [], ended = sessEnded(card);
    card.cmds.hidden = !cmds.length;
    setText(card.cmdsLabel, tx("sess.cmds", "后台命令"));
    setText(card.cmdsMeta, String(cmds.length));
    const row = (c) => {
      const name = c.description || c.command || c.id, says = sessCmdStatus(c, ended), on = c.status === "running" && !ended;
      const when = on ? `<time class="sc-cmd-when" data-since="${Number(c.started_at) || 0}"></time>`
        : `<span class="sc-cmd-when">${esc(c.status === "error" ? (c.exit != null ? "exit " + c.exit : says) : formatCalendarTimeCompact(c.changed_at || c.started_at))}</span>`;
      const tip = [name, [says, on ? "" : sessCmdTook(c, ended)].filter(Boolean).join(" · "), c.command !== name && c.command].filter(Boolean).join("\n");
      return `<li><button type="button" class="sc-cmd is-${on || c.status !== "running" ? esc(c.status) : "over"}" data-cmd="${esc(c.id)}" title="${esc(tip)}" aria-label="${esc([name, says].filter(Boolean).join("，"))}">`
        + `<span class="sc-cmd-name">${esc(name)}</span>${when}${on || c.status !== "running" ? scIcon(c.status) : ""}</button></li>`;
    };
    let up = cmds.filter((c) => sessStandsOut(card, c)), over = cmds.filter((c) => !up.includes(c));
    if (over.length === 1) { up = cmds; over = []; }
    const bad = over.filter((c) => c.status === "error").length, open = !!card.open.cmds;
    const fold = !over.length ? "" : `<li><button type="button" class="sc-fold" aria-expanded="${open}"><span class="sc-cmd-name">`
      + esc(bad ? tx("sess.cmdsOverBad", "{n} 条已结束，{bad} 条失败", { n: over.length, bad }) : tx("sess.cmdsOver", "{n} 条已结束", { n: over.length })) + `</span>${scIcon("fold")}</button></li>`;
    setHTML(card.cmdsList, up.map(row).join("") + fold + (open ? over.map(row).join("") : ""));
    card.root.style.setProperty("--c", up.length + (over.length && 1 + (open && over.length)));
  }
  // The times of what runs, once a second while the chat is on screen; each read of the list starts it again.
  function tickSess(card) {
    clearTimeout(card.tickTimer);
    card.tickTimer = 0;
    const times = (card.root.offsetParent && card.rail?.querySelectorAll("[data-since]")) || [];
    for (const t of times) setText(t, +t.dataset.since ? tlFormatDurMs(Math.max(Date.now() - t.dataset.since, 1000)) : "");
    if (times.length && !document.hidden) card.tickTimer = setTimeout(() => tickSess(card), 1000);
  }
  // How a background command stands: 运行中, 完成, 失败 (with its exit code), 已停止; one never finished on a
  // log that has ended, unknown.
  function sessCmdStatus(c, ended = false) {
    switch (c.status) {
      case "running": return ended ? "" : tx("tl.badgeRunning", "运行中");
      case "done": return tx("sess.subDone", "完成");
      case "error": return tx("sess.cmdFailed", "失败") + (c.exit != null ? " · exit " + c.exit : "");
      case "stopped": return tx("st.stopped", "已停止");
    }
    return "";
  }
  // How long it ran: till its end, or till now while it runs.
  function sessCmdTook(c, ended) {
    const end = c.status === "running" ? (ended ? 0 : Date.now()) : c.changed_at;
    return end && c.started_at && end >= c.started_at ? tlFormatDurMs(Math.max(end - c.started_at, 1000)) : "";
  }
  // A sub-agent's call in the chat stands as the hub found the sub-agent: finished with no word of it in the
  // chat's log (Claude Code's meta marked it finished, a Codex child's own log ended its task), or running
  // again once resumed. So it does in the messages the chat has (a run's steps read when it opened among
  // them), grouped and drawn anew (drawThread asks first, so that draw already shows it; a read landing draws
  // again). The messages sent to them name them too: a new sub-agent, or a new name, draws them anew.
  function settleSessCalls(card, subs) {
    const names = subs.map((s) => s.id + "\u0001" + s.name).join("\u0002");
    let n = card.subNames !== undefined && card.subNames !== names ? 1 : 0;
    card.subNames = names;
    // (Only one run in the background runs again: a foreground call does not outlive its turn.)
    const st = new Map(subs.filter((s) => s.call && (s.status !== "running" || s.background)).map((s) => [s.call, s.status === "stopped" ? "interrupted" : s.status]));
    for (const list of st.size ? [threadMsgs(card.thread), card.thread._reading?.messages, ...(card.thread._workSteps?.values() || [])] : []) {
      for (const m of list || []) {
        if (m?.kind === "tool" && st.has(m.step_id) && m.status !== st.get(m.step_id)) {
          m.status = st.get(m.step_id);
          m.error = m.status === "error";
          n++;
        }
      }
    }
    if (!n) return;
    card.thread._grp = null;
    queueMicrotask(() => card.thread._redraw?.());
  }
  // How a sub-agent stands, said where it is known: a log that has ended leaves one never finished unknown.
  function sessSubStatus(status, ended = false) {
    switch (status) {
      case "running": return ended ? "" : tx("sess.subRunningSt", "进行中");
      case "done": return tx("sess.subDone", "完成");
      case "error": return tx("st.error", "出错");
      case "stopped": return tx("dispatch.stopped", "已中止");
    }
    return "";
  }
  // The sub-agents the worker drawer shows, by the drawer's history id ("sub:<card>:<log read>:<id>"): what
  // it reads (the card's overview URL turned to its sub-agent's), what it is called and how it stands.
  const sessSubTargets = new Map();
  // A sub-agent (what "sub"), or a background command ("cmd": its own page, ?task=), opened in the drawer.
  function openSessSub(card, id, what = "sub") {
    const row = (what === "cmd" ? card.ov?.commands : card.ov?.subagents)?.find((s) => s.id === id);
    if (!row || !card.ovURL) return;
    // Its status in the key: one opened again once finished is read anew, never its page from while it ran.
    const key = `${what}:${card.root.id}:${card.ovGen}:${id}:${row.status}`, url = card.ovURL.replace("/overview", "/subagent");
    const title = row.name || row.description || row.type || row.command || id;
    sessSubTargets.clear(); // the drawer shows one at a time
    sessSubTargets.set(key, {
      id: key, kind: card.ov.kind || "", session: id, cwd: "", title, [what]: row, card,
      url: url + (url.includes("?") ? "&" : "?") + (what === "cmd" ? "task=" : "sub=") + encodeURIComponent(id),
    });
    openWorkerDrawer({ histId: key, archiveOnly: true, title });
    if (what === "sub" && readSub(row)) drawGraph(card);
  }
  // What the chat says still runs behind it (12f's data-running): the one that does, opened; of several, all of them
  // here, lit up, where the card shows.
  function openSessRunning(card) {
    const live = (list) => (list || []).filter((s) => s.status === "running"), subs = live(card.ov?.subagents), cmds = live(card.ov?.commands);
    if (subs.length + cmds.length > 1 && card.root.getClientRects().length) {
      card.open.live = true;
      drawGraph(card);
      for (const row of [...card.rail.querySelectorAll("button.is-running")].reverse()) { // the first of each list in view last
        row.scrollIntoView({ block: "nearest" });
        row.classList.remove("is-called");
        void row.offsetWidth; // again, if it still glows from the last time
        row.classList.add("is-called");
      }
    } else openSessSub(card, (subs.find((s) => !s.parent) || subs[0] || cmds[0])?.id, subs.length ? "sub" : "cmd");
  }
  // Back to where it was called: the turn of its call, read in as a jump to my message reads it, then its card.
  function jumpToSessCall(t) {
    const s = t?.sub;
    if (s?.call && t.card) return jumpToSessTurn(t.card, s.turn || "", s.call_at ?? s.at ?? 0, s.call);
  }

  // The chat's back-to-bottom button, the main chat's: there while the chat is scrolled off its end, where new
  // messages no longer pull it along.
  function syncChatJump(card) {
    const { jump, jumpBadge, thread } = card;
    if (!jump) return;
    // A smooth follow starts before its first scroll frame. Its temporary gap is not unread.
    const show = !thread._streamFollowBottom && !nearBottom(thread);
    setSuperJumpVisible(jump, show, scroller(thread));
    // An ordinary append keeps the old tail at its absolute position. A reconnect numbers
    // the live window anew: find that message from the end, even if base and length stayed
    // the same. With no overlap, keep the count but don't count the replay as new.
    const list = thread._msgs, base = thread._base || 0;
    const prev = card.jumpLast, last = list?.at(-1);
    let n = show && prev && last ? card.jumpCount : 0;
    if (show && prev && last && prev !== last) {
      let at = card.jumpEnd - base - 1;
      if (list[at] !== prev) at = list.findLastIndex(m => samePatchMsg(m, prev));
      if (at >= 0) for (let i = at + 1; i < list.length; i++) {
        if (list[i].kind === "assistant" || list[i].kind === "user") n++;
      }
    }
    card.jumpLast = last;
    card.jumpEnd = base + (list?.length || 0);
    if (n === card.jumpCount) return;
    card.jumpCount = n;
    rollCounterSlot(jumpBadge, n > 99 ? "99+" : n ? String(n) : "", !!n);
    jumpBadge.hidden = !n;
    jump.title = n ? tx("calico.jumpNewActivity", "跳到最新，有 {n} 条新动态", { n }) : tx("calico.jumpBottom", "回到底部");
    jump.setAttribute("aria-label", jump.title);
  }

  // On every scroll and draw of the chat, once a frame.
  function syncSessTurnCurSoon(card) {
    if (!card || card.curRAF) return;
    card.curRAF = requestAnimationFrame(() => { card.curRAF = 0; syncChatJump(card); syncSessTurnCur(card); });
  }
  // The message I am reading: the turn under the chat's reading line, as the main chat's turn nav does. At the
  // chat's end, the last one: a short last turn never comes up to that line. Just after a jump, the message
  // jumped to, till the chat scrolls: the end may leave it below the line too.
  function syncSessTurnCur(card) {
    if (!card.list.childElementCount || !card.root.offsetParent) return;
    const th = card.thread, sc = scroller(th), r = sc.getBoundingClientRect(), tr = th.getBoundingClientRect();
    if (!r.height) return;
    const cs = getComputedStyle(th), pl = parseFloat(cs.paddingLeft) || 0, pr = parseFloat(cs.paddingRight) || 0;
    const x = tr.left + pl + (tr.width - pl - pr) / 2, y = r.top + Math.min(sc.clientHeight * 0.28, 132);
    let id = "";
    if (card.jumped && Math.abs(sc.scrollTop - card.jumped.st) < 2) id = card.jumped.id;
    else if (!th._reading && sc.scrollHeight - sc.scrollTop - sc.clientHeight < 2) id = getThreadTurnNodes(th).at(-1)?.dataset?.turnId || "";
    else {
      for (const dy of [0, 24, -24, 48]) {
        const t = document.elementFromPoint(x, y + dy)?.closest?.(".turn[data-turn-id]");
        if (t && th.contains(t)) { id = t.dataset.turnId; break; }
      }
    }
    if (id.startsWith("part-")) id = th._grp?.turns.find(t => t.id === id)?.rawItems[0]?.msg.turn_id || "";
    if (id !== card.jumped?.id) card.jumped = null;
    if (!id || id === card.cur) return;
    // The list may have thousands of entries. Only the previous and current
    // buttons change when the reading line moves into another turn.
    if (!card.rows) card.rows = new Map(Array.from(card.list.querySelectorAll(".sc-turn"), b => [b.dataset.turn, b]));
    const old = card.rows.get(card.cur), row = card.rows.get(id);
    old?.classList.toggle("is-cur", false);
    old?.removeAttribute("aria-current");
    row?.classList.toggle("is-cur", true);
    row?.setAttribute("aria-current", "true");
    card.cur = id;
    showSessCur(card, row);
  }
  function showSessCur({ list }, row = list.querySelector(".is-cur")) {
    if (row && (row.offsetTop < list.scrollTop || row.offsetTop + row.offsetHeight > list.scrollTop + list.clientHeight)) {
      list.scrollTop = row.offsetTop - (list.clientHeight - row.offsetHeight) / 2;
    }
  }

  // To a message of mine; one not loaded is read in from its line (the overview's at), again if the live
  // view moved the cursor. Only the latest click goes on. A folded repeat lands on the turn before it.
  // step: a call in that turn to land on instead, where its card shows (not in a folded run of work).
  async function jumpToSessTurn(card, id, at = card.ov?.turns?.find((t) => t.id === id)?.at, step = "", place = null) {
    const th = card.thread, seq = ++card.jumpSeq, gen = th._earlierGen;
    if (at == null && id.startsWith("part-")) at = Number(id.slice(5));
    const current = () => card.jumpSeq === seq && th._earlierGen === gen && th.offsetParent;
    const retry = () => jumpToSessTurn(card, id, at, step, place);
    const locate = () => place ? chatPlaceNode(th, place) : sessTurnNode(th, id, !th._msgs && card.preview, step ? at : null);
    th._seek?.abort();
    th._restore = null;
    if (place) card.restoring = seq; // even a matching turn id may be only the tail of the turn
    let n = locate();
    if (n) th._earlierAhead?.abort();
    let following, lastEnd = -1;
    for (let reads = 0; !n && at != null && reads < 3;) {
      if (th._loadingEarlier) {
        th._earlierAhead?.abort(); // a jump reads straight to its target, past the page on its way
        await th._earlierLoad;
      }
      else if (place?.partOf && reads && th._reading) {
        // Older text anchors may lie on a later part. Follow only this
        // turn, under the id it has now if a repeat has been folded.
        const page = th._reading;
        following ||= page.messages[0]?.turn_id;
        if (!following || page.messages.at(-1)?.turn_id !== following || page.later <= lastEnd) break;
        lastEnd = page.later;
        await loadEarlier(th, { later: true, auto: true });
      } else if (place && reads && (th._reading || !th._msgs)) {
        break;
      } else if (th._reading && at >= th._liveEarlier) {
        showChatTail(th);
      } else if (th._reading || at < earlierCursor(th)) {
        th._earlierFailed = false;
        reads++;
        await loadEarlier(th, { from: at, auto: !!place, retry });
      } else break;
      if (!current()) return;
      if (th._earlierFailed) { card.restoring = null; return; }
      n = locate();
    }
    if (!n && !place) {
      // Only an older Hub lists no line to read from: there scrolling up is the way.
      if (at == null) toast(tx("sess.turnNotLoaded", "这条消息还没加载，往上滚动可以加载更早的消息"));
      else if (th._pages?.expired) toast(th._pages.expired, "attn");
      else toast(tx("sess.turnLoadFailed", "这条消息没加载出来"), "attn", { key: "turn-load", action: { label: tx("common.retry", "重试"), run: () => { if (gen === th._earlierGen) void retry(); } } });
      return;
    }
    const sc = scroller(th);
    const call = step ? th.querySelector(`[data-step-id="${CSS.escape(step)}"]`) : null;
    const visibleCall = call?.getClientRects().length;
    const align = () => {
      if (place) return applyChatPlace(th, place, n);
      cancelThreadScrollPin(th);
      stopStreamBottomFollow(th);
      markProgrammaticScroll(160);
      const to = visibleCall ? call : n;
      const offset = sc.scrollTop + to.getBoundingClientRect().top - sc.getBoundingClientRect().top;
      const top = offset - (visibleCall ? sc.clientHeight / 3 : 12);
      sc.scrollTop = top;
      const jump = card.jumped = { id, st: sc.scrollTop };
      // Keep the actual landing, even if the end of the log left it lower.
      const anchor = { node: to, relTop: offset - jump.st };
      if (visibleCall) Object.assign(anchor, { isStep: true, stepId: step });
      armThreadAnchorPin(th, { anchors: [anchor], onAdjust: st => { jump.st = st; } });
      return !step && th._reading && top > jump.st + 1;
    };
    // A short page can clamp scrollTop. Fill below the selected message
    // or saved paragraph and locate it again in the joined view.
    if (align()) {
      if (th._loadingEarlier) await th._earlierLoad; // the read ahead aborted above
      if (!current()) return;
      if (th._reading) await loadEarlier(th, { later: true, auto: true });
      if (!current()) return;
      n = locate();
      if (n || place) align();
    }
    if (place) { card.restoring = null; return; }
    if (!th._msgs && card.preview) { // keep the jump even if we leave before the live read
      const at = turnAt(card.preview.find((m) => m.turn_id === id));
      if (at >= 0) th._restore = saveChatPlace(th, sc, { turnId: id, at, relTop: 12, scrollTop: sc.scrollTop });
    }
    if (visibleCall) {
      call.classList.remove("is-located");
      void call.offsetWidth; // again, if it still glows from the last jump
      call.classList.add("is-located");
      setTimeout(() => call.classList.remove("is-located"), 1600);
    }
    syncSessTurnCur(card);
  }
  // Leaving a chat drops its jump on the way and its reads: none waiting, none on their way landing (a
  // sub-agent running keeps it reading while it is shown); reopening it (a reconnect) does not.
  function dropSessJumps() {
    for (const c of sessCards) {
      c.jumpSeq++;
      c.thread._earlierAhead?.abort();
      sessHold(c, true);
    }
  }
  function sessTurnNode(th, id, preview, callAt) {
    const msgs = preview || th._reading?.messages || threadMsgs(th), nodes = getThreadTurnNodes(th);
    // A call can be in another part even when the user line is visible.
    // With its steps folded, land on the part containing the call.
    if (callAt != null && th._pages && !preview) {
      if (callAt < earlierCursor(th) || (th._reading && callAt >= th._reading.later)) return;
      const part = msgs.findLast(m => m?.turn_id === id && m._partAt <= callAt);
      if (part) id = "part-" + part._partAt;
      else if (msgs[0]?.turn_id === id) return nodes[0];
    }
    if (id.startsWith("part-")) return nodes.find(n => n.dataset?.turnId === id);
    for (let i = msgs.findIndex((m) => m?.kind === "user" && m.turn_id === id); i >= 0; i--) {
      const n = msgs[i]?.kind === "user" && nodes.find((x) => x.dataset?.turnId === msgs[i].turn_id);
      if (n) return n;
    }
  }
