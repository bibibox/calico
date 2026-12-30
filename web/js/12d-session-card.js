  // ───────────────────────────── the card beside a personal chat
  // A herdr agent's chat (#thread) and a session outside herdr (#x-thread) each keep one, shown on wide
  // screens where the chat sits where the main chat does beside its notebook card (CSS decides when).
  // It lists the messages I sent over the whole log, as the hub reads it (chat_overview.go), to jump back to,
  // and on a second tab the session's sub-agents (subagents.go), each opened read-only in the worker drawer.
  const SESS_OVERVIEW_EVERY_MS = 2000;
  function mountSessCard(root, thread) {
    if (!root || !thread) return null;
    root.innerHTML = '<h3 class="sc-title" role="tablist">'
      + '<button type="button" class="sc-tab" role="tab" data-sc-tab="turns"><span class="sc-label"></span><span class="sc-meta"></span></button>'
      + '<span class="sc-sep" aria-hidden="true" hidden>·</span>'
      + '<button type="button" class="sc-tab" role="tab" data-sc-tab="subs" hidden><span class="sc-sub-label"></span><span class="sc-run" hidden></span><span class="sc-sub-meta"></span></button>'
      + '</h3><ol class="sc-list"></ol><ol class="sc-list sc-subs" hidden></ol><p class="sc-empty" hidden></p>';
    const q = (s) => root.querySelector(s);
    const card = {
      root, thread, label: q(".sc-label"), meta: q(".sc-meta"), list: q(".sc-list"), empty: q(".sc-empty"),
      title: q(".sc-title"), turnTab: q('[data-sc-tab="turns"]'), subTab: q('[data-sc-tab="subs"]'), sep: q(".sc-sep"),
      subLabel: q(".sc-sub-label"), subMeta: q(".sc-sub-meta"), subDot: q(".sc-run"), subList: q(".sc-subs"), tab: "turns",
      ov: null, ovV: "", ovURL: "", ovDone: false, ovGen: 0, ovTimer: 0, ovBusy: null, ovAgain: false, ovFailed: false, ovBackoff: 0, ovState: "idle", listSig: "", cur: "", curRAF: 0, jumpSeq: 0, jump: null,
    };
    if (!card.list) return null;
    card.list.addEventListener("click", (e) => {
      const b = e.target.closest?.(".sc-turn");
      if (b) jumpToSessTurn(card, b.dataset.turn || "");
    });
    card.title?.addEventListener("click", (e) => {
      const b = e.target.closest?.("[data-sc-tab]");
      if (b && card.tab !== b.dataset.scTab) { card.tab = b.dataset.scTab; renderSessOverview(card); }
    });
    card.subList?.addEventListener("click", (e) => {
      const b = e.target.closest?.(".sc-sub");
      if (b) openSessSub(card, b.dataset.sub || b.dataset.cmd || "", b.dataset.cmd ? "cmd" : "sub");
    });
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
    const head = root.parentElement?.querySelector?.(":scope > .d-head");
    if (head && typeof ResizeObserver === "function") {
      new ResizeObserver(() => root.style.setProperty("--sc-top", head.offsetHeight + 6 + "px")).observe(head);
    }
    if (thread.closest) {
      const sc = scroller(thread);
      sc.addEventListener("scroll", () => syncSessTurnCurSoon(card), { passive: true });
      // Scrolling the chat by hand (the keys the chat's own follow gives way to): a jump still reading its
      // page gives way. A sideways wheel, as over a wide table, is no scroll of the chat.
      const giveWay = () => { card.jumpSeq++; thread._restore = null; };
      sc.addEventListener("wheel", (e) => { if (e.deltaY) giveWay(); }, { passive: true });
      sc.addEventListener("touchmove", giveWay, { passive: true });
      sc.addEventListener("pointerdown", giveWay, { passive: true }); // its scrollbar dragged
      sc.addEventListener("keydown", (e) => {
        if (["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(e.key)) giveWay();
      }, { passive: true });
      card.jump = root.parentElement?.querySelector?.(".chat-jump > .super-jump");
      card.jump?.addEventListener("click", () => { giveWay(); stick(thread, true); syncSessTurnCurSoon(card); });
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
    if (!th._placeKey || th._restore || !th._turnIds?.length || (card && card.restoring === card.jumpSeq)) return null;
    if (th._msgs && th._chatView?.hasCurrentRun?.() === false) return null;
    if (!place.atBottom) {
      const sr = sc.getBoundingClientRect();
      const visible = (n) => n.getBoundingClientRect().bottom > sr.top + 4;
      const turn = getThreadTurnNodes(th).find(visible);
      if (!turn) return null;
      const seg = Array.from(turn.children).find(visible) || turn;
      const rect = seg.getBoundingClientRect();
      place.turnId = turn.dataset.turnId;
      place.segKey = seg.dataset.segKey;
      place.relTop = rect.top - sr.top;
      // Only transcript ids encode a log offset. Generated display ids cannot page the log.
      const at = turnAt(th._grp?.turns.find(t => t.id === place.turnId)?.user?.msg);
      if (at >= 0) place.at = at;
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
    applyChatPlace(th, place, findNodeByTurnId(th, place.turnId));
  }
  function applyChatPlace(th, place, turn) {
    const sc = scroller(th);
    cancelThreadScrollPin(th);
    stopStreamBottomFollow(th);
    markProgrammaticScroll(120);
    const seg = place.segKey ? turn && Array.from(turn.children).find(n => n.dataset.segKey === place.segKey) : turn;
    if (!seg) { sc.scrollTop = place.scrollTop; return; }
    const block = resolveCalicoAnchorBlock(seg, place);
    const node = block || seg, relTop = block ? place.blockOffset : place.relTop;
    sc.scrollTop += node.getBoundingClientRect().top - sc.getBoundingClientRect().top - relTop;
    armThreadAnchorPin(th, { anchors: [{ node, relTop }] });
  }
  // The chat stops showing what it showed (another pane, a fresh stream, a startup note, raw terminal
  // text): the card forgets its list until the chat draws a log again. So does the chat its stream's plan,
  // which a pane's chat keeps for that pane's worker drawer (keepThreadPlan), never for the next pane.
  function clearSessCard(card) {
    if (!card) return;
    card.thread._serverPlan = null;
    sessHold(card); // nothing read again for it, till it draws a log
    card.ovGen++;
    card.ov = null; card.ovV = ""; card.cur = ""; card.jumped = null; card.raw = false;
    if (card.jump) card.jump.hidden = true; // till a draw finds the chat off its end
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
    if (url !== card.ovURL) {
      sessHold(card);
      card.ovURL = url || "";
      card.ovGen++; card.ovBackoff = 0;
      card.ov = null; card.ovV = ""; card.cur = ""; card.jumped = null; card.ovFailed = false; card.raw = false;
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
  function sessHold(card) {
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
    if (!url || sessStopped(card)) return;
    if (card.ovBusy === gen) { card.ovAgain = true; return; }
    card.ovBusy = gen; card.ovAgain = false;
    let r = null, err = null;
    try {
      r = await api(url + (url.includes("?") ? "&" : "?") + "v=" + encodeURIComponent(card.ovV));
    } catch (e) { // an older computer, a session kept in a database, one gone: no list to show
      err = e || {};
    }
    if (card.ovBusy === gen) card.ovBusy = null;
    if (gen !== card.ovGen) return; // a read for a log left behind neither blocks the new one nor lands
    const again = card.ovAgain;
    sessHold(card);
    if (err?.status === 401 && !err.transient) { card.ovState = "paused"; return; }
    if (!r !== card.ovFailed || (r && !r.same)) {
      card.ovFailed = !r;
      if (r && !r.same) { card.ov = r; card.ovV = r.v || ""; }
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
    if (again && !ended) void fetchSessOverview(card);
    else if (!ended && sessRunning(card)) sessPollIn(card, SESS_OVERVIEW_EVERY_MS);
  }

  // A message's first line as the chat would show it (the hub lists my messages only, never a compaction or a retry).
  function sessTurnLabel(text) {
    const parts = parseUserParts(text);
    if (!parts.bodyRaw && parts.imgs.length) return tx("calico.imageMsg", "图片消息");
    return firstCleanThreadLine(parts.bodyRaw || text) || "";
  }
  // Shown with its heading as soon as the chat reads a log; its rows once both the list and the chat's own
  // messages are in (a row is there to jump to them), saying so when the list is empty. Hidden where the
  // hub keeps no list for the chat, or the chat shows raw terminal text. Cheap when nothing changed:
  // drawThread asks on every draw.
  function renderSessOverview(card) {
    const ov = card.ov, th = card.thread;
    // The overview can lag behind the first turn. Its link always points to the
    // turn currently rendered, even if the server already assigned a different id.
    const first = th._opening?.msg || (!ov?.turns?.length && th.id === "thread" && th._msgs?.[0]?.first && th._msgs[0]);
    const ready = first ? 2 : th._msgs ? (th._msgs.length || th._older?.length ? 2 : 1) : 0;
    const subs = ov?.subagents || [];
    if (!subs.length && !ov?.commands?.length) card.tab = "turns";
    const sig = [curLang(), new Date().toDateString(), card.ovGen, card.ovV, !!ov, ready, card.tab, sessEnded(card)].join("|");
    card.root.hidden = (!first && (!card.ovURL || (card.ovFailed && !card.ov))) || !!card.raw;
    settleSessCalls(card, subs); // on every draw: the messages it brought may hold a call finished meanwhile
    if (sig === card.listSig && first === card.first) return;
    card.first = first;
    card.listSig = sig;
    if (th.id === "thread") redrawOnLiveChange(th); // what runs behind the chat shows in it too
    const rows = first ? [{ ...first, id: first.turn_id }] : ov?.turns || [];
    const listed = rows.map((t) => ({ ...t, label: sessTurnLabel(t.text) })).filter((t) => t.label);
    const turns = ready === 2 ? listed : [];
    card.list.innerHTML = turns.map((t) => {
      const when = formatCalendarTimeCompact(t.started_at);
      const time = when ? `<span class="sc-turn-time" aria-hidden="true">${esc(when)}</span>` : "";
      return `<li><button type="button" class="sc-turn" data-turn="${esc(t.id)}" title="${esc(t.label)}"><span class="sc-turn-label">${esc(t.label)}</span>${time}</button></li>`;
    }).join("");
    setText(card.label, tx("sess.turns", "我的消息"));
    setText(card.meta, turns.length ? String(turns.length) : "");
    card.empty.hidden = !ov || listed.length > 0 || card.tab === "subs"; // a fresh pane has no log, so no messages, to draw
    setText(card.empty, tx("sess.empty", "发出的消息会列在这里，点一下可以跳回去"));
    renderSessSubs(card, subs);
    card.cur = "";
    if (!turns.length || card.tab === "subs") return;
    card.list.scrollTop = card.list.scrollHeight; // the latest in view, till the chat says which one I read
    syncSessTurnCur(card);
  }

  // The second tab, there while the session has sub-agents: its count and, while one runs (on a log still
  // going), a dot. Its rows: what each was asked, its type, whether it runs in the background, how it stands
  // and when it started; running ones first, then the newest (the hub's order).
  // Its tab "子任务 N", N its sub-agents and background commands, there while it has any; a dot while one runs
  // on a log still going. Its rows in two groups, each there while it has any: the sub-agents (what each was
  // asked, its type, whether it runs in the background, how it stands, its latest change) and the commands
  // (what each does, how it stands, how long it ran, its latest change); running ones first, then the
  // latest change (the hub's order).
  function renderSessSubs(card, subs) {
    const cmds = card.ov?.commands || [], n = subs.length + cmds.length, on = card.tab === "subs", ended = sessEnded(card);
    card.title.classList.toggle("has-tabs", n > 0);
    card.thread.classList?.toggle("has-subagents", subs.length > 0); // its sub-agent cards in the chat open them too
    card.sep.hidden = card.subTab.hidden = !n;
    setText(card.subLabel, tx("sess.tasks", "子任务"));
    setText(card.subMeta, n ? String(n) : "");
    card.subDot.hidden = ended || !sessRunning(card);
    for (const [b, sel] of [[card.turnTab, !on], [card.subTab, on]]) {
      b.classList.toggle("on", sel && n > 0);
      b.setAttribute("aria-selected", sel ? "true" : "false");
    }
    card.list.hidden = on;
    card.subList.hidden = !on;
    const row = (attr, id, name, title, st, status, meta) => `<li><button type="button" class="sc-sub" ${attr}="${esc(id)}" title="${esc(title)}">`
      + `<span class="sc-sub-name">${esc(name)}</span>`
      + `<span class="sc-sub-info">${st ? `<span class="sc-sub-st is-${esc(status)}">${esc(st)}</span>` : ""}${esc(meta.filter(Boolean).join(" · "))}</span>`
      + `</button></li>`;
    const group = (key, fb, rows) => rows.length ? `<li class="sc-group">${esc(tx(key, fb))}</li>` + rows.join("") : "";
    card.subList.innerHTML = !on ? "" : group("sess.subs", "子 agent", subs.map((s) => row("data-sub", s.id, s.name || s.type || s.id, s.name,
      sessSubStatus(s.status, ended), s.status, [s.type, s.background ? tx("sess.subBackground", "后台") : "", formatCalendarTimeCompact(s.changed_at || s.started_at)])))
      + group("sess.cmds", "后台命令", cmds.map((c) => row("data-cmd", c.id, c.description || c.command || c.id, c.command,
        sessCmdStatus(c, ended), c.status, [sessCmdTook(c, ended), formatCalendarTimeCompact(c.changed_at || c.started_at)])));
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
    for (const list of st.size ? [threadMsgs(card.thread), ...(card.thread._workSteps?.values() || [])] : []) {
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
  }
  // What the chat says still runs behind it (12f's data-running): the one that does, opened; of several, their list here,
  // where the card shows.
  function openSessRunning(card) {
    const live = (list) => (list || []).filter((s) => s.status === "running"), subs = live(card.ov?.subagents), cmds = live(card.ov?.commands);
    if (subs.length + cmds.length > 1 && card.root.getClientRects().length) {
      card.tab = "subs";
      renderSessOverview(card);
    } else openSessSub(card, (subs[0] || cmds[0])?.id, subs.length ? "sub" : "cmd");
  }
  // Back to where it was called: the turn of its call, read in as a jump to my message reads it, then its card.
  function jumpToSessCall(t) {
    const s = t?.sub;
    if (s?.call && t.card) void jumpToSessTurn(t.card, s.turn || "", s.at || 0, s.call);
  }

  // The chat's back-to-bottom button, the main chat's: there while the chat is scrolled off its end, where new
  // messages no longer pull it along.
  function syncChatJump(card) {
    if (card.jump) setSuperJumpVisible(card.jump, !nearBottom(card.thread), scroller(card.thread));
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
    else if (sc.scrollHeight - sc.scrollTop - sc.clientHeight < 2) id = getThreadTurnNodes(th).at(-1)?.dataset?.turnId || "";
    else {
      for (const dy of [0, 24, -24, 48]) {
        const t = document.elementFromPoint(x, y + dy)?.closest?.(".turn[data-turn-id]");
        if (t && th.contains(t)) { id = t.dataset.turnId; break; }
      }
    }
    if (id !== card.jumped?.id) card.jumped = null;
    if (!id || id === card.cur) return;
    card.cur = id;
    let row = null;
    for (const b of card.list.querySelectorAll(".sc-turn")) {
      const on = b.dataset.turn === id;
      b.classList.toggle("is-cur", on);
      if (on) { b.setAttribute("aria-current", "true"); row = b; } else b.removeAttribute("aria-current");
    }
    const list = card.list;
    if (row && (row.offsetTop < list.scrollTop || row.offsetTop + row.offsetHeight > list.scrollTop + list.clientHeight)) {
      list.scrollTop = row.offsetTop - (list.clientHeight - row.offsetHeight) / 2;
    }
  }

  // To a message of mine; one not loaded is read in from its line (the overview's at), again if the live
  // view moved the cursor. Only the latest click goes on. A folded repeat lands on the turn before it.
  // step: a call in that turn to land on instead, where its card shows (not in a folded run of work).
  async function jumpToSessTurn(card, id, at = card.ov?.turns?.find((t) => t.id === id)?.at, step = "", place = null) {
    const th = card.thread, seq = ++card.jumpSeq, gen = th._earlierGen;
    th._restore = null;
    if (place) card.restoring = seq; // even a matching turn id may be only the tail of the turn
    let n = sessTurnNode(th, id);
    for (let reads = 0; !n && at != null && reads < 3;) {
      if (th._loadingEarlier) await th._earlierLoad;
      else if (at < earlierCursor(th)) {
        th._earlierFailed = false;
        reads++;
        await loadEarlier(th, { from: at, auto: !!place });
      } else break;
      if (card.jumpSeq !== seq || th._earlierGen !== gen || !th.offsetParent) return;
      if (th._earlierFailed) { card.restoring = null; return; }
      n = sessTurnNode(th, id);
    }
    if (place) { card.restoring = null; applyChatPlace(th, place, n); return; }
    if (!n) {
      toast(tx("sess.turnNotLoaded", "这条消息还没加载，往上滚动可以加载更早的消息"));
      return;
    }
    const sc = scroller(th);
    cancelThreadScrollPin(th);
    stopStreamBottomFollow(th);
    markProgrammaticScroll(160);
    const call = step ? th.querySelector(`[data-step-id="${CSS.escape(step)}"]`) : null;
    const to = call?.getClientRects().length ? call : n;
    sc.scrollTop += to.getBoundingClientRect().top - sc.getBoundingClientRect().top - (to === n ? 12 : sc.clientHeight / 3);
    card.jumped = { id, st: sc.scrollTop };
    if (to === call) {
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
      sessHold(c);
      c.ovGen++;
    }
  }
  function sessTurnNode(th, id) {
    const msgs = threadMsgs(th), nodes = getThreadTurnNodes(th);
    for (let i = msgs.findIndex((m) => m?.kind === "user" && m.turn_id === id); i >= 0; i--) {
      const n = msgs[i]?.kind === "user" && nodes.find((x) => x.dataset?.turnId === msgs[i].turn_id);
      if (n) return n;
    }
  }
