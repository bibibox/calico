  // ───────────────────────────── Super-Chat Render Sub-Renderers (hoisted functions, zero TDZ)
  function syncSuperWorkingRow(wk, st, r, allEntries, opts, ctx) {
    if (wk && !wk._routerHealthBound && typeof wk.addEventListener === "function") {
      wk._routerHealthBound = true;
      wk.addEventListener("click", (e) => {
        const nudgeBtn = e.target?.closest?.("[data-router-nudge]");
        if (nudgeBtn) {
          e.preventDefault();
          e.stopPropagation();
          triggerRouterNudge();
          return;
        }
        const term = e.target?.closest?.("[data-router-term]");
        if (term && !e.button && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
          e.preventDefault();
          openDetailScreenPeek(term.dataset.routerTerm);
        }
      });
    }
    const prevCalicoId = superLastCalicoId, wasBusy = !!superBusyShown;
    const rawBusyInfo = resolveSuperBusy(r, allEntries, opts || {}, ctx);
    const gotNewCalicoReply = superLastCalicoId !== prevCalicoId && !!(prevCalicoId || wasBusy);
    const busyInfo = anchorWin ? null : rawBusyInfo;
    const busy = busyInfo?.text || null;
    const wasWkHidden = !!wk.hidden;
    let busyChanged = (busy || "") !== ctx.prevBusy;
    if (busyChanged) ctx.ensureLiveAnchor();
    st.hidden = !!busy;
    let keepWkLeaving = false;
    let notifiedShow = false;
    const notifyBeforeShow = () => {
      if (notifiedShow || typeof ctx.onBeforeWorkingShow !== "function") return;
      notifiedShow = true;
      ctx.onBeforeWorkingShow();
    };
    const syncWorkingHealthExtra = (wrapEl) => {
      if (!wrapEl) return;
      const h = busyInfo?.health || "";
      const hi = busyInfo?.healthInfo || null;
      let extraHtml = busy && busyInfo.termPane ? `<span class="wk-actions">${routerTermLinkHTML(busyInfo.termPane)}</span>` : "";
      if (busy && (h === "slow" || h === "stuck") && hi) {
        if (h === "stuck") {
          extraHtml = renderRouterStuckActionsHTML(hi.paneId || "");
        } else {
          const meta = formatSlowTypingMeta(hi);
          if (meta) extraHtml = `<span class="wk-health-meta is-slow">${esc(meta)}</span>`;
          if (hi.isRetrying || hi.silentMs >= 120000) extraHtml += renderRouterStuckActionsHTML(hi.paneId || "");
        }
      }
      const curExtra = wrapEl.querySelector?.(":scope > .wk-health-extra") || wrapEl.querySelector?.(".wk-health-extra");
      if (!extraHtml) {
        if (curExtra && curExtra.parentNode === wrapEl) wrapEl.removeChild(curExtra);
        wk._healthExtraSig = "";
        return;
      }
      const sig = `${h}|${routerNudgeInFlight ? 1 : 0}|${extraHtml}`;
      if (curExtra && wk._healthExtraSig === sig) return;
      wk._healthExtraSig = sig;
      const nextExtra = parseSuperNode(`<span class="wk-health-extra">${extraHtml}</span>`);
      if (!nextExtra) return;
      if (curExtra && curExtra.parentNode === wrapEl) wrapEl.replaceChild(nextExtra, curExtra);
      else wrapEl.appendChild(nextExtra);
    };
    if (busy) {
      if (superSilentAckLeaveTimer) { clearTimeout(superSilentAckLeaveTimer); superSilentAckLeaveTimer = 0; }
      if (superSilentAckCollapsing) notifyBeforeShow();
      cancelSuperSilentAckCollapse(wk);
      const isSilentAckFlash = busyInfo.phase === "silent-ack";
      if (wk.className !== busyInfo.cls) wk.className = busyInfo.cls;
      if (wk.getAttribute?.("role") !== "status") {
        wk.setAttribute?.("role", "status");
        wk.setAttribute?.("aria-live", "polite");
        wk.setAttribute?.("aria-atomic", "true");
      }
      const syncSilentAckPaw = (wrapEl) => {
        if (!wrapEl) return;
        const curPaw = wrapEl.querySelector?.(".ack-paw, .react-svg");
        if (isSilentAckFlash) {
          const wantIconHtml = busyInfo.iconHtml || ICON_SILENT_PAW;
          const wantKind = busyInfo.reactKind || "ack";
          if (!curPaw || curPaw.dataset?.wkReact !== wantKind) {
            if (curPaw && curPaw.parentNode === wrapEl) wrapEl.removeChild(curPaw);
            const pawNode = parseSuperNode(wantIconHtml);
            const textNode = wrapEl.querySelector?.(".wk-t");
            if (pawNode) {
              if (pawNode.dataset) pawNode.dataset.wkReact = wantKind;
              if (textNode && textNode.parentNode === wrapEl) wrapEl.insertBefore(pawNode, textNode);
              else wrapEl.insertBefore(pawNode, wrapEl.firstElementChild || null);
            }
          }
        } else if (curPaw && curPaw.parentNode === wrapEl) {
          wrapEl.removeChild(curPaw);
        }
      };
      const effectivePrev = wk._swapTargetText || ctx.prevBusy;
      const curTextEl = ctx.wasWorking ? wk.querySelector?.(".wk-t") : null;
      if (curTextEl) {
        const swapTarget = curTextEl.parentElement?.classList?.contains?.("wk-wrap") ? curTextEl.parentElement : curTextEl;
        syncSilentAckPaw(swapTarget);
        if (wk._avatarRev !== identityProfile.rev) {
          const avEl = wk.querySelector?.(":scope > .avatar") || wk.querySelector?.(".avatar");
          if (avEl) avEl.innerHTML = calicoAvatarImgHTML();
          wk._avatarRev = identityProfile.rev;
        }
      }
      if (busy !== effectivePrev) {
        if (curTextEl) {
          const swapTarget = curTextEl.parentElement?.classList?.contains?.("wk-wrap") ? curTextEl.parentElement : curTextEl;
          if (wk._swapRAF && typeof cancelAnimationFrame === "function") { cancelAnimationFrame(wk._swapRAF); wk._swapRAF = 0; }
          if (wk._swapTimer) { clearTimeout(wk._swapTimer); wk._swapTimer = 0; }
          if (wk._swapOutTimer) { clearTimeout(wk._swapOutTimer); wk._swapOutTimer = 0; }
          wk._swapTargetText = "";
          if (opts?.wkRotate && !opts?.immediate && view === "calico" && !document.hidden && !prefersReducedMotion()) {
            wk._swapTargetText = busy;
            swapTarget.classList?.remove("is-swap");
            swapTarget.classList?.add("is-swap-out");
            wk._swapOutTimer = setTimeout(() => {
              wk._swapOutTimer = 0;
              const nextText = wk._swapTargetText;
              wk._swapTargetText = "";
              if (!nextText || wk.hidden) {
                swapTarget.classList?.remove("is-swap-out");
                return;
              }
              curTextEl.textContent = nextText;
              swapTarget.classList?.remove("is-swap-out");
            }, SUPER_WK_FADE_MS);
          } else {
            swapTarget.classList?.remove("is-swap-out");
            curTextEl.textContent = busy;
            const inEnterDelay = !!(wk._enterDelayUntil && performance.now() < wk._enterDelayUntil);
            if (!inEnterDelay && view === "calico" && !document.hidden && !prefersReducedMotion()) {
              swapTarget.classList?.remove("is-swap");
              const armSwap = () => {
                wk._swapRAF = 0;
                swapTarget.classList?.add("is-swap");
                wk._swapTimer = setTimeout(() => {
                  wk._swapTimer = 0;
                  swapTarget.classList?.remove("is-swap");
                }, 280);
              };
              if (typeof requestAnimationFrame === "function") {
                wk._swapRAF = requestAnimationFrame(armSwap);
              } else {
                armSwap();
              }
            }
          }
        } else {
          wk._swapTargetText = "";
          wk._avatarRev = identityProfile.rev;
          const flashIconHtml = isSilentAckFlash ? (busyInfo.iconHtml || ICON_SILENT_PAW) : "";
          wk.innerHTML = `<span class="avatar">${calicoAvatarImgHTML()}</span><span class="wk-wrap">${flashIconHtml}<span class="wk-t">${esc(busy)}</span></span>`;
        }
      }
      const wrapAfter = wk.querySelector?.(".wk-wrap");
      if (wrapAfter) syncWorkingHealthExtra(wrapAfter);
      if (busyInfo.health === "slow" || busyInfo.health === "stuck") scheduleRouterHealthTick();
      if (!ctx.wasWorking) {
        if (view === "calico" && !document.hidden && !prefersReducedMotion()) {
          const enterDelay = busyInfo.enterDelay || "";
          wk._enterDelayUntil = enterDelay === "pick" ? performance.now() + 140 : 0;
          if (wk.dataset) {
            wk.dataset.entering = "1";
            if (enterDelay) wk.dataset.enterDelay = enterDelay;
            else delete wk.dataset.enterDelay;
          }
          if (wk._enterTimer) clearTimeout(wk._enterTimer);
          wk._enterTimer = setTimeout(() => {
            wk._enterTimer = 0;
            wk._enterDelayUntil = 0;
            if (wk.dataset) {
              delete wk.dataset.entering;
              delete wk.dataset.enterDelay;
            }
          }, enterDelay === "pick" ? 680 : 540);
        } else {
          wk._enterDelayUntil = 0;
          if (wk.dataset) {
            delete wk.dataset.entering;
            delete wk.dataset.enterDelay;
          }
        }
      }
      if (busyInfo.rotating) scheduleSuperWorkingRotate();
      else stopSuperWorkingRotate();
    } else {
      stopSuperWorkingRotate();
      stopRouterHealthTick();
      syncWorkingHealthExtra(wk.querySelector?.(".wk-wrap"));
      if (wk._enterTimer) { clearTimeout(wk._enterTimer); wk._enterTimer = 0; }
      wk._enterDelayUntil = 0;
      if (wk._swapTimer) { clearTimeout(wk._swapTimer); wk._swapTimer = 0; }
      if (wk._swapOutTimer) { clearTimeout(wk._swapOutTimer); wk._swapOutTimer = 0; }
      if (wk._swapRAF && typeof cancelAnimationFrame === "function") { cancelAnimationFrame(wk._swapRAF); wk._swapRAF = 0; }
      wk._swapTargetText = "";
      if (wk.dataset) {
        delete wk.dataset.entering;
        delete wk.dataset.enterDelay;
      }
      wk.querySelector?.(".wk-wrap.is-swap")?.classList?.remove("is-swap");
      wk.querySelector?.(".wk-wrap.is-swap-out")?.classList?.remove("is-swap-out");
      const abortAckLeave = !!(anchorWin || sup.paused || r.replied || gotNewCalicoReply || opts?.immediate);
      if (!abortAckLeave && (superSilentAckCollapsing || superSilentAckLeaveTimer)) {
        // A smooth silent-ack leave/collapse is already running: keep the row mounted until it lands.
        keepWkLeaving = true;
      } else if (!abortAckLeave && opts?.silentAckDone && ctx.wasSilentAck && view === "calico" && !document.hidden && !prefersReducedMotion()) {
        keepWkLeaving = true;
        wk.classList?.add("is-ack-leaving");
        if (superSilentAckLeaveTimer) clearTimeout(superSilentAckLeaveTimer);
        superSilentAckLeaveTimer = setTimeout(() => {
          superSilentAckLeaveTimer = 0;
          // Collapse the row box smoothly instead of hard-hiding it: a single-frame
          // hidden=true drops the whole row height (and shifts the pinned transcript).
          superSilentAckCollapsing = true;
          wk.style?.setProperty?.("--ack-collapse-h", Math.max(0, Number(wk.offsetHeight) || 0) + "px");
          wk.classList?.add("is-ack-collapsing");
          void wk.offsetHeight; // flush the starting height so the transition has a from-value
          wk.classList?.add("is-ack-collapsed");
          if (superSilentAckCollapseTimer) clearTimeout(superSilentAckCollapseTimer);
          superSilentAckCollapseTimer = setTimeout(() => {
            superSilentAckCollapseTimer = 0;
            superSilentAckCollapsing = false;
            wk.classList?.remove("is-ack-leaving", "is-ack-flash", "is-ack-collapsing", "is-ack-collapsed");
            wk.style?.removeProperty?.("--ack-collapse-h");
            wk.querySelector?.(".ack-paw, .react-svg")?.remove?.();
            wk.hidden = true;
          }, SUPER_SILENT_ACK_COLLAPSE_MS + 20);
        }, SUPER_SILENT_ACK_LEAVE_MS);
      } else {
        if (!wk.hidden && typeof ctx.onBeforeWorkingHide === "function") {
          ctx.onBeforeWorkingHide();
        }
        if (superSilentAckLeaveTimer) { clearTimeout(superSilentAckLeaveTimer); superSilentAckLeaveTimer = 0; }
        cancelSuperSilentAckCollapse(wk);
        wk.classList?.remove("is-ack-leaving", "is-ack-flash");
        wk.querySelector?.(".ack-paw, .react-svg")?.remove?.();
      }
    }
    const willShowWk = !!busy || keepWkLeaving;
    if (wk.hidden && willShowWk) {
      notifyBeforeShow();
    } else if (!wk.hidden && !willShowWk && typeof ctx.onBeforeWorkingHide === "function") {
      ctx.onBeforeWorkingHide();
    }
    wk.hidden = !willShowWk;
    if (wasWkHidden !== wk.hidden && !busyChanged) {
      busyChanged = true;
      ctx.ensureLiveAnchor();
    }
    return { busy, busyChanged };
  }

  function syncSuperChrome(r, allEntries, wk, opts, ctx) {
    setText($("#router-kind"), KIND_LABEL[r.kind] || r.kind || "");
    const st = $("#router-status");
    const stCls = "status " + calicoDot(r.status);
    if (st.className !== stCls) st.className = stCls;
    const stText = r.replied
      ? tx("calico.st.wrapping", "在收尾")
      : (r.turn_kind === "background" && (r.status === "working" || r.status === "waiting" || r.status === "starting")
        ? tx("calico.head.background", "后台处理中")
        : calicoStatus(r.status));
    setHTML(st, `<span class="dot ${esc(calicoDot(r.status))}"></span>${esc(stText)}`);
    const { busy, busyChanged } = syncSuperWorkingRow(wk, st, r, allEntries, opts, ctx);
    setText($("#router-queue"), sup.paused ? tx("calico.paused", "已暂停投递") : routerQueued() ? tx("calico.queued", "{n} 条排队中", { n: routerQueued() }) : "");
    const cx = $("#router-ctx");
    setText(cx, r.handover ? tx("calico.handover", "正在交接记忆…") : r.alive && r.context ? tx("calico.ctx", "上下文 {pct}%", { pct: r.context }) : "");
    cx.classList.toggle("warn", !!r.handover || (!!r.alive && Number(r.context) >= 75));
    const cxTitle = r.rotate_at > 0 ? tx("calico.ctxTitleAuto", "用到 {pct}% 时，Calico 会把要记住的事写进 memory/，然后换一个新会话", { pct: r.rotate_at }) : tx("calico.ctxTitleOff", "自动换会话已关闭（自动化 → 设置）");
    if (cx.title !== cxTitle) cx.title = cxTitle;
    renderRouterModel(r);
    renderCalicoHead(r);
    const topBarChanged = renderRouterPendingBars(ctx.ensureLiveAnchor);
    if (topBarChanged) scheduleCalicoLayoutBatch({ topHeight: true });
    const pauseLabel = sup.paused ? tx("calico.menuResume", "恢复投递") : tx("calico.menuPause", "暂停投递");
    $$('[data-act="pause"]').forEach((b) => setText(b, pauseLabel));
    if (view === "calico" && !cachePreAuth) renderTarget();
    return { busy, busyChanged, topBarChanged };
  }

  function resolveSuperLiveVisibility(calicoEl, scroller, {
    atBottom, suppressAutoBottom, holdRestore, activeJumping, shouldApplyUnreadAnchor,
  }) {
    const liveVisibleMain = view === "calico" && !activeThreadRoot // a topic is up in its place
      && !cachePreAuth
      && !isLoginVisible()
      && !document.hidden
      && document.visibilityState !== "hidden"
      && !calicoEl?.classList?.contains?.("is-parked")
      && !isMainOverlayBlocked();
    const liveVisibleAtBottom = !!(
      liveVisibleMain
      && atBottom
      && !suppressAutoBottom
      && !holdRestore
      && !activeJumping
      && scroller && scroller.clientHeight > 0
      && !shouldApplyUnreadAnchor
      && !updateReloadPassiveReadPaused
      && !skippedUnreadReturn
      && !pendingUnreadAnchorOnVisible
      && !ScrollController.isUnreadInitialAnchor()
    );
    return { liveVisibleMain, liveVisibleAtBottom };
  }

  function isLiveUnreadInsertVisibleOrAbove(scroller, box, entryId) {
    if (!scroller || !box || !entryId || scroller.clientHeight <= 0) return false;
    if (typeof scroller.getBoundingClientRect !== "function") return false;
    const rowEl = findUnreadRowEl(box, entryId);
    if (!rowEl || typeof rowEl.getBoundingClientRect !== "function") return false;
    const sr = scroller.getBoundingClientRect();
    const er = rowEl.getBoundingClientRect();
    if (!sr || !er || sr.bottom <= sr.top) return false;
    return er.top < sr.bottom - 2;
  }

  function syncSuperUnreadAndThreads(allEntries, knownEntries, isEmptyChat, {
    shouldApplyUnreadAnchor,
    atBottom,
    liveVisibleMain = false,
    liveVisibleAtBottom = false,
    newExternalArrivals = 0,
    scroller = null,
    box = null,
  }) {
    let curThreadInfo = { threads: new Map(), allThreads: new Map(), msgToRoot: new Map(), allMsgToRoot: new Map() };
    let knownThreadInfo = curThreadInfo;
    if (!isEmptyChat) {
      const liveEntries = liveChatEntries();
      const prevCurN = entryIdNum(readCursorId), prevMarkN = entryIdNum(sessionUnreadMarkerId);
      const prevMarkerStale = !sessionUnreadMarkerId || (prevCurN > 0 && prevMarkN <= prevCurN);
      if (liveVisibleAtBottom && !isWindowUnfocused() && newExternalArrivals > 0
        && prevMarkerStale && (!hydratedFromCache || liveSuperSynced)) {
        const latestLiveId = latestPersistedEntryId(liveEntries);
        if (latestLiveId && entryIdNum(latestLiveId) > prevCurN) {
          commitChatRead(latestLiveId, { immediate: false, timelineOnly: true, skipThreadsRender: true });
        }
      }
      const unreadNow = computeUnreadInfo(liveEntries, readCursorId);
      const dockFirstId = shouldDockUnread(unreadNow) ? unreadNow.firstUnreadId : "";
      const curN = entryIdNum(readCursorId), markN = entryIdNum(sessionUnreadMarkerId);
      const markerStale = !sessionUnreadMarkerId || (curN > 0 && markN <= curN);
      if (shouldApplyUnreadAnchor) {
        sessionUnreadMarkerId = resolveInitialUnreadMarker(dockFirstId, liveEntries);
      } else if (!sessionUnreadMarkerId && preservedUpdateUnreadMarkerId && liveEntries.some((e) => e?.id === preservedUpdateUnreadMarkerId)) {
        sessionUnreadMarkerId = resolveInitialUnreadMarker(dockFirstId, liveEntries);
      } else if (dockFirstId && markN > 0 && entryIdNum(dockFirstId) < markN) {
        sessionUnreadMarkerId = dockFirstId;
      } else if (markerStale && dockFirstId) {
        const allowAwayOrPreserved = !liveVisibleMain || updateReloadPassiveReadPaused || !!skippedUnreadReturn;
        const allowBelowViewport = liveVisibleMain
          && !liveVisibleAtBottom
          && !atBottom
          && !isCalicoNearBottom(scroller)
          && !isLiveUnreadInsertVisibleOrAbove(scroller, box, dockFirstId);
        if (allowAwayOrPreserved || allowBelowViewport) {
          sessionUnreadMarkerId = dockFirstId;
        }
      }
      curThreadInfo = computeReplyThreads(allEntries);
      knownThreadInfo = knownEntries === allEntries ? curThreadInfo : computeReplyThreads(knownEntries);
      if (activeThreadRoot && !knownThreadInfo.allThreads.has(activeThreadRoot) && activeThreadAnchor) {
        const migrated = knownThreadInfo.allMsgToRoot.get(activeThreadAnchor);
        if (migrated && knownThreadInfo.allThreads.has(migrated)) {
          activeThreadRoot = migrated;
          syncTopicFilterHash(migrated);
        }
      }
    }
    return { curThreadInfo, knownThreadInfo };
  }

  function computeSuperBodyKey({ isEmptyChat, allEntries, msgCtx, curDayStamp, pendList, actionPendIds, pinList, onbActiveNow, routerAuthErr, routerOutageErr, topicFilterKey = "" }) {
    return [
      curLang(),
      isEmptyChat ? "E" : "L",
      topicFilterKey,
      entriesFingerprint(allEntries),
      msgCtx.sig,
      sessionUnreadMarkerId
        ? `${sessionUnreadMarkerId}:${countEntriesFromMarker(allEntries, sessionUnreadMarkerId)}:${computeUnreadInfo(liveChatEntries(), readCursorId).count === 0 ? 1 : 0}`
        : "",
      olderShowRow ? 1 : 0,
      anchorWin ? 1 : 0,
      newerShowRow ? 1 : 0,
      curDayStamp,
      sup.hasPending ? 1 : 0,
      pendList.map((p) => `${p.id}:${pendingKindOf(p)}`).join(","),
      actionPendIds && actionPendIds.size ? [...actionPendIds].sort().join(",") : "",
      pinList.map((p) => p.id).join(","),
      dismissedLocal.size ? [...dismissedLocal].join(",") : "",
      pickedReplyOpts.size ? [...pickedReplyOpts.entries()].map(([k, v]) => `${k}:${v.sending ? 1 : 0}:${v.state || "picked"}:${v.inPlace ? 1 : 0}:${v.text}`).join(",") : "",
      openInlineDecisionId || "",
      openInlineDecisionId ? getInlineCommentQuote(openInlineDecisionId) : "",
      replyTo?.mode === "supplement" ? (replyTo.entry || "") : "",
      inlineDraftDotsFingerprint(),
      clapLocalFingerprint(),
      downvoteLocalFingerprint(),
      pendingChatDeleteSig(),
      delegateDecisionPrefSig(),
      superThreadWorkerFingerprint(),
      pendingAskSig(),
      topicReadsSig(),
      onbActiveNow ? onbBodyPart() : "onb-off",
      routerAuthErr ? `${routerAuthErr.code}:${routerAuthErr.reason || ""}:${routerAuthErr.kind || ""}:${routerAuthErr.login_cmd || ""}:${routerAuthErr.at || ""}` : "",
      routerOutageErr ? `${routerOutageErr.code}:${routerOutageErr.kind || ""}:${routerOutageErr.at || ""}` : "",
      shouldShowMobileNudge() ? 1 : 0,
      morningNudge.status || "",
    ].join("|");
  }

  function indexSuperInPlaceReceipts(allEntries, extraLists = []) {
    const map = new Map();
    const seen = new Set();
    const scan = (list) => {
      if (!Array.isArray(list)) return;
      for (let ii = 0; ii < list.length; ii++) {
        const x = list[ii];
        if (!x || x.role !== "user" || !x.in_place || !x.re?.entry) continue;
        const dedupKey = x.id || x._localId || "";
        if (dedupKey) {
          if (seen.has(dedupKey)) continue;
          seen.add(dedupKey);
        }
        let arr = map.get(x.re.entry);
        if (!arr) { arr = []; map.set(x.re.entry, arr); }
        arr.push(x);
      }
    };
    scan(allEntries);
    for (let i = 0; i < extraLists.length; i++) scan(extraLists[i]);
    for (const arr of map.values()) {
      if (arr.length > 1) {
        arr.sort((a, b) => {
          const d = (entryIdNum(a?.id) || Number.MAX_SAFE_INTEGER) - (entryIdNum(b?.id) || Number.MAX_SAFE_INTEGER);
          if (d !== 0) return d;
          return (a?.at ? (+new Date(a.at) || 0) : 0) - (b?.at ? (+new Date(b.at) || 0) : 0);
        });
      }
    }
    return map;
  }

  function indexInPlaceCalicoReplies(allEntries, ...extraLists) {
    const buckets = new Map();
    const seen = new Set();
    let seq = 0;
    const scan = (list) => {
      if (!Array.isArray(list)) return;
      for (let i = 0; i < list.length; i++) {
        const c = list[i];
        if (!c || c.role !== "calico" || !c.id || isHiddenSuperEntry(c)) continue;
        if (c.tone === "quota-switch" || c.tone === "peer-note") continue;
        if (Array.isArray(c.switch_options) && c.switch_options.length > 0) continue;
        const targetId = typeof c.re?.entry === "string" ? c.re.entry.trim() : "";
        if (!targetId || targetId === c.id || (c.re?.worker && String(c.re.who || "").trim() === String(c.re.worker).trim())) continue;
        if (seen.has(c.id)) continue;
        seen.add(c.id);
        const summary = inPlaceReplySummaryText(c);
        if (!summary) continue;
        let arr = buckets.get(targetId);
        if (!arr) { arr = []; buckets.set(targetId, arr); }
        arr.push({
          id: c.id,
          num: entryIdNum(c.id),
          summary,
          at: c.at || "",
          atMs: c.at ? (+new Date(c.at) || 0) : 0,
          who: typeof c.re?.who === "string" ? c.re.who.trim() : "",
          reText: typeof c.re?.text === "string" ? c.re.text.trim() : "",
          excerpt: !!c.re?.excerpt,
          ord: seq++,
        });
      }
    };
    scan(allEntries);
    for (let i = 0; i < extraLists.length; i++) scan(extraLists[i]);
    const map = new Map();
    for (const [targetId, arr] of buckets.entries()) {
      if (arr.length > 1) {
        arr.sort((a, b) => {
          if (a.num > 0 && b.num > 0 && a.num !== b.num) return a.num - b.num;
          if (a.atMs > 0 && b.atMs > 0 && a.atMs !== b.atMs) return a.atMs - b.atMs;
          return a.ord - b.ord;
        });
      }
      const latest = arr[arr.length - 1];
      map.set(targetId, {
        id: latest.id,
        num: latest.num,
        summary: latest.summary,
        at: latest.at,
        all: arr,
      });
    }
    return map;
  }

  function renderSuperInPlaceReceipts(e, eKey, inPlaceByTarget, threadInfo, knownThreadInfo = threadInfo, inPlaceCalicoReplies = null, nextVisibleId = "", decisionReceiptHtml = "") {
    const list = e?.id ? inPlaceByTarget.get(e.id) : null;
    const decHtml = String(decisionReceiptHtml || "");
    if ((!list || !list.length) && !decHtml) return "";
    let shown = list ? list : [];
    if (shown.length && e.role === "calico" && Array.isArray(e.options) && e.options.length > 0) {
      const localPick = pickedReplyOpts.get(e.id);
      const pickText = (localPick ? (localPick.inPlace ? localPick.text : "") : e.pick?.in_place ? e.pick.text : "").trim();
      const pickNorm = receiptSummaryText(pickText);
      let skipped = false;
      shown = shown.filter((r) => {
        if (!skipped && pickNorm && receiptSummaryText(r.text) === pickNorm) {
          skipped = true;
          return false;
        }
        return true;
      });
    }
    if (!shown.length && !decHtml) return "";
    const lbl = tx("calico.receiptInPlace", "已回复：");
    const groupAria = tx("calico.inPlaceThreadletAria", "就地留评微回执");
    const decCls = decHtml ? " has-decision-receipt" : "";
    if (!shown.length) {
      return `<div class="inplace-receipts${decCls}" role="group" aria-label="${esc(groupAria)}">${decHtml}</div>`;
    }
    const threadletHtml = (r) => {
      const rk = entryKey(r);
      const replyRoot = (rk && (knownThreadInfo?.allMsgToRoot?.get(rk) || threadInfo.allMsgToRoot.get(rk)))
        || knownThreadInfo?.allMsgToRoot?.get(eKey)
        || threadInfo.allMsgToRoot.get(eKey)
        || r.id
        || e.id;
      const full = threadEntryPlainText(r).trim() || plainLine(r.text || "");
      const sum = plainLine(full);
      const exTxt = r.re?.excerpt && r.re?.text ? cleanSelectionQuoteText(r.re.text) : "";
      const exHtml = exTxt ? `<span class="ir-quote">${esc(formatExcerptQuotes(exTxt))}</span>` : "";
      const tipFull = exTxt ? `${formatExcerptQuotes(exTxt)} ${full}` : full;
      const atStr = r.at ? hhmm(r.at) : "";
      const rMs = r.id ? (sup.msg_states?.[r.id] || null) : null;
      const rState = rMs?.state || "";
      const rReason = rMs?.reason || "";
      const rProcCls = rState === "processing"
        ? (rReason === "retrying" ? " is-processing is-retrying" : " is-processing")
        : rState === "queued" ? " is-queued" : "";
      const rStateAttr = (rState === "processing" || rState === "queued")
        ? ` data-msg-state="${esc(rState)}"${rReason ? ` data-msg-reason="${esc(rReason)}"` : ""}`
        : "";
      const justSent = !!(rk && justSentInPlace.has(rk) && !inPlaceAnimSeen.has(rk));
      if (justSent) markInPlaceAnimSeen(rk);
      const sentAttr = justSent ? ' data-just-sent="1"' : "";
      const btnHtml = `<button type="button" class="inplace-receipt${r.pending ? " is-sending" : ""}${rProcCls}"${rStateAttr}${sentAttr} data-open-thread="${esc(replyRoot)}" data-focus-msg="${esc(rk)}" title="${esc(tipFull)}">${ICON_RECEIPT_PAW}<span class="ir-lbl">${esc(lbl)}</span>${exHtml}<span class="ir-val">${esc(sum)}</span>${atStr ? `<span class="ir-time">· ${esc(atStr)}</span>` : ""}<span class="ir-chev" aria-hidden="true">${ICON_RE_CHEV}</span></button>`;
      const rxList = normalizeEntryReactions(r);
      const mineRowHtml = rxList.length > 0
        ? `<div class="inplace-receipt-row has-reaction" data-focus-msg="${esc(rk)}">${btnHtml}${renderReceiptReactionSlotHtml(r.id || rk, rxList, { silentAck: !!r.silent_ack, busy: msgActionInFlight.has("ask:" + (r.id || "")) })}</div>`
        : btnHtml;
      const colReply = r.id ? (inPlaceCalicoReplies?.get?.(r.id) || null) : null;
      // A reply shown right below the host needs no summary.
      const replyRowHtml = colReply && colReply.id !== nextVisibleId ? renderInPlaceCalicoReplyLinkHtml(colReply, rk) : "";
      const mediaHtml = renderInPlaceCommentMediaHtml(r);
      return `<div class="inplace-threadlet${replyRowHtml ? " has-reply" : ""}${mediaHtml ? " has-media" : ""}" data-focus-msg="${esc(rk)}">${mineRowHtml}${mediaHtml}${replyRowHtml}</div>`;
    };
    // Multi-round follow-ups fold inside the same 1px rail: only the latest
    // threadlet stays visible; earlier ones collapse behind one quiet row.
    if (shown.length >= 2 && e.role === "calico") {
      const older = shown.slice(0, -1);
      const latest = shown[shown.length - 1];
      const expanded = !!(e.id && expandedInPlaceFolds.has(e.id));
      const moreLbl = inPlaceFoldLabel(older.length, expanded);
      return `<div class="inplace-receipts${decCls} has-older${expanded ? " is-expanded" : ""}" role="group" aria-label="${esc(groupAria)}">${decHtml}<button type="button" class="ip-more" data-ip-more="${esc(e.id)}" data-ip-count="${older.length}" aria-expanded="${expanded ? "true" : "false"}">${ICON_IP_MORE_CHEV}<span class="ip-more-txt">${esc(moreLbl)}</span></button><div class="ip-older"${expanded ? "" : " inert"}><div class="ip-older-inner">${older.map(threadletHtml).join("")}</div></div>${threadletHtml(latest)}</div>`;
    }
    return `<div class="inplace-receipts${decCls}" role="group" aria-label="${esc(groupAria)}">${decHtml}${shown.map(threadletHtml).join("")}</div>`;
  }
  const expandedInPlaceFolds = new Set();
  const ICON_IP_MORE_CHEV = `<svg class="ip-more-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>`;
  function inPlaceFoldLabel(n, expanded) {
    if (n === 1) {
      return expanded
        ? tx("calico.commentsHideEarlierOne", "收起前 1 条评论")
        : tx("calico.commentsShowEarlierOne", "展开前 1 条评论");
    }
    return expanded
      ? tx("calico.commentsHideEarlier", "收起前 {n} 条评论", { n })
      : tx("calico.commentsShowEarlier", "展开前 {n} 条评论", { n });
  }
  // Toggle the fold directly on the live DOM so the grid-rows transition plays
  // smoothly; the Set keeps later re-renders in the same state.
  function toggleInPlaceFold(btn) {
    const id = btn?.dataset?.ipMore || "";
    const wrap = btn?.closest?.(".inplace-receipts");
    if (!id || !wrap) return false;
    const expanded = !expandedInPlaceFolds.has(id);
    if (expanded) expandedInPlaceFolds.add(id);
    else expandedInPlaceFolds.delete(id);
    wrap.classList?.toggle?.("is-expanded", expanded);
    btn.setAttribute?.("aria-expanded", expanded ? "true" : "false");
    const older = wrap.querySelector?.(":scope > .ip-older");
    if (older) {
      if (expanded) older.removeAttribute?.("inert");
      else older.setAttribute?.("inert", "");
      older.inert = !expanded;
    }
    const txt = btn.querySelector?.(".ip-more-txt");
    if (txt) txt.textContent = inPlaceFoldLabel(Number(btn.dataset?.ipCount) || 0, expanded);
    return true;
  }
  function findWorkerEventBeforeEntry(allEntries, worker, idx) {
    if (!worker) return "";
    for (let j = idx - 1; j >= 0; j--) {
      const p = allEntries[j];
      if (p.role !== "event" || p.ref !== worker || !p.id) continue;
      if (isHiddenSuperEntry(p)) continue;
      return p.id;
    }
    return "";
  }

  function quoteWorkerLabel(q, workerByNameMap) {
    const wn = typeof q?.worker === "string" ? q.worker.trim() : "";
    const who = typeof q?.who === "string" ? q.who.trim() : "";
    if (!wn) return who;
    if (who && who !== wn) return who;
    const w = workerByNameMap?.get?.(wn) || null;
    const wLbl = typeof w?.label === "string" ? w.label.trim() : "";
    return wLbl || who || wn;
  }

  function buildSuperQuoteInfo(q, k, idx, tr, trTh, allEntries, threadInfo, knownThreadInfo, opts = null) {
    const synthesizedTopic = !!opts?.synthesizedTopic;
    const workerByNameMap = opts?.workerByNameMap || null;
    const isExternalQuote = !!(opts?.isUserEntry && !synthesizedTopic && isStructuredExternalQuote(q));
    if (isExternalQuote) {
      return {
        q,
        targetId: "",
        isWorkerQuote: false,
        isExcerpt: false,
        isExternalQuote: true,
        synthesizedTopic: false,
        openRoot: "",
        topicTitle: "",
        totalCount: 0,
        hasExplicitTopic: false,
        workerLabel: "",
        fullTitle: "",
        sig: `ext|${q.who || ""}|${q.text || ""}`,
      };
    }
    const targetId = q.entry || (q.worker ? findWorkerEventBeforeEntry(allEntries, q.worker, idx) : "");
    const tEnt = targetId ? (threadInfo.byId.get(targetId) || knownThreadInfo.byId.get(targetId)) : null;
    const isHumanTarget = !!(targetId && (tEnt?.role === "user" || (tEnt?.role === "calico" && tEnt.pick) || /^(?:你|你选择了|You|You picked)$/.test(String(q.who || "").trim())));
    const isWorkerQuote = !synthesizedTopic && !isHumanTarget && !!(q.worker || threadInfo.workerReportOf?.has(k) || knownThreadInfo.workerReportOf?.has(k) || tEnt?.role === "event");
    const hasNamedTopic = !!(trTh && trTh.topic);
    const openRoot = trTh && (
      (trTh.totalCount >= 2 && (!isWorkerQuote || hasNamedTopic))
      || (!isWorkerQuote && (synthesizedTopic || isTimerQuote(q)) && hasNamedTopic)
    ) ? tr : "";
    const effectiveTargetId = (openRoot && isWorkerQuote && !q.entry) ? "" : targetId;
    const topicTitle = openRoot
      ? (trTh.title || trTh.topic || "").trim()
      : (hasNamedTopic ? (trTh.topic || "").trim() : "");
    const totalCount = openRoot ? trTh.totalCount : 0;
    const hasExplicitTopic = !!(hasNamedTopic && topicTitle);
    const workerLabel = isWorkerQuote ? quoteWorkerLabel(q, workerByNameMap) : "";
    const dispWho = isWorkerQuote ? (workerLabel || (q.who || "").trim()) : quoteWhoLabel(q.who);
    const isExcerpt = !!q.excerpt;
    return {
      q,
      targetId: effectiveTargetId,
      isWorkerQuote,
      isExcerpt,
      isExternalQuote: false,
      synthesizedTopic,
      openRoot,
      topicTitle,
      totalCount,
      hasExplicitTopic,
      workerLabel,
      fullTitle: openRoot ? (trTh.fullTitle || "") : "",
      sig: `${effectiveTargetId}|${openRoot}|${topicTitle}|${totalCount}|${hasExplicitTopic ? 1 : 0}|${isExcerpt ? 1 : 0}|${workerLabel}|${dispWho}|${q.worker || ""}|${q.text || ""}`,
    };
  }

  function analyzeSuperQuote(e, idx, afterTimeSep, st) {
    const {
      allEntries, threadInfo, knownThreadInfo, entryById, renderedVisibleKeys, workerByNameMap,
      prev, prevCalicoInfo, lastUser, sinceUser, lastEvent, lastEventId, lastCalico, sinceCalico, lastTalkRoot,
    } = st;
    const k = entryKey(e);
    const tr = k ? (threadInfo.allMsgToRoot.get(k) || "") : "";
    const trTh = tr ? threadInfo.allThreads.get(tr) : null;
    const knownTr = k && knownThreadInfo !== threadInfo ? (knownThreadInfo.allMsgToRoot.get(k) || "") : "";
    const knownTh = knownTr ? knownThreadInfo.allThreads.get(knownTr) : null;
    const useKnown = !!(knownTh && knownTh.totalCount > (trTh?.totalCount || 0));
    const effectiveTr = useKnown ? knownTr : tr;
    const effectiveTh = useKnown ? knownTh : trTh;
    // Keyed on the stored who: a nickname change must not drop a sticky quote (qSig repaints the shown name).
    const quoteEntrySig = `${e.role || ""}|${e.at || ""}|${e.re?.entry || ""}|${e.re?.worker || ""}|${e.re?.who || ""}|${e.re?.excerpt ? 1 : 0}|${e.re?.text || ""}|${e.topic || ""}`;
    const retainSticky = () => {
      const sticky = k ? stickyRenderedQuotes.get(k) : null;
      if (!sticky || sticky.entrySig !== quoteEntrySig || !sticky.qi) return null;
      const prevQi = sticky.qi;
      if (prevQi.isExternalQuote) return prevQi;
      if ((!prevQi.isWorkerQuote || effectiveTh?.topic) && effectiveTh && (effectiveTh.totalCount >= 2 || (!prevQi.isWorkerQuote && (prevQi.synthesizedTopic || isTimerQuote(prevQi.q)) && effectiveTh.topic))) {
        const nextQi = buildSuperQuoteInfo(prevQi.q, k, idx, effectiveTr, effectiveTh, allEntries, threadInfo, knownThreadInfo, {
          synthesizedTopic: !!prevQi.synthesizedTopic,
          workerByNameMap,
          isUserEntry: e.role === "user",
        });
        recordStickyQuote(k, quoteEntrySig, nextQi);
        return nextQi;
      }
      return prevQi;
    };
    const synthesizeTopicQuote = ({ allowUntaggedMulti = false } = {}) => {
      const eligible = (th) => !!(th && (th.topic || (allowUntaggedMulti && th.totalCount >= 2)));
      const synTh = eligible(effectiveTh) ? effectiveTh
        : eligible(trTh) ? trTh
        : eligible(knownTh) ? knownTh : null;
      const synTr = synTh === knownTh ? knownTr : tr;
      if (!synTh) return null;
      const allowSep = afterTimeSep && e.role !== "user";
      const synTopicKey = normalizeTopicKey(synTh.topic);
      if (e.role === "calico" && synTopicKey) {
        if (!allowSep && st.lastShownTopicKey && st.lastShownTopicKey === synTopicKey) return null;
        return { q: { entry: "", who: "", text: "" }, synTr, synTh };
      }
      const sameTopic = !!(lastTalkRoot && (lastTalkRoot === tr || (synTr && lastTalkRoot === synTr)));
      if (!allowSep && sameTopic) return null;
      let pos = synTh.list.indexOf(e);
      if (pos < 0 && k) pos = synTh.list.findIndex((x) => entryKey(x) === k);
      const hasPriorInTh = pos > 0 || (pos === 0 && !!synTh.missingRoot);
      if (!hasPriorInTh) {
        if (e.role !== "calico" || !synTh.topic || !lastTalkRoot || sameTopic) return null;
      }
      return { q: { entry: "", who: "", text: "" }, synTr, synTh };
    };
    let q = e.re;
    let synthesizedTopic = false;
    let quoteTr = effectiveTr || tr;
    let quoteTh = effectiveTh || trTh;
    if (!q) {
      const syn = synthesizeTopicQuote();
      if (!syn) return retainSticky();
      q = syn.q;
      quoteTr = syn.synTr || quoteTr;
      quoteTh = syn.synTh || quoteTh;
      synthesizedTopic = true;
    } else {
      const qEnt = q.entry ? (entryById.get(q.entry) || threadInfo.byId.get(q.entry) || knownThreadInfo.byId.get(q.entry)) : null;
      // Suppress redundant raw worker-report top quote bars now that worker reports are hidden from main chat,
      // while falling back to a normal topic header when switching topics or after a time separator.
      if (e.role === "calico" && qEnt && workerReportEvent(qEnt)) {
        const syn = synthesizeTopicQuote({ allowUntaggedMulti: true });
        if (!syn) return retainSticky();
        q = syn.q;
        quoteTr = syn.synTr || quoteTr;
        quoteTh = syn.synTh || quoteTh;
        synthesizedTopic = true;
      } else {
        const targetVisible = !!(q.entry && renderedVisibleKeys.has(q.entry));
        const workerTargetVisible = !!(!q.entry && q.worker && q.worker === lastEvent && lastEventId && renderedVisibleKeys.has(lastEventId));
        let suppressQuote = false;
        if (!q.excerpt) {
          if (targetVisible && e.role === "user" && q.entry && ((q.entry === lastCalico && !sinceCalico) || (q.entry === lastUser && !sinceUser))) suppressQuote = true;
          if (!afterTimeSep) {
            if (targetVisible && q.entry && q.entry === lastUser && !sinceUser) suppressQuote = true;
            if (targetVisible && e.role === "calico" && q.entry && q.entry === lastUser && prev === "calico" && prevCalicoInfo?.re?.entry === q.entry) suppressQuote = true;
            if (targetVisible && q.entry && q.entry === lastCalico && !sinceCalico) suppressQuote = true;
            if (targetVisible && q.entry && q.entry === lastEventId) suppressQuote = true;
            if (workerTargetVisible) suppressQuote = true;
          }
        }
        if (suppressQuote) {
          if (e.role === "calico") {
            const syn = synthesizeTopicQuote();
            if (syn) {
              q = syn.q;
              quoteTr = syn.synTr || quoteTr;
              quoteTh = syn.synTh || quoteTh;
              synthesizedTopic = true;
            } else {
              return retainSticky();
            }
          } else {
            return retainSticky();
          }
        }
      }
    }
    const qi = buildSuperQuoteInfo(q, k, idx, quoteTr, quoteTh, allEntries, threadInfo, knownThreadInfo, {
      synthesizedTopic,
      workerByNameMap,
      isUserEntry: e.role === "user",
    });
    if (!qi.openRoot && !qi.targetId && !qi.q?.worker && !qi.hasExplicitTopic && !(qi.q?.who || "").trim() && !plainLine(qi.q?.text || "")) {
      return null;
    }
    if (k) recordStickyQuote(k, quoteEntrySig, qi);
    return qi;
  }

  function quoteAttachmentIconSvg(kind, trailing = false) {
    const body = kind === "image"
      ? '<rect x="2" y="3" width="12" height="10" rx="2"/><circle cx="5.5" cy="6" r="1"/><path d="M2.5 11 6 8l2.5 2.5L10.5 9l3 3"/>'
      : kind === "video"
        ? '<rect x="2" y="3" width="12" height="10" rx="2"/><path d="M6.5 6 10.5 8l-4 2z"/>'
        : '<path d="M10.5 4.5 6 9a1.5 1.5 0 0 0 2 2l5-5a2.8 2.8 0 1 0-4-4L4 7a4 4 0 0 0 5.7 5.7L14 8.5"/>';
    return `<svg class="re-att-ico${trailing ? " is-trailing" : ""}" viewBox="0 0 16 16" aria-hidden="true">${body}</svg>`;
  }
  function formatQuoteSnippet(rawText, targetEnt = null) {
    const raw = plainLine(rawText || "");
    const hadClip = raw.includes("📎");
    let text = raw.replace(/\s*📎\s*/g, " ").replace(/[ \t]{2,}/g, " ").trim();
    let kind = "", label = "";
    if (targetEnt?.role === "user" && typeof parseUserParts === "function") {
      const p = parseUserParts(targetEnt.text || "");
      const imgN = p.imgs.length, vidN = p.videos.length, fileN = p.files.length, total = imgN + vidN + fileN;
      if (total > 0) {
        if (p.bodyRaw && (!text || (text === raw && raw.includes("/")))) text = plainLine(p.bodyRaw);
        else if (!p.bodyRaw && raw.includes("附件")) text = "";
        if (imgN && !vidN && !fileN) { kind = "image"; label = imgN > 1 ? tx("quote.imagesN", "{n} 张图片", { n: imgN }) : tx("quote.image", "图片"); }
        else if (vidN && !imgN && !fileN) { kind = "video"; label = vidN > 1 ? tx("quote.videosN", "{n} 个视频", { n: vidN }) : tx("quote.video", "视频"); }
        else if (fileN === 1 && !imgN && !vidN) {
          kind = "file";
          const b = String(p.files[0] || "").split(/[\\/]/).pop() || "";
          label = b.replace(/^[0-9a-f]{6}-/i, "").trim() || b || tx("quote.attachment", "附件");
        } else { kind = "file"; label = tx("quote.attachmentsN", "{n} 个附件", { n: total }); }
      }
    }
    if (!kind && hadClip) { kind = "file"; label = tx("quote.attachment", "附件"); }
    if (text && kind) {
      const brk = kind === "image" ? tx("quote.imageBracket", "[图片]") : kind === "video" ? tx("quote.videoBracket", "[视频]") : tx("quote.attachBracket", "[附件]");
      return { html: `${esc(text)}${quoteAttachmentIconSvg(kind, true)}`, plain: `${text} ${brk}` };
    }
    if (!text && kind) return { html: `${quoteAttachmentIconSvg(kind)}<span class="re-att-lbl">${esc(label)}</span>`, plain: label };
    return { html: esc(text), plain: text };
  }

  const TIMER_QUOTE_WHO_RE = /^(?:定时|定时巡检|定时任务|timer|scheduled|routine)$/i;
  const TIMER_PROMPT_CMD_RE = /^(?:(?:请|先|帮我|自动|定时|每隔?\s*\d+\s*(?:分钟|小时|天|秒)|每天|每日|每周)\s*)*(?:(?:检查|查看|巡检|排查|执行|运行|拉取|同步|监控|汇总|复核|核查|扫描|轮询|跟进|查询|读取|打开|发送|推送|触发)|(?:please\s+)?(?:check|inspect|run|exec|execute|poll|fetch|sync|watch|monitor|summarize|verify|scan|audit|query|read|open|send|trigger)\b|worker:|calico\s|\/[a-z0-9._-]+\/|--[a-z])/i;
  const TIMER_INTERNAL_NOISE_RE = /\bworker:[a-z0-9._:-]+|\bcalico\s+(?:reply|spawn|status|timer|peek|send|report)\b|--[a-z0-9-]+(?:=\S+)?/gi;
  function isTimerQuote(q) {
    if (!q || q.entry || q.worker || q.excerpt) return false;
    return TIMER_QUOTE_WHO_RE.test(String(q.who || "").trim());
  }
  function clipTimerQuoteLabel(raw, maxUnits = 1800) {
    const cleaned = String(raw || "")
      .replace(TIMER_INTERNAL_NOISE_RE, " ")
      .replace(/\s+/g, " ")
      .replace(/^[\s·•:：\-—–,，、;；]+|[\s·•:：\-—–,，、;；.。!！?？…]+$/g, "")
      .trim();
    if (!cleaned) return "";
    return typeof clipThreadTitle === "function" ? clipThreadTitle(cleaned, maxUnits) : (cleaned.length > 22 ? cleaned.slice(0, 21) + "…" : cleaned);
  }
  function cleanTimerQuotePreview(rawText) {
    const raw = plainLine(rawText || "").trim();
    if (!raw) return "";
    // 1. Prefer an explicit leading bracket title like 【夜间构建批次】 or [Nightly Check].
    const brk = raw.match(/^(?:【([^】\n]{1,60})】|\[([^\]\n]{1,60})\])/);
    if (brk) {
      const inner = clipTimerQuoteLabel(brk[1] || brk[2] || "");
      if (inner && !TIMER_PROMPT_CMD_RE.test(inner) && !TIMER_QUOTE_WHO_RE.test(inner)) return inner;
    }
    // 2. If the prompt starts with a short title before a colon or dash (e.g. "晚间巡检：检查 worker:..."), keep only the title.
    const headSep = raw.match(/^([^\n]{2,26}?)\s*(?:：|:(?=\s|$)|\s+[-—–]\s+)\s*(.+)$/);
    if (headSep) {
      const head = clipTimerQuoteLabel(headSep[1]);
      if (head && !TIMER_PROMPT_CMD_RE.test(head) && !TIMER_QUOTE_WHO_RE.test(head) && !/\bworker:/i.test(head)) {
        return head;
      }
    }
    // 3. Reject raw internal execution/command prompts so they collapse cleanly to the quiet timer tag.
    if (TIMER_PROMPT_CMD_RE.test(raw) || /\bworker:[a-z0-9._:-]+/i.test(raw) || /\bcalico\s+(?:reply|spawn|status|timer|peek|send|report)\b/i.test(raw)) {
      return "";
    }
    // 4. Otherwise extract a crisp first clause, clipped cleanly.
    const clause = raw.split(/[。！？!?\n;；]/)[0] || raw;
    const clipped = clipTimerQuoteLabel(clause, 1800);
    if (!clipped || TIMER_PROMPT_CMD_RE.test(clipped) || TIMER_QUOTE_WHO_RE.test(clipped)) return "";
    return clipped;
  }

  function topicDotTone(raw) {
    const key = normalizeTopicKey(raw);
    if (!key) return "";
    let h = fnvHashStr(2166136261, key) >>> 0;
    h ^= h >>> 16;
    h = Math.imul(h, 0x85ebca6b) >>> 0;
    h ^= h >>> 13;
    h = Math.imul(h, 0xc2b2ae35) >>> 0;
    return String(((h ^ (h >>> 16)) >>> 0) % 6);
  }

  function renderSuperQuoteHtml(qi, e, entryById, threadInfo, knownThreadInfo, opts = null) {
    if (!qi) return "";
    const { q, targetId, isWorkerQuote, isExcerpt, isExternalQuote, synthesizedTopic, openRoot, topicTitle, totalCount, hasExplicitTopic, workerLabel, fullTitle } = qi;
    const isTopicCont = !!opts?.topicCont;
    const eKey = entryKey(e);
    if (isExternalQuote) {
      return renderExternalQuoteHtml(q, eKey ? `main:${eKey}` : "", e?.source_label || e?.via || "");
    }
    const chevTail = `<span class="re-tail" aria-hidden="true">${ICON_RE_CHEV}</span>`;
    const timerOrigin = !synthesizedTopic && isTimerQuote(q);
    if (timerOrigin) {
      const timerTag = tx("calico.timerTag", "定时巡检");
      const timerLabel = cleanTimerQuotePreview(q.text || "");
      const hasTopic = !!(hasExplicitTopic && topicTitle);
      const timerRedundant = !!(hasTopic && timerLabel && isThreadPreviewRedundant(timerLabel, topicTitle, fullTitle));
      const showTopic = hasTopic && !opts?.hideTopicTitle, tipSub = hasTopic ? (timerLabel && !timerRedundant ? timerLabel : timerTag) : timerLabel;
      const subLabel = showTopic ? tipSub : timerLabel;
      const body = showTopic
        ? `<span class="re-topic">${esc(topicTitle)}</span><span class="re-snip">${esc(subLabel)}</span>`
        : (subLabel
          ? `<span class="re-who">${esc(timerTag)}</span><span class="re-snip">${esc(subLabel)}</span>`
          : `<span class="re-who">${esc(timerTag)}</span>`);
      const tip = hasTopic ? `${topicTitle} · ${tipSub}` : (subLabel ? `${timerTag} · ${subLabel}` : timerTag);
      const timerCls = "re is-timer-quote";
      if (openRoot) {
        return `<button type="button" class="${timerCls}" data-open-thread="${esc(openRoot)}" data-focus-msg="${esc(eKey)}" aria-expanded="false" title="${esc(tip)}">${body}${chevTail}</button>`;
      }
      return `<div class="${timerCls}" title="${esc(tip)}">${body}</div>`;
    }
    const targetEnt = targetId
      ? (entryById.get(targetId) || threadInfo.byId.get(targetId) || knownThreadInfo.byId.get(targetId) || null)
      : null;
    const fmtSnip = isExcerpt
      ? { plain: cleanSelectionQuoteText(q.text || ""), html: esc(cleanSelectionQuoteText(q.text || "")) }
      : formatQuoteSnippet(q.text || "", targetEnt);
    const rawSnip = isExcerpt && fmtSnip.plain ? formatExcerptQuotes(fmtSnip.plain) : fmtSnip.plain;
    const rawSnipHtml = isExcerpt && fmtSnip.plain ? esc(formatExcerptQuotes(fmtSnip.plain)) : fmtSnip.html;
    const snip = rawSnip || (isWorkerQuote ? (workerLabel || "") : "");
    const snipHtml = rawSnipHtml || (isWorkerQuote ? esc(workerLabel || "") : "");
    const reCls = isExcerpt ? "re is-excerpt" : "re";
    if (isExcerpt && targetId) {
      const who = isWorkerQuote ? (workerLabel || (q.who || "").trim()) : quoteWhoLabel(q.who);
      const hasTopicBar = !!(hasExplicitTopic && topicTitle);
      if (!hasTopicBar && !who && !rawSnip) return "";
      const hideExcerptTitle = !!(opts?.hideTopicTitle && hasTopicBar && rawSnip);
      const body = hasTopicBar && rawSnip
        ? (hideExcerptTitle
          ? `<span class="re-snip">${rawSnipHtml}</span>`
          : `<span class="re-topic">${esc(topicTitle)}</span><span class="re-snip">${rawSnipHtml}</span>`)
        : (who && rawSnip
          ? `<span class="re-who">${esc(who)}</span><span class="re-snip">${rawSnipHtml}</span>`
          : (rawSnip
            ? `<span class="re-snip">${rawSnipHtml}</span>`
            : `<span class="re-who">${esc(who || topicTitle)}</span>`));
      const tip = hasTopicBar && rawSnip ? `${topicTitle} · ${rawSnip}` : (rawSnip || who || topicTitle);
      return `<a class="${reCls}" href="#" data-goto="${esc(targetId)}" title="${esc(tip)}">${body}${chevTail}</a>`;
    }
    if (openRoot) {
      const title = topicTitle || quoteWhoLabel(q.who);
      if (!title && !snip) return "";
      const redundant = !isExcerpt && !!(title && snip && (
        isThreadPreviewRedundant(snip, title, fullTitle) ||
        (!hasExplicitTopic && normalizeThreadCompareText(snip).startsWith(normalizeThreadCompareText(title)))
      ));
      const hideTitle = !!(opts?.hideTopicTitle && snip);
      const showBoth = !!(title && snip && !redundant && !hideTitle);
      const isPureTopicBar = !!(synthesizedTopic && !showBoth && !snip && title);
      const isTopicPill = !!(opts?.topicPill && showBoth && hasExplicitTopic && !isExcerpt && !isWorkerQuote);
      const topicTone = (isPureTopicBar && !isTopicCont) || isTopicPill ? topicDotTone(topicTitle || title) : "";
      const toneAttr = topicTone ? ` data-topic-tone="${topicTone}"` : "";
      const topicMark = (isPureTopicBar && !isTopicCont) || isTopicPill ? `<span class="re-topic-dot" aria-hidden="true"></span>` : "";
      const body = isTopicPill
        ? `<span class="re-topic-pill">${topicMark}<span class="re-topic">${esc(title)}</span></span><span class="re-snip">${snipHtml}</span>`
        : showBoth
          ? `<span class="re-topic">${esc(title)}</span><span class="re-snip">${snipHtml}</span>`
          : hideTitle
            ? `<span class="re-snip">${snipHtml}</span>`
            : `${topicMark}<span class="re-topic">${snip ? snipHtml : esc(title)}</span>`;
      const tip = (showBoth || (hideTitle && title)) ? `${title} · ${snip}` : (snip || title);
      const gotoAttr = targetId ? ` data-goto="${esc(targetId)}"` : "";
      const topicBarCls = isTopicPill
        ? " is-topic-bar is-topic-with-quote"
        : (isPureTopicBar ? (isTopicCont ? " is-topic-bar is-topic-cont" : " is-topic-bar") : "");
      return `<button type="button" class="${reCls}${topicBarCls}"${toneAttr} data-open-thread="${esc(openRoot)}" data-focus-msg="${esc(eKey)}"${gotoAttr} aria-expanded="false" title="${esc(tip)}">${body}${chevTail}</button>`;
    }
    const who = isWorkerQuote ? (workerLabel || (q.who || "").trim()) : quoteWhoLabel(q.who);
    const hasTopicBar = !!(hasExplicitTopic && topicTitle);
    if (!hasTopicBar && !who && !rawSnip) return "";
    const topicRedundant = !isExcerpt && !!(hasTopicBar && snip && isThreadPreviewRedundant(snip, topicTitle, fullTitle));
    const hideLinkTitle = !!(opts?.hideTopicTitle && hasTopicBar && snip);
    const showTopicBoth = !!(hasTopicBar && snip && !topicRedundant && !hideLinkTitle);
    const isLinkTopicPill = !!(opts?.topicPill && showTopicBoth && !isExcerpt && !isWorkerQuote);
    const linkTone = isLinkTopicPill ? topicDotTone(topicTitle) : "";
    const linkToneAttr = linkTone ? ` data-topic-tone="${linkTone}"` : "";
    const linkTopicBarCls = isLinkTopicPill ? " is-topic-bar is-topic-with-quote" : "";
    const body = isLinkTopicPill
      ? `<span class="re-topic-pill"><span class="re-topic-dot" aria-hidden="true"></span><span class="re-topic">${esc(topicTitle)}</span></span><span class="re-snip">${snipHtml}</span>`
      : showTopicBoth
        ? `<span class="re-topic">${esc(topicTitle)}</span><span class="re-snip">${snipHtml}</span>`
        : hideLinkTitle
          ? `<span class="re-snip">${snipHtml}</span>`
          : hasTopicBar
            ? `<span class="re-topic">${esc(topicTitle)}</span>`
            : (who && rawSnip
              ? `<span class="re-who">${esc(who)}</span><span class="re-snip">${rawSnipHtml}</span>`
              : (who
                ? `<span class="re-who">${esc(who)}</span>`
                : `<span class="re-snip">${rawSnipHtml}</span>`));
    const tip = (showTopicBoth || hideLinkTitle) ? `${topicTitle} · ${snip}` : (hasTopicBar ? topicTitle : (rawSnip || who));
    if (targetId) {
      if (targetEnt && isHiddenSuperEntry(targetEnt)) {
        const wName = q.worker || (targetEnt.ref && targetEnt.ref !== ROUTER && !isPeerEventRef(targetEnt.ref) ? targetEnt.ref : "");
        if (wName) {
          return `<a class="${reCls}${linkTopicBarCls}"${linkToneAttr} href="#/w/${encodeURIComponent(wName)}" data-open-worker="${esc(wName)}" title="${esc(tip)}">${body}${chevTail}</a>`;
        }
      }
      return `<a class="${reCls}${linkTopicBarCls}"${linkToneAttr} href="#" data-goto="${esc(targetId)}" title="${esc(tip)}">${body}${chevTail}</a>`;
    }
    if (q.worker) {
      return `<a class="${reCls}${linkTopicBarCls}"${linkToneAttr} href="#/w/${encodeURIComponent(q.worker)}" data-open-worker="${esc(q.worker)}" data-goto-worker="${esc(q.worker)}" data-before="${esc(e.id || "")}" title="${esc(tip)}">${body}${chevTail}</a>`;
    }
    return `<div class="${reCls}${linkTopicBarCls}"${linkToneAttr} title="${esc(tip)}">${body}</div>`;
  }

  function buildSuperUserItem(e, eKey, at, eRoot, qi, st, hideTopicTitle = false) {
    // qi may be a sticky reuse; the shown author is resolved per render.
    const qSig = qi ? `${qi.sig}|${quoteWhoLabel(qi.q?.who)}${hideTopicTitle ? "|ht:1" : ""}` : "";
    const srcSig = `${e.source_label || ""}\x1f${e.source_url || ""}\x1f${e.source_handoff ? 1 : 0}`;
    const inPlaceHtml = renderSuperInPlaceReceipts(e, eKey, st.inPlaceByTarget, st.threadInfo, st.knownThreadInfo, st.inPlaceCalicoReplies, st.nextVisibleId);
    const vidVerSig = VIDEO_EXT.test(e.text || "") ? `|vf:${failedMediaVideosVer}` : "";
    const isPinned = !!(e.id && st.pinIds.has(e.id));
    const ms = resolveEntryMicroState(e, st.msgCtx);
    const msSig = msgStateSlotSig(ms);
    const isSilentAck = ms?.kind === "silent_ack";
    const hasReaction = !!(ms && (ms.kind === "reaction" || (ms.kind === "silent_ack" && Array.isArray(ms.reactions) && ms.reactions.some((r) => !r.implicitSilentAck))));
    const isMsgState = !!ms && ms.kind !== "silent_ack" && ms.kind !== "reaction";
    let replyJump = (!ms || ms.kind === "reaction") && e.id && st.crossFloorReplies ? (st.crossFloorReplies.get(e.id) || null) : null;
    if (replyJump) {
      const infos = [st.knownThreadInfo, st.threadInfo], jr = infos.map((i) => i?.allMsgToRoot.get(replyJump.replyId)).find(Boolean) || eRoot;
      const jTh = jr && infos.map((i) => i?.allThreads.get(jr)).find(Boolean), jTp = st.topicByRoot.get(jr);
      if (jTh && !jTp?.closed && isTopicVisuallyUnread(jTh, jTp)) replyJump = { ...replyJump, unread: true };
    }
    const rjSig = replyJumpSig(replyJump);
    const cmtQuote = e.id ? getInlineCommentQuote(e.id) : "";
    const cmtHasBody = !!(e.id && (getInlineDraft(e.id).trim() || getInlineFiles(e.id).length));
    const cmtOpen = !!(e.id && !narrow() && openInlineDecisionId === e.id && (cmtQuote || cmtHasBody));
    const cmt = cmtOpen ? { open: true, hasDraft: false } : null;
    const cmtSig = cmtOpen ? `1|${cmtQuote}|${curLang()}` : "";
    const renderCmt = () => (cmtOpen ? renderInlineCommentFormHtml(e.id) : "");
    const msgSig = `u:${curLang()}:${srcSig}${vidVerSig}|${e.text || ""}`;
    const sig = `u|${e.id || ""}|${at}|${isPinned ? 1 : 0}|ms:${msSig}|rj:${rjSig}|ip:${inPlaceHtml}|cm:${cmtSig}|${eRoot}|${st.curDayStamp}|q:${qSig}|${msgSig}`;
    const renderQuote = () => renderSuperQuoteHtml(qi, e, st.entryById, st.threadInfo, st.knownThreadInfo, { hideTopicTitle });
    const renderFoot = () => mineActs(e, at, isPinned, eRoot);
    return {
      key: eKey,
      role: "user",
      sig,
      msgSig,
      quoteSig: qSig,
      hasQuote: !!qi,
      renderQuote,
      inPlaceHtml,
      cmt,
      cmtSig,
      renderCmt,
      canPromoteInPlace: true,
      entryId: e.id || "",
      pinned: isPinned,
      silentAck: isSilentAck,
      hasReaction,
      msgState: ms,
      replyJump,
      rootId: eRoot,
      at,
      renderFoot,
      render: () => {
        const pinBadge = isPinned ? renderPinEyebrowHtml(true) : "";
        const srcBadgeHtml = renderSourceBadgeHtml(e);
        const rootAttr = eRoot ? ` data-thread-root="${esc(eRoot)}"` : "";
        const parts = parseUserParts(e.text);
        const quoteHtml = renderQuote();
        const mediaHtml = renderUserAttachments(parts);
        const idTitleAttrs = `data-id="${esc(e.id)}"${at ? ` title="${esc(fullTime(at))}"` : ""}`;
        const quoteCls = quoteHtml ? " has-quote" : "";
        const pinCls = isPinned ? " is-pinned" : "";
        const ackCls = isSilentAck ? " has-silent-ack" : "";
        const reactCls = hasReaction ? " has-reaction" : "";
        const msCls = isMsgState ? " has-msg-state" : "";
        const hasReplyJump = !!(replyJump && replyJump.replyId);
        const cornerMs = hasReplyJump ? null : ms;
        const cornerPawHtml = cornerMs ? renderUserLeftPawSlotHtml(cornerMs, { entering: (isSilentAck || hasReaction) && isSilentAckEntering(e.id || "") }) : "";
        const belowBarHtml = ms ? renderUserBelowStateBarHtml(ms) : "";
        const replyRowHtml = hasReplyJump ? renderUserReplyRowHtml(replyJump, ms, { entering: hasReaction && isSilentAckEntering(e.id || "") }) : "";
        const cmtHtml = renderCmt();
        if (mediaHtml && !parts.hasBubbleContent) {
          return `<div class="mine is-media-only${quoteCls}${pinCls}${ackCls}${reactCls}${msCls}"${rootAttr}>${pinBadge}${srcBadgeHtml}${quoteHtml}<div class="mine-bubble-row"><div class="msg user is-media-only" ${idTitleAttrs}>${mediaHtml}</div>${cornerPawHtml}</div>${belowBarHtml}${replyRowHtml}${inPlaceHtml}${renderFoot()}${cmtHtml}</div>`;
        }
        if (!mediaHtml && !parts.hasBubbleContent && qi?.isExternalQuote) {
          return `<div class="mine is-quote-only${quoteCls}${pinCls}${ackCls}${reactCls}${msCls}"${rootAttr}>${pinBadge}${srcBadgeHtml}${quoteHtml}<div class="mine-bubble-row"><div class="msg user is-quote-only" ${idTitleAttrs}>${esc(tx("quote.onlyPlaceholder", "引用了以上消息"))}</div>${cornerPawHtml}</div>${belowBarHtml}${replyRowHtml}${inPlaceHtml}${renderFoot()}${cmtHtml}</div>`;
        }
        return `<div class="mine${mediaHtml ? " has-media" : ""}${quoteCls}${pinCls}${ackCls}${reactCls}${msCls}"${rootAttr}>${pinBadge}${srcBadgeHtml}${quoteHtml}${mediaHtml}<div class="mine-bubble-row">${renderUserMsgBubbleHtml(parts, idTitleAttrs, e.id || eKey)}${cornerPawHtml}</div>${belowBarHtml}${replyRowHtml}${inPlaceHtml}${renderFoot()}${cmtHtml}</div>`;
      },
    };
  }

  function resolveSuperSpawnDispatchInfo(e, at, workerByNameMap) {
    const isWorkerCandidate = !!e?.ref && e.ref !== ROUTER && !String(e.ref).startsWith("h:") && !isPeerRef(e.ref) && !String(e.ref).includes(":") && !String(e.ref).includes("/");
    const past = isWorkerCandidate ? workerHist(e.ref, e.at) : null;
    const pane = isWorkerCandidate && !past ? paneOf(e.ref) : null;
    const fallbackPast = isWorkerCandidate && !past && !pane ? (getHistIndex().byName.get(e.ref)?.[0]?.h || null) : null;
    const resolvedPast = past || fallbackPast;
    const knownWorker = isWorkerCandidate ? (workerByNameMap?.get(e.ref) || null) : null;
    const canOpenWorker = !!isWorkerCandidate;
    const evHref = resolvedPast ? `#/h/${encodeURIComponent(resolvedPast.id)}`
      : pane ? `#/p/${encodeURIComponent(pane)}`
      : canOpenWorker ? `#/w/${encodeURIComponent(e.ref)}` : "";
    const evTitle = (resolvedPast || canOpenWorker) ? tx("calico.evFullRecord", "看它的完整记录") : "";
    const evTagName = evHref ? "a" : "div";
    const whenStr = hhmm(at || e.at);
    const w = knownWorker;
    const liveA = pane ? find(pane) : null;
    const wSt = w ? workerStatus(w) : "";
    const busyW = w && workerBusy(w);
    const stuck = w && !w.ended && wSt === "blocked";
    const erroredW = w && !w.ended && wSt === "error";
    const retryingW = w && !w.ended && wSt === "retrying";
    const endedErr = !!(w && w.ended && (w.status === "error" || w.status === "failed"));
    const endedStopped = !!(!erroredW && !endedErr && ((w && w.ended && isWorkerAborted(w, resolvedPast)) || (!w && !pane && isWorkerAborted(null, resolvedPast))));
    const spawnAgeMs = e.at ? (Date.now() - (+new Date(e.at) || 0)) : Infinity;
    const justSpawned = Number.isFinite(spawnAgeMs) && spawnAgeMs >= -5000 && spawnAgeMs < 15000;
    const liveStarting = !!(
      (!w && justSpawned && !past) ||
      (w && !w.ended && (wSt === "unknown" || wSt === "shell" || wSt === "" || (justSpawned && wSt !== "done" && wSt !== "gone")))
    );
    const dState = retryingW ? "retrying" : busyW && wSt === "waiting" ? "waiting" : busyW ? "running"
      : stuck ? "blocked" : (erroredW || endedErr) ? "error" : liveStarting ? "running" : endedStopped ? "stopped" : "done";
    const stop = stopKind(dState, liveA, w);
    const dlIndHtml = (dState === "running" || dState === "retrying")
      ? `<span class="dl-spin${dState === "retrying" ? " is-attn" : ""}" aria-hidden="true"></span>`
      : dState === "waiting" ? `<span class="dot waiting" aria-hidden="true"></span>`
      : `<span class="dl-dot${stop === "router" ? "" : stop === "quota" ? " is-danger" : dState === "blocked" ? " is-attn" : dState === "error" ? " is-danger" : dState === "stopped" ? " is-stopped" : " is-done"}" aria-hidden="true"></span>`;
    const dlStateText = dState === "running" ? tx("dispatch.running", "进行中")
      : dState === "waiting" ? STATUS_LABEL.waiting
      : dState === "retrying" ? tx("dispatch.retrying", "重试中")
      : dState === "blocked" ? blockedWorkerLabel(liveA, tx("dispatch.blocked", "等你确认"), w)
      : dState === "error" ? stopKindLabel(stop) || tx("dispatch.error", "出错")
      : dState === "stopped" ? tx("dispatch.stopped", "已中止")
      : tx("dispatch.done", "已完成");
    const dlStateCls = dState === "running" || stop === "router" ? " is-running"
      : stop === "quota" ? " is-danger"
      : (dState === "blocked" || dState === "retrying") ? " is-attn"
      : dState === "error" ? " is-danger"
      : dState === "stopped" ? " is-stopped"
      : "";
    const rawLbl = (w?.label || "").trim()
      || (past?.label || "").trim()
      || (liveA ? agentLabelOf(liveA) : "")
      || (e.ref || "").trim();
    let dlLabel = rawLbl;
    if (!dlLabel) {
      const mSp = /^(?:派出|续上)\s+([^\s（(：:]+)/.exec(String(e.text || "").trim());
      dlLabel = mSp ? mSp[1] : locEv(e.text);
    }
    const intentTip = w?.task ? extractCleanIntent(w.task, dlLabel) : "";
    const dispBadge = renderEngineModelBadge({
      kind: w?.kind || liveA?.kind || past?.kind || "",
      run: resolveWorkerRunTuple(liveA, w, past),
      machine: liveA?.machine ?? w?.machine ?? past?.machine ?? "",
    });
    const tipParts = [
      e.ref && dlLabel !== e.ref ? `${dlLabel} (${e.ref})` : dlLabel,
      dispBadge.tip || (w?.kind ? engineDisplayName(w.kind) : ""),
      intentTip,
      whenStr,
    ].filter(Boolean);
    const dlTitle = tipParts.join(" · ") || evTitle;
    const msgSig = `sp|${curLang()}|${e.id || ""}|${e.ref || ""}|${evTagName}|${dlLabel}`;
    const sig = `${msgSig}|${evHref}|${dlTitle}|${dState}|${dlStateText}`;
    return {
      id: e.id || "",
      ref: e.ref || "",
      evHref,
      evTagName,
      dState,
      dlIndHtml,
      dlLabel,
      dlStateText,
      dlStateCls,
      dlTitle,
      msgSig,
      sig,
    };
  }

  function resolveAttachedWorkerInfos(spawnEntries, workerByNameMap) {
    if (!Array.isArray(spawnEntries) || !spawnEntries.length) return [];
    const out = [];
    for (let i = 0; i < spawnEntries.length; i++) {
      const sp = spawnEntries[i];
      if (!sp) continue;
      out.push(resolveSuperSpawnDispatchInfo(sp, +new Date(sp.at) || 0, workerByNameMap));
    }
    return out;
  }

  function renderAttachedWorkersHtml(workers) {
    if (!Array.isArray(workers) || !workers.length) return "";
    const groupLbl = tx("dispatch.attachedGroup", "关联任务");
    const rows = workers.map((w) => {
      const cls = `msg-worker-row state-${w.dState}`;
      const idAttr = w.id ? ` data-id="${esc(w.id)}"` : "";
      const refAttr = w.ref ? ` data-ref="${esc(w.ref)}"` : "";
      const openAttr = w.ref && w.evTagName === "a" ? ` data-open-worker="${esc(w.ref)}"` : "";
      const titleAttr = w.dlTitle ? ` title="${esc(w.dlTitle)}"` : "";
      const openTag = w.evTagName === "a"
        ? `a href="${w.evHref}"${titleAttr}`
        : `div${titleAttr}`;
      const chev = w.evHref
        ? `<svg class="dl-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.75L10.25 8 6 12.25"/></svg>`
        : "";
      return `<${openTag} class="${cls}"${idAttr}${refAttr}${openAttr}><span class="wk-ind" aria-hidden="true">${w.dlIndHtml}</span><span class="dl-label">${esc(w.dlLabel)}</span><span class="dl-sep" aria-hidden="true">·</span><span class="dl-state${w.dlStateCls}">${esc(w.dlStateText)}</span>${chev}</${w.evTagName}>`;
    }).join("");
    return `<div class="msg-workers" role="group" aria-label="${esc(groupLbl)}">${rows}</div>`;
  }

  function latestSpawnKeyByRef(entries) {
    const out = new Map();
    if (!Array.isArray(entries) || !entries.length) return out;
    for (let i = 0; i < entries.length; i++) {
      const e = entries[i];
      if (!e || e.role !== "event" || e.tone !== "spawn" || isHiddenSuperEntry(e)) continue;
      const ref = String(e.ref || "").trim();
      if (!ref) continue;
      out.set(ref, entryKey(e) || e);
    }
    return out;
  }

  function computeSuperAttachedSpawns(allEntries, threadInfo, workerByNameMap, latestSpawns) {
    const byCalicoKey = new Map();
    const attachedSpawnKeys = new Set();
    if (!Array.isArray(allEntries) || !allEntries.length) {
      return { byCalicoKey, attachedSpawnKeys };
    }
    const latestByRef = latestSpawns || latestSpawnKeyByRef(allEntries);
    const ATTACH_MAX_GAP_MS = 60 * 1000;
    const entryById = new Map();
    if (threadInfo?.byId) {
      for (const [k, v] of threadInfo.byId.entries()) entryById.set(k, v);
    }
    for (let i = 0; i < allEntries.length; i++) {
      const x = allEntries[i];
      if (x?.id && !entryById.has(x.id)) entryById.set(x.id, x);
    }
    const spawnTopicKey = (sp, wRec) => {
      const direct = normalizeTopicKey(sp?.topic);
      if (direct) return direct;
      const wt = normalizeTopicKey(wRec?.topic);
      if (wt) return wt;
      const origId = typeof wRec?.origin_entry === "string" ? wRec.origin_entry.trim() : "";
      if (origId) {
        const origEnt = entryById.get(origId);
        if (origEnt) {
          const ot = effectiveEntryTopic(origEnt, allEntries, entryById);
          if (ot) return ot;
        }
      }
      return "";
    };
    const calicoTopicKey = (c, cKey) => {
      const direct = effectiveEntryTopic(c, allEntries, entryById);
      if (direct) return direct;
      if (cKey && threadInfo?.allMsgToRoot && threadInfo?.allThreads) {
        const root = threadInfo.allMsgToRoot.get(cKey);
        const th = root ? threadInfo.allThreads.get(root) : null;
        if (th?.topicKey) return th.topicKey;
      }
      return "";
    };
    const isEligibleCalicoHost = (c) => !!(
      c && c.role === "calico" && !isHiddenSuperEntry(c)
      && c.tone !== "quota-switch" && c.tone !== "peer-note"
    );
    const isWorkerReportOrDoneFor = (ej, wName) => !!(
      ej && ej.role === "event" && wName && ej.ref === wName && ej.tone !== "spawn"
      && (workerReportEvent(ej) || ej.tone === "done")
    );
    const isCalicoQuotingWorkerReport = (c, cKey, wName) => {
      if (!c || !wName) return false;
      if (c.re?.worker === wName) return true;
      if (cKey && threadInfo?.workerReportOf?.get(cKey) === wName) return true;
      if (c.re?.entry) {
        const qEnt = entryById.get(c.re.entry);
        if (qEnt && isWorkerReportOrDoneFor(qEnt, wName)) return true;
      }
      return false;
    };

    for (let i = 0; i < allEntries.length; i++) {
      const sp = allEntries[i];
      if (!sp || sp.role !== "event" || sp.tone !== "spawn" || isHiddenSuperEntry(sp)) continue;
      const spKey = entryKey(sp) || ("__idx:" + i);
      const spAt = +new Date(sp.at) || 0;
      const spRef = String(sp.ref || "").trim();
      if (spRef && latestByRef.get(spRef) !== (entryKey(sp) || sp)) continue;
      const wRec = spRef ? (workerByNameMap?.get(spRef) || null) : null;
      const wOrigin = typeof wRec?.origin_entry === "string" ? wRec.origin_entry.trim() : "";
      const wOriginRoot = wOrigin && threadInfo?.allMsgToRoot ? (threadInfo.allMsgToRoot.get(wOrigin) || "") : "";
      const spTopic = spawnTopicKey(sp, wRec);
      const spThread = String(sp.thread || "").trim();

      const checkCandidate = (c, dir) => {
        if (!isEligibleCalicoHost(c)) return null;
        const cThread = String(c.thread || "").trim();
        if (spThread && cThread && spThread !== cThread) return null;
        const cAt = +new Date(c.at) || 0;
        if (spAt && cAt && Math.abs(cAt - spAt) > ATTACH_MAX_GAP_MS) return null;
        const cKey = entryKey(c);
        if (!cKey) return null;
        const cRoot = threadInfo?.allMsgToRoot ? (threadInfo.allMsgToRoot.get(cKey) || "") : "";
        const sameOriginDirect = !!(wOrigin && (c.id === wOrigin || c.re?.entry === wOrigin));
        const sameOriginRoot = !!(wOriginRoot && cRoot && wOriginRoot === cRoot);
        const conflictOriginRoot = !!(wOriginRoot && cRoot && wOriginRoot !== cRoot);
        if (conflictOriginRoot) return null;
        const cTopic = calicoTopicKey(c, cKey);
        if (spTopic && cTopic) {
          if (spTopic !== cTopic) return null;
        } else if (spTopic || cTopic) {
          if (!sameOriginDirect && !sameOriginRoot) return null;
        }
        if (dir < 0) {
          if (c.pick) {
            const pkAt = +new Date(c.pick.at) || 0;
            if ((pkAt && spAt && pkAt <= spAt) || (wOrigin && c.id && c.id === wOrigin)) return null;
          }
        } else {
          if (spRef && isCalicoQuotingWorkerReport(c, cKey, spRef)) return null;
        }
        return {
          key: cKey,
          dt: (spAt && cAt) ? Math.abs(cAt - spAt) : 0,
          hasTime: !!(spAt && cAt),
          origHit: sameOriginDirect || sameOriginRoot,
        };
      };

      const scan = (dir) => {
        for (let j = i + dir; j >= 0 && j < allEntries.length; j += dir) {
          const ej = allEntries[j];
          if (!ej) continue;
          const ejAt = +new Date(ej.at) || 0;
          if (spAt && ejAt && Math.abs(ejAt - spAt) > ATTACH_MAX_GAP_MS) break;
          if (ej.role === "user") break;
          if (ej.role === "event") {
            if (dir > 0 && spRef && isWorkerReportOrDoneFor(ej, spRef)) break;
            if (isHiddenSuperEntry(ej)) continue;
            if (ej.tone === "spawn") continue;
            break;
          }
          if (ej.role === "calico") {
            if (isHiddenSuperEntry(ej)) continue;
            return checkCandidate(ej, dir);
          }
        }
        return null;
      };

      const prevCand = scan(-1);
      const nextCand = scan(1);
      let chosen = null;
      if (prevCand && nextCand) {
        if (prevCand.origHit !== nextCand.origHit) {
          chosen = prevCand.origHit ? prevCand : nextCand;
        } else if (prevCand.hasTime && nextCand.hasTime) {
          chosen = nextCand.dt <= prevCand.dt ? nextCand : prevCand;
        } else {
          chosen = nextCand;
        }
      } else {
        chosen = nextCand || prevCand;
      }
      if (chosen && chosen.key) {
        let list = byCalicoKey.get(chosen.key);
        if (!list) { list = []; byCalicoKey.set(chosen.key, list); }
        list.push(sp);
        attachedSpawnKeys.add(spKey);
        if (sp.id) attachedSpawnKeys.add(sp.id);
      }
    }
    return { byCalicoKey, attachedSpawnKeys };
  }

  function buildSuperCalicoItem(e, ei, eKey, at, eRoot, cont, hasDecisionCard, qi, st, rhythm = null) {
    const { entryById, allEntries, actionPendIds, pinIds, inPlaceByTarget, threadInfo, knownThreadInfo, curDayStamp, msgCtx, attachedSpawnsByCalico, workerByNameMap } = st;
    const sameTopic = !!rhythm?.sameTopic;
    const topicSwitch = !!rhythm?.topicSwitch;
    const topicCont = !!rhythm?.topicCont;
    const topicPill = !!rhythm?.topicPill;
    const hideTopicTitle = !!rhythm?.hideTopicTitle;
    // qi may be a sticky reuse; the shown author is resolved per render.
    const qBase = qi ? `${qi.sig}|${quoteWhoLabel(qi.q?.who)}` : "";
    const qSig = qi ? (topicCont ? `${qBase}|tc:1` : (topicPill ? `${qBase}|tp:1` : (hideTopicTitle ? `${qBase}|ht:1` : qBase))) : "";
    const srcSig = `${e.source_label || ""}\x1f${e.source_url || ""}\x1f${e.source_handoff ? 1 : 0}`;
    const copyOpenTarget = resolveCopyOpenTarget(e, entryById);
    const copyOpenUrl = copyOpenTarget ? copyOpenTarget.url : "";
    const copyOpenHandoff = !!(copyOpenTarget && copyOpenTarget.handoff);
    const copyOpenUsed = !!(copyOpenTarget && isCopyOpenUsed(e.id));
    const hasCoCheck = !!(copyOpenTarget && isPureCheckEntry(e));
    const actsCopyOpenTarget = hasCoCheck ? null : copyOpenTarget;
    const inPlaceReplies = e?.id ? (inPlaceByTarget.get(e.id) || null) : null;
    const optsArg = hasCoCheck
      ? { copyOpenTarget, msgCtx, inPlaceReplies, inPlaceCalicoReplies: st.inPlaceCalicoReplies, nextVisibleId: st.nextVisibleId }
      : { msgCtx, inPlaceReplies, inPlaceCalicoReplies: st.inPlaceCalicoReplies, nextVisibleId: st.nextVisibleId };
    const rawOptsSig = hasDecisionCard ? replyOptsSig(e, ei, allEntries, actionPendIds, optsArg) : "";
    const isSettledReceipt = String(rawOptsSig || "").startsWith("rec|");
    const isPendingDec = String(rawOptsSig || "").startsWith("dec|");
    const settledReceiptHtml = (hasDecisionCard && isSettledReceipt) ? replyOptsMarkup(e, ei, allEntries, actionPendIds, optsArg) : "";
    const optsSig = isSettledReceipt ? "" : rawOptsSig;
    const renderOpts = () => ((hasDecisionCard && !isSettledReceipt) ? replyOptsMarkup(e, ei, allEntries, actionPendIds, optsArg) : "");
    const attachedWorkers = resolveAttachedWorkerInfos(attachedSpawnsByCalico?.get(eKey), workerByNameMap);
    const workersSig = attachedWorkers.length ? attachedWorkers.map((w) => w.sig).join("\x1f") : "";
    const inPlaceHtml = renderSuperInPlaceReceipts(e, eKey, inPlaceByTarget, threadInfo, knownThreadInfo, st.inPlaceCalicoReplies, st.nextVisibleId, settledReceiptHtml);
    const artifactsSig = entryArtifactsSig(e);
    const claps = effectiveClaps(e.id, e);
    const downvoted = effectiveDownvoted(e.id, e);
    const dvNote = downvoted && isDownvoteNoteActive(e.id);
    const isPinned = !!(e.id && pinIds.has(e.id));
    const groundingSig = entryGroundingSig(e);
    const hasGrounding = !!groundingSig;
    const groundingInMeta = hasGrounding && !!optsSig;
    const hasGroundingInActs = hasGrounding && !groundingInMeta;
    const groundingMetaSig = groundingInMeta ? groundingSig : "";
    const msgSig = `c|${curLang()}|${e.id || ""}|${at}|${srcSig}|${artifactsSig}|${e.text || ""}`;
    const cmtQuote = e.id ? getInlineCommentQuote(e.id) : "";
    const cmtAllowed = !!e.id && (!isPendingDec || !!cmtQuote);
    const cmtOpen = cmtAllowed && !narrow() && openInlineDecisionId === e.id;
    const cmtHasDraft = cmtAllowed && !cmtOpen && !!(getInlineDraft(e.id).trim() || getInlineFiles(e.id).length);
    const cmt = cmtAllowed ? { open: cmtOpen, hasDraft: cmtHasDraft } : null;
    const cmtSig = cmtAllowed ? `${cmtOpen ? 1 : 0}${cmtHasDraft ? 1 : 0}|${cmtOpen ? cmtQuote : ""}|${curLang()}` : "";
    const renderCmt = () => (cmtOpen ? renderInlineCommentFormHtml(e.id) : "");
    const sig = `${msgSig}|q:${qSig}|${curDayStamp}|${cont ? 1 : 0}:${sameTopic ? 1 : 0}:${topicSwitch ? 1 : 0}|wk:${workersSig}|${rawOptsSig}|${inPlaceHtml}|cm:${cmtSig}|p:${isPinned ? 1 : 0}|${eRoot}|cl:${claps}|dv:${downvoted ? 1 : 0}:${dvNote ? 1 : 0}|co:${copyOpenUrl}:${copyOpenHandoff ? 1 : 0}:${copyOpenUsed ? 1 : 0}:${hasCoCheck ? 1 : 0}|gr:${groundingSig}:${groundingInMeta ? 1 : 0}|av:${identityProfile.rev}`;
    const renderQuote = () => renderSuperQuoteHtml(qi, e, entryById, threadInfo, knownThreadInfo, (topicCont || topicPill || hideTopicTitle) ? { topicCont, topicPill, hideTopicTitle } : null);
    const renderFoot = () => msgActs(e, at, isPinned, eRoot, claps, actsCopyOpenTarget, downvoted, dvNote, hasGroundingInActs, cmt);
    return {
      key: eKey,
      role: "calico",
      entry: e,
      sig,
      msgSig,
      quoteSig: qSig,
      renderQuote,
      attachedWorkers,
      workersSig,
      optsSig,
      renderOpts,
      inPlaceHtml,
      cmt,
      cmtSig,
      renderCmt,
      canPromoteCalicoInPlace: true,
      entryId: e.id || "",
      at,
      cont,
      sameTopic,
      topicSwitch,
      hasQuote: !!qi,
      pinned: isPinned,
      claps,
      downvoted,
      dvNote,
      copyOpenTarget,
      copyOpenUrl,
      copyOpenHandoff,
      copyOpenUsed,
      hasCoCheck,
      hasGrounding: hasGroundingInActs,
      groundingInMeta,
      groundingMetaSig,
      groundingSig,
      rootId: eRoot,
      renderFoot,
      render: () => {
        const pinBadge = isPinned ? renderPinEyebrowHtml(true) : "";
        const srcBadgeHtml = renderSourceBadgeHtml(e);
        const rootAttr = eRoot ? ` data-thread-root="${esc(eRoot)}"` : "";
        const quoteHtml = renderQuote();
        const artifactsHtml = renderEntryArtifacts(e, "");
        const attachedWorkersHtml = renderAttachedWorkersHtml(attachedWorkers);
        const groundingMetaHtml = groundingInMeta ? renderGroundingMetaHtml(e) : "";
        const optsHtml = renderOpts();
        const bodyText = e.tone === "quota-switch" && curLang() === "en" ? locEv(e.text) : e.text;
        return `<div class="say${cont ? " cont" : ""}${sameTopic ? " is-same-topic" : ""}${topicSwitch ? " is-topic-switch" : ""}${quoteHtml ? " has-quote" : ""}${isPinned ? " is-pinned" : ""}${claps > 0 ? " has-claps" : ""}${downvoted ? " has-downvote" : ""}${copyOpenTarget ? " has-copy-open" : ""}${hasCoCheck ? " has-co-check" : ""}${hasGroundingInActs ? " has-grounding" : ""}"${rootAttr}>${pinBadge}<span class="avatar">${cont ? "" : calicoAvatarImgHTML()}</span><div class="msg assistant${e.tone === "quota-switch" ? " is-quota-switch" : ""}" data-id="${esc(e.id)}"${at ? ` title="${esc(fullTime(at))}"` : ""}>${srcBadgeHtml}${quoteHtml}${renderCalicoBody(bodyText, e.files, e.tone === "peer-note")}${artifactsHtml}${attachedWorkersHtml}${groundingMetaHtml}${optsHtml}${renderFoot()}${inPlaceHtml}${renderCmt()}</div></div>`;
      },
    };
  }

  function buildSuperEventItem(e, eKey, at, workerByNameMap) {
    if (e.tone === "spawn") {
      const info = resolveSuperSpawnDispatchInfo(e, at, workerByNameMap);
      const cls = `event is-dispatch state-${info.dState}`;
      const dlTag = info.evTagName === "a" ? `a href="${info.evHref}"${info.dlTitle ? ` title="${esc(info.dlTitle)}"` : ""}`
        : `div${info.dlTitle ? ` title="${esc(info.dlTitle)}"` : ""}`;
      return {
        key: eKey,
        role: "event",
        sig: info.sig,
        msgSig: info.msgSig,
        canPromoteEventInPlace: true,
        isDispatch: true,
        tagName: info.evTagName,
        href: info.evHref,
        title: info.dlTitle,
        cls,
        dlIndHtml: info.dlIndHtml,
        dlLabel: info.dlLabel,
        dlStateText: info.dlStateText,
        dlStateCls: info.dlStateCls,
        render: () => {
          const idAttr = e.id ? ` data-id="${esc(e.id)}"` : "";
          const refAttr = e.ref ? ` data-ref="${esc(e.ref)}"` : "";
          const chev = info.evHref ? `<svg class="dl-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.75L10.25 8 6 12.25"/></svg>` : "";
          return `<${dlTag} class="${cls}"${idAttr}${refAttr}><span class="dl-spine" aria-hidden="true">${info.dlIndHtml}</span><span class="dl-inline"><span class="dl-label">${esc(info.dlLabel)}</span><span class="dl-sep" aria-hidden="true">·</span><span class="dl-state${info.dlStateCls}">${esc(info.dlStateText)}</span>${chev}</span></${info.evTagName}>`;
        },
      };
    }

    // A reminder: a quiet bell where the assistant's text starts, its session links as pills, the time after it.
    if (e.kind === "reminder") {
      const whenStr = hhmm(at || e.at);
      const text = locEv(e.text).replace(/^(?:提醒[：:]|Reminder:)\s*/, "");
      const msgSig = `ev|${curLang()}|${e.id || ""}|reminder|${whenStr}|${text}`;
      return {
        key: eKey,
        sig: msgSig,
        msgSig,
        tagName: "div",
        cls: "event is-reminder",
        render: () => `<div class="event is-reminder"${e.id ? ` data-id="${esc(e.id)}"` : ""}><span class="ev-bell" role="img" aria-label="${esc(tx("remind.evAria", "提醒"))}">${remindBellSvg()}</span><span class="ev-text">${refPillsHtml(text)}<time class="when">${esc(whenStr)}</time></span></div>`,
      };
    }

    const hid = e.ref?.startsWith("h:") ? e.ref.slice(2)
      : (!e.ref && (e.text?.includes("换了一个新会话") || (e.text?.includes("睡一会儿") && e.text?.includes("做梦"))) ? routerHist(e.at)?.id : "");
    const isPeerEv = isPeerRef(e.ref);
    const isWorkerCandidate = !hid && !isPeerEv && !!e.ref && e.ref !== ROUTER && !String(e.ref).includes(":") && !String(e.ref).includes("/");
    const isWorkerReportEv = isWorkerCandidate && (String(e.text || "").includes(" 回报：") || String(e.text || "").includes(" reported:"));
    const past = isWorkerCandidate ? workerHist(e.ref, e.at) : null;
    const pane = isWorkerCandidate && !past ? paneOf(e.ref) : null;
    const fallbackPast = isWorkerCandidate && !past && !pane ? (getHistIndex().byName.get(e.ref)?.[0]?.h || null) : null;
    const resolvedPast = past || fallbackPast;
    const knownWorker = isWorkerCandidate ? (workerByNameMap.get(e.ref) || null) : null;
    const canOpenWorker = !!(isWorkerCandidate && (pane || resolvedPast || knownWorker || isWorkerReportEv));
    const hTitle = e.text?.includes("做梦") ? tx("calico.evDreamHist", "翻看做梦前的对话")
      : e.text?.includes("意外中断") ? tx("calico.evInterruptedHist", "翻看中断前的对话")
      : tx("calico.evHandoverHist", "翻看交接前的对话");
    const evHref = hid ? `#/h/${encodeURIComponent(hid)}`
      : resolvedPast ? `#/h/${encodeURIComponent(resolvedPast.id)}`
      : pane ? `#/p/${encodeURIComponent(pane)}`
      : canOpenWorker ? `#/w/${encodeURIComponent(e.ref)}` : "";
    const evTitle = hid ? hTitle
      : (resolvedPast || canOpenWorker) ? tx("calico.evFullRecord", "看它的完整记录") : "";
    const evTagName = evHref ? "a" : "div";
    const tag = evTagName === "a" ? `a href="${evHref}"${evTitle ? ` title="${esc(evTitle)}"` : ""}`
      : "div";
    const whenStr = hhmm(at || e.at);

    const tone = e.tone === "blocked" ? "blocked" : e.tone === "done" ? "done" : e.tone === "error" ? "error" : "unknown";
    const wstate = "";
    const hasEvChev = evTagName === "a" && (canOpenWorker || isWorkerReportEv);
    const cls = `event${e.tone === "error" ? " error" : ""}${isWorkerReportEv ? " is-report" : ""}${hasEvChev ? " has-chev" : ""}`;
    const evDisplayText = locEv(e.text);
    const msgSig = `ev|${curLang()}|${e.id || ""}|${e.ref || ""}|${e.tone || ""}|${evTagName}|${whenStr}|${evDisplayText}`;
    const sig = `${msgSig}|${evHref}|${evTitle}|${tone}|${wstate}|${hasEvChev ? 1 : 0}`;
    return {
      key: eKey,
      role: "event",
      ref: e.ref || "",
      sig,
      msgSig,
      canPromoteEventInPlace: true,
      tagName: evTagName,
      href: evHref,
      title: evTitle,
      cls,
      tone,
      wstate,
      hasEvChev,
      render: () => {
        const idAttr = e.id ? ` data-id="${esc(e.id)}"` : "";
        const refAttr = e.ref ? ` data-ref="${esc(e.ref)}"` : "";
        return `<${tag} class="${cls}"${idAttr}${refAttr}><span class="dot ${tone}"></span><span class="when">${whenStr}</span><span class="ev-text">${esc(evDisplayText)}</span>${wstate ? `<span class="wstate">${esc(wstate)}</span>` : ""}${hasEvChev ? `<span class="ev-chev" aria-hidden="true">›</span>` : ""}</${evTagName}>`;
      },
    };
  }

  function appendSuperTailItems(items, { r, allEntries, onbActiveNow, isEmptyChat, routerAuthErr, routerOutageErr, topicFiltered = false, topicAfterItems = null }) {
    if (topicFiltered) {
      items.push(...topicAfterItems);
      return;
    }
    if (!anchorWin && !onbActiveNow && !isEmptyChat && shouldShowMobileNudge()) {
      let userTurns = 0, calicoReplies = 0, lastRole = "";
      for (let i = 0; i < allEntries.length; i++) {
        const e = allEntries[i];
        if (!e || isHiddenSuperEntry(e)) continue;
        if (e.role === "user") { userTurns++; lastRole = "user"; }
        else if (e.role === "calico") { calicoReplies++; lastRole = "calico"; }
      }
      const routerChatBusy = ((sup.router?.status === "working" || sup.router?.status === "starting") && !sup.router?.replied) || (!!sup.router?.queued_chat && !sup.paused);
      if (!sup.earlier && userTurns === 1 && calicoReplies >= 1 && lastRole === "calico" && !routerChatBusy) {
        const mnHtml = renderMobileNudgeHtml("turn1");
        if (mnHtml) {
          items.push({ key: "__mobile_nudge__", sig: `mn1|${curLang()}`, render: () => mnHtml });
        }
      }
    }
    if (!anchorWin) {
      // The card says what the error rows right above it do, and what to do about it.
      if (routerAuthErr || routerOutageErr) {
        while (items.at(-1)?.role === "event" && items.at(-1).tone === "error" && items.at(-1).ref === ROUTER) items.pop();
      }
      const morningItem = renderMorningNudgeItem();
      if (morningItem) items.push(morningItem);
      if (routerAuthErr) {
        const authSig = `ra|${curLang()}|${routerAuthErr.code}|${routerAuthErr.reason || ""}|${routerAuthErr.kind || ""}|${routerAuthErr.login_cmd || ""}`;
        items.push({ key: "__router_auth__", sig: authSig, render: () => renderRouterAuthNotice(r) });
      } else if (routerOutageErr) {
        const outageSig = `rr|${curLang()}|${routerOutageErr.code}|${routerOutageErr.kind || ""}`;
        items.push({ key: "__router_outage__", sig: outageSig, render: () => renderRouterOutageNotice(r) });
      }
    } else if (newerShowRow) {
      items.push({ key: "__newer__", sig: "newer|" + curLang(), render: () => earlierRowHTML("loading") });
    }
  }

  function buildSuperThreadItems(ctx) {
    const { r, allEntries, knownEntries, onbActiveNow, isEmptyChat, curThreadInfo, knownThreadInfo, pendList, actionPendIds, pinList, curDayStamp, msgCtx, routerAuthErr, routerOutageErr, topicFiltered = false, activeTopicTh = null } = ctx;
    const items = [];
    const topicPages = topicFiltered ? getTopicSlicePageItems(activeTopicTh) : null;
    if (topicFiltered) {
      items.push(...topicPages.beforeItems);
    } else if (olderShowRow) {
      items.push({ key: "__earlier__", sig: "earlier|" + curLang(), render: () => earlierRowHTML("loading") });
    }
    if (isEmptyChat && !topicFiltered) stickyRenderedQuotes.clear();
    if (topicFiltered && !allEntries.length) {
      if (!topicPages.beforeItems.length) {
        const emptyLbl = tx("topic.emptySlice", "这个话题下暂无消息");
        items.push({ key: "__topic_empty__", sig: `te|${curLang()}|${emptyLbl}`, render: () => `<div class="thread-empty">${esc(emptyLbl)}</div>` });
      }
    } else if (!topicFiltered && (onbActiveNow || isEmptyChat)) {
      if (onbActiveNow) {
        items.push({
          key: "__onboarding__",
          sig: onbItemSig(),
          render: renderOnboardingItem,
        });
      } else if (isEmptyChat) {
        items.push({
          key: "__hello__",
          sig: "hello|" + curLang() + "|av:" + identityProfile.rev + "|mn:" + (shouldShowMobileNudge() ? 1 : 0),
          render: () => `<div class="hello">${calicoAvatarImgHTML()}
          <h3>${esc(tx("calico.welcomeTitle", "一个入口，管一群 agent"))}</h3>
          <p>${esc(tx("calico.welcomeDesc", "把事情告诉 Calico。它会理解上下文、拆好活，交给 Claude、Codex、Antigravity 或 Cursor 在你的机器上并行去做，只在需要你决定或验收时出声。"))}</p>
          <div class="ideas">${ONB_IDEAS.map((idea, i) => `<button data-idea="${esc(tx(`calico.idea${i + 1}Text`, idea.promptZh))}">${esc(tx(`calico.idea${i + 1}Label`, idea.labelZh))}</button>`).join("")}</div>${renderMobileNudgeHtml("onb")}</div>`,
        });
      }
    } else {
      const entryById = new Map();
      for (let i = 0; i < allEntries.length; i++) {
        if (allEntries[i]?.id) entryById.set(allEntries[i].id, allEntries[i]);
      }
      const st = {
        allEntries,
        threadInfo: curThreadInfo,
        knownThreadInfo,
        entryById,
        inPlaceByTarget: indexSuperInPlaceReceipts(allEntries, [knownEntries, anchorWin?.inPlaceEntries]),
        inPlaceCalicoReplies: indexInPlaceCalicoReplies(allEntries, knownEntries),
        crossFloorReplies: computeCrossFloorReplyMap(allEntries, knownEntries || allEntries),
        topicByRoot: new Map((sup.topics || []).map((t) => [t?.root_id, t])),
        actionPendIds: actionPendIds || activeCardPendingIdSet(),
        pinIds: new Set(pinList.map((p) => p.id)),
        renderedVisibleKeys: new Set(),
        curDayStamp,
        msgCtx,
        prev: "",
        prevCalicoInfo: null,
        lastUser: "",
        sinceUser: 0,
        lastEvent: "",
        lastEventId: "",
        lastCalico: "",
        sinceCalico: 0,
        lastTalkRoot: "",
        nextVisibleId: "",
        lastTalkTopicId: "",
        lastShownTopicKey: "",
        lastDayShownTopicId: "",
      };
      const workerByNameMap = getWorkerLookup().byName;
      const latestSpawns = latestSpawnKeyByRef(knownEntries && knownEntries.length ? knownEntries : allEntries);
      const attachedSpawns = computeSuperAttachedSpawns(allEntries, curThreadInfo, workerByNameMap, latestSpawns);
      st.workerByNameMap = workerByNameMap;
      st.attachedSpawnsByCalico = attachedSpawns.byCalicoKey;
      const fRoot = topicFiltered ? activeTopicTh?.rootId || activeThreadRoot : "", fKey = topicFiltered ? activeTopicKey(activeTopicTh) : "";
      const seenDayKeys = new Set();
      let lastAt = 0;
      let unreadSepBefore = false;
      let sepSinceTalk = false;

      // Rendered messages in order, so each host knows the message shown right below it.
      const shownIdx = [];
      for (let ei = 0; ei < allEntries.length; ei++) {
        const e = allEntries[ei];
        // In a topic, an answer given in place whose own message is off this page shows as a message.
        const isOrphanInPlace = topicFiltered && e?.role === "user" && e.in_place && e.re?.entry && !entryById.has(e.re.entry);
        if (isHiddenSuperEntry(e) && !isOrphanInPlace) continue;
        if (e.role === "event" && e.tone === "spawn") {
          const spRef = String(e.ref || "").trim();
          if (attachedSpawns.attachedSpawnKeys.has(entryKey(e) || ("__idx:" + ei)) || (spRef && latestSpawns.get(spRef) !== (entryKey(e) || e))) continue;
        }
        shownIdx.push(ei);
      }

      for (let si = 0; si < shownIdx.length; si++) {
        const ei = shownIdx[si];
        const e = allEntries[ei];
        const eKey = entryKey(e) || ("__idx:" + ei);
        st.nextVisibleId = allEntries[shownIdx[si + 1]]?.id || "";
        if (!topicFiltered && sessionUnreadMarkerId && e.id === sessionUnreadMarkerId) {
          const uId = e.id;
          const uCnt = countEntriesFromMarker(allEntries, uId);
          const uRead = computeUnreadInfo(liveChatEntries(), readCursorId).count === 0;
          const uLbl = uCnt > 0
            ? tx("calico.unreadSepCount", "以下 {n} 条新动态", { n: uCnt })
            : tx("calico.unreadSep", "以下为未读消息");
          items.push({
            key: "__unread__",
            sig: `unread:${curLang()}:${uId}:${uCnt}:${uRead ? 1 : 0}`,
            render: () => `<div class="unread-sep${uRead ? " is-read" : ""}" id="unread-sep" data-first-unread="${esc(uId)}" data-unread-count="${esc(String(uCnt))}" role="separator" aria-label="${esc(uLbl)}"><span class="unread-sep-lbl"><span class="unread-sep-dot" aria-hidden="true"></span><span class="unread-sep-txt">${esc(uLbl)}</span></span></div>`,
          });
          unreadSepBefore = true;
          st.lastShownTopicKey = "";
        }
        const at = +new Date(e.at) || 0;
        const talk = e.role === "user" || e.role === "calico";
        const curDayKey = at ? localDayKey(at) : "";
        const newDay = !!(at && lastAt && curDayKey !== localDayKey(lastAt));
        if (newDay) {
          const dLabel = daySepLabel(at);
          const dKey = seenDayKeys.has(curDayKey) ? `__day:${curDayKey}:${eKey}` : `__day:${curDayKey}`;
          seenDayKeys.add(curDayKey);
          items.push({
            key: dKey,
            sig: `day:${curLang()}:${dLabel}`,
            render: () => `<div class="day-sep" data-day="${esc(curDayKey)}" role="separator" aria-label="${esc(dLabel)}"><span>${esc(dLabel)}</span></div>`,
          });
          st.prev = "";
          st.prevCalicoInfo = null;
          st.lastTalkTopicId = "";
          st.lastShownTopicKey = "";
          st.lastDayShownTopicId = "";
          sepSinceTalk = true;
        } else if (at && talk && (!lastAt || at - lastAt > 10 * 60e3)) {
          const hadLastAt = !!lastAt;
          const tLabel = sepTime(at);
          items.push({
            key: "__tsep:" + eKey,
            sig: `tsep:${tLabel}`,
            render: () => `<div class="time-sep">${esc(tLabel)}</div>`,
          });
          st.prev = "";
          st.prevCalicoInfo = null;
          st.lastTalkTopicId = "";
          st.lastShownTopicKey = "";
          if (hadLastAt) sepSinceTalk = true;
        }
        if (at) lastAt = at;
        const curERoot = eKey ? (curThreadInfo.allMsgToRoot.get(eKey) || "") : "";
        const knownERoot = eKey && knownThreadInfo !== curThreadInfo ? (knownThreadInfo.allMsgToRoot.get(eKey) || "") : "";
        const eRoot = (knownERoot && (knownThreadInfo.allThreads.get(knownERoot)?.totalCount || 0) > (curThreadInfo.allThreads.get(curERoot)?.totalCount || 0))
          ? knownERoot
          : (curERoot || knownERoot);
        const eThreadRoot = eKey ? (curThreadInfo.msgToRoot.get(eKey) || "") : "";
        const curThObj = (eRoot && ((knownThreadInfo.allThreads.get(eRoot)) || curThreadInfo.allThreads.get(eRoot))) || null;
        const explicitTopic = talk ? cleanTopicText(e.topic || curThObj?.topic || "") : "";
        const explicitTopicKey = normalizeTopicKey(explicitTopic);
        const curTopicId = explicitTopicKey
          ? ("t:" + explicitTopicKey)
          : (eRoot && curThObj && curThObj.totalCount >= 2 ? ("r:" + eRoot) : "");
        const rawQi = talk ? analyzeSuperQuote(e, ei, sepSinceTalk, st) : null;
        // In topic-filtered stage, the bar above the chat already names the current topic; suppress redundant synthesized topic-only bars.
        const qi = (topicFiltered && rawQi?.synthesizedTopic && !rawQi.isExcerpt && !rawQi.isExternalQuote && !rawQi.isWorkerQuote)
          ? null
          : rawQi;
        const qiTopicKey = qi ? normalizeTopicKey(qi.topicTitle || explicitTopic) : "";
        let sameFilterQuote = false; // it quotes the topic shown, whose name the bar has
        if (topicFiltered && qi && !qi.synthesizedTopic && !qi.isExternalQuote) {
          const tid = qi.targetId, infos = [knownThreadInfo, curThreadInfo], pick = (f) => infos.map(f).find(Boolean);
          const tr = tid ? pick((i) => i.allMsgToRoot.get(tid)) || "" : "";
          const tk = normalizeTopicKey((tid && (entryById.get(tid) || pick((i) => i.byId.get(tid)))?.topic) || (tr && pick((i) => i.allThreads.get(tr))?.topic) || "");
          const qk = normalizeTopicKey(qi.topicTitle);
          sameFilterQuote = tk && fKey ? tk === fKey : tr && fRoot ? tr === fRoot : (!!fKey && qk === fKey) || (!!fRoot && qi.openRoot === fRoot && (!fKey || !qk));
        }
        const shownTopicId = qiTopicKey ? ("t:" + qiTopicKey) : curTopicId;
        const isSameShownTopic = !!(shownTopicId && st.lastDayShownTopicId && st.lastDayShownTopicId === shownTopicId);
        const topicBarCont = !!(e.role === "calico" && qi?.synthesizedTopic && isSameShownTopic);
        const topicPillSwitch = !!(e.role === "calico" && qi && !qi.synthesizedTopic && !qi.isExcerpt && !qi.isExternalQuote && !qi.isWorkerQuote && qi.hasExplicitTopic && qi.topicTitle && !isSameShownTopic && !sameFilterQuote);
        const hideSameTopicTitle = !!(qi && !qi.synthesizedTopic && !qi.isExternalQuote && (sameFilterQuote || (e.role === "calico" && !qi.isWorkerQuote && isSameShownTopic)));
        const hasDecisionCard = e.role === "calico" && ((Array.isArray(e.options) && e.options.length > 0) || !!e.check);
        const hasSourceBadge = !!cleanSourceBadgeLabel(e.source_label);
        const curSenderKey = e.role === "calico" ? calicoSenderKey(e) : "";
        const curCalicoInfo = e.role === "calico" ? {
          role: "calico", key: eKey, at, re: e.re || null, senderKey: curSenderKey,
          hasDecisionCard, hasSourceBadge, quoteVisible: !!qi, threadRoot: eThreadRoot,
        } : null;
        const prevCalicoInfo = st.prevCalicoInfo;
        const boundary = e.role === "calico"
          ? calicoGroupBoundary(prevCalicoInfo, curCalicoInfo)
          : { join: false, reason: "not-calico" };
        const cont = !unreadSepBefore && e.role === "calico" && st.prev === "calico" && boundary.join;
        const sameTopicCont = !!(cont && !qi && curTopicId && st.lastTalkTopicId && curTopicId === st.lastTalkTopicId);
        const topicSwitch = !!(
          e.role === "calico" && !unreadSepBefore && !sepSinceTalk && st.prev
          && ((curTopicId && st.lastTalkTopicId && curTopicId !== st.lastTalkTopicId)
            || (explicitTopicKey && !st.lastTalkTopicId)
            || (!curTopicId && st.lastTalkTopicId))
        );
        unreadSepBefore = false;
        st.prev = e.role;
        st.prevCalicoInfo = e.role === "calico"
          ? { role: "calico", key: eKey, at, re: e.re || null, senderKey: curSenderKey, hasDecisionCard, threadRoot: eThreadRoot }
          : null;

        if (e.role === "user") {
          items.push(buildSuperUserItem(e, eKey, at, eRoot, qi, st, hideSameTopicTitle));
          st.renderedVisibleKeys.add(eKey);
          if (e.id) st.renderedVisibleKeys.add(e.id);
          st.lastUser = eKey; st.sinceUser = 0; st.lastEvent = ""; st.lastEventId = ""; st.sinceCalico++; st.lastTalkRoot = eRoot; st.lastTalkTopicId = curTopicId;
          if (explicitTopicKey && qi?.hasExplicitTopic) {
            st.lastShownTopicKey = explicitTopicKey;
            st.lastDayShownTopicId = "t:" + explicitTopicKey;
          } else if (!explicitTopicKey || (st.lastShownTopicKey && st.lastShownTopicKey !== explicitTopicKey)) {
            st.lastShownTopicKey = "";
          }
          sepSinceTalk = false;
        } else if (e.role === "calico") {
          items.push(buildSuperCalicoItem(e, ei, eKey, at, eRoot, cont, hasDecisionCard, qi, st, { sameTopic: sameTopicCont, topicSwitch, topicCont: topicBarCont, topicPill: topicPillSwitch, hideTopicTitle: hideSameTopicTitle }));
          st.renderedVisibleKeys.add(eKey);
          if (e.id) st.renderedVisibleKeys.add(e.id);
          st.sinceUser++; st.lastEvent = ""; st.lastEventId = ""; st.lastCalico = eKey; st.sinceCalico = 0; st.lastTalkRoot = eRoot; st.lastTalkTopicId = curTopicId;
          st.lastShownTopicKey = explicitTopicKey || "";
          st.lastDayShownTopicId = shownTopicId || "";
          sepSinceTalk = false;
        } else {
          st.renderedVisibleKeys.add(eKey);
          if (e.id) st.renderedVisibleKeys.add(e.id);
          st.lastEvent = e.ref || "";
          st.lastEventId = e.id || "";
          items.push(buildSuperEventItem(e, eKey, at, workerByNameMap));
        }
      }
    }
    appendSuperTailItems(items, { r, allEntries, onbActiveNow, isEmptyChat, routerAuthErr, routerOutageErr, topicFiltered, topicAfterItems: topicPages?.afterItems });
    return items;
  }

  function applySuperThreadDomPatch(box, scroller, items, ctx) {
    let domMutated = false;
    let domLayoutChanged = false;
    let patchFullRebuild = true;
    let patchAdded = 0;
    let newTailCalicoEl = null;
    let firstNewTailEl = null;
    let pendingOptFlips = null;
    const savedInlineFocus = captureInlineInputFocus(box);
    if (canPatchSuperDom(box)) {
      const calicoEl = $("#v-calico");
      const calicoVisible = view === "calico" && !document.hidden && !calicoEl?.classList?.contains("is-parked");
      const allowEnterAnim = !ctx.force && !ctx.wantUnreadAnchor && !ctx.restore && !olderBusy && !ctx.suppressAutoBottom && !ctx.opts?.noEnterAnim
        && !ctx.shouldApplyUnreadAnchor && !ctx.drawerFreezeMain && calicoVisible && ctx.atBottom
        && !(calicoInitialAnchor?.mode === "unread")
        && !(calicoInitialAnchor?.mode === "unread-auto" && !calicoInitialAnchor.atBottom);
      const earlierPrepend = !ctx.force && !!ctx.opts?.earlierPrepend && calicoVisible && !ctx.drawerFreezeMain;
      const allowOptFlip = calicoVisible && !ctx.drawerFreezeMain && !prefersReducedMotion();
      const res = patchSuperThread(box, items, { onBeforeLayoutMutate: ctx.ensureLiveAnchor, allowEnterAnim, earlierPrepend, allowOptFlip, scroller });
      domMutated = res.mutated;
      domLayoutChanged = res.layoutChanged;
      patchFullRebuild = !!res.fullRebuild;
      patchAdded = res.added || 0;
      if (res.tailCalicoEl) newTailCalicoEl = res.tailCalicoEl;
      if (res.firstNewTailEl) firstNewTailEl = res.firstNewTailEl;
      if (res.optCollapseFlips?.length) pendingOptFlips = res.optCollapseFlips;
      if (domMutated) superDomGen++;
    } else {
      const html = items.map((it) => it.render()).join("");
      if (html !== superSig || ctx.force) {
        ctx.ensureLiveAnchor();
        superSig = html;
        superDomGen++;
        box.innerHTML = html;
        domMutated = true;
        domLayoutChanged = true;
      }
    }
    if (domMutated && savedInlineFocus) {
      restoreInlineInputFocus(box, savedInlineFocus);
    }
    const needScrollWork = ctx.busyChanged || ctx.topBarChanged || ctx.shouldApplyUnreadAnchor || ctx.holdRestore || ctx.forceBottom;
    if (domMutated) {
      if (!patchFullRebuild && box._calicoNodes instanceof Map) {
        const changedNodes = [];
        for (const el of box._calicoNodes.values()) {
          if (!el || el.nodeType !== 1 || el.isConnected === false) continue;
          if (!el._calicoRichHydrated || el._calicoRichHydratedSig !== el._calicoSig) {
            el._calicoRichHydrated = true;
            el._calicoRichHydratedSig = el._calicoSig;
            changedNodes.push(el);
          }
        }
        hydrateRichNodes(box, changedNodes);
        if (typeof messageActions !== "undefined") messageActions.hydrate(changedNodes);
      } else {
        hydrateRichContent(box);
        if (typeof messageActions !== "undefined") messageActions.hydrate(box.children);
        if (box._calicoNodes instanceof Map) {
          for (const el of box._calicoNodes.values()) {
            if (!el || el.nodeType !== 1 || el.isConnected === false) continue;
            el._calicoRichHydrated = true;
            el._calicoRichHydratedSig = el._calicoSig;
          }
        }
      }
      renderPendingBar({ skipJump: true, entries: ctx.knownEntries, threadInfo: ctx.knownThreadInfo });
      syncActiveFileMarks(box, ctx.openFilePathNow);
      syncCitePillMarks(box);
      syncActiveThreadMarks(ctx.knownThreadInfo, { skipMenu: true });
      if (flashEntry.until > Date.now() && flashEntry.id) {
        const fid = CSS.escape(flashEntry.id);
        const fEl = box.querySelector(`.msg[data-id="${fid}"], .event[data-id="${fid}"], .msg-worker-row[data-id="${fid}"]`);
        if (fEl && !fEl.classList.contains("flash")) {
          fEl.classList.add("flash");
          if (flashEntry.soft) fEl.classList.add("is-flash-soft");
        }
        if (fEl && flashEntry.sourceId && flashEntry.sourceId !== flashEntry.id && typeof fEl.querySelector === "function") {
          const sub = findJumpSubReceipt(fEl, flashEntry.sourceId, flashEntry.id)
            || fEl.querySelector(".reply-receipt");
          if (sub && !sub.classList.contains("flash")) sub.classList.add("flash");
        }
      }
      if (!domLayoutChanged && !needScrollWork && !(ctx.scrollLock && ctx.newExternalArrivals > 0)) {
        updateSuperJump();
        return { newTailCalicoEl, firstNewTailEl, pendingOptFlips, patchFullRebuild, added: patchAdded, earlyReturn: true };
      }
    } else {
      renderPendingBar({ skipJump: true, entries: ctx.knownEntries, threadInfo: ctx.knownThreadInfo });
      syncActiveFileMarks(box, ctx.openFilePathNow);
      syncCitePillMarks(box);
      syncActiveThreadMarks(ctx.knownThreadInfo, { skipMenu: true });
      if (!needScrollWork && !(ctx.scrollLock && ctx.newExternalArrivals > 0)) {
        updateSuperJump();
        return { newTailCalicoEl, firstNewTailEl, pendingOptFlips, patchFullRebuild, added: patchAdded, earlyReturn: true };
      }
    }
    return { newTailCalicoEl, firstNewTailEl, pendingOptFlips, patchFullRebuild, added: patchAdded, earlyReturn: false };
  }

  function applySuperUnreadAnchorScrollNow(scroller, box, allEntries, forceBottom, preRead = null) {
    const ch = preRead ? preRead.clientHeight : scroller.clientHeight;
    if (ch <= 0) {
      updateSuperJump();
      return;
    }
    clearScrollReadTimer();
    const hasEntries = chatEntries().length > 0;
    if (hasEntries) unreadAnchorApplied = true;
    const sepEl = preRead ? preRead.sepEl : (sessionUnreadMarkerId ? $("#unread-sep", box) : null);
    const firstEl = preRead ? preRead.firstEl : (sessionUnreadMarkerId ? findUnreadRowEl(box, sessionUnreadMarkerId) : null);
    if (isMainOverlayBlocked() && !forceBottom && (sessionUnreadMarkerId || computeUnreadInfo(allEntries, readCursorId).count > 0)) {
      pendingUnreadAnchorOnVisible = true;
      if (sepEl && firstEl) placeUnreadAnchor(scroller, sepEl, preRead);
      updateSuperJump();
      return;
    }
    if (sepEl && firstEl) {
      const placed = placeUnreadAnchor(scroller, sepEl, preRead);
      pendingUnreadAnchorOnVisible = false;
      const dist = preRead ? Math.max(0, preRead.scrollHeight - placed.wantTop - ch) : undefined;
      if (placed.fitsAtBottom) {
        beginInitialAnchor("unread-auto", { atBottom: true });
        ScrollController.cancelPendingRAFs();
        if (!ScrollController.scheduleSuperRAF(() => {
          if (view !== "calico" || !ScrollController.initialAnchor) return;
          applyInitialAnchor();
          if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
        })) {
          captureViewScroll("calico", null, navCur);
          if (!hasPendingUnreadImages(box, sepEl)) maybeScheduleReadAtBottom({ deferCursor: true });
          if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
        }
      } else {
        beginInitialAnchor("unread", { atBottom: false });
        if (pendingReadDeferCursor || readSyncTimer) cancelPendingChatRead();
        ScrollController.setRestore({
          unreadSep: true,
          anchorId: sessionUnreadMarkerId,
          anchorOffset: UNREAD_TOP_PAD,
          atBottom: false,
          scrollTop: placed.wantTop,
          until: performance.now() + INITIAL_ANCHOR_MS,
        });
        ScrollController.cancelPendingRAFs();
        if (!ScrollController.scheduleRestoreRAF(() => {
          if (view !== "calico" || !ScrollController.restore?.unreadSep) return;
          applyInitialAnchor();
          if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
        })) {
          captureViewScroll("calico", null, navCur);
          if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
        }
      }
      updateSuperJump(placed.fitsAtBottom ? { dist: 0 } : (dist !== undefined ? { dist } : undefined));
      return;
    }
    const deferOneUnread = computeUnreadInfo(allEntries, readCursorId).count > 0;
    ScrollController.clearRestore();
    ScrollController.setBottomStick(true);
    beginInitialAnchor("bottom");
    ScrollController.restoreGeometry(scroller, { atBottom: true }, preRead);
    pendingUnreadAnchorOnVisible = false;
    if (!ScrollController.scheduleSuperRAF(() => {
      if (ScrollController.stickBottom) {
        ScrollController.restoreGeometry(scroller, { atBottom: true });
      }
      captureViewScroll("calico", null, navCur);
      updateSuperJump();
      maybeScheduleReadAtBottom(deferOneUnread ? { deferCursor: true } : undefined);
      if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
    })) {
      captureViewScroll("calico", null, navCur);
      maybeScheduleReadAtBottom(deferOneUnread ? { deferCursor: true } : undefined);
    }
    updateSuperJump({ dist: 0 });
  }
  function applySuperUnreadAnchorScroll(scroller, box, allEntries, forceBottom) {
    scheduleCalicoLayoutBatch({ unreadAnchor: { scroller, box, allEntries, forceBottom } });
  }

  function applySuperHoldRestoreScroll(scroller, holdRestore, opts) {
    clearScrollReadTimer();
    ScrollController.cancelPendingRAFs();
    if (opts?.once) {
      ScrollController.clearRestore();
      ScrollController.restoreGeometry(scroller, holdRestore);
      updateSuperJump();
      return;
    }
    ScrollController.setRestore(holdRestore, 340);
    if (holdRestore.unreadSep && ScrollController.isUnreadInitialAnchor()) {
      applyInitialAnchor();
      return;
    }
    ScrollController.restoreGeometry(scroller, holdRestore);
    updateSuperJump();
    ScrollController.scheduleRestoreRAF(() => {
      const curRestore = ScrollController.restore;
      if (view !== "calico" || !curRestore) return;
      ScrollController.restoreGeometry(scroller, curRestore);
      captureViewScroll("calico", null, navCur);
      updateSuperJump();
    });
  }

  function applySuperBottomOrRevealScroll(scroller, allEntries, forceBottom, newTailEl, revealCtx = null) {
    if (isMainOverlayBlocked() && !forceBottom && (sessionUnreadMarkerId || computeUnreadInfo(allEntries, readCursorId).count > 0)) {
      pendingUnreadAnchorOnVisible = true;
      ScrollController.cancelInitialAnchor();
      ScrollController.cancelSuperRAF();
      updateSuperJump();
      return;
    }
    if (forceBottom) {
      clearCalicoDeferredNew();
      ScrollController.cancelRevealScroll();
      pendingUnreadAnchorOnVisible = false;
      clearScrollReadTimer();
    }
    if (!forceBottom && !document.hidden && scroller.clientHeight > 0) {
      const box = $("#super-thread");
      const fallbackNewEl = !newTailEl && revealCtx?.firstNewExternalId
        ? findUnreadRowEl(box, revealCtx.firstNewExternalId)
        : null;
      const overflow = findOverflowProtectedScrollTop(
        scroller,
        box,
        revealCtx?.preReadingTail || null,
        newTailEl || fallbackNewEl,
      );
      if (overflow) {
        ScrollController.cancelRevealScroll();
        ScrollController.cancelInitialAnchor();
        ScrollController.releaseBottomStick({ clearRestore: true, cancelRAF: true });
        noteCalicoDeferredNew(Math.max(1, revealCtx?.newExternalArrivals || 1));
        if (overflow.stayPut) {
          ScrollController.rememberReadingPosition(scroller);
          captureViewScroll("calico", null, navCur);
          updateSuperJump();
          syncCalicoResizeBaseline();
          return;
        }
        const seq = ScrollController.beginProgrammatic();
        ScrollController.revealActive = true;
        const finishSmartScroll = () => {
          if (seq !== ScrollController.progSeq) return;
          ScrollController.revealActive = false;
          if (view === "calico") {
            captureViewScroll("calico", null, navCur);
            updateSuperJump();
            syncCalicoResizeBaseline();
          }
        };
        if (prefersReducedMotion()) {
          ScrollController.writeTop(scroller, overflow.wantTop, { seq, markMs: 180, behavior: "auto" });
          finishSmartScroll();
        } else {
          smartScrollCalico(scroller, overflow.wantTop, { seq, markMs: 380 }).then(finishSmartScroll);
        }
        updateSuperJump();
        return;
      }
    }
    ScrollController.cancelRevealScroll();
    cancelOlderRecheckRAF();
    olderCommitChainLatch = false;
    ScrollController.setBottomStick(true);
    ScrollController.clearRestore();
    ScrollController.restoreGeometry(scroller, { atBottom: true });
    updateSuperJump({ dist: 0 });
    const set = scroller.scrollTop;
    if (!ScrollController.scheduleSuperRAF(() => {
      const sh = scroller.scrollHeight;
      const dist = sh - scroller.scrollTop - scroller.clientHeight;
      let finalDist = dist;
      if (dist > 1 && ScrollController.stickBottom && !isCalicoAutoScrollLocked($("#super-thread")) && !isSuperRowFlipActive()
        && (ScrollController.initialAnchor?.mode === "bottom" || ScrollController.isForceBottomActive() || scroller.scrollTop === set)) {
        ScrollController.restoreGeometry(scroller, { atBottom: true });
        finalDist = 0;
      }
      captureViewScroll("calico", null, navCur);
      updateSuperJump({ dist: finalDist });
      maybeScheduleReadAtBottom();
      if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
      if (!anchorWin && older.length && isCalicoNearBottom(scroller) && (older.length + (sup.entries?.length || 0) > OLDER_TRIM_THRESHOLD)) {
        scheduleOlderTrimAtBottom(scroller, 600);
      }
    })) {
      maybeScheduleReadAtBottom();
      if (!anchorWin && older.length && isCalicoNearBottom(scroller) && (older.length + (sup.entries?.length || 0) > OLDER_TRIM_THRESHOLD)) {
        scheduleOlderTrimAtBottom(scroller, 600);
      }
    }
  }

  function reconcileSuperScroll(scroller, box, ctx) {
    if (ctx.shouldApplyUnreadAnchor) {
      applySuperUnreadAnchorScroll(scroller, box, ctx.allEntries, ctx.forceBottom);
      return;
    }
    if (!ctx.forceBottom && !ctx.holdRestore && !ctx.activeJumping && !olderBusy && !ctx.scrollLock
      && ScrollController.isUnreadInitialAnchor()
      && performance.now() <= ScrollController.initialAnchor.until) {
      applyInitialAnchor();
      return;
    }
    if (ctx.holdRestore && !ctx.holdRestore.atBottom) {
      applySuperHoldRestoreScroll(scroller, ctx.holdRestore, ctx.opts);
      return;
    }
    if ((ctx.atBottom && !ctx.suppressAutoBottom) || ctx.forceBottom) {
      applySuperBottomOrRevealScroll(scroller, ctx.allEntries, ctx.forceBottom, ctx.firstNewTailEl || ctx.newTailCalicoEl, {
        preReadingTail: ctx.preReadingTail,
        newExternalArrivals: ctx.newExternalArrivals,
        firstNewExternalId: ctx.firstNewExternalId,
      });
      return;
    }
    if (ctx.scrolling) {
      if (!ctx.forceBottom && ctx.scrollLock && ctx.newExternalArrivals > 0) {
        const distNow = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
        if (distNow > 2) noteCalicoDeferredNew(ctx.newExternalArrivals);
      }
      updateSuperJump();
      return;
    }
    ScrollController.releaseBottomStick({ cancelRAF: true });
    if (activeJump?.phase === "settling") {
      activeJump.scheduleRecheck?.();
    } else if (!ctx.activeJumping && ctx.liveAnchor) {
      const anchorSnap = ctx.topBarChanged
        ? { ...ctx.liveAnchor, pinScreen: true, scrollTop: ctx.prevScrollTop }
        : { ...ctx.liveAnchor, scrollTop: ctx.prevScrollTop };
      ScrollController.restoreGeometry(scroller, anchorSnap);
      if (ctx.topBarChanged) syncCalicoResizeBaseline();
    } else if (!ctx.activeJumping) {
      ScrollController.rememberReadingPosition(scroller);
    }
    if (!ctx.forceBottom && ctx.scrollLock && ctx.newExternalArrivals > 0) {
      const distNow = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
      if (distNow > 2) noteCalicoDeferredNew(ctx.newExternalArrivals);
    }
    updateSuperJump();
  }

  function detectSuperExternalArrivals(allEntries, prevEntries, { forceBottom, wantUnreadAnchor, earlierPrepend }) {
    if (forceBottom || wantUnreadAnchor || anchorWin || earlierPrepend
      || !Array.isArray(prevEntries) || !prevEntries.length) {
      return { count: 0, firstId: "" };
    }
    const prevKeys = new Set();
    let prevMaxNum = 0;
    for (let i = 0; i < prevEntries.length; i++) {
      const pe = prevEntries[i];
      if (!pe) continue;
      const pk = entryKey(pe);
      if (pk) prevKeys.add(pk);
      if (pe.id) prevKeys.add(pe.id);
      const pn = entryIdNum(pe.id);
      if (pn > prevMaxNum) prevMaxNum = pn;
    }
    let lastPrevIdx = -1;
    for (let i = allEntries.length - 1; i >= 0; i--) {
      const ae = allEntries[i];
      if (!ae) continue;
      const ak = entryKey(ae);
      if ((ak && prevKeys.has(ak)) || (ae.id && prevKeys.has(ae.id))) {
        lastPrevIdx = i;
        break;
      }
    }
    let count = 0;
    let firstId = "";
    for (let i = lastPrevIdx + 1; i < allEntries.length; i++) {
      const ae = allEntries[i];
      if (!ae || isHiddenSuperEntry(ae) || ae.role === "user") continue;
      const ak = entryKey(ae);
      if ((ak && prevKeys.has(ak)) || (ae.id && prevKeys.has(ae.id))) continue;
      const an = entryIdNum(ae.id);
      if (prevMaxNum > 0 && an > 0 && an <= prevMaxNum) continue;
      count++;
      if (!firstId && ae.id) firstId = ae.id;
    }
    return { count, firstId };
  }

  function capturePreReadingTail(scroller, box) {
    if (!scroller || !box || scroller.clientHeight <= 0 || typeof scroller.getBoundingClientRect !== "function") return null;
    const lastCalico = findLastVisibleCalicoRow(box);
    if (!lastCalico || typeof lastCalico.getBoundingClientRect !== "function") return null;
    const sr = scroller.getBoundingClientRect();
    const lr = lastCalico.getBoundingClientRect();
    if (lr && lr.height > 0 && lr.top >= sr.top - 4 && lr.top < sr.bottom - 20) {
      return { el: lastCalico };
    }
    return null;
  }

  // What the list shows: the whole chat, or the topic shown in place (17-topic-view.js).
  function resolveSuperEntriesForRender() {
    const rawEntries = chatEntries(), topicFiltered = !!activeThreadRoot;
    if (topicFiltered) syncThreadTopicTail();
    const knownEntries = allKnownEntries();
    const slice = topicFiltered ? resolveFilteredSuperEntries(knownEntries, computeReplyThreads(knownEntries)) : null;
    const allEntries = slice ? slice.entries : rawEntries, activeTopicTh = slice?.th || null;
    const topicFilterKey = topicFiltered
      ? `tf:${activeThreadRoot}:${tdLoadingRoot ? 1 : 0}:${tdPageBusy}:${tdPageError}:${activeTopicTh?.hasOlder ? 1 : 0}:${activeTopicTh?.hasNewer ? 1 : 0}:${slice.memOlderCount}`
      : "";
    return { rawEntries, knownEntries, topicFiltered, allEntries, activeTopicTh, topicFilterKey };
  }

  function renderSuper(opts) {
    ingestEntryFileMeta(sup?.entries);
    if (pendingTopicSwitch?.skelEl) { pendingTopicSwitch.dirty = true; return; }
    const force = opts === true || !!opts?.force;
    const forceBottom = !!opts?.scrollBottom;
    if (forceBottom && opts?.scrollSeq !== ScrollController.progSeq) {
      ScrollController.beginProgrammatic();
      ScrollController.cancelAnchors();
    }
    if (forceBottom && !jumpReturnOrigin?.returning) jumpReturnOrigin = null;
    if (forceBottom && anchorWin) exitAnchorWindowToTail();
    const wantUnreadAnchor = !!opts?.unreadAnchor;
    const restore = opts?.restore || null;
    const box = $("#super-thread"), wk = $("#super-working");
    const scroller = box.parentElement;
    const activeInlineMain = getActiveInlineFocus();
    const scrollLock = !forceBottom && !opts?.opened ? getCalicoScrollLock(box) : null; // a view just opened has no place to hold yet
    const drawerFreezeMain = !forceBottom && (!restore && (!!activeInlineMain || !!scrollLock));
    const holdRestore = !forceBottom && (restore || ScrollController.layoutLock?.snap || ScrollController.activeRestore());
    const scrolling = ScrollController.smoothScrolling || calicoTouchActive || calicoScrolling;
    const initialBottomLock = !forceBottom && !holdRestore && !activeThreadRoot && !anchorWin && !scrollLock
      && ScrollController.isBottomInitialAnchor();
    const stickBottomLock = !forceBottom && !holdRestore && !anchorWin && !scrollLock
      && ScrollController.isForceBottomActive();
    const activeJumping = !!activeJump;
    const shouldApplyUnreadAnchor = (wantUnreadAnchor || !unreadAnchorApplied)
      && !forceBottom && !holdRestore && !activeThreadRoot && !activeJumping && !scrolling && !anchorWin && !scrollLock && view === "calico";
    const needDistRead = !forceBottom && !drawerFreezeMain && !anchorWin && !holdRestore && !initialBottomLock && !stickBottomLock && !shouldApplyUnreadAnchor;
    const distBefore = needDistRead ? (scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight) : 0;
    const atBottom = forceBottom ? true : (drawerFreezeMain || anchorWin) ? false : holdRestore ? !!holdRestore.atBottom
      : (initialBottomLock || stickBottomLock || shouldApplyUnreadAnchor || distBefore <= AT_BOTTOM_PX || ScrollController.isAtTrackedBottom(scroller));
    if (forceBottom) {
      clearCalicoDeferredNew();
      ScrollController.armBottomStick({ forceMs: 4000 });
    } else if (scrollLock) {
      ScrollController.releaseBottomStick({ cancelRAF: true });
      ScrollController.cancelInitialAnchor();
    } else if (drawerFreezeMain || anchorWin) {
      ScrollController.clearForceBottom();
    } else if (holdRestore && !holdRestore.atBottom) {
      ScrollController.releaseBottomStick();
    }
    const flashHighlighting = flashEntry.until > Date.now();
    const suppressAutoBottom = activeJumping || flashHighlighting || scrolling;
    const needLiveAnchor = (!atBottom || flashHighlighting)
      && !forceBottom && !holdRestore && !activeJumping && !scrolling
      && !shouldApplyUnreadAnchor && !ScrollController.isUnreadInitialAnchor();
    let liveAnchor = null;
    let liveAnchorCaptured = false;
    const ensureLiveAnchor = () => {
      if (!needLiveAnchor || liveAnchorCaptured) return liveAnchor;
      liveAnchorCaptured = true;
      liveAnchor = (activeInlineMain?.entryId ? captureEntryAnchor(scroller, activeInlineMain.entryId, { pinScreen: true }) : null)
        || (scrollLock?.reason === "inline" && scrollLock.entryId ? captureEntryAnchor(scroller, scrollLock.entryId, { pinScreen: true, inlineBoxEl: scrollLock.boxEl }) : null)
        || ScrollController.captureReadingAnchor(scroller);
      return liveAnchor;
    };
    const prevScrollTop = needLiveAnchor ? scroller.scrollTop : 0;
    const wasWorking = !wk.hidden && !wk.classList?.contains?.("is-ack-leaving");
    const wasSilentAck = !wk.hidden && !!wk.classList?.contains?.("is-ack-flash");
    const prevBusy = wasWorking ? (wk.querySelector?.(".wk-t")?.textContent ?? wk.textContent) : "";
    const r = sup.router || {};
    const { rawEntries, knownEntries, topicFiltered, allEntries, activeTopicTh, topicFilterKey } = resolveSuperEntriesForRender();
    reconcileStaleReplyTo(allEntries);
    for (const e of allEntries) {
      const local = e.id && e.pick && pickedReplyOpts.get(e.id);
      // An option picked after an answer in words stands until the hub's own pick is no longer that answer.
      if (local && !local.sending && !(local.state === "picked" && e.pick.state === "custom")) pickedReplyOpts.delete(e.id);
    }

    const wasWkHidden = !!wk.hidden;
    const wasWkCollapsing = !wasWkHidden && (superSilentAckCollapsing || !!wk.classList?.contains?.("is-ack-collapsing"));
    const calicoEl = $("#v-calico");
    const calicoVisible = view === "calico" && !document.hidden && !calicoEl?.classList?.contains("is-parked");
    const allowWkFlipBase = !force && !wantUnreadAnchor && !shouldApplyUnreadAnchor
      && !holdRestore && !suppressAutoBottom && !anchorWin && !olderBusy
      && !opts?.noEnterAnim && calicoVisible && !prefersReducedMotion()
      && !(calicoInitialAnchor?.mode === "unread")
      && !(calicoInitialAnchor?.mode === "unread-auto" && !calicoInitialAnchor.atBottom);
    const canWkEnterFlip = (wasWkHidden || wasWkCollapsing) && allowWkFlipBase && !drawerFreezeMain
      && (forceBottom ? isCalicoNearBottom(scroller) : atBottom);
    const canWkExitFlip = !wasWkHidden && allowWkFlipBase;
    let wkEnterSnap = null;
    let wkExitSnap = null;
    const onBeforeWorkingShow = canWkEnterFlip
      ? () => { if (!wkEnterSnap) wkEnterSnap = captureWorkingEnterFlip(box, scroller, wk); }
      : null;
    const onBeforeWorkingHide = canWkExitFlip
      ? () => { if (!wkExitSnap) wkExitSnap = captureWorkingExitFlip(box, scroller, wk); }
      : null;

    const { busy, busyChanged, topBarChanged } = syncSuperChrome(r, allEntries, wk, opts, {
      wasWorking, wasSilentAck, prevBusy, ensureLiveAnchor, onBeforeWorkingShow, onBeforeWorkingHide, activeTopicTh,
    });
    const wkMountedNow = (wasWkHidden || wasWkCollapsing) && !wk.hidden && !superSilentAckCollapsing;
    const wkHiddenNow = !wasWkHidden && !!wk.hidden;
    const isEmptyChat = !rawEntries.length && !pendingSays.length && !sup.entries.some((e) => e && !isPendingChatDelete(e.id));
    const onbHistoryFreeNow = onbHistoryFree(rawEntries);
    const onbActiveNow = !topicFiltered && view === "calico" && !cachePreAuth && onbActive(onbHistoryFreeNow);
    if (onbActiveNow && onb.loadState === "") loadOnboarding();
    applyOnbComposer(onbActiveNow ? onbPhase() : "inactive");
    const pendList = activePending();
    const actionPendIds = activeCardPendingIdSet();
    const pinList = activePinned();
    const extArrivals = detectSuperExternalArrivals(allEntries, _lastRenderedSuperEntries, {
      forceBottom, wantUnreadAnchor, earlierPrepend: !!opts?.earlierPrepend,
    });
    const newExternalArrivals = extArrivals.count;
    const firstNewExternalId = extArrivals.firstId;
    const { liveVisibleMain, liveVisibleAtBottom } = resolveSuperLiveVisibility(calicoEl, scroller, {
      atBottom, suppressAutoBottom, holdRestore, activeJumping, shouldApplyUnreadAnchor,
    });
    const { curThreadInfo, knownThreadInfo } = syncSuperUnreadAndThreads(allEntries, knownEntries, isEmptyChat, {
      shouldApplyUnreadAnchor, atBottom, liveVisibleMain, liveVisibleAtBottom, newExternalArrivals, scroller, box,
    });

    const curDayStamp = dayBounds();
    unreadSepDirty = false;
    const openFilePathNow = !$("#file-view")?.hidden ? (fvCur?.reqPath || "") : "";
    const routerAuthErr = !onbActiveNow ? routerAuthNoticeError(r) : null;
    const routerOutageErr = !onbActiveNow && !routerAuthErr ? routerOutageError(r) : null;
    const willAnchorAtUnread = shouldApplyUnreadAnchor && !!sessionUnreadMarkerId;
    const mainAtBottomForMsg = !anchorWin && !willAnchorAtUnread && (forceBottom || shouldApplyUnreadAnchor || initialBottomLock || stickBottomLock || (scroller ? isCalicoNearBottom(scroller) : true));
    lastMsgNearBottom = mainAtBottomForMsg;
    const retryingInBanner = !!(busy && isSuperWorkingRetrying(r) && !anchorWin);
    const msgCtx = computeMsgStateContext(allEntries, {
      atBottom: mainAtBottomForMsg,
      retryingInBanner,
    });
    const nextBodyKey = computeSuperBodyKey({
      isEmptyChat, allEntries, msgCtx, curDayStamp, pendList, actionPendIds, pinList, onbActiveNow, routerAuthErr, routerOutageErr, topicFilterKey,
    });
    lastSuperFastSig = computeSuperFastSig(allEntries);
    if (view === "calico" && !cachePreAuth) {
      const nbSig = [
        sup.chat_revision || 0, // a message deleted from a full window changes neither the count nor the last one
        sup.entries.length,
        sup.entries[sup.entries.length - 1]?.id || "",
        workerStateFingerprint(),
        pendList.map((p) => p.id).join(","),
        sup.tasks_sig || "",
      ].join("|");
      scheduleNotebookRefresh(nbSig);
      refreshToday(nbSig);
    }

    const prevInRenderSuper = _inRenderSuper;
    _inRenderSuper = true;
    let newTailCalicoEl = null;
    let firstNewTailEl = null;
    let pendingOptFlips = null;
    let wkEnterSkipped = false;
    let patchAddedCount = 0;
    let patchWasFullRebuild = false;
    const preReadingTail = (!forceBottom && atBottom && !suppressAutoBottom && !shouldApplyUnreadAnchor && !holdRestore && !scrollLock && newExternalArrivals > 0)
      ? capturePreReadingTail(scroller, box)
      : null;
    try {
      if (!force && nextBodyKey === superBodyKey && (!canPatchSuperDom(box) || box.firstElementChild)) {
        renderPendingBar({ skipJump: true, entries: knownEntries, threadInfo: knownThreadInfo });
        syncActiveFileMarks(box, openFilePathNow);
        syncCitePillMarks(box);
        syncActiveThreadMarks(knownThreadInfo, { skipMenu: true });
        const resized = syncComposerSuggest({ entries: allEntries, knownEntries, onbActiveNow }); // before the scroll and the row's motion measure
        if (!resized && !busyChanged && !topBarChanged && !shouldApplyUnreadAnchor && !holdRestore && !forceBottom) {
          updateSuperJump();
          return;
        }
      } else {
        const items = buildSuperThreadItems({
          r, allEntries, knownEntries, onbActiveNow, isEmptyChat, curThreadInfo, knownThreadInfo,
          pendList, actionPendIds, pinList, curDayStamp, msgCtx, routerAuthErr, routerOutageErr,
          topicFiltered, activeTopicTh,
        });
        superBodyKey = nextBodyKey;
        _lastRenderedSuperEntries = allEntries.slice();
        const patched = applySuperThreadDomPatch(box, scroller, items, {
          opts, force, wantUnreadAnchor, restore, suppressAutoBottom, shouldApplyUnreadAnchor,
          drawerFreezeMain, atBottom, ensureLiveAnchor, busyChanged, topBarChanged,
          holdRestore, forceBottom, knownEntries, knownThreadInfo, openFilePathNow,
          scrollLock, newExternalArrivals,
        });
        newTailCalicoEl = patched.newTailCalicoEl;
        firstNewTailEl = patched.firstNewTailEl;
        pendingOptFlips = patched.pendingOptFlips;
        patchAddedCount = patched.added || 0;
        patchWasFullRebuild = !!patched.patchFullRebuild;
        if (patched.patchFullRebuild || patched.added > 0) wkEnterSkipped = true;
        if (!syncComposerSuggest({ entries: allEntries, knownEntries, onbActiveNow }) && patched.earlyReturn) return;
      }
      reconcileSuperScroll(scroller, box, {
        opts, allEntries, forceBottom, holdRestore, atBottom, suppressAutoBottom,
        shouldApplyUnreadAnchor, activeJumping, topBarChanged, scrolling,
        liveAnchor, prevScrollTop, newTailCalicoEl, firstNewTailEl,
        scrollLock, preReadingTail, newExternalArrivals, firstNewExternalId,
      });
    } finally {
      if (pendingOptFlips && pendingOptFlips.length) {
        playOptCollapseFlips(box, scroller, pendingOptFlips, { wk, wkMountedNow });
      } else if (wkEnterSnap && wkMountedNow && !wkEnterSkipped && !topBarChanged) {
        playWorkingEnterFlip(box, scroller, wk, wkEnterSnap);
      } else if (wkExitSnap && wkHiddenNow && !patchWasFullRebuild && !topBarChanged) {
        playWorkingExitFlip(box, scroller, wkExitSnap, { added: patchAddedCount });
      }
      _inRenderSuper = prevInRenderSuper;
      syncWorkerRefMarks();
      if (!prevInRenderSuper) {
        unparkNearViewportRows(scroller);
        syncCalicoInlineFocus();
      }
      if (!isEmptyChat && !(shouldApplyUnreadAnchor && !unreadAnchorApplied)) {
        syncTopicReadFromMainViewport({ threadInfo: knownThreadInfo, entries: knownEntries, allowDwellArm: true, skipRender: true });
      }
      if (opts?.deferMenu) scheduleDeferredThreadsMenuRender();
      else renderCalicoThreadsMenu(knownThreadInfo, knownEntries);
      syncTurnNav(activeTopicTh);
    }
  }
