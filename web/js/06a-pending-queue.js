  // ───────────────────────────── Active Pending Bar & Pinned State (Pins live inside #notes-pane)
  // Hoisted functions + var state: zero TDZ even when invoked from earlier modules.
  var pendingOpen = false;
  var pendingBarSig = "";
  var pendingListSig = "";
  // "pane|dialog id" -> until (ms): an answered dialog's buttons stay disabled
  // until the Hub's queue moves past it, or the hold runs out.
  var askSending = new Map();
  var ASK_SEND_HOLD_MS = 4000;
  var _pqDismissAllBusy = false;
  var _pqBound = false;
  var _activePendingCache = { ref: null, key: "", val: [] };
  var _todoAsksCache = { ref: null, live: null, asks: [], panes: new Set() };
  // Open panes' live cards since the Hub's last snapshot (ref, its todo):
  // pane -> null (menu closed) or the dialog now on screen.
  var _liveAsks = { ref: null, map: new Map() };
  var _activeTodoCache = { ref: null, key: "", live: null, val: [] };
  var _activePinnedCache = { ref: null, len: -1, locKey: "", val: [] };

  function pqKeepSnap(anchorEntryId = "") {
    const sc = view === "calico" ? viewScroller("calico") : null;
    if (!sc || activeThreadRoot || isCalicoNearBottom(sc)) return null;
    return ScrollController.captureInPlaceSnap(sc, anchorEntryId);
  }

  // A blocked agent shows "needs you" only while the Hub queues its dialog.
  function isAgentPendingAskVisible(a) {
    if (!isAgentAskVisible(a)) return false;
    if (state.todo === undefined) return a.asking !== false; // no snapshot yet
    const pid = String(a?.pane_id || "").trim();
    return !pid || todoAskPanes().has(pid);
  }
  // The terminal dialogs in the Hub's to-do queue (state.todo).
  function todoAsks() {
    const list = state.todo || [];
    const live = _liveAsks.ref === list ? _liveAsks.map : null;
    if (_todoAsksCache.ref !== list || _todoAsksCache.live !== live) {
      const asks = [];
      for (const p of list) {
        if (p?.kind !== "ask" || !p.pane_id) continue;
        const v = live?.get(p.pane_id);
        if (v === undefined) asks.push(p);
        else if (v) asks.push({ ...p, ask: v });
      }
      _todoAsksCache = { ref: list, live, asks, panes: new Set(asks.map((p) => p.pane_id)) };
    }
    return _todoAsksCache;
  }
  function todoAskPanes() {
    return todoAsks().panes;
  }
  // Whether the chat can answer the dialog this pane of the main assistant's stands at: its card is queued, and it is
  // not its CLI's sign-in page. One that is neither is for the terminal.
  function routerDialogInChat(paneId) {
    const ask = todoAsks().asks.find((p) => p.pane_id === paneId)?.ask;
    return !!ask && !ask.sign_in;
  }
  function pendingAskSig() {
    return [...todoAskPanes()].join(",");
  }
  // The queue as the bar shows it, dialogs by their id and showing.
  function todoSig() {
    return activeTodo().map((p) => (p.kind === "ask" ? `${p.id}:${p.ask?.key || p.ask?.id || ""}:${askShowing(p.ask)}` : p.id)).join(",");
  }
  // A dialog's showing (the Hub's interaction id): an answer names it, so it lands on that one only, once.
  function askShowing(ask) {
    return ask?.interaction?.id || "";
  }
  var globalAskDrafts = new Map(); // askDraftKey -> the answer being typed, in the queue or the sheet
  // Why agent v (worker w) stands at status, as the Hub tells it: a dialog waits for "" you, "router" the main assistant,
  // or "quota", its CLI's own menu at a spent quota; an error is "quota" when that caused it.
  function stopKind(status, v, w = null) {
    if (status === "blocked") return v?.blocked_kind || w?.blocked_kind || "";
    return (status === "error" || status === "failed") && (v?.error_kind || w?.error_kind) || "";
  }
  function stopKindLabel(kind) {
    if (kind === "quota") return tx("worker.quotaLimit", "额度已满");
    return kind === "router" ? tx("worker.routerHandling", "等 Calico 处理") : "";
  }
  function blockedWorkerLabel(agent, confirmation = STATUS_LABEL.blocked, w = null) {
    return isAgentPendingAskVisible(agent) ? stopKindLabel(stopKind("blocked", agent, w)) || confirmation : tx("worker.viewStatus", "待查看");
  }
  // Dialogs a and b read alike: all their screens show (key), or as an older node tells them, their last lines (id).
  function sameDialog(a, b) {
    return a?.id === b?.id && (!a?.key || !b?.key || a.key === b.key);
  }
  // An open pane's live card sees its menu close or change before the Hub's
  // next snapshot; until then the pane's queued dialog follows the card.
  function syncSuperAskFromLive(pane, workerName, live) {
    const st = String(live?.status || "");
    if (!pane || !st) return;
    const closed = st !== "blocked" || live.asking === false || live.ask_silenced === true;
    if (closed) dismissBlockedToast(pane, workerName || "");
    else if (live.asking !== true) return; // the screen read failed: no news
    const list = state.todo;
    const raw = Array.isArray(list) && list.find((p) => p?.kind === "ask" && p.pane_id === pane);
    if (!raw) return;
    // Another dialog, or a newer showing of this one (an older node's card has none: its id alone tells).
    const same = (a, b) => sameDialog(a, b) && (!askShowing(a) || askShowing(a) === askShowing(b));
    const shown = closed ? null : (live.approval?.id && !same(live.approval, raw.ask) ? live.approval : undefined);
    const map = _liveAsks.ref === list ? _liveAsks.map : null;
    const had = map?.get(pane);
    if (had === shown || (had && shown && same(shown, had))) return;
    const next = new Map(map || []);
    if (shown === undefined) next.delete(pane);
    else next.set(pane, shown);
    _liveAsks = { ref: list, map: next };
    scheduleLiveUpdates(LIVE_SIDE | LIVE_HEAD | (superBodyKey ? LIVE_SUPER : 0));
    if (view === "calico") renderPendingBar({ skipJump: true });
    syncNavPendingBadge();
  }
  // Answer a pane's dialog through the Hub, which reads it again and acts only
  // while it is still this showing (interaction), else this dialog (id), and
  // only once. pick: { choice: index } or { key }.
  // Only a pane whose actions say approve: one not listed, or read only, answers nothing.
  function answerAsk(pane, ask, pick) {
    const v = find(pane), peer = v?.hub && rowHub(v);
    if (!actsOf(v).approve || peer === false) return Promise.reject(new Error(tx("ext.cantSendHere", "这里没法发消息，去电脑上回答")));
    const it = askShowing(ask);
    // The row alone chooses the Hub. A written answer can itself contain "!peer".
    return api("/api/super/ask/answer", { local: true, peer, timeout: 20000, body: {
      pane: peer ? bareId(pane, v.hub) : pane, id: ask?.key || ask?.id || "", ...(it && { interaction: it }), ...pick,
    } });
  }
  // What came of the showing an answer named (its state): another tab answered it, the terminal did, it lapsed,
  // a newer one alike is up, or it is history.
  var ASK_STATE_SAID = {
    sending: ["calico.askSending", "这个回答已经提交，正在等结果"],
    answered: ["calico.askAnswered", "这个问题已经在 Calico 里回答过了"],
    elsewhere: ["calico.askElsewhere", "这个问题已经在终端里回答过了"],
    expired: ["calico.askExpired", "这个问题已经失效，没有作答"],
    gone: ["calico.askGone", "这个问题已经关闭"],
    history: ["calico.askHistory", "这是历史里的问题，只能查看"],
  };
  function askAnswerError(err) {
    const said = ASK_STATE_SAID[err?.data?.state];
    if (said) return tx(said[0], said[1]);
    return err?.code === "ask_changed" ? tx("calico.askChanged", "这个确认已经变了，请看最新的问题") : err?.message;
  }
  // A live card answers with the dialog id and showing it shows (data-ask-id, data-ask-interaction), so the Hub
  // refuses a card the screen has already moved past.
  function answerShownAsk(pane, id, pick, it = "") {
    return answerAsk(pane, { id, ...(it && { interaction: { id: it } }) }, pick).then(() => true, (err) => { toast(askAnswerError(err), "attn"); return false; });
  }
  // A pane's live card picks choice i through the Hub. A card from an older
  // node has no dialog id, so it still types the choice; send(kind, body).
  function answerLiveChoice(pane, a, i, send, id = a?.id, it = askShowing(a)) {
    const c = a?.choices?.[i];
    if (!c || !actsOf(find(pane)).approve) return null;
    if (id) return answerShownAsk(pane, id, { choice: i }, it);
    if (c.keys?.length) return send("keys", { keys: c.keys });
    if (c.text) return send("text", { text: c.text });
    return send("keys", { keys: ["enter"] });
  }
  // A live card's key k: Esc and Enter answer through the Hub like a choice; the arrows, and an older node's card
  // (no dialog id), type it.
  function answerLiveKey(pane, k, send, id, it) {
    if (id && (k === "esc" || k === "enter")) return answerShownAsk(pane, id, { key: k }, it);
    return send("keys", { keys: [k] });
  }
  // The dialog a pane's live card l answers. A paired remote's card has only its id (the menu's fingerprint), no
  // showing: as it first shows, it takes the one of the Hub's queued dialog of this pane with that id, if any, and
  // keeps it on l (shownAs). prev, the pane's live before, passes it on while the card stays up, so a newer menu
  // alike queued later never lands on this card. Its own showing, or none to take, stays as it is.
  function liveCardAsk(pane, l, prev) {
    const a = l?.approval;
    if (!a?.id || askShowing(a)) return a;
    if (!l.shownAs) {
      const was = prev?.shownAs;
      l.shownAs = was?.pane === pane && sameDialog(prev.approval, a) ? was
        : { pane, it: askShowing((state.todo || []).find((p) => p?.kind === "ask" && p.pane_id === pane && sameDialog(p.ask, a))?.ask) };
    }
    return l.shownAs.it ? { ...a, interaction: { id: l.shownAs.it } } : a;
  }

  function pendingKindOf(p, e = null) {
    if (p?.kind === "ask" || p?.kind === "opt" || p?.kind === "check") return p.kind;
    const hasOpts = (Array.isArray(p?.options) && p.options.some((o) => typeof o === "string" && o.trim()))
      || (e ? entryConfirmOptions(e).length > 0 : false);
    return hasOpts ? "opt" : "check";
  }
  function optimisticallyResolved(p, list = chatEntries()) {
    const id = typeof p === "string" ? p : p?.id;
    if (!id) return false;
    if (dismissedLocal.has(id) || pickedReplyOpts.has(id)) return true;
    if (!pendingSays.length) return false;
    return pendingSays.some((m) => userReplyResolvesEntry(m, typeof p === "object" && p ? p : id, list));
  }
  // What this page settled ahead of the Hub: dismissals, picks, replies in
  // flight and deletions.
  function pendingLocalKey() {
    const sayKey = pendingSays.length ? `${pendingSays.length}:${pendingSays[pendingSays.length - 1]?._localId || ""}:${sup.entries?.length || 0}` : "";
    return `${[...dismissedLocal].join(",")}|${[...pickedReplyOpts.keys()].join(",")}|${sayKey}|${pendingChatDeleteSig()}`;
  }
  function withoutLocallyResolved(list) {
    const entries = pendingSays.length ? chatEntries() : sup.entries;
    const deleting = !!pendingChatDeleteSig();
    return list.filter((p) => p?.id && !(deleting && isPendingChatDelete(p.id)) && !optimisticallyResolved(p, entries));
  }
  function activePending() {
    const list = sup.pending || [];
    if (!list.length) return [];
    const key = pendingLocalKey(), c = _activePendingCache;
    if (c.ref === list && c.key === key) return c.val;
    const out = withoutLocallyResolved(list); // already in the Hub's order
    _activePendingCache = { ref: list, key, val: out };
    return out;
  }
  // The Hub's to-do queue (dialogs and --opt/--check, in its order) minus
  // the messages this page already settled. A restored state has no todo yet,
  // so sup.pending stands in until the Hub sends one; a sent [] or null is final.
  function activeTodo() {
    const list = (state.todo === undefined ? sup.pending : state.todo) || [];
    const key = pendingLocalKey(), c = _activeTodoCache, { asks, live } = todoAsks();
    if (c.ref === list && c.key === key && c.live === live) return c.val;
    const rest = withoutLocallyResolved(list.filter((p) => p?.kind !== "ask"));
    const byId = new Map([...asks, ...rest].map((p) => [p.id, p]));
    _activeTodoCache = { ref: list, key, live, val: asks.length ? list.map((p) => byId.get(p?.id)).filter(Boolean) : rest };
    return _activeTodoCache.val;
  }

  function activeTodoIdSet(entries = null) {
    const ids = new Set(), list = sup.todos || [];
    if (!list.length) return ids;
    entries ||= pendingSays.length ? chatEntries() : sup.entries;
    for (const td of list) if (td?.id && !isPendingChatDelete(td.id) && !optimisticallyResolved(td, entries)) ids.add(td.id);
    return ids;
  }
  function activeCardPendingIdSet() {
    const entries = pendingSays.length ? chatEntries() : sup.entries, ids = activeTodoIdSet(entries);
    for (const p of activePending()) if (p?.id) ids.add(p.id);
    for (const t of sup.topics || []) {
      if (!t || t.closed || !t.pending_ids?.length) continue;
      for (const id of t.pending_ids) if (id && !ids.has(id) && !isPendingChatDelete(id) && !optimisticallyResolved(id, entries)) ids.add(id);
    }
    return ids;
  }

  function isTopicOnlyPendingId(id) {
    return !!id && !!sup.hasPending && !activePending().some((p) => p?.id === id)
      && (sup.topics || []).some((t) => t && !t.closed && t.pending_ids?.includes(id));
  }

  function blockedAskPendingItems() {
    const todo = todoAsks().asks;
    if (!todo.length) return [];
    const now = Date.now(), out = [], keys = new Set();
    for (let i = 0; i < todo.length; i++) {
      const t = todo[i];
      const paneId = String(t.pane_id || "").trim();
      if (!paneId) continue;
      const a = (state.agents || []).find((x) => x?.pane_id === paneId) || { pane_id: paneId, name: t.name || "" };
      const w = findWorkerForPane(paneId, a);
      const askObj = t.ask || null;
      const sendKey = `${paneId}|${askShowing(askObj) || askObj?.id || ""}`;
      keys.add(sendKey);
      const choices = Array.isArray(askObj?.choices) ? askObj.choices : [];
      const dlg = askObj ? readDialog(askObj.question, askObj.call) : null;
      const isRouterLogin = a.name === ROUTER && !!askObj?.sign_in;
      const loginHint = isRouterLogin ? loginAuthHintHTML() : "";
      const who = isRouterLogin ? `${cliAuthMeta(a.kind).engine} CLI` : title(a);
      const topic = cleanTopicText(w?.topic || a.topic);
      const askBadge = a.name === ROUTER ? null : renderEngineModelBadge({ kind: w?.kind || a.kind || "", run: resolveWorkerRunTuple(a, w, null), machine: a.machine ?? w?.machine ?? "", omitIcon: true });
      const fallbackSub = isRouterLogin
        ? tx("calico.askRouterCliSignIn", "底层引擎待登录（非 Calico 本身）")
        : a.name === ROUTER
          ? tx("calico.blockedRouterSub", "它停在一个对话框上，处理后才能继续")
          : [askBadge?.text || askBadge?.engineName || "", a.cwd ? tilde(a.cwd) : ""].filter(Boolean).join(" · ");
      out.push({
        id: t.id,
        kind: "ask",
        paneId,
        agent: a,
        worker: w,
        who,
        topic,
        summary: plainLine(dlg?.q || "") || fallbackSub || who,
        at: t.at || a.created_at || w?.created_at || "",
        asking: askObj,
        choices,
        isRouterLogin,
        loginHint,
        stop: askObj?.kind || stopKind("blocked", a, w),
        sending: (askSending.get(sendKey) || 0) > now || askObj?.interaction?.state === "sending", // this tab's, or another's
        loading: !askObj,
      });
    }
    for (const [k, until] of askSending) if (until <= now || !keys.has(k)) askSending.delete(k);
    return out;
  }
  function unifiedPendingQueue() {
    const todo = activeTodo(), asks = new Map(blockedAskPendingItems().map((p) => [p.id, p]));
    return asks.size ? todo.map((p) => asks.get(p.id) || p) : todo;
  }
  function unifiedPendingCount() {
    return activeTodo().length;
  }

  // ───────────────────────────── Independent Pinned Messages (Feishu-Pin style)
  function clientPinSummary(e) {
    if (!e) return "";
    let t = String(e.text || "");
    if (e.role === "user") t = formatQuoteSnippet(t, e).plain;
    const sum = plainLine(t.replace(/```[\s\S]*?```/g, " ").replace(/\[image:[^\]]+\]/g, " ")).slice(0, 120) || plainLine(t).slice(0, 120);
    return sum || (Array.isArray(e.files) && e.files.length ? (String(e.files[0]).split(/[\\/]/).pop() || "") : "");
  }
  function activePinned() {
    const list = sup.pinned || [];
    if (!list.length && !pinnedLocal.size) return [];
    const locKey = pinnedLocal.size ? [...pinnedLocal.entries()].map(([id, v]) => `${id}:${v.pinned ? 1 : 0}`).join(",") : "";
    const delKey = pendingChatDeleteSig();
    const c = _activePinnedCache;
    if (c.ref === list && c.len === list.length && c.locKey === locKey && c.delKey === delKey) return c.val;
    const base = [];
    const have = new Set();
    for (let i = 0; i < list.length; i++) {
      const p = list[i];
      if (!p?.id || (delKey && isPendingChatDelete(p.id)) || pinnedLocal.get(p.id)?.pinned === false || have.has(p.id)) continue;
      have.add(p.id);
      base.push(p);
    }
    const added = [];
    for (const [id, loc] of pinnedLocal) {
      if (loc.pinned && (!delKey || !isPendingChatDelete(id)) && !have.has(id) && loc.item) {
        have.add(id);
        added.unshift(loc.item);
      }
    }
    const out = added.length ? [...added, ...base] : base;
    _activePinnedCache = { ref: list, len: list.length, locKey, delKey, val: out };
    return out;
  }
  function renderPinsUI() {
    if (typeof renderNotebookSaved === "function") renderNotebookSaved();
  }
  // `entry` lets callers pin a message the main view hasn't loaded (turn nav pages past it).
  async function togglePin(id, forceVal, entry) {
    if (!id) return;
    const cur = activePinned().some((p) => p.id === id);
    const next = typeof forceVal === "boolean" ? forceVal : !cur;
    if (next === cur) return;
    const e = findChatEntryById(id) || entry || null;
    pinnedLocal.set(id, {
      pinned: next,
      item: next ? { id, at: e?.at || new Date().toISOString(), summary: clientPinSummary(e), role: e?.role || "calico", topic: cleanTopicText(e?.topic) } : null,
    });
    renderPinsUI();
    if (view === "calico") renderSuper();
    try {
      await api("/api/super/pin", { body: { id, pinned: next } });
    } catch (err) {
      pinnedLocal.delete(id);
      renderPinsUI();
      if (view === "calico") renderSuper();
      toast(err.message, "attn");
    }
  }

  function pendingItemMeta(p, entries = null, threadInfo = null, byId = null) {
    if (!p) return { topic: "", kind: "check", actionLabel: tx("calico.todoCue", "待处理") };
    if (pendingKindOf(p) === "ask") {
      return {
        topic: p.who || p.topic || "",
        kind: "ask",
        tone: p.stop,
        actionLabel: p.isRouterLogin
          ? tx("calico.head.cliAuthNeeded", "底层引擎待登录")
          : stopKindLabel(p.stop) || tx("calico.pendingAskTag", "终端审批"),
      };
    }
    const e = p.id ? (byId ? (byId.get(p.id) || null) : ((entries || []).find((x) => x?.id === p.id) || null)) : null;
    let topic = cleanTopicText(e?.topic || p.topic);
    if (!topic && p.id && threadInfo) {
      const rootId = threadInfo.allMsgToRoot?.get(p.id) || threadInfo.msgToRoot?.get(p.id) || "";
      const th = rootId ? (threadInfo.allThreads?.get(rootId) || threadInfo.threads?.get(rootId) || null) : null;
      topic = cleanTopicText(th?.topic);
    }
    if (!topic && e) {
      const wName = typeof e.re?.worker === "string" ? e.re.worker.trim() : "";
      if (wName) {
        const w = (sup.workers || []).find((x) => x?.name === wName && cleanTopicText(x.topic));
        if (w) topic = cleanTopicText(w.topic);
      }
      if (!topic && e.re?.entry && byId) {
        let cur = byId.get(e.re.entry);
        for (let step = 0; step < 64 && cur && !topic; step++) {
          topic = cleanTopicText(cur.topic);
          cur = cur.re?.entry ? byId.get(cur.re.entry) : null;
        }
      }
    }
    const kind = pendingKindOf(p, e);
    const actionLabel = kind === "opt"
      ? tx("calico.needsDecision", "待拍板")
      : tx("calico.todoCue", "待处理");
    return { topic, kind, actionLabel };
  }

  function closePendingMoreMenu() {
    const menu = $("#pending-more-menu"), btn = $("#pending-more-btn");
    if (menu) {
      if (typeof menu.hidePopover === "function") {
        try { if (menu.matches?.(":popover-open")) menu.hidePopover(); } catch {}
      }
      menu.classList?.remove("is-fallback-open");
    }
    if (btn) btn.setAttribute("aria-expanded", "false");
  }
  function positionPendingMoreMenuFallback(btn, menu) {
    anchorPopover(menu, btn, {
      checkNativeAnchor: "area",
      placement: "top",
      align: "end",
      gap: 6,
      margin: 8,
      fallbackVW: 1280,
      fallbackVH: 800,
      estWidth: 136,
      estHeight: 40,
    });
  }
  function syncPendingMorePopoverEvents() {
    const menu = $("#pending-more-menu");
    if (!menu || menu._pqToggleBound) return;
    menu._pqToggleBound = true;
    menu.addEventListener("toggle", (ev) => {
      const open = ev.newState === "open";
      const curBtn = $("#pending-more-btn");
      if (curBtn) curBtn.setAttribute("aria-expanded", open ? "true" : "false");
      if (open && curBtn) positionPendingMoreMenuFallback(curBtn, menu);
    });
  }

  function syncPendingToggleExpanded(bar, expanded) {
    if (!bar) return;
    const val = String(!!expanded);
    const toggles = typeof bar.querySelectorAll === "function" ? bar.querySelectorAll("[data-toggle-pending]") : null;
    if (toggles && toggles.length) {
      for (let i = 0; i < toggles.length; i++) toggles[i].setAttribute("aria-expanded", val);
      return;
    }
    bar.querySelector?.("[data-toggle-pending]")?.setAttribute?.("aria-expanded", val);
  }

  // The queue is not drawn again each second: a countdown's time stays on the live card.
  function askQueueNote(note) {
    return String(note || "").replace(/^(⚠ .*) in \d+:\d\d\b.*$/gm, "$1");
  }
  // A queued dialog's row: the same body and buttons as its live card, which the row names (data-ask-*) so a stale click
  // is refused. A pane whose actions don't say approve (answerAsk's own check) shows them disabled; opening it stays.
  function renderPendingAskActions(p) {
    const a = p.asking, v = find(p.paneId), off = p.sending || !actsOf(v).approve;
    const open = (label, cls = "is-ghost") => `<button type="button" class="pq-opt ${cls}" data-pq-open-worker="${esc(p.paneId)}"${label === viewTerm ? " data-term" : ""}>${esc(label)}</button>`;
    const viewTerm = tx("calico.askViewTerm", "查看终端"), goTo = tx("calico.askOpen", "打开 →");
    // What it asks leave for shows too: its reason alone is only the agent's word.
    const call = a?.call && { ...a.call, note: askQueueNote(a.call.note) };
    const body = (p.summary && p.summary !== p.who ? `<div class="pq-ask-q">${esc(p.summary)}</div>` : "")
      + (call ? `<div class="ctx">${askBodyHTML(readDialog("", call).blocks)}</div>` : "");
    const opts = !a ? `<div class="pq-opts"><span class="pq-loading">${esc(tx("calico.askLoading", "读取确认项…"))}</span>${open(goTo)}</div>`
      : a.in_session ? `<div class="pq-opts">${open(goTo, "is-primary")}</div>`
      : a.freeform && !p.choices.length ? askOptsHTML(a, { off, more: open(goTo, "is-primary") })
        : askOptsHTML(a, { off, more: p.isRouterLogin || p.loginHint || call ? open(canViewTerminal(v) ? viewTerm : goTo) : p.choices.length ? "" : open(goTo) });
    return `<div class="pq-row-body" data-ask-pane="${esc(p.paneId)}" data-ask-id="${esc(a?.key || a?.id || "")}" data-ask-interaction="${esc(askShowing(a))}">${body}${opts}${a?.freeform && !call && !a.in_session ? askFreeformHTML(a, { off, inForm: true, draft: askDraftKey(p.paneId, a) }) : ""}${p.loginHint || ""}</div>`;
  }

  function renderPendingBar(opts = {}) {
    renderPinsUI();
    if (typeof renderNbTodos === "function") renderNbTodos();
    const wrap = $("#pending-wrap"), bar = $("#pending-bar"), listEl = $("#pending-list");
    if (!wrap || !bar || !listEl) return;
    const pend = unifiedPendingQueue(), total = pend.length;
    if (!total) {
      pendingOpen = false;
      closePendingMoreMenu();
      wrap.hidden = true;
      wrap.classList.remove("open");
      listEl.hidden = true;
      if (pendingListSig !== "") listEl.innerHTML = "";
      pendingBarSig = pendingListSig = "";
      if (!opts.skipJump) updateSuperJump();
      if (typeof syncComposerSuggest === "function") syncComposerSuggest(); return;
    }
    const activeItem = pend[0];
    const canExpand = total >= 2 || activeItem.kind === "ask";
    if (!canExpand) pendingOpen = false;
    wrap.hidden = false;
    wrap.classList.toggle("open", pendingOpen);

    // Fast path when collapsed and bar inputs haven't changed (zero Map/threadInfo allocations).
    const fastHeadKey = `${curLang()}:${total}:${canExpand ? 1 : 0}:${activeItem.id}:${activeItem.who || ""}:${activeItem.topic || ""}:${pendingKindOf(activeItem)}:${activeItem.stop || ""}:${activeItem.isRouterLogin ? 1 : 0}:${activeItem.summary || ""}`;
    if (!pendingOpen && pendingBarSig && pendingBarSig.startsWith(fastHeadKey + "|")) {
      syncPendingToggleExpanded(bar, false);
      closePendingMoreMenu();
      listEl.hidden = true;
      if (pendingListSig !== "") { listEl.innerHTML = ""; pendingListSig = ""; }
      if (!opts.skipJump) updateSuperJump();
      if (typeof syncComposerSuggest === "function") syncComposerSuggest(); return;
    }

    const entries = opts.entries || chatEntries();
    const byId = new Map();
    for (let i = 0; i < entries.length; i++) {
      if (entries[i]?.id) byId.set(entries[i].id, entries[i]);
    }
    const threadInfo = opts.threadInfo || computeReplyThreads(entries);
    const activeMeta = pendingItemMeta(activeItem, entries, threadInfo, byId);
    const sum = activeItem.summary || "";
    const barSig = `${fastHeadKey}|${activeMeta.topic}:${activeMeta.kind}:${activeMeta.actionLabel}`;
    if (barSig !== pendingBarSig) {
      pendingBarSig = barSig;
      let mainInner = "", mainTitle = sum;
      const dotCls = `pending-dot is-${activeMeta.tone || activeMeta.kind}`;
      if (activeMeta.kind === "ask") {
        mainTitle = activeItem.topic ? `${activeItem.who} · ${activeItem.topic} — ${sum}` : `${activeItem.who} · ${activeMeta.actionLabel} — ${sum}`;
        mainInner = `<span class="${dotCls}" aria-hidden="true"></span><span class="pending-topic">${esc(activeItem.who)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-kind is-${activeMeta.tone || "ask"}">${esc(activeMeta.actionLabel)}</span>${sum && sum !== activeItem.who ? `<span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(sum)}</span>` : ""}`;
      } else if (activeMeta.topic) {
        mainTitle = sum ? `${activeMeta.topic} · ${activeMeta.actionLabel} — ${sum}` : `${activeMeta.topic} · ${activeMeta.actionLabel}`;
        mainInner = `<span class="${dotCls}" aria-hidden="true"></span><span class="pending-topic">${esc(activeMeta.topic)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-kind is-${activeMeta.kind}">${esc(activeMeta.actionLabel)}</span>${sum && sum !== activeMeta.topic ? `<span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(sum)}</span>` : ""}`;
      } else {
        mainInner = `<span class="${dotCls}" aria-hidden="true"></span><span class="pending-label">${esc(activeMeta.actionLabel)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(sum)}</span>`;
      }
      const mainBtn = activeMeta.kind === "ask"
        ? `<button type="button" class="pending-main" data-toggle-pending data-pq-ask-pane="${esc(activeItem.paneId)}" aria-expanded="${pendingOpen}" aria-controls="pending-list" title="${esc(mainTitle)}">${mainInner}</button>`
        : `<button type="button" class="pending-main" data-goto-pending="${esc(activeItem.id)}" title="${esc(mainTitle)}">${mainInner}</button>`;
      if (!canExpand) {
        const doneBtn = `<button type="button" class="pending-done" data-dismiss="${esc(activeItem.id)}" title="${esc(tx("calico.markHandled", "标为已处理"))}" aria-label="${esc(tx("calico.markHandled", "标为已处理"))}">${ICON_CHECK_BOX}</button>`;
        bar.innerHTML = `${mainBtn}${doneBtn}`;
      } else {
        const moreTitle = tx("calico.viewAllPending", "查看全部 {p} 条待处理消息", { p: total });
        const moreAria = tx("calico.expandAllPending", "展开全部 {p} 条待处理消息", { p: total });
        bar.innerHTML = `${mainBtn}<button type="button" class="pending-more" data-toggle-pending aria-expanded="${pendingOpen}" aria-controls="pending-list" title="${esc(moreTitle)}" aria-label="${esc(moreAria)}"><span class="pending-count">${total}</span><svg class="pending-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M7 14l5-5 5 5"/></svg></button>`;
      }
    } else {
      syncPendingToggleExpanded(bar, pendingOpen);
    }

    if (canExpand && pendingOpen) {
      const pendMetaList = pend.map((p) => pendingItemMeta(p, entries, threadInfo, byId));
      const dismissableCount = pend.filter((p) => pendingKindOf(p) !== "ask").length;
      const listSig = JSON.stringify([
        curLang(), dismissableCount,
        pend.map((p, i) => [
          p.id, p.asking?.key || p.asking?.id || "", askShowing(p.asking), p.summary, p.at, pendMetaList[i].topic, pendMetaList[i].kind, pendMetaList[i].actionLabel,
          p.isRouterLogin ? 1 : 0, p.loginHint ? 1 : 0,
          p.sending ? 1 : 0, p.loading ? 1 : 0,
          p.kind === "ask" ? (p.choices || []).map((c) => `${c.label || ""}:${c.current ? 1 : 0}`) : 0, p.asking?.freeform ? 1 : 0,
          p.asking?.call ? { ...p.asking.call, note: askQueueNote(p.asking.call.note) } : 0,
          p.kind === "ask" && actsOf(find(p.paneId)).approve ? 1 : 0,
        ]),
      ]);
      if (listSig !== pendingListSig) {
        pendingListSig = listSig;
        const moreMenuHtml = dismissableCount >= 1
          ? `<button type="button" class="pending-overflow-btn" id="pending-more-btn" popovertarget="pending-more-menu" aria-controls="pending-more-menu" aria-expanded="false" aria-label="${esc(tx("calico.pendingMoreActions", "更多操作"))}" title="${esc(tx("calico.pendingMoreActions", "更多操作"))}"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="5" cy="12" r="1.5"/><circle cx="12" cy="12" r="1.5"/><circle cx="19" cy="12" r="1.5"/></svg></button><div class="pending-more-menu" id="pending-more-menu" popover="auto"><button type="button" class="pending-menu-item" data-dismiss-all title="${esc(tx("calico.dismissAllTitle", "全部标为不处理（{n} 条）", { n: dismissableCount }))}" aria-label="${esc(tx("calico.dismissAllAria", "全部不处理（{n} 条）", { n: dismissableCount }))}">${esc(tx("calico.dismissAll", "全部不处理"))}</button></div>`
          : "";
        const headHtml = `<div class="pending-list-head"><span class="pending-list-title">${esc(tx("calico.pendingQueueTitle", "待拍板"))}<span class="pending-sep" aria-hidden="true">·</span><span class="pending-list-n">${total}</span></span><div class="pending-list-acts">${moreMenuHtml}</div></div>`;
        const rows = pend.map((p, i) => {
          const meta = pendMetaList[i];
          const dotCls = `pending-dot is-${meta.tone || meta.kind}`;
          const rowTitle = meta.kind === "ask"
            ? tx("calico.openContext", "查看上下文")
            : (meta.topic ? (p.summary ? `${meta.topic} · ${meta.actionLabel} — ${p.summary}` : `${meta.topic} · ${meta.actionLabel}`) : p.summary);
          let bodyHtml = "";
          if (meta.kind === "ask") {
            const subTopic = p.topic ? `<span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(p.topic)}</span>` : "";
            bodyHtml = `<span class="pending-topic-group"><span class="pending-topic">${esc(p.who)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-kind is-${meta.tone || "ask"}">${esc(meta.actionLabel)}</span>${subTopic}</span>`;
          } else if (meta.topic) {
            bodyHtml = `<span class="pending-topic-group"><span class="pending-topic">${esc(meta.topic)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-kind is-${meta.kind}">${esc(meta.actionLabel)}</span>${p.summary && p.summary !== meta.topic ? `<span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(p.summary)}</span>` : ""}</span>`;
          } else {
            bodyHtml = `<span class="pending-kind is-${meta.kind}">${esc(meta.actionLabel)}</span><span class="pending-sep" aria-hidden="true">·</span><span class="pending-sum">${esc(p.summary)}</span>`;
          }
          const jumpAttr = meta.kind === "ask" ? `data-pq-open-worker="${esc(p.paneId)}"` : `data-goto-pending="${esc(p.id)}"`;
          const doneBtnHtml = meta.kind === "ask" ? "" : `<button type="button" class="pending-done" data-dismiss="${esc(p.id)}" title="${esc(tx("calico.markHandled", "标为已处理"))}" aria-label="${esc(tx("calico.markHandled", "标为已处理"))}">${ICON_CHECK_BOX}</button>`;
          const askBodyHtml = meta.kind === "ask" ? renderPendingAskActions(p) : "";
          return `<div class="pending-item is-${meta.kind}${askBodyHtml ? " has-actions" : ""}" data-pq-id="${esc(p.id)}"><div class="pq-row-head"><button type="button" class="pending-jump" ${jumpAttr} title="${esc(rowTitle)}"><span class="${dotCls}" aria-hidden="true"></span>${bodyHtml}<span class="pending-time">${esc(sepTime(p.at))}</span><span class="pq-chev-go" aria-hidden="true">›</span></button>${doneBtnHtml}</div>${askBodyHtml}</div>`;
        });
        const was = document.activeElement; // an answer being typed goes on
        listEl.innerHTML = `${headHtml}<div class="pending-list-rows">${rows.join("")}</div>`;
        for (const el of listEl.querySelectorAll?.(".ask-freeform-input") || []) {
          el.value = globalAskDrafts.get(el.dataset.draft) || "";
          if (was?.dataset?.draft !== el.dataset.draft || was.isConnected) continue;
          el.focus({ preventScroll: true });
          el.setSelectionRange(was.selectionStart, was.selectionEnd);
        }
        syncPendingMorePopoverEvents();
      }
      listEl.hidden = false;
    } else {
      closePendingMoreMenu();
      listEl.hidden = true;
      if (pendingListSig !== "") { listEl.innerHTML = ""; pendingListSig = ""; }
    }
    if (!opts.skipJump) updateSuperJump(); if (typeof syncComposerSuggest === "function") syncComposerSuggest();
  }

  async function dismissPending(id, opts = null) {
    if (!id || dismissedLocal.has(id)) return;
    const keepSnap = pqKeepSnap(id);
    const syncViews = (snap) => {
      renderSide();
      if (view === "calico") renderSuper(snap ? { restore: snap } : undefined);
      else {
        renderCalicoThreadsMenu();
        if (typeof renderNbTodos === "function") renderNbTodos();
        if (activeThreadRoot) syncTopicStageUI();
      }
    };
    dismissedLocal.add(id);
    dismissedAt.set(id, new Date().toISOString());
    const nearBot = !anchorWin && isCalicoNearBottom(viewScroller("calico"));
    markTopicReadByEntryId(id, allKnownEntries(), { skipRender: true, skipWatermarkAdvance: !nearBot });
    if (replyTo?.entry === id) setReply(null);
    syncViews(keepSnap);
    try {
      if (opts?.keepalive) await api("/api/super/dismiss", { body: { id }, keepalive: true });
      else await api("/api/super/dismiss", { body: { id } });
    } catch (err) {
      dismissedLocal.delete(id);
      dismissedAt.delete(id);
      syncViews(null);
      if (!opts?.silent) toast(err.message, "attn");
      return false;
    }
  }

  async function dismissAllPending() {
    if (_pqDismissAllBusy) return;
    const targets = activePending().map((p) => p.id).filter((id) => id && !dismissedLocal.has(id));
    if (!targets.length) return;
    _pqDismissAllBusy = true;
    closePendingMoreMenu();
    const keepSnap = pqKeepSnap();
    const added = [];
    const nearBot = !anchorWin && isCalicoNearBottom(viewScroller("calico"));
    const nowIso = new Date().toISOString();
    for (const id of targets) {
      dismissedLocal.add(id);
      dismissedAt.set(id, nowIso);
      markTopicReadByEntryId(id, chatEntries(), { skipRender: true, skipWatermarkAdvance: !nearBot });
      added.push(id);
      if (replyTo?.entry === id) setReply(null);
      if (openInlineDecisionId === id) { openInlineDecisionId = null; lastInlineFocusMeta = null; }
    }
    if (!todoAsks().asks.length) pendingOpen = false;
    renderSide();
    if (view === "calico") renderSuper(keepSnap ? { restore: keepSnap } : undefined);
    try {
      await api("/api/super/dismiss-all", { body: { thread: "chat:main" } });
    } catch (err) {
      for (const id of added) { dismissedLocal.delete(id); dismissedAt.delete(id); }
      renderSide();
      if (view === "calico") renderSuper();
      toast(err.message, "attn");
    } finally {
      _pqDismissAllBusy = false;
    }
  }

  // shownId, shownInt: the dialog id and showing the clicked button was rendered for; a button left
  // over from the pane's previous dialog, or from an earlier one alike, must not answer its next one.
  async function answerPendingAsk(pane, choiceIdx = null, keyName = "", shownId, shownInt, text = "") {
    const ask = pane ? todoAsks().asks.find((p) => p.pane_id === pane)?.ask : null;
    if (!ask) return;
    if ((shownId !== undefined && shownId !== (ask.key || ask.id || "")) || (shownInt && shownInt !== askShowing(ask))) { toast(askAnswerError({ code: "ask_changed" }), "attn"); return; }
    const sendKey = `${pane}|${askShowing(ask) || ask.id || ""}`;
    if ((askSending.get(sendKey) || 0) > Date.now()) return;
    let pick;
    if (choiceIdx !== null && choiceIdx !== undefined && choiceIdx !== "") {
      if (!ask.choices?.[Number(choiceIdx)]) return;
      const error = askUnsent(ask, Number(choiceIdx), globalAskDrafts.get(askDraftKey(pane, ask)));
      if (error) { toast(error, "attn"); return { error }; }
      pick = { choice: Number(choiceIdx) };
    } else if (keyName) {
      pick = { key: keyName };
    } else if (text && ask.freeform === true) {
      pick = { text };
    } else return;
    const rerender = () => {
      if (view === "calico") renderPendingBar({ skipJump: true });
      if (typeof syncGlobalPending === "function") syncGlobalPending();
    };
    askSending.set(sendKey, Infinity);
    rerender();
    try {
      const result = await answerAsk(pane, ask, pick);
      askSending.set(sendKey, Date.now() + ASK_SEND_HOLD_MS);
      setTimeout(() => {
        if (askSending.get(sendKey) <= Date.now()) askSending.delete(sendKey);
        rerender(); // still the same dialog by then: enable it again
      }, ASK_SEND_HOLD_MS + 50);
      return result;
    } catch (err) {
      askSending.delete(sendKey);
      rerender();
      toast(askAnswerError(err), "attn");
      return { error: askAnswerError(err) };
    }
  }

  function openPendingAskContext(paneId, terminal = false) {
    if (!paneId) return;
    pendingOpen = false;
    renderPendingBar();
    const ag = (state.agents || []).find((a) => a && (a.pane_id === paneId || a.id === paneId));
    if (ag?.backend && !actsOf(ag).terminal) {
      location.hash = "#/p/" + encodeURIComponent(paneId);
      return;
    }
    if (ag && ag.name && ag.name !== ROUTER && typeof openWorkerDrawer === "function") {
      openWorkerDrawer({ worker: ag.name, paneId: ag.pane_id || paneId });
      return;
    }
    if (terminal || !routerDialogInChat(paneId)) openDetailScreenPeek(paneId);
    else location.hash = "#/p/" + encodeURIComponent(paneId);
  }

  function sendPendingAskText(row) {
    const text = row.querySelector(".ask-freeform-input").value.trim();
    if (text) answerPendingAsk(row.dataset.askPane, null, "", row.dataset.askId, row.dataset.askInteraction, text);
  }
  function pqWrapClick(ev) {
    const disAll = ev.target.closest("[data-dismiss-all]");
    if (disAll) { ev.preventDefault(); ev.stopPropagation(); dismissAllPending(); return; }
    const moreBtn = ev.target.closest("#pending-more-btn");
    if (moreBtn) {
      const menu = $("#pending-more-menu");
      if (menu && typeof menu.showPopover !== "function") {
        ev.preventDefault(); ev.stopPropagation();
        const nextOpen = !menu.classList.contains("is-fallback-open");
        menu.classList.toggle("is-fallback-open", nextOpen);
        moreBtn.setAttribute("aria-expanded", nextOpen ? "true" : "false");
        if (nextOpen) positionPendingMoreMenuFallback(moreBtn, menu);
      }
      return;
    }
    const dis = ev.target.closest("[data-dismiss]");
    if (dis) { ev.preventDefault(); ev.stopPropagation(); dismissPending(dis.dataset.dismiss); return; }
    const row = ev.target.closest("[data-ask-pane]");
    if (row && ev.target.closest("[data-ask-full]")) { ev.preventDefault(); ev.stopPropagation(); row.classList.toggle("is-full"); return; }
    if (row && ev.target.closest("[data-ask-send]")) { ev.preventDefault(); ev.stopPropagation(); sendPendingAskText(row); return; }
    const askOpt = row && ev.target.closest("[data-choice], [data-k]");
    if (askOpt) { ev.preventDefault(); ev.stopPropagation(); answerPendingAsk(row.dataset.askPane, askOpt.dataset.choice ?? null, askOpt.dataset.k || "", row.dataset.askId, row.dataset.askInteraction); return; }
    if (ev.target.closest("[data-toggle-pending]")) {
      ev.preventDefault();
      ev.stopPropagation();
      pendingOpen = !pendingOpen;
      if (pendingOpen && typeof closeSuperCiteSuggest === "function") closeSuperCiteSuggest();
      renderPendingBar();
      return;
    }
    const openW = ev.target.closest("[data-pq-open-worker]");
    if (openW) { ev.preventDefault(); ev.stopPropagation(); openPendingAskContext(openW.dataset.pqOpenWorker, "term" in openW.dataset); return; }
    const go = ev.target.closest("[data-goto-pending]");
    if (go) {
      ev.preventDefault();
      ev.stopPropagation();
      if (pendingOpen) { pendingOpen = false; renderPendingBar({ skipJump: true }); }
      jumpToEntry(go.dataset.gotoPending);
    }
  }
  function bindPendingQueueEvents() {
    if (_pqBound) return;
    _pqBound = true;
    const wrap = $("#pending-wrap");
    if (!wrap) return;
    wrap.addEventListener("click", pqWrapClick);
    wrap.addEventListener("input", (ev) => { if (ev.target.dataset.draft) globalAskDrafts.set(ev.target.dataset.draft, ev.target.value); });
    wrap.addEventListener("keydown", (ev) => {
      if (ev.key !== "Enter" || !ev.target.matches(".ask-freeform-input")) return;
      ev.preventDefault(); // never the composer's own send, which this row sits in
      if (!isIMEComposing(ev)) sendPendingAskText(ev.target.closest("[data-ask-pane]"));
    });
    document.addEventListener("click", (ev) => {
      if (!pendingOpen) return;
      const w = $("#pending-wrap");
      const inside = (typeof ev.composedPath === "function" && ev.composedPath().includes(w)) || !!ev.target?.closest?.("#pending-wrap");
      if (!inside) { closePendingMoreMenu(); if (pendingOpen) { pendingOpen = false; renderPendingBar(); } }
    });
    document.addEventListener("keydown", (ev) => {
      if (ev.key !== "Escape") return;
      const menu = $("#pending-more-menu");
      if (menu && (menu.classList.contains("is-fallback-open") || menu.matches?.(":popover-open"))) {
        ev.preventDefault(); // this Escape is spent: a topic shown stays (17)
        closePendingMoreMenu();
        return;
      }
      if (!pendingOpen) return;
      ev.preventDefault();
      const returnFocus = $("#pending-list")?.contains?.(document.activeElement);
      pendingOpen = false;
      renderPendingBar();
      if (returnFocus) $("#pending-bar")?.querySelector?.("[data-toggle-pending]")?.focus?.({ preventScroll: true });
    });
  }
  bindPendingQueueEvents();
