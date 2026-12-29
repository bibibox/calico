  // ───────────────────────────── The notebook's list of topics
  var thPopSig = "", _lastThPopLayoutSig = "", _nbWkExpRoot = ""; // _nbWkExpRoot: the topic whose worker list is unrolled
  let inactiveThreadsOpen = store.get("notesInactiveThreadsOpen", false) === true;
  function invalidateCalicoThreadsMenu(opts) {
    if (!opts?.keepDomSig) thPopSig = "";
    _thPopInputSig = "";
  }
  function openThreadFromAnywhere(rootId, focusId = "", opts = {}) {
    if (!rootId) return;
    if (view === "calico") {
      openThreadDrawer(rootId, focusId, focusId, opts);
      return;
    }
    pendingOpenThread = { rootId, focusId, ...opts };
    if (location.hash === "#/calico") {
      route();
    } else {
      location.hash = "#/calico";
      if (view !== "calico") route();
    }
  }

  let _lastMarkedGen = -1, _lastMarkedRoot = null, _lastSideMarkedKey = "";
  function syncActiveThreadMarks(threadInfo, opts = {}) {
    const curRoot = activeThreadRoot || "";
    const box = $("#super-thread");
    if (box && (_lastMarkedGen !== superDomGen || _lastMarkedRoot !== curRoot)) {
      const hadPrevRoot = !!_lastMarkedRoot;
      _lastMarkedGen = superDomGen;
      _lastMarkedRoot = curRoot;
      if (hadPrevRoot) {
        for (const btn of box.querySelectorAll(".re[data-open-thread].active")) {
          if (!curRoot || btn.dataset.openThread !== curRoot) {
            btn.classList.remove("active");
            btn.setAttribute("aria-expanded", "false");
          }
        }
      }
      if (curRoot) {
        const escRoot = CSS.escape(curRoot);
        for (const btn of box.querySelectorAll(`.re[data-open-thread="${escRoot}"]`)) {
          btn.classList.add("active");
          btn.setAttribute("aria-expanded", "true");
        }
      }
    }
    const sideKey = view === "calico" ? curRoot : "";
    if (_lastSideMarkedKey !== sideKey) {
      _lastSideMarkedKey = sideKey;
      for (const btn of document.querySelectorAll(".item-th-btn.active")) {
        if (!sideKey || btn.dataset.agentThread !== sideKey) {
          btn.classList.remove("active");
          btn.setAttribute("aria-expanded", "false");
        }
      }
      if (sideKey) {
        const escSide = CSS.escape(sideKey);
        for (const btn of document.querySelectorAll(`.item-th-btn[data-agent-thread="${escSide}"]`)) {
          btn.classList.add("active");
          btn.setAttribute("aria-expanded", "true");
        }
      }
    }
    if (thPopList && !opts.skipMenu) {
      const entries = allKnownEntries();
      renderCalicoThreadsMenu(threadInfo || computeReplyThreads(entries), entries);
    }
  }
  var _thPopInputSig = "";
  let _nextTopicRecentExpireAt = 0;
  function validWaitingTimerTime(raw) {
    if (typeof raw !== "string") return "";
    const s = raw.trim();
    if (!s) return "";
    const ms = Date.parse(s);
    return Number.isFinite(ms) && ms > 0 ? s : "";
  }
  var _nbTopicStuckRows = 0, _nbTopicPendingRows = 0, _nbTopicUnreadRows = 0, nbRenameState = null;
  function syncNotebookPendingIndicators(unifiedTotalOverride = null, blockedCountOverride = null) {
    const total = unifiedTotalOverride === null ? unifiedPendingCount() : Math.max(0, Number(unifiedTotalOverride) || 0);
    const stuckAgents = blockedCountOverride === null
      ? (state.agents || []).filter((a) => isAgentPendingAskVisible(a) || (!a.ended && a.status === "error")).length
      : Math.max(0, Number(blockedCountOverride) || 0);
    const stuckCount = Math.max(_nbTopicStuckRows, stuckAgents);
    const hasStuck = stuckCount > 0;
    const hasPending = _nbTopicPendingRows > 0 || total > 0;
    const hasAttention = hasStuck || hasPending || _nbTopicUnreadRows > 0;
    const unreadOnly = !hasStuck && !hasPending && _nbTopicUnreadRows > 0;
    const tdDot = $("#calico-threads-dot");
    const nbDot = $("#open-notes-dot");
    const nbBtn = $("#open-notes-btn");
    if (tdDot) {
      tdDot.hidden = !hasAttention;
      tdDot.classList?.toggle("is-stuck", hasStuck);
      tdDot.classList?.toggle("is-unread-only", unreadOnly);
    }
    if (nbDot) {
      nbDot.hidden = !hasAttention;
      nbDot.classList?.toggle("is-stuck", hasStuck);
      nbDot.classList?.toggle("is-unread-only", unreadOnly);
    }
    if (nbBtn) {
      nbBtn.classList.toggle("has-stuck", hasStuck);
      nbBtn.classList.toggle("has-pending", hasPending || hasStuck);
      nbBtn.classList.toggle("has-unread", _nbTopicUnreadRows > 0);
      if (total > 0) nbBtn.dataset.pendingCount = String(total);
      else delete nbBtn.dataset.pendingCount;
      const baseLabel = tx("calico.notes", "小本本");
      const nextAria = hasStuck
        ? tx("notes.btnStuckCountAria", "{label}（{n} 项卡住）", { label: baseLabel, n: stuckCount })
        : hasPending
          ? tx("notes.btnPendingCountAria", "{label}（{n} 条待拍板）", { label: baseLabel, n: Math.max(total, _nbTopicPendingRows) })
          : _nbTopicUnreadRows > 0
            ? tx("notes.btnUnreadAria", "{label}（有未读话题）", { label: baseLabel })
            : baseLabel;
      if (nbBtn.getAttribute("aria-label") !== nextAria) {
        nbBtn.setAttribute("aria-label", nextAria);
      }
    }
  }
  // What a worker under the topic shown is at: its step and how long it has run, why it stands still, or when it finished.
  function notebookWorkerMeta(wk, now = Date.now()) {
    const ago = formatCompactElapsed(wk.doneAt || wk.createdAt, now);
    if (wk.doneAt) return { text: wk.failed ? `${wk.failed} · ${ago}` : tx("notes.workerDoneAt", "完工 · {t}", { t: ago }) };
    if (isWorkerStuckStatus(wk)) {
      const a = getAgentByName().get(wk.name), w = getWorkerLookup().byName.get(wk.name), kind = stopKind(wk.status, a, w);
      return wk.status === "blocked"
        ? { text: blockedWorkerLabel(a, STATUS_LABEL.blocked, w), stuck: kind !== "router" }
        : { text: stopKindLabel(kind) || STATUS_LABEL.error, stuck: true };
    }
    if (wk.status === "waiting") return { text: STATUS_LABEL.waiting };
    const td = wk.todo, step = td?.total > 0 ? `${Math.min(td.total, td.step || td.done || 0)}/${td.total}` : "";
    return { text: [step || (wk.status === "retrying" ? STATUS_LABEL.retrying : ""), ago].filter(Boolean).join(" · ") };
  }
  // Not one a message there only mentions.
  function isTopicOwnWorker(links, name) { return !links?.[name] || !!links[name].owns; }
  // A topic's workers done in the last day, latest first.
  function notebookDoneWorkers(topic, key, active, now) {
    const names = new Set((topic.workers || []).filter((n) => isTopicOwnWorker(topic.worker_links, n)));
    if (key) for (const w of sup.workers || []) if (normalizeTopicKey(w.topic) === key) names.add(w.name);
    const byName = getWorkerLookup().byName, done = [];
    for (const name of names) {
      const w = byName.get(name), k = normalizeTopicKey(w?.topic), doneAt = toValidTs(w?.report_at) || toValidTs(w?.ended_at);
      if (!w || active.some((a) => a.name === name) || (key && k && k !== key) || (!w.ended && !["idle", "done"].includes(workerStatus(w))) || !doneAt || now - doneAt > 864e5) continue;
      const st = hubDisplayStatus(w), failed = st === "failed" || st === "error" ? STATUS_LABEL[st] : isWorkerAborted(w) ? tx("dispatch.stopped", "已中止") : "";
      done.push({ name, label: w.label || "", doneAt, failed, note: w.note || "" });
    }
    return done.sort((a, b) => b.doneAt - a.doneAt).slice(0, 3);
  }
  // The topics as rows: what each is waiting for, sorted and split into active and past. For the list, and the bar above
  // the chat (syncTopicStageUI). pre: what the caller has worked out already.
  function collectNotebookTopicRows(now = Date.now(), pre = null) {
    const recentMs = 30 * 60 * 1000, curKey = activeThreadRoot ? activeTopicKey() : "";
    const isShown = (rootId, key) => !!activeThreadRoot && (rootId === activeThreadRoot || (!!key && key === curKey));
    let topics = pre?.topics || sup.topics || [];
    const isShownTopic = (t) => !!t && isShown(t.root_id, normalizeTopicKey(t.topic));
    if (activeThreadRoot && !topics.some(isShownTopic)) { // older than the listed ones, or a thread without a name
      const t = [activeThreadTopic(), ...(sup.threads || [])].find(isShownTopic);
      if (t) topics = [...topics, t];
    }
    const workerByName = pre?.workerByName || getWorkerLookup().byName;
    const agentByName = pre?.agentByName || getAgentByName();
    const resolveTopicActiveWorkers = (names, detailed) => (names || []).map((n) => String(n || "").trim()).filter(Boolean).map((name) => {
      const w = workerByName.get(name), a = agentByName.get(name);
      return {
        name, label: w?.label || a?.label || "", status: a ? effectiveAgentStatus(a) : (w ? workerStatus(w) : "working"),
        ...(detailed && { createdAt: liveCreatedMs(a) || toValidTs(w?.created_at), todo: a?.todo || null, note: w?.note || "" }),
      };
    });
    const pendingById = pre?.pendingById || new Map(activePending().map((p) => [p.id, pendingKindOf(p)]));
    const supPendingIds = new Set((sup.pending || []).map((p) => p?.id).filter(Boolean));
    const entriesForPending = pendingSays.length ? chatEntries() : sup.entries;
    const todoIds = pre?.todoIds || activeTodoIdSet(entriesForPending);
    const isTopicPendingIdOpen = (id) => {
      if (!id || isPendingChatDelete(id)) return false;
      if (supPendingIds.has(id)) return pendingById.has(id);
      return !optimisticallyResolved(id, entriesForPending);
    };
    const allRows = [];
    const pinSet = serverPinnedTopicKeySet();
    const empty = new Map();
    let nextExpireAt = 0;
    for (const topic of topics) {
      if (!topic?.root_id || isPendingChatDelete(topic.latest_id || topic.root_id)) continue;
      const th = topicThread(topic, empty);
      const isClosed = !!topic.closed;
      const unread = !isClosed && isTopicVisuallyUnread(th, topic);
      let pendingKind = "", pendingTargetId = "", hadTodoPending = false;
      if (!isClosed) {
        const rawPendIds = Array.isArray(topic.pending_ids) ? topic.pending_ids : [];
        if (rawPendIds.length) {
          for (const id of rawPendIds) {
            if (!isTopicPendingIdOpen(id)) continue;
            if (todoIds.has(id)) { hadTodoPending = true; continue; }
            const kind = pendingById.get(id) || topic.pending_kind || "check";
            if (pendingKind === "opt" && kind !== "opt") continue;
            pendingKind = kind; pendingTargetId = id;
          }
        } else if (topic.pending_kind) {
          const fid = topic.focus_id || "";
          if (fid && todoIds.has(fid)) {
            hadTodoPending = true;
          } else if (!topic.stuck && fid && isTopicPendingIdOpen(fid)) {
            pendingKind = topic.pending_kind;
            pendingTargetId = fid;
          }
        }
      }
      const pending = !!pendingKind;
      const isPinned = isTopicRowPinned(th, topic, pinSet);
      const hasBlockedWorker = !!topic.stuck;
      const isCur = isShown(topic.root_id, th.topicKey);
      const activeWorkers = resolveTopicActiveWorkers(topic.active_workers, isCur);
      const hasActiveWorker = activeWorkers.length > 0;
      const hasCalicoBusy = !!topic.router_busy;
      const workersWaiting = hasActiveWorker && activeWorkers.every((w) => w.status === "waiting");
      const waitingTimerNextRun = validWaitingTimerTime(topic.waiting_timer_next_run);
      const hasWaitingTimer = !!topic.has_waiting_timer && !!waitingTimerNextRun;
      const hasTopic = th.totalCount >= 2 || !!th.topic;
      const inProgress = hasActiveWorker || pending || (hasCalicoBusy && hasTopic) || hasWaitingTimer;
      const progress = topic.progress;
      const isStub = th.totalCount < 3 && !inProgress && !progress;
      const hasTodoRef = hadTodoPending || todoIds.has(topic.root_id) || todoIds.has(topic.latest_id);
      const hasTopicContext = !!th.topic || isPinned || hasActiveWorker || hasBlockedWorker || hasWaitingTimer || !!progress || isCur;
      if (!hasTopicContext && th.totalCount < 3 && (pendingKind === "check" || hasTodoRef)) continue;
      if (!isClosed && !isPinned && !hasActiveWorker && !hasBlockedWorker && !hasWaitingTimer && !progress && !hasCalicoBusy && !pending && !isCur && th.totalCount <= 1 && hasTodoRef) continue;
      if (isStub && !unread && !th.topic && !isPinned && !isCur) continue;
      const latestAt = toValidTs(th.latest?.at);
      const recent = !isClosed && !isStub && latestAt > 0 && now - latestAt <= recentMs;
      if (recent) {
        const expiry = latestAt + recentMs;
        nextExpireAt = Math.min(nextExpireAt || expiry, expiry);
      }
      const tier = hasBlockedWorker ? 0 : pending ? 1
        : unread && !hasActiveWorker && !hasCalicoBusy ? (isStub ? 2.5 : 2) : hasActiveWorker || hasCalicoBusy ? 3 : hasWaitingTimer ? 4
          : progress && progress.done < progress.total ? 5 : recent ? 5.5 : progress ? 6 : isStub ? 8 : 7;
      allRows.push({ th, tier, isClosed, isPinned, isStub, pending, pendingKind, unread, hasCalicoBusy,
        hasBlockedWorker, hasActiveWorker, workersWaiting, activeWorkers, doneWorkers: isCur ? notebookDoneWorkers(topic, th.topicKey, activeWorkers, now) : [], hasWaitingTimer, waitingTimerNextRun, latestAt,
        isRecentlyActive: recent, inProgress, progress,
        urgentTargetId: (hasBlockedWorker ? topic.focus_id : pendingTargetId) || th.latest.id || th.rootId,
      });
    }
    // A legacy pin can outlive the message window. Resolve it when opened.
    const coveredPins = new Set(allRows.flatMap((r) => topicCandidatePinKeys(r.th)));
    for (const pin of computeEffectivePinnedTopicsRecords()) {
      const keys = extractPinnedTopicKeys(pin);
      if (keys.some((key) => coveredPins.has(key))) continue;
      const title = cleanTopicText(extractPinnedTopicDisplay(pin));
      if (!title) continue;
      const th = { rootId: pin.root_id || "", topic: title, topicKey: normalizeTopicKey(title),
        title, fullTitle: title, latest: { id: pin.root_id || "" }, _pinKey: keys[0] };
      allRows.push({ th, tier: 7, isPinned: true, pinnedFallback: true });
    }
    allRows.sort((a, b) => Number(b.isPinned && !b.isClosed) - Number(a.isPinned && !a.isClosed)
      || Number(a.isClosed) - Number(b.isClosed)
      || a.tier - b.tier
      || (b.latestAt || 0) - (a.latestAt || 0)
      || entryIdNum(b.th.latest?.id) - entryIdNum(a.th.latest?.id));
    const isActive = (r) => r.isPinned || r.inProgress || r.progress || r.unread || r.isRecentlyActive;
    const isActiveOpen = (r) => !r.isClosed && isActive(r);
    const activeRows = allRows.filter(isActiveOpen);
    const inactiveRows = allRows.filter((r) => !isActiveOpen(r));
    const pinnedActive = activeRows.filter((r) => r.isPinned);
    const unpinnedActive = activeRows.filter((r) => !r.isPinned);
    const shownActive = [...pinnedActive, ...unpinnedActive.slice(0, 20)];
    const shownInactive = inactiveRows.slice(0, Math.max(0, 30 - Math.min(20, shownActive.length)));
    const curRow = allRows.find((r) => isShown(r.th.rootId, r.th.topicKey)) || null;
    if (curRow && !shownActive.includes(curRow) && !shownInactive.includes(curRow)) (isActiveOpen(curRow) ? shownActive : shownInactive).push(curRow);
    return { allRows, activeRows, inactiveRows, shownActive, shownInactive, curRow, nextExpireAt };
  }
  // ── Redrawing the list: rows keep their elements by key (hover, focus and running animations stay), and move to
  // their new places instead of jumping there.
  const _nbFadeAnims = new Map();
  const _nbCancel = (a) => { try { a?.cancel?.(); } catch {} };
  const _nbPlay = (el, kf, opt) => { try { return el.animate(kf, opt) || null; } catch { return null; } };
  const _nbRectTop = (el) => { const r = el?.getBoundingClientRect?.(); return r && r.height > 0 ? r.top : null; };
  const _nbAnimDone = (a) => (a?.finished && typeof a.finished.then === "function") ? a.finished
    : new Promise((res) => { if (!a) { res(); return; } const pf = a.onfinish, pc = a.oncancel; a.onfinish = () => { pf?.(); res(); }; a.oncancel = () => { pc?.(); res(); }; });
  function stopNotebookListAnims(opts) {
    const prev = thPopList?._nbAnims;
    if (thPopList) thPopList._nbAnims = null;
    if (prev?.length) for (const a of prev) _nbCancel(a);
    if (!opts?.keepFade && _nbFadeAnims.size) { for (const a of _nbFadeAnims.values()) _nbCancel(a); _nbFadeAnims.clear(); }
  }
  function _nbSyncAttrs(el, next) {
    if (!el?.attributes || !next?.attributes) return;
    for (let i = el.attributes.length - 1; i >= 0; i--) { const n = el.attributes[i].name; if (!next.hasAttribute(n)) el.removeAttribute(n); }
    for (let i = 0; i < next.attributes.length; i++) { const a = next.attributes[i]; if (el.getAttribute(a.name) !== a.value) el.setAttribute(a.name, a.value); }
    if ("inert" in el) { const want = next.hasAttribute("inert"); if (el.inert !== want) el.inert = want; }
  }
  function _nbPlace(parent, node, ref) {
    if (node === ref) return;
    if (node.isConnected && parent.isConnected && typeof parent.moveBefore === "function" && !node.matches?.(":hover")) { try { parent.moveBefore(node, ref); return; } catch {} }
    parent.insertBefore(node, ref);
  }
  const _nbIsSvg = (el) => el?.namespaceURI === "http://www.w3.org/2000/svg" || el?.tagName?.toUpperCase?.() === "SVG";
  function _nbKey(el) {
    const cl = el?.classList;
    if (!cl) return "";
    if (cl.contains("th-card")) {
      const b = el.querySelector?.("[data-th-pick]"), r = b?.getAttribute?.("data-th-pick"), t = b?.getAttribute?.("data-th-topic");
      return r ? "r:" + r : t ? "t:" + normalizeTopicKey(t) : "";
    }
    if (cl.contains("th-pop-dot")) return "dot";
    if (cl.contains("th-wk-dot")) return "wk-dot";
    if (cl.contains("th-wk-sub")) return "wk:" + (el.getAttribute?.("data-th-worker") || "");
    if (cl.contains("np-th-calm-sep")) return "sep";
    if (cl.contains("np-fold-more")) return cl.contains("np-th-inactive-fold") ? "fold-inact" : el.querySelector?.(".np-th-search-more.is-solo") ? "fold-search" : "fold-more";
    if (el.tagName === "LI") { const wk = el.querySelector?.("[data-th-worker]")?.getAttribute?.("data-th-worker"); return wk ? "wk:" + wk : el.querySelector?.("[data-th-wk-more]") ? "wk-more" : ""; }
    if (el.id) return "#" + el.id;
    for (const c of ["th-pop-main", "th-title-box", "th-end", "th-pop-item", "th-rename-btn", "th-pin-btn", "th-wk-list", "np-fold", "np-empty", "np-skel-row"]) if (cl.contains(c)) return c;
    return "";
  }
  const _nbSlotKey = (el, counts) => { const b = _nbKey(el) || ("@" + el.tagName), n = counts.get(b) || 0; counts.set(b, n + 1); return n ? `${b}#${n}` : b; };
  function _nbAdoptPooled(root, ctx) {
    for (const stub of [...(root.querySelectorAll?.(".th-card") || [])]) {
      const k = _nbKey(stub), pooled = k ? ctx.cardPool.get(k) : null;
      if (pooled && !ctx.claimed.has(pooled)) {
        ctx.claimed.add(pooled);
        _nbMorphEl(pooled, stub, ctx);
        const p = stub.parentNode;
        if (p) { _nbPlace(p, pooled, stub); p.removeChild(stub); }
      } else ctx.entered?.push(stub);
    }
  }
  function _nbMorphEl(oldEl, nextEl, ctx) {
    if (oldEl.isEqualNode?.(nextEl) && (!("inert" in oldEl) || oldEl.inert === nextEl.hasAttribute("inert"))) return;
    _nbSyncAttrs(oldEl, nextEl);
    if (!nextEl.children.length) { if (oldEl.children.length || oldEl.textContent !== nextEl.textContent) oldEl.textContent = nextEl.textContent; return; }
    if (!oldEl.children.length) oldEl.textContent = "";
    _nbMorphChildren(oldEl, nextEl, ctx);
  }
  function _nbMorphChildren(oldParent, newParent, ctx) {
    const oldKids = [...oldParent.children], newKids = [...newParent.children];
    const oldMap = new Map(), oldCnt = new Map(), newCnt = new Map();
    for (const el of oldKids) oldMap.set(_nbSlotKey(el, oldCnt), el);
    for (let i = 0; i < newKids.length; i++) {
      const nextEl = newKids[i], sk = _nbSlotKey(nextEl, newCnt);
      let match = oldMap.get(sk);
      if ((!match || ctx.claimed.has(match)) && nextEl.classList?.contains("th-card")) { const ck = _nbKey(nextEl); match = ck ? ctx.cardPool.get(ck) : null; }
      if (match && !ctx.claimed.has(match) && match.tagName === nextEl.tagName && (!_nbIsSvg(match) || match.isEqualNode?.(nextEl))) {
        ctx.claimed.add(match);
        if (!_nbIsSvg(match)) _nbMorphEl(match, nextEl, ctx);
        _nbPlace(oldParent, match, oldParent.children[i] || null);
      } else {
        _nbPlace(oldParent, nextEl, oldParent.children[i] || null);
        if (nextEl.classList?.contains("th-card") || nextEl.tagName === "LI" || nextEl.classList?.contains("th-wk-sub") || nextEl.classList?.contains("th-wk-list")) ctx.entered?.push(nextEl);
        else _nbAdoptPooled(nextEl, ctx);
      }
    }
    for (const old of oldKids) if (!ctx.claimed.has(old) && old.parentNode === oldParent) oldParent.removeChild(old);
  }
  function _nbIsVisible(el) {
    if (!el?.isConnected) return false;
    if (!isNotebookExpanded() && el.closest?.(".np-fold")) return false;
    const inactBody = el.closest?.(".np-th-inactive-body");
    return !(inactBody && !inactBody.closest?.(".np-th-sec-inactive.is-open"));
  }
  function _nbPrepDom(target, html) {
    if (!target || typeof document === "undefined" || typeof document.createElement !== "function" || typeof target.insertBefore !== "function" || typeof target.removeChild !== "function" || typeof target.querySelectorAll !== "function") return null;
    const tmp = document.createElement("div");
    if (typeof tmp.isEqualNode !== "function" || typeof tmp.hasAttribute !== "function") return null;
    tmp.innerHTML = html;
    return (!tmp.children || (html.trim() && !tmp.children.length)) ? null : tmp;
  }
  function _nbCardPool(root) {
    const pool = new Map();
    for (const c of root.querySelectorAll(".th-card")) { const k = _nbKey(c); if (k && !pool.has(k)) pool.set(k, c); }
    return pool;
  }
  function _nbAnimateListUpdate(html, opts) {
    const tmp = _nbPrepDom(thPopList, html);
    const canAnim = !!opts?.canAnim && !!tmp && typeof thPopList.animate === "function";
    if (!canAnim && !opts?.keepAnims) stopNotebookListAnims();
    if (!tmp) { thPopList.innerHTML = html; opts?.also?.(); return; }
    const wide = isWideNotesViewport(), beforeTop = new Map();
    let beforeRefTop = null, beforePaneH = 0;
    // Phase 1 (reads): capture live positions before cancelling previous FLIPs.
    if (canAnim) {
      for (const el of thPopList.querySelectorAll(".th-card, .np-th-calm-sep, .np-th-sec-inactive, .th-wk-list > li")) {
        if (!_nbIsVisible(el)) continue;
        const y = _nbRectTop(el);
        if (y !== null) beforeTop.set(el, y);
      }
      if (npRefEl && !npRefEl.hidden) beforeRefTop = _nbRectTop(npRefEl);
      if (wide && notesPane && !_npTrans) beforePaneH = notesPane.getBoundingClientRect?.()?.height || 0;
      stopNotebookListAnims({ keepFade: true });
    }
    // Phase 2 (writes): recursive keyed morph with cross-container .th-card pool reuse.
    const entered = [];
    _nbMorphChildren(thPopList, tmp, { cardPool: _nbCardPool(thPopList), claimed: new Set(), entered: canAnim ? entered : null });
    opts?.also?.(); // what is drawn below it moves in the same step
    for (const [el, a] of _nbFadeAnims) if (!el?.isConnected) { _nbCancel(a); _nbFadeAnims.delete(el); }
    if (!canAnim) return;
    for (const c of thPopList.querySelectorAll(".th-card")) if (_nbIsVisible(c) && !beforeTop.has(c) && !entered.includes(c)) entered.push(c);
    // Phase 3 (reads): measure post-morph resting rects with zero interleaved writes.
    const afterTop = new Map();
    for (const el of beforeTop.keys()) { if (!_nbIsVisible(el)) continue; const y = _nbRectTop(el); if (y !== null) afterTop.set(el, y); }
    const afterRefTop = beforeRefTop !== null && npRefEl?.isConnected && !npRefEl.hidden ? _nbRectTop(npRefEl) : null;
    const afterPaneH = wide && beforePaneH > 0 && notesPane && !_npTrans ? (notesPane.getBoundingClientRect?.()?.height || 0) : 0;
    const visEntered = entered.filter(_nbIsVisible);
    // Phase 4 (writes): compute ancestor-deduplicated FLIPs and start compositor animations.
    const plan = [], totalDy = new Map();
    const resolveDy = (el) => {
      if (totalDy.has(el)) return totalDy.get(el);
      let p = el.parentElement, anc = 0;
      while (p && p !== thPopList) { if (afterTop.has(p)) { anc = resolveDy(p); break; } p = p.parentElement; }
      const dy = Math.max(-220, Math.min(220, (beforeTop.get(el) - afterTop.get(el)) - anc)), eff = Math.abs(dy) >= 1 ? dy : 0;
      totalDy.set(el, anc + eff);
      if (eff) plan.push([el, eff]);
      return anc + eff;
    };
    for (const el of afterTop.keys()) resolveDy(el);
    if (afterRefTop !== null) { const refDy = Math.max(-220, Math.min(220, beforeRefTop - afterRefTop)); if (Math.abs(refDy) >= 1) plan.push([npRefEl, refDy]); }
    const dur = 240, easing = "cubic-bezier(0.22, 1, 0.36, 1)", flipAnims = [];
    for (const [el, dy] of plan) { const a = _nbPlay(el, [{ transform: `translate3d(0, ${dy.toFixed(1)}px, 0)` }, { transform: "translate3d(0, 0, 0)" }], { duration: dur, easing }); if (a) flipAnims.push(a); }
    for (const el of visEntered) {
      const isSub = el.classList?.contains("th-wk-sub") || el.classList?.contains("th-wk-list") || el.tagName === "LI", eOpt = { duration: isSub ? 175 : 195, delay: 45, easing, fill: "backwards" };
      if (_nbFadeAnims.has(el)) { _nbCancel(_nbFadeAnims.get(el)); _nbFadeAnims.delete(el); }
      const fade = _nbPlay(el, [{ opacity: 0 }, { opacity: 1 }], eOpt);
      if (fade) { const drop = () => { if (_nbFadeAnims.get(el) === fade) _nbFadeAnims.delete(el); }; _nbFadeAnims.set(el, fade); _nbAnimDone(fade).then(drop, drop); }
      const slide = _nbPlay(el, [{ transform: `translate3d(0, ${isSub ? -3 : -5}px, 0)` }, { transform: "translate3d(0, 0, 0)" }], eOpt);
      if (slide) flipAnims.push(slide);
    }
    if (wide && beforePaneH > 0 && afterPaneH > 0 && Math.abs(afterPaneH - beforePaneH) >= 1) {
      const cardAnim = _nbPlay(notesPane, [{ height: beforePaneH.toFixed(1) + "px" }, { height: afterPaneH.toFixed(1) + "px" }], { duration: dur, easing, fill: "none" });
      if (cardAnim) flipAnims.push(cardAnim);
    }
    if (flipAnims.length) {
      thPopList._nbAnims = flipAnims;
      Promise.allSettled(flipAnims.map(_nbAnimDone)).then(() => {
        if (thPopList._nbAnims === flipAnims) { thPopList._nbAnims = null; scheduleNotebookScrollEdge(); }
      });
    }
  }

  function renderCalicoThreadsMenu(threadInfo, allEntries) {
    if (!thPopList) return;
    const now = Date.now();
    if (_nbWkExpRoot !== activeThreadRoot) _nbWkExpRoot = "";
    const topics = sup.topics || [];
    const { byName: workerByName } = getWorkerLookup();
    const agentByName = getAgentByName();
    const pendingById = new Map(activePending().map((p) => [p.id, pendingKindOf(p)]));
    const todoIds = activeTodoIdSet(pendingSays.length ? chatEntries() : sup.entries);
    const localPendingResKey = [
      dismissedLocal.size ? [...dismissedLocal].join(",") : "",
      pickedReplyOpts.size ? [...pickedReplyOpts.keys()].join(",") : "",
      pendingSays.length ? String(pendingSays[pendingSays.length - 1]?._localId || pendingSays.length) : "",
    ].join(";");
    const pendingKey = [...pendingById].map(([id, kind]) => id + ":" + kind).join(",") + "|" + [...todoIds].join(",") + "|" + localPendingResKey;
    const activeWorkersKey = topics.map((t) => (t?.active_workers || []).map((n) => {
      const w = workerByName.get(n);
      const a = agentByName.get(n);
      return `${n}:${w?.label || a?.label || ""}:${a ? effectiveAgentStatus(a) : (w ? workerStatus(w) : "")}:${activeThreadRoot && a?.todo ? `${a.todo.step}/${a.todo.done}/${a.todo.total}` : ""}`;
    }).join(",")).join(";");
    const routerHealthKey = isHubDisconnected() ? "offline" : String(sup.router?.health || "");
    const rowsKey = [topicRenderKey(), pendingKey, activeWorkersKey, pendingChatDeleteSig(), pinnedTopicsFingerprint(),
      readCursorId, serverReadCursorId, topicFloorId, _sessionReadGen, activeThreadRoot, curLang(), identityProfile.rev, routerHealthKey].join("|");
    if (_nextTopicRecentExpireAt && now > _nextTopicRecentExpireAt) invalidateCalicoThreadsMenu({ keepDomSig: true });
    const nbColdLoading = isNotebookColdLoading();
    // The topic shown: its workers' times and ends, and, on the compact card, its row among the first.
    const curInput = activeThreadRoot ? [Math.floor(now / 60000), isNotebookExpanded(), _nbWkExpRoot, (sup.workers || []).filter((w) => !workerBusy(w)).map((w) => `${w.name}:${workerStatus(w)}:${w.topic || ""}:${w.report_at || w.ended_at || ""}`).join(",")].join("|") : "";
    const input = rowsKey + "|" + dayBounds() + "|" + nbColdLoading + "|" + (sup.earlier ? 1 : 0) + "|" + curInput;
    if (input === _thPopInputSig) return;
    _thPopInputSig = input;

    const { allRows, activeRows, inactiveRows, shownActive, shownInactive, curRow, nextExpireAt } = collectNotebookTopicRows(now, { topics, workerByName, agentByName, pendingById, todoIds });
    _nextTopicRecentExpireAt = nextExpireAt;
    const thCntEl = $("#np-threads-cnt");
    if (thCntEl) thCntEl.textContent = activeRows.length > 0 ? String(activeRows.length) : "";
    const stuckRowsCount = activeRows.filter((r) => r.hasBlockedWorker).length;
    const pendingRowsCount = activeRows.filter((r) => r.pending).length;
    const unreadRowsCount = activeRows.filter((r) => r.unread).length;
    _hasAnyTopicUnread = unreadRowsCount > 0;
    _nbTopicStuckRows = stuckRowsCount;
    _nbTopicPendingRows = pendingRowsCount;
    _nbTopicUnreadRows = unreadRowsCount;
    syncNotebookPendingIndicators();
    syncTopicStageUI(allRows);
    const curWorkers = curRow ? [...curRow.activeWorkers || []].sort((a, b) => isWorkerStuckStatus(b) - isWorkerStuckStatus(a)).concat(curRow.doneWorkers || []).map((w) => ({ ...w, meta: notebookWorkerMeta(w, now) })) : [];
    const curMore = curWorkers.length > 6, curShown = curMore && !_nbWkExpRoot ? curWorkers.slice(0, 5) : curWorkers;
    const curPulled = !!curRow && !isNotebookExpanded() && !shownActive.slice(0, THREADS_COMPACT_ACTIVE).includes(curRow);
    // What is shown for the topic changes along with its row.
    const syncScope = () => { if (notesOpen && (activeThreadRoot || nbScoped)) renderNotebook({ noMorph: true, skipTasks: true }); };
    const rowSigOf = ({ th, ...row }) => [th.rootId, th.title, th.fullTitle, th.topic, th.preview, th.latest, row];
    // Stable DOM signature: intentionally excludes notesExpanded so CSS 0fr -> 1fr runs without DOM rebuild.
    const sig = JSON.stringify([
      curLang(),
      identityProfile.rev,
      routerHealthKey,
      dayBounds(),
      activeThreadRoot || "",
      _nbWkExpRoot, curPulled, curWorkers.map((w) => w.meta.text),
      allRows.length,
      activeRows.length,
      nbColdLoading ? 1 : 0,
      sup.earlier ? 1 : 0,
      shownActive.map(rowSigOf),
      shownInactive.map(rowSigOf),
    ]);
    if (sig === thPopSig) {
      syncNotebookExpanded();
      syncScope();
      return;
    }
    if (nbRenameState) {
      if (nbRenameState.input && nbRenameState.input.isConnected === false) {
        nbRenameState = null;
      } else {
        syncNotebookExpanded();
        syncScope();
        return;
      }
    }
    const calmRow = shownActive.find((r) => !r.isPinned && r.tier >= 5);
    // Rows move to their new places when the list's shape changes, not for a new word in one of them.
    const rowShape = (r) => `${r.th.rootId || r.th.topicKey}:${((r.hasBlockedWorker || r.pending) && r.th.preview) || (!r.isClosed && r.progress?.current) ? 1 : 0}:${r.activeWorkers?.length ? 1 : 0}`;
    const layoutSig = JSON.stringify([nbColdLoading, !!sup.earlier, curPulled, _nbWkExpRoot, calmRow?.th.rootId, curShown.map((w) => w.name), curMore, curRow?.th.rootId, shownActive.map(rowShape), shownInactive.map(rowShape)]);
    const layoutChanged = !!thPopSig && layoutSig !== _lastThPopLayoutSig;
    const visible = sidePaneActiveMode === "threads" && notesOpen && !_inNotebookTransition && !_npTrans && !_inNotebookColdReveal && !_inNotebookSilentUpdate;
    const listOpts = {
      canAnim: layoutChanged && visible && gmLive() && !$("#v-calico").classList.contains("no-notes-anim") && !(notesPane._slideSettleAt > performance.now() + 16),
      keepAnims: !layoutChanged && visible, also: syncScope,
    };
    _lastThPopLayoutSig = layoutSig;
    thPopSig = sig;
    thPopList.classList.toggle("is-topic-focused", !!curRow);
    if (!allRows.length) {
      _npHasExtraThreads = false;
      const earlierBtnHtml = !nbColdLoading && sup.earlier
        ? `<div class="np-fold np-fold-more" style="--stagger: 50ms"><div class="np-fold-inner"><button type="button" class="np-th-search-more is-solo" data-th-search><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.2 4.2"/></svg><span>${esc(tx("notes.searchHistoryTopicsEllipsis", "搜索历史话题…"))}</span></button></div></div>`
        : "";
      _nbAnimateListUpdate((nbColdLoading
        ? '<div class="np-skel-row" aria-hidden="true"><span class="np-skel-bar" style="--skel-w:74%"></span></div>'
        : `<div class="np-empty" role="status">${esc(tx("notes.emptyThreads", "暂无多轮话题线"))}</div>`) + earlierBtnHtml, { also: syncScope });
      syncNotebookExpanded();
      return;
    }
    const workerName = (wk) => {
      const label = cleanNotebookTitle(wk.label), disp = label || stripNotebookInternalPrefix(wk.name) || wk.name;
      return { disp, head: label && label !== wk.name ? `${label} (${wk.name})` : disp };
    };
    const renderCurWorkers = (rowTitle) => {
      if (!curWorkers.length) return "";
      const unrolled = !!_nbWkExpRoot;
      const items = curShown.map((wk) => {
        const { disp, head } = workerName(wk), cls = wk.meta.stuck ? " is-stuck" : wk.doneAt ? " is-done" : wk.status === "waiting" ? " is-waiting" : "";
        const tip = [head, wk.todo?.current || wk.note, wk.meta.text, tx("notes.workerRunDetailsTitle", "点击查看后台任务只读运行详情")].filter(Boolean).join(" · ");
        return `<li><button type="button" class="th-wk-sub is-exp${cls}${wk.meta.text ? " has-hint" : ""}" data-th-worker="${esc(wk.name)}" data-np-title="${esc(rowTitle)}" title="${esc(tip)}"><span class="th-wk-dot${cls}" aria-hidden="true"></span><span class="th-wk-sub-txt">${esc(disp)}</span>${wk.meta.text ? `<span class="th-wk-hint${wk.meta.stuck ? " is-stuck" : ""}">${esc(wk.meta.text)}</span>` : ""}</button></li>`;
      }).join("");
      const more = curMore ? `<li><button type="button" class="th-wk-toggle" data-th-wk-more aria-expanded="${unrolled}">${esc(unrolled ? tx("notes.collapseMoreWorkers", "收起其余任务") : tx("notes.expandMoreWorkers", "展开其余 {n} 个", { n: curWorkers.length - 5 }))}</button></li>` : "";
      return `<ul class="th-wk-list" role="list">${items}${more}</ul>`;
    };
    const renderRow = (r, foldPreview) => {
      const { th, isClosed, isPinned, isStub, pending, pendingKind, urgentTargetId, unread,
        hasActiveWorker, activeWorkers, hasBlockedWorker, hasCalicoBusy, hasWaitingTimer, waitingTimerNextRun,
        inProgress, pinnedFallback, progress } = r;
      const isAct = r === curRow, stuck = !!hasBlockedWorker;
      const waitingNextText = hasWaitingTimer && waitingTimerNextRun ? when(waitingTimerNextRun) : "";
      const waitingCueActive = !!hasWaitingTimer && !stuck && !pending && !hasCalicoBusy && !hasActiveWorker;
      const calicoBusyTone = hasCalicoBusy
        ? (routerHealthKey === "stuck" ? "stuck" : routerHealthKey === "slow" ? "slow" : "busy")
        : "";
      const dotCls = isClosed ? "is-idle" : stuck ? "is-stuck" : pending ? "is-attn"
        : hasCalicoBusy ? (calicoBusyTone === "stuck" ? "is-calico-stuck" : calicoBusyTone === "slow" ? "is-calico-slow" : "is-calico-busy")
        : r.workersWaiting ? "is-waiting" : hasActiveWorker ? "is-worker" : unread ? "is-unread" : hasWaitingTimer ? "is-waiting" : inProgress ? "" : "is-idle";
      const urgentCue = notebookUrgentCue(stuck, pendingKind);
      const idName = identityDisplayName();
      const calicoBusyCue = (hasCalicoBusy && !urgentCue)
        ? (calicoBusyTone === "stuck"
          ? { kind: "calico-stuck", label: tx("notes.calicoStuckCue", "疑似卡住") }
          : calicoBusyTone === "slow"
            ? { kind: "calico-slow", label: tx("notes.calicoSlowCue", "耗时较久") }
            : null)
        : null;
      const unreadCueActive = !!(unread && !inProgress && !pending && !stuck && !hasCalicoBusy);
      const cue = urgentCue || calicoBusyCue || (unreadCueActive
        ? { kind: "unread", label: tx("notes.unreadCue", "未读") }
        : (waitingCueActive
          ? {
              kind: "waiting",
              label: waitingNextText
                ? tx("notes.waitingAtCue", "等待 {time}", { time: waitingNextText })
                : tx("notes.waitingCue", "等待中"),
            }
          : null));
      const srPrefix = urgentCue
        ? urgentCue.prefix
        : hasCalicoBusy
          ? (calicoBusyTone === "stuck"
            ? tx("notes.calicoStuckPrefix", "{name} 疑似卡住，", { name: idName })
            : calicoBusyTone === "slow"
              ? tx("notes.calicoSlowPrefix", "{name} 耗时较久，", { name: idName })
              : tx("notes.calicoBusyPrefix", "{name} 处理中，", { name: idName }))
          : unreadCueActive
            ? tx("notes.unreadPrefix", "未读，")
            : waitingCueActive
              ? (waitingNextText
                ? tx("notes.waitingAtPrefix", "等待定时 {time}，", { time: waitingNextText })
                : tx("notes.waitingPrefix", "等待定时，"))
              : "";
      const hasProgress = !!(progress && progress.total > 0);
      const taskRingState = (hasActiveWorker || hasCalicoBusy || (progress?.doing || 0) > 0) ? "active" : "idle";
      const showProgressRing = !!(hasProgress && !isClosed && !stuck && !pending && !unreadCueActive && calicoBusyTone !== "stuck");
      const leadHtml = showProgressRing
        ? `<span class="th-pop-dot np-task-compact-dot${dotCls ? " " + dotCls : ""}" aria-hidden="true"></span>${taskRingSVG(progress.done || 0, progress.doing || 0, progress.total, taskRingState, hasActiveWorker)}${srPrefix ? `<span class="visually-hidden">${esc(srPrefix)}</span>` : ""}`
        : `<span class="th-pop-dot${dotCls ? " " + dotCls : ""}" aria-hidden="true"></span>${srPrefix ? `<span class="visually-hidden">${esc(srPrefix)}</span>` : ""}`;
      const cleanRowTopic = cleanNotebookTitle(th.topic || (th._pinKey ? th.title : ""));
      const dispTitle = cleanNotebookTitle(th.title) || cleanTopicText(th.title) || tx("drawer.threadTitle", "话题线");
      const dispFullTitle = cleanNotebookTitle(th.fullTitle) || dispTitle;
      const stepStatText = hasProgress ? `${progress.done}/${progress.total}` : "";
      const rowAt = toValidTs(r.latestAt) || toValidTs(th.latest?.at);
      const crossDayDate = formatSubtleDayLabel(rowAt, { hideToday: true });
      const fullDateTip = rowAt ? fullTime(rowAt) : "";
      const dateHtml = crossDayDate
        ? `<time class="th-pop-date" datetime="${esc(new Date(rowAt).toISOString())}" title="${esc(fullDateTip)}">${esc(crossDayDate)}</time>`
        : "";
      const tail = [
        cue ? `<span class="th-pop-cue is-${cue.kind}" aria-hidden="true">${esc(cue.label)}</span>` : "",
        stepStatText ? `<span class="th-pop-cue is-stat" aria-hidden="true">${esc(stepStatText)}</span>` : dateHtml,
      ].filter(Boolean);
      const cueHtml = tail.length > 1 ? `<span class="th-tail">${tail.join("")}</span>` : (tail[0] || "");
      let workerSubHtml = isAct ? renderCurWorkers(dispTitle) : "";
      const pw = curRow ? null : activeWorkers?.find(isWorkerStuckStatus) || activeWorkers?.find((w) => w.status !== "waiting") || activeWorkers?.[0];
      if (pw) {
        const extra = activeWorkers.length - 1, { disp, head } = workerName(pw);
        const tip = `${head}${extra ? ` (+${extra})` : ""} · ${tx("notes.workerRunDetailsTitle", "点击查看后台任务只读运行详情")}`;
        workerSubHtml = `<button type="button" class="th-wk-sub" data-th-worker="${esc(pw.name)}" data-np-title="${esc(dispTitle)}" title="${esc(tip)}"><span class="th-pop-dot ${pw.status === "waiting" ? "is-waiting" : "is-worker"}${isWorkerStuckStatus(pw) ? " is-stuck" : ""}" aria-hidden="true"></span><span class="th-wk-sub-txt">${esc(disp)}</span>${extra ? `<span class="th-wk-sub-more" aria-hidden="true">+${extra}</span>` : ""}</button>`;
      }
      const waits = (stuck || pending) && !!th.preview, preview = curRow && !isAct ? "" : waits ? th.preview : isClosed ? "" : progress?.current || "";
      const previewInner = preview ? `<div class="th-pop-preview${waits ? "" : " is-progress"}" title="${esc(preview)}">${esc(preview)}</div>` : "";
      const previewHtml = previewInner && foldPreview && !isAct ? `<div class="np-fold" style="--stagger: 35ms"><div class="np-fold-inner">${previewInner}</div></div>` : previewInner;

      const canPin = !!cleanRowTopic;
      const pinKey = canPin ? normalizePinnedTopicKey(cleanRowTopic) : "";
      const pinTip = isPinned ? tx("notes.unpinTopicTitle", "取消置顶话题") : tx("notes.pinTopicTitle", "置顶此话题防沉底");
      const pinAria = isPinned ? tx("notes.unpinTopic", "取消置顶话题") : tx("notes.pinTopic", "置顶话题");
      const pinBtnHtml = canPin
        ? `<button type="button" class="th-pin-btn${isPinned ? " is-pinned" : ""}" data-th-pin="${esc(pinKey)}" data-th-pin-root="${esc(th.rootId || "")}" data-th-pin-topic="${esc(cleanRowTopic)}" data-th-pin-title="${esc(dispTitle)}" aria-pressed="${isPinned ? "true" : "false"}" title="${esc(pinTip)}" aria-label="${esc(pinAria)}">${isPinned ? ICON_TOPIC_PIN_FILLED : ICON_TOPIC_PIN}</button>`
        : "";
      const canRename = !globalThis.__calicoDemo && (!!cleanRowTopic || /^e\d+$/.test(th.rootId || ""));
      const renameLbl = cleanRowTopic ? tx("topic.renameTitle", "重命名话题") : tx("topic.nameTitle", "命名此话题");
      const renameBtnHtml = canRename
        ? `<button type="button" class="th-rename-btn" data-th-rename="1" data-th-rename-root="${esc(th.rootId || "")}" data-th-rename-topic="${esc(cleanRowTopic)}" data-th-rename-title="${esc(dispTitle)}" title="${esc(renameLbl)}" aria-label="${esc(renameLbl)}">${ICON_EDIT_MINI}</button>`
        : "";
      const endHtml = cueHtml || renameBtnHtml ? `<span class="th-end">${cueHtml}${renameBtnHtml}</span>` : "";
      const isLive = !isClosed && (isPinned || inProgress || progress || unread);

      const cls = `th-pop-item${isAct ? " active" : ""}${stuck ? " is-stuck" : ""}${pending ? ` is-pending is-pending-${pendingKind}` : ""}${hasCalicoBusy && !pending && !stuck ? " is-calico-busy" : ""}${unread && !pending && !stuck ? " is-unread" : ""}${waitingCueActive && !unread ? " is-waiting" : ""}${isLive ? " is-active" : " is-inactive"}${progress ? " has-task" : ""}`;
      const rowAttrs = `data-th-pick="${esc(th.rootId)}"${progress?.task_id ? ` data-np-task="${esc(progress.task_id)}"` : ""}`;
      const rowMetaAttrs = `${th.rootId ? ` data-th-latest="${esc(entryKey(th.latest))}" data-th-focus="${esc(urgentTargetId || entryKey(th.latest))}"` : ""}${stuck ? ' data-th-stuck="1"' : ""}${pending ? ` data-th-pending="1" data-th-pending-kind="${pendingKind}"` : ""}${hasCalicoBusy ? ' data-th-calico-busy="1"' : ""}${hasWaitingTimer ? ' data-th-waiting="1"' : ""}${waitingTimerNextRun ? ` data-th-waiting-next="${esc(waitingTimerNextRun)}"` : ""}${unread ? ' data-th-unread="1"' : ""}${inProgress ? ' data-th-active="1"' : ""}${isStub ? ' data-th-stub="1"' : ""}${isClosed ? ' data-th-closed="1"' : ""}${isPinned ? ' data-th-pinned="1"' : ""}${pinnedFallback ? ' data-th-pinned-fallback="1"' : ""}${cleanRowTopic ? ` data-th-topic="${esc(cleanRowTopic)}"` : ""}`;
      const baseRowTitleTip = (pinnedFallback && !th.rootId)
        ? tx("notes.pinnedFallbackTip", "{title} · 点击查找历史对话", { title: dispTitle })
        : dispFullTitle;
      const rowTitleTip = crossDayDate && fullDateTip ? `${baseRowTitleTip} · ${fullDateTip}` : baseRowTitleTip;

      return `<div class="th-card${isAct ? " is-topic-focused" : ""}${progress ? " has-task" : ""}${isPinned ? " is-pinned" : ""}${workerSubHtml ? " has-worker-sub" : ""}" role="listitem">
        <div class="th-row-wrap${isAct ? " is-active" : ""}${isPinned ? " is-pinned" : ""}${!canPin ? " no-pin" : ""}${canRename ? " has-rename" : ""}${isLive ? "" : " is-inactive"}">
          <div class="th-pop-main${endHtml ? " has-cue" : ""}${pending ? ` is-pending-${pendingKind}` : ""}${isLive ? "" : " is-inactive"}">${leadHtml}<div class="th-title-box"><button type="button" class="${cls}" ${rowAttrs}${rowMetaAttrs} aria-pressed="${isAct}" title="${esc(rowTitleTip)}"><span class="th-pop-title">${esc(dispTitle)}</span></button>${pinBtnHtml}</div>${endHtml}</div>
          ${previewHtml}
        </div>
        ${workerSubHtml}
      </div>`;
    };
    const primaryActive = shownActive.slice(0, THREADS_COMPACT_ACTIVE).concat(curPulled ? curRow : []);
    const extraActive = shownActive.filter((r) => !primaryActive.includes(r));
    const pastRows = shownInactive.filter((r) => !primaryActive.includes(r));
    const hiddenTotal = extraActive.length + pastRows.length;
    const moreLabel = extraActive.length > 0
      ? `+${extraActive.length}`
      : pastRows.length > 0
        ? tx("notes.moreHistory", "+{n} 历史", { n: pastRows.length })
        : "";
    const moreTitle = extraActive.length > 0
      ? (inactiveRows.length > 0
        ? tx("notes.moreThreadsActiveWithHistTitle", "展开查看全部 {active} 条活跃话题（另有 {hist} 条历史）", { active: activeRows.length, hist: inactiveRows.length })
        : tx("notes.moreThreadsActiveTitle", "展开查看全部 {n} 条活跃话题", { n: activeRows.length }))
      : pastRows.length > 0
        ? tx("notes.moreThreadsAllTitle", "展开查看全部 {all} 条话题（含 {hist} 条历史）", { all: allRows.length, hist: inactiveRows.length })
        : "";
    _npHasExtraThreads = hiddenTotal > 0;
    if (npThreadsMoreEl && moreLabel) {
      npThreadsMoreEl.textContent = moreLabel;
      npThreadsMoreEl.title = moreTitle;
    }
    const calmSepHtml = '<div class="np-th-calm-sep" role="separator" aria-hidden="true"></div>';
    const renderRows = (rows) => rows.map((r) => (r === calmRow && r !== shownActive[0] ? calmSepHtml : "") + renderRow(r, true)).join("");
    const activeRowsHtml = primaryActive.length
      ? renderRows(primaryActive) +
        (extraActive.length
          ? `<div class="np-fold np-fold-more" style="--stagger: 40ms"><div class="np-fold-inner"><div class="np-th-sublist">${renderRows(extraActive)}</div></div></div>`
          : "")
      : `<div class="np-empty" role="status">${esc(tx("notes.emptyActiveThreads", "暂无活跃话题"))}</div>`;
    const histLabel = curLang() === "zh" ? "历史话题" : tx("notes.historyThreads", "历史话题");
    const searchHistLabel = tx("notes.searchHistoryTopics", "搜索历史话题");
    const searchIconSvg = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.2 4.2"/></svg>';
    const hasMoreHistory = shownInactive.length < inactiveRows.length || !!sup.earlier;
    const moreHistBtnHtml = hasMoreHistory
      ? `<button type="button" class="np-th-search-more" data-th-search>${searchIconSvg}<span>${esc(tx("notes.searchMoreHistory", "搜索更早话题…"))}</span></button>`
      : "";
    const pastOpen = inactiveThreadsOpen || pastRows.includes(curRow);
    const inactiveSecHtml = pastRows.length
      ? `<div class="np-fold np-fold-more np-th-inactive-fold" style="--stagger: 50ms"><div class="np-fold-inner"><div class="np-th-sec-inactive${shownActive.length === 0 ? " is-solo" : ""}${pastOpen ? " is-open" : ""}"><div class="np-th-subhead"><button type="button" class="np-th-inactive-toggle" data-th-inactive-toggle aria-expanded="${pastOpen ? "true" : "false"}" aria-controls="np-th-inactive-list"><span class="np-th-inactive-label"><svg class="np-th-chev" viewBox="0 0 12 12" aria-hidden="true"><path d="M4.5 2.5L8 6l-3.5 3.5"/></svg><span class="np-sec-title" id="np-h-th-inactive">${esc(histLabel)}</span></span><span class="np-sub">${inactiveRows.length}</span></button><button type="button" class="np-th-search-btn" data-th-search title="${esc(searchHistLabel)}" aria-label="${esc(searchHistLabel)}">${searchIconSvg}</button></div><div class="np-th-inactive-body" id="np-th-inactive-list"${pastOpen ? "" : ' aria-hidden="true" inert'}><div class="np-th-inactive-body-inner"><div class="np-th-sublist">${pastRows.map((r) => renderRow(r, false)).join("")}</div>${moreHistBtnHtml}</div></div></div></div></div>`
      : (sup.earlier
        ? `<div class="np-fold np-fold-more" style="--stagger: 50ms"><div class="np-fold-inner"><button type="button" class="np-th-search-more is-solo" data-th-search>${searchIconSvg}<span>${esc(tx("notes.searchHistoryTopicsEllipsis", "搜索历史话题…"))}</span></button></div></div>`
        : "");
    _nbAnimateListUpdate(activeRowsHtml + inactiveSecHtml, listOpts);
    syncNotebookExpanded();
  }
  thPopList?.addEventListener("click", (e) => {
    if (e.target.closest(".th-inline-form")) return;
    const searchHistBtn = e.target.closest("[data-th-search]");
    if (searchHistBtn) {
      e.preventDefault();
      e.stopPropagation();
      if (typeof openSuperSearchForTopics === "function") openSuperSearchForTopics();
      return;
    }
    const renameBtn = e.target.closest("[data-th-rename]");
    if (renameBtn) {
      e.preventDefault();
      e.stopPropagation();
      startNotesTopicRename(renameBtn);
      return;
    }
    const pinBtn = e.target.closest("[data-th-pin]");
    if (pinBtn) {
      e.preventDefault();
      e.stopPropagation();
      toggleTopicPin(pinBtn.dataset.thPin, pinBtn.dataset.thPinRoot || "", pinBtn.dataset.thPinTopic || "", pinBtn.dataset.thPinTitle || "");
      return;
    }
    const toggleBtn = e.target.closest("[data-th-inactive-toggle]");
    if (toggleBtn) {
      e.preventDefault();
      e.stopPropagation();
      const sec = toggleBtn.closest?.(".np-th-sec-inactive");
      const willOpen = !sec?.classList?.contains("is-open"); // the topic shown may hold it open
      const mutate = () => {
        inactiveThreadsOpen = willOpen;
        store.set("notesInactiveThreadsOpen", inactiveThreadsOpen);
        if (sec) sec.classList?.toggle("is-open", inactiveThreadsOpen);
        toggleBtn.setAttribute?.("aria-expanded", inactiveThreadsOpen ? "true" : "false");
        const body = sec?.querySelector?.(".np-th-inactive-body");
        if (body) {
          if ("inert" in body) body.inert = !inactiveThreadsOpen;
          body.setAttribute?.("aria-hidden", inactiveThreadsOpen ? "false" : "true");
        }
      };
      if (typeof runNotebookTransition === "function") {
        const inner = sec?.querySelector?.(".np-th-inactive-body-inner") || null;
        runNotebookTransition(mutate, {
          isCollapse: !willOpen,
          revealEl: willOpen ? inner : null,
          revealCls: "is-np-reveal",
        });
      } else {
        mutate();
        scheduleNotebookScrollEdge();
      }
      return;
    }
    const wkSubBtn = e.target.closest("[data-th-worker]");
    if (wkSubBtn) {
      e.preventDefault();
      e.stopPropagation();
      const worker = wkSubBtn.dataset.thWorker || "";
      if (worker) {
        const taskTitle = wkSubBtn.dataset.npTitle || "";
        openFromNotebook((ret) => openWorkerDrawer({ worker, title: taskTitle, ...(ret ? { returnTo: ret } : {}) }));
      }
      return;
    }
    const moreBtn = e.target.closest("[data-th-wk-more]");
    if (moreBtn) {
      e.preventDefault();
      e.stopPropagation();
      const open = !_nbWkExpRoot;
      runNotebookTransition(() => { _nbWkExpRoot = open ? activeThreadRoot : ""; renderCalicoThreadsMenu(); }, { isCollapse: !open });
      return;
    }
    const item = e.target.closest("[data-th-pick]");
    if (!item) return;
    e.stopPropagation();
    if (e.detail > 0) item.blur(); // else its row keeps its buttons out after the pointer has left
    const rootId = item.dataset.thPick;
    const rawRowTopic = item.dataset.thTopic || "";
    const rowTopic = cleanTopicText(typeof extractPinnedTopicDisplay === "function" ? extractPinnedTopicDisplay(rawRowTopic) : rawRowTopic);
    if (activeThreadRoot && isSameActiveTopicTarget(rootId, rowTopic)) { exitTopicFilter(); return; }
    if (!rootId) { openTopicByTitle(rowTopic); return; }
    if (!isWideNotesViewport()) DrawerShell.clearNotesOverlay({ sync: true });
    enterTopicFilter(rootId, "", item.dataset.thLatest || "", { defaultBottom: true, fallbackTopic: rowTopic });
  });


  function escRegex(s) {
    return String(s).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  }
  var _workerThreadMapCache;
  function computeWorkerThreadMap() {
    const key = topicRenderKey();
    if (_workerThreadMapCache?.key === key) return _workerThreadMapCache.map;
    const out = new Map();
    for (const t of [...(sup.topics || []), ...(sup.threads || [])]) {
      const latestAt = toValidTs(t.latest_at);
      for (const name of t.workers || []) {
        const link = t.worker_links?.[name];
        const cand = {
          rootId: t.root_id, focusId: link?.entry_id || t.latest_id || t.root_id,
          title: t.title || t.topic, topic: t.topic || "", list: [],
          topicMatch: !!link?.topic_match, totalCount: t.total_count, latestAt,
          lastMentionAt: toValidTs(link?.mention_at) || latestAt, structured: link ? !!link.structured : true,
        };
        if (!out.has(name)) out.set(name, []);
        out.get(name).push(cand);
      }
    }
    for (const [name, threads] of out) {
      threads.sort((a, b) => Number(b.topicMatch) - Number(a.topicMatch)
        || b.lastMentionAt - a.lastMentionAt || Number(b.structured) - Number(a.structured)
        || Number(b.totalCount >= 3) - Number(a.totalCount >= 3) || b.latestAt - a.latestAt
        || a.rootId.localeCompare(b.rootId));
      out.set(name, { ...threads[0], threads });
    }
    _workerThreadMapCache = { key, map: out };
    return out;
  }
