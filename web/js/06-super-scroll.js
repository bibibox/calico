  $("#super-thread")._loadMore = () => canLoadOlder() && loadOlder();
  {
    const box = $("#super-thread");
    const sc = box?.parentElement;
    let calicoResizeW = sc?.clientWidth || 0;
    let calicoResizeH = sc?.clientHeight || 0;
    let calicoResizeTop = typeof sc?.getBoundingClientRect === "function" ? sc.getBoundingClientRect().top : 0;
    let calicoResizeGraceUntil = 0;
    let calicoResizeAnchorTimer = 0;
    let calicoResizeRestoreRAF = 0;

    const rememberUserPosition = () => {
      calicoResizeAnchorTimer = 0;
      if (view !== "calico" || !sc || sc.clientHeight <= 0 || sc.scrollTop < 0) return;
      if (ScrollController.readingPosition && !calicoScrolling) return;
      ScrollController.rememberReadingPosition(sc);
    };
    onCalicoUserScrollSettled = () => {
      const now = performance.now();
      if (typeof scheduleScrollParkedUnpark === "function") scheduleScrollParkedUnpark(sc);
      if (now < ScrollController.progUntil || now < calicoResizeGraceUntil) return;
      if (calicoResizeAnchorTimer) clearTimeout(calicoResizeAnchorTimer);
      rememberUserPosition();
    };

    const restoreObservedGeometry = (viewportChanged, pinScreen = false) => {
      if (view !== "calico" || !sc || sc.clientHeight <= 0 || sc.scrollTop < 0) return false;
      if (isLayoutGliding() || isKbFlipActive() || _inRenderSuper || _calicoStreamAnchorDepth > 0) return false;
      if (calicoInitialAnchor || activeJump || calicoLayoutLock || ScrollController.smoothScrolling || sc._foldRevealDriving) return false;
      if (calicoScrolling || calicoTouchActive || (!viewportChanged && (vvTransitioning || olderBusy || newerBusy || isSuperRowFlipActive()))) return false;

      const restore = ScrollController.activeRestore();
      const focus = viewportChanged && !restore && getActiveInlineFocus();
      if (focus && !focus.inDrawer && focus.scroller === sc) {
        ensureInlineCardVisible(sc, focus.entryId, { instant: true });
        ScrollController.rememberReadingPosition(sc);
        updateSuperJump();
        return true;
      }

      const atBottom = viewportChanged
        ? !anchorWin && ScrollController.isStickyBottom() && !isCalicoAutoScrollLocked(box)
        : ScrollController.canFollowContentBottom();
      const reading = ScrollController.readingPosition;
      const snap = restore || (atBottom ? { atBottom: true } : reading?.anchorId ? reading : null);
      const prevTop = sc.scrollTop;
      if (snap) {
        if (!viewportChanged && !restore && snap.atBottom) {
          const overflow = findOverflowProtectedScrollTop(sc, box, null, null, { checkLastCalico: true });
          if (overflow) {
            ScrollController.releaseBottomStick({ cancelRAF: true });
            if (!overflow.stayPut) ScrollController.writeTop(sc, overflow.wantTop, { markMs: 120 });
            ScrollController.rememberReadingPosition(sc);
            updateSuperJump();
            return Math.abs(sc.scrollTop - prevTop) > 0.5;
          }
        }
        ScrollController.restoreGeometry(sc, pinScreen && !restore && !snap.atBottom ? { ...snap, pinScreen: true } : snap);
      } else {
        ScrollController.rememberReadingPosition(sc);
      }
      const moved = Math.abs(sc.scrollTop - prevTop) > 0.5;
      if (viewportChanged || moved) updateSuperJump();
      if (!viewportChanged && moved && snap?.atBottom) {
        captureViewScroll("calico", null, navCur);
        maybeScheduleReadAtBottom();
      }
      return moved;
    };

    const reconcileCalicoGeometry = (forceWidth = false) => {
      if (!sc || view !== "calico" || isLayoutGliding() || isKbFlipActive()) return false;
      const w = sc.clientWidth, h = sc.clientHeight;
      if (w <= 0 || h <= 0) return false;
      const top = sc.getBoundingClientRect?.().top ?? calicoResizeTop;
      const initializing = !calicoResizeW && !calicoResizeH;
      const widthChanged = w !== calicoResizeW;
      const topShifted = Math.abs(top - calicoResizeTop) > 0.5;
      const viewportChanged = forceWidth || widthChanged || h !== calicoResizeH || topShifted;
      calicoResizeW = w;
      calicoResizeH = h;
      calicoResizeTop = top;

      if ((initializing || (pendingUnreadAnchorOnVisible && !isMainOverlayBlocked()))
        && !unreadAnchorApplied && chatEntries().length && !activeThreadRoot && !activeJump) {
        renderSuper({ unreadAnchor: true });
        return true;
      }
      if (viewportChanged) calicoResizeGraceUntil = performance.now() + 120;
      const restored = restoreObservedGeometry(viewportChanged, topShifted);
      if (!initializing && (forceWidth || widthChanged) && typeof requestAnimationFrame === "function") {
        if (calicoResizeRestoreRAF) cancelAnimationFrame(calicoResizeRestoreRAF);
        calicoResizeRestoreRAF = ScrollController.scheduleFrame(() => {
          calicoResizeRestoreRAF = 0;
          // Use the latest anchor if a render or another observer ran in the meantime.
          restoreObservedGeometry(true);
        });
      }
      return restored;
    };
    reanchorCalicoOnViewportChange = reconcileCalicoGeometry;
    syncCalicoResizeBaseline = () => {
      if (!sc || sc.clientHeight <= 0 || view !== "calico") return;
      if (calicoResizeRestoreRAF) {
        cancelAnimationFrame(calicoResizeRestoreRAF);
        calicoResizeRestoreRAF = 0;
      }
      calicoResizeW = sc.clientWidth;
      calicoResizeH = sc.clientHeight;
      calicoResizeTop = sc.getBoundingClientRect?.().top ?? calicoResizeTop;
      ScrollController.rememberReadingPosition(sc);
    };
    compensateCalicoAsyncAnchor = (targetEl = null) => {
      if (targetEl && targetEl !== box && targetEl !== sc && !box?.contains?.(targetEl) && !targetEl.closest?.("#super-thread")) return false;
      return reconcileCalicoGeometry();
    };

    box?.addEventListener("load", (e) => {
      if (e.target?.tagName !== "IMG") return;
      const p = e.target.parentElement?.dataset?.img;
      const inMultiGal = !!e.target.closest?.(".file-gallery:not(.is-1), .md-gallery:not(.is-1), .mine-media:not(.is-single)");
      const wasPendingAr = !!e.target.parentElement?.hasAttribute?.("data-ar-pending");
      const inFixedGrid = inMultiGal && !wasPendingAr;
      if (p && e.target.naturalWidth > 0 && e.target.naturalHeight > 0) {
        const w = e.target.naturalWidth, h = e.target.naturalHeight;
        const isNew = !thumbDims.has(p);
        if (isNew) {
          thumbDims.set(p, { w, h });
          invalidateMdCacheForImage(p);
        }
        const stampDims = () => {
          for (const el of document.querySelectorAll(".thumb[data-img] img")) {
            if (el.parentElement?.dataset?.img === p
              && !el.closest?.(".file-gallery:not(.is-1), .md-gallery:not(.is-1)")) {
              syncThumbAspect(el, w, h);
            }
          }
          if (isNew || wasPendingAr) relayoutJustifiedGalleriesForImage(p, e.target);
        };
        if (isNew || wasPendingAr || !e.target.getAttribute?.("width")) {
          if (inFixedGrid || calicoInitialAnchor || activeJump) stampDims();
          else withCalicoStreamScrollAnchor(box, stampDims);
        }
      }
      if (calicoInitialAnchor) applyInitialAnchor();
      else if (!inFixedGrid) reconcileCalicoGeometry();
    }, true);
    box?.addEventListener("error", (e) => {
      if (e.target?.tagName !== "IMG") return;
      if (calicoInitialAnchor) applyInitialAnchor();
      else reconcileCalicoGeometry();
    }, true);

    if (sc && typeof ResizeObserver === "function") {
      const observer = new ResizeObserver(() => reconcileCalicoGeometry());
      observer.observe(sc);
      observer.observe(box);
      const working = $("#super-working");
      if (working) observer.observe(working);
    } else {
      addEventListener("resize", () => reconcileCalicoGeometry(), { passive: true });
    }
    const clearCalicoAuto = (markHydrate, clearKb) => {
      if (view !== "calico") return;
      cancelOlderTrimTimer();
      olderCommitChainLatch = false;
      if (markHydrate && hydratedFromCache && !liveSuperSynced) calicoUserGestureSinceHydrate = true;
      abortJumpOnUserScroll();
      calicoResizeGraceUntil = 0;
      if (calicoResizeRestoreRAF) { cancelAnimationFrame(calicoResizeRestoreRAF); calicoResizeRestoreRAF = 0; }
      if (clearKb && isKbFlipActive()) clearKbFlip({ flushVH: true });
    };
    sc?.addEventListener("wheel", (e) => {
      if (view !== "calico") return;
      calicoTouchMomentum = false;
      if (e.deltaY < 0) ScrollController.releaseBottomStick();
      clearCalicoAuto(true, true);
    }, { passive: true });
    let touchStartY = 0;
    sc?.addEventListener("touchstart", (e) => {
      calicoTouchActive = true;
      calicoTouchMomentum = true;
      touchStartY = e.touches?.[0]?.clientY || 0;
      clearCalicoAuto(false, true);
    }, { passive: true });
    sc?.addEventListener("touchmove", (e) => {
      const y = e.touches?.[0]?.clientY || 0;
      if (touchStartY && y > touchStartY + 6) ScrollController.releaseBottomStick();
      clearCalicoAuto(true, false);
    }, { passive: true });
    const hasActiveAutoScroll = () => !!(
      activeJump || ScrollController.smoothScrolling || ScrollController.revealActive
      || skippedUnreadReturn?.returning || jumpReturnOrigin?.returning
    );
    sc?.addEventListener("pointerdown", () => {
      if (hasActiveAutoScroll()) clearCalicoAuto(false, false);
    }, { passive: true });
    sc?.addEventListener("touchend", () => {
      calicoTouchActive = false;
      if (!calicoScrolling && (!sc || sc.scrollTop >= 0)) calicoTouchMomentum = false;
      onCalicoUserScrollSettled();
      if (pendingOlderCommit && !calicoScrolling) {
        flushPendingOlderBatch();
      }
      if (!calicoScrolling && deferredScrollMask && view === "calico") {
        const pending = deferredScrollMask;
        deferredScrollMask = 0;
        scheduleLiveUpdates(pending);
      }
    }, { passive: true });
    sc?.addEventListener("touchcancel", () => {
      calicoTouchActive = false;
      if (!sc || sc.scrollTop >= 0) calicoTouchMomentum = false;
      if (pendingOlderCommit && !calicoScrolling) flushPendingOlderBatch();
      if (!calicoScrolling && deferredScrollMask && view === "calico") {
        const pending = deferredScrollMask;
        deferredScrollMask = 0;
        scheduleLiveUpdates(pending);
      }
    }, { passive: true });
    let superJumpScrollRAF = 0;
    let superJumpScrollSawUser = false;
    const prefetchEdgePx = (maxRange) => Math.min(
      Math.max(480, Math.round(sc.clientHeight * 1.1)),
      Math.max(40, Math.floor(maxRange * 0.45)),
    );
    const maybePrefetchOlder = (opts = null) => {
      if (view !== "calico" || activeJump || !sc || sc.scrollTop < 0 || performance.now() < programmaticScrollUntil) return;
      if (pendingOlderCommit) return;
      if (olderBusy) {
        if (!olderShowRow && !olderBgFetch && !calicoTouchActive && !(calicoTouchMomentum && calicoScrolling) && sc.scrollTop <= 60) {
          showOlderRowIfAtTop(true);
        }
        return;
      }
      if (!canLoadOlder()) return;
      const maxRange = sc.scrollHeight - sc.clientHeight;
      const edgePx = prefetchEdgePx(maxRange);
      if (olderCommitChainLatch) {
        if (opts?.fromUserScroll && maxRange > 100 && sc.scrollTop >= edgePx && Math.abs(sc.scrollTop - olderCommitTop) > 16) {
          olderCommitChainLatch = false;
        }
        return;
      }
      if (maxRange > 100 && sc.scrollTop < edgePx) loadOlder();
    };
    const maybePrefetchNewer = () => {
      if (view !== "calico" || activeJump || !sc || !anchorWin || performance.now() < programmaticScrollUntil) return;
      const maxRange = sc.scrollHeight - sc.clientHeight;
      const dist = Math.max(0, maxRange - sc.scrollTop);
      if (newerBusy) {
        if (!newerShowRow && dist <= 60) showNewerRowIfAtBottom(true);
        return;
      }
      if (!canLoadNewer()) return;
      if (maxRange > 100 && dist < prefetchEdgePx(maxRange)) loadNewer();
    };
    sc?.addEventListener("scroll", () => {
      if (view !== "calico") return;
      const isProg = ScrollController.consumeProgrammatic(sc);
      const lockActive = isCalicoAutoScrollLocked(box);
      const curST = sc.scrollTop;
      const curCW = sc.clientWidth;
      const curCH = sc.clientHeight;
      const curSH = sc.scrollHeight;
      const distNow = curSH - curST - curCH;
      const nearBottom = !isProg && !anchorWin && (curCH <= 0 || distNow <= AT_BOTTOM_PX);
      if (!isProg) {
        calicoResizeGraceUntil = 0;
        _threadMainPin = null;
        ScrollController.readingPosition = null;
        abortJumpOnUserScroll();
        ScrollController.setBottomStick(nearBottom && !lockActive);
        if (calicoDeferredNewCount > 0 && !anchorWin) {
          if (distNow <= 4 || (nearBottom && !lockActive)) clearCalicoDeferredNew();
        }
        if (noteCalicoUserScroll(sc, { checkedProg: true })) superJumpScrollSawUser = true;
      }
      const now = performance.now();
      if (isProg || now < programmaticScrollUntil) {
        calicoLastST = curST;
      } else {
        if (curST < calicoLastST - 2) calicoScrollDir = -1;
        else if (curST > calicoLastST + 2) calicoScrollDir = 1;
        calicoLastST = curST;
      }
      if (!isProg && curCW === calicoResizeW && curCH === calicoResizeH) {
        if (calicoResizeAnchorTimer) clearTimeout(calicoResizeAnchorTimer);
        if (nearBottom) rememberUserPosition();
        else calicoResizeAnchorTimer = setTimeout(rememberUserPosition, 60);
      }
      if (superJumpScrollRAF) return;
      if (now < calicoResizeGraceUntil && calicoStickBottom && $("#super-jump")?.hidden) return;
      const run = () => {
        const sawUser = superJumpScrollSawUser;
        superJumpScrollSawUser = false;
        superJumpScrollRAF = 0;
        if (sawUser && skippedUnreadReturn && !skippedUnreadReturn.returning && !anchorWin
          && performance.now() >= programmaticScrollUntil
          && hasReachedSkippedUnreadAnchor(sc, $("#super-thread"))) {
          skippedUnreadReturn = null;
        }
        if (sawUser && jumpReturnOrigin && !jumpReturnOrigin.returning
          && performance.now() >= programmaticScrollUntil) {
          const distNow = sc.scrollHeight - sc.scrollTop - sc.clientHeight;
          const sameWin = !anchorWin === !jumpReturnOrigin.fromAnchorWin;
          if ((!anchorWin && distNow <= 42) || (sameWin && Math.abs(sc.scrollTop - jumpReturnOriginTop(sc, jumpReturnOrigin)) <= 84)) {
            jumpReturnOrigin = null;
          }
        }
        updateSuperJump();
        if (sawUser && performance.now() >= programmaticScrollUntil) {
          noteUserActive();
          if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ fromUserScroll: true });
          maybeScheduleReadAtBottom({ fromUserAction: true, allowVisibleTail: calicoScrollDir >= 0 });
          scheduleScrollReadCheck(260);
          maybePrefetchOlder({ fromUserScroll: true });
          maybePrefetchNewer();
          if (!anchorWin && older.length) {
            if (!isCalicoNearBottom(sc)) cancelOlderTrimTimer();
            else if ("onscrollend" in window) cancelOlderTrimTimer();
            else scheduleOlderTrimAtBottom(sc, 450);
          }
        }
      };
      if (typeof requestAnimationFrame === "function") {
        let ranSync = false;
        const id = requestAnimationFrame(() => { ranSync = true; run(); });
        if (!ranSync) superJumpScrollRAF = id;
      } else run();
    }, { passive: true });
    if ("onscrollend" in window) {
      sc?.addEventListener("scrollend", () => {
        if (calicoScrolling) {
          if (calicoScrollEndTimer) clearTimeout(calicoScrollEndTimer);
          calicoScrollEndTimer = setTimeout(() => {
            calicoScrollEndTimer = 0;
            endCalicoUserScroll(false);
          }, 80);
        }
        if (performance.now() >= programmaticScrollUntil && performance.now() >= calicoResizeGraceUntil) {
          scheduleScrollReadCheck(120);
          onCalicoUserScrollSettled();
        }
        if (!anchorWin && older.length && !activeJump && !calicoLayoutLock && isCalicoNearBottom(sc)) {
          scheduleOlderTrimAtBottom(sc, 320);
        }
        maybePrefetchOlder();
        maybePrefetchNewer();
      }, { passive: true });
    }
    const onScrollKey = (e) => {
      if (view !== "calico" || e.defaultPrevented) return;
      if (!["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(e.key)) return;
      const tag = e.target?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || e.target?.isContentEditable || isMainOverlayBlocked()) return;
      clearCalicoAuto(true, false);
    };
    document.addEventListener("keydown", onScrollKey);
    if (typeof ResizeObserver !== "function") {
      addEventListener("resize", () => updateSuperJump(), { passive: true });
    }

    const supportsScrollFade = typeof CSS !== "undefined"
      && CSS.supports?.("animation-timeline", "scroll(self inline)")
      && CSS.supports?.("mask-composite", "subtract")
      && CSS.supports?.("mask-clip", "no-clip");
    const bindHorizontalStrip = (el) => {
      if (!el || el._hStripBound) return;
      el._hStripBound = true;
      el.addEventListener("wheel", (e) => {
        if (e.ctrlKey) return;
        const maxScroll = el.scrollWidth - el.clientWidth;
        if (maxScroll <= 1) return;
        if (!e.deltaY || Math.abs(e.deltaX) >= Math.abs(e.deltaY)) return;
        let delta = e.deltaY;
        if (e.deltaMode === 1) delta *= 24;
        else if (e.deltaMode === 2) delta *= Math.max(120, el.clientWidth * 0.8);
        e.preventDefault();
        el.scrollLeft += delta;
      }, { passive: false });
      const syncFade = () => {
        const maxScroll = (el.scrollWidth || 0) - (el.clientWidth || 0);
        const overflow = maxScroll > 1;
        el.classList.toggle("is-overflow", overflow);
        if (supportsScrollFade) return;
        el.classList.toggle("more-start", overflow && el.scrollLeft > 1);
        el.classList.toggle("more-end", overflow && el.scrollLeft < maxScroll - 1);
      };
      el._syncScrollFade = syncFade;
      {
        let raf = 0;
        const schedule = () => {
          if (raf) return;
          raf = requestAnimationFrame(() => { raf = 0; syncFade(); });
        };
        if (!supportsScrollFade) el.addEventListener("scroll", schedule, { passive: true });
        if (typeof ResizeObserver === "function") new ResizeObserver(schedule).observe(el);
        else addEventListener("resize", schedule, { passive: true });
        syncFade();
      }
    };
    bindHorizontalStrip($("#td-workers"));
    const resumePassiveReadOnUserInteract = () => {
      if (document.hidden || cachePreAuth || isLoginVisible() || isMainChatObscuredForRead(true)) return;
      if (flushPendingUnreadAnchor()) return;
      if (!pendingResumeAnchor) maybeScheduleReadAtBottom({ deferCursor: true, allowVisibleTail: true });
      if (view === "calico" && _hasAnyTopicUnread) {
        syncTopicReadFromMainViewport({ allowDwellArm: true });
      }
    };
    const USER_ACTIVE_INTERACT_EVENTS = ["pointerdown", "keydown", "wheel", "touchstart"];
    const onUserActivity = (e) => {
      const wasActive = isUserRecentlyActive();
      const wasPaused = updateReloadPassiveReadPaused;
      noteUserActive();
      if (wasPaused) clearUpdateReloadPassiveReadPause();
      if (wasPaused || !wasActive) {
        // Let the scroller handle cancellation before resuming passive read work.
        if (e?.type !== "keydown" && e?.target && (e.target === sc || sc?.contains?.(e.target))) {
          if (e.type !== "pointerdown" || hasActiveAutoScroll()) return;
        }
        if (e?.type === "wheel" && Number(e.deltaY) < 0) return;
        resumePassiveReadOnUserInteract();
      }
    };
    for (const evName of USER_ACTIVE_INTERACT_EVENTS) {
      document.addEventListener?.(evName, onUserActivity, { capture: true, passive: true });
    }
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) {
        clearUserActive();
        clearAllTopicDwellTimers();
        if (pendingReadDeferCursor) cancelPendingChatRead();
        else flushPendingChatRead(true);
        flushAllPendingClaps(true);
        flushAllPendingDownvotes(true);
      } else {
        flushPendingUnreadAnchor();
      }
    });
    addEventListener("focus", () => {
      if (document.hidden || cachePreAuth || isLoginVisible() || isMainChatObscuredForRead(true)) return;
      flushPendingUnreadAnchor();
    });
    addEventListener("blur", () => {
      clearUserActive();
      clearAllTopicDwellTimers();
      if (pendingReadDeferCursor) cancelPendingChatRead();
    });
    addEventListener("pagehide", () => {
      clearUserActive();
      flushSnapCacheWrite();
      clearAllTopicDwellTimers();
      if (pendingReadDeferCursor) cancelPendingChatRead();
      else flushPendingChatRead(true);
      flushAllPendingClaps(true);
      flushAllPendingDownvotes(true);
    });
    const pulseUnreadLanded = (landed) => {
      if (!landed?.classList) return;
      const isSep = landed.id === "unread-sep";
      const pulseEl = isSep ? landed : (landed.matches?.(".say, .mine") ? (landed.querySelector?.(":scope > .msg") || landed) : landed);
      const el = !isSep && pulseEl === landed && landed.matches?.(".mine") ? (landed.querySelector?.(".msg") || pulseEl) : pulseEl;
      const cls = isSep ? "is-pulse" : "flash";
      if (!el?.classList) return;
      el.classList.remove(cls);
      void el.offsetWidth;
      el.classList.add(cls);
      setTimeout(() => { el.classList?.remove(cls); }, 1250);
    };
    const finishBottomJump = () => {
      clearCalicoDeferredNew();
      ScrollController.snapToBottom(sc);
      captureViewScroll("calico", null, navCur);
      syncCalicoResizeBaseline();
      const afterId = latestPersistedEntryId();
      if (afterId) commitChatRead(afterId, { immediate: true });
    };
    $("#super-jump")?.addEventListener("mousedown", (ev) => {
      if (isMainInlineFocused()) ev.preventDefault();
    });
    $("#super-jump")?.addEventListener("click", async () => {
      if (!sc) return;
      clearCalicoDeferredNew();
      clearCalicoInlineFocusHold();
      if (isMainInlineFocused()) {
        try { document.activeElement?.blur?.(); } catch {}
        syncCalicoInlineFocus({ forceClear: true });
      }
      const seq = ScrollController.prepareForJump();
      const isCanceled = () => seq !== ScrollController.progSeq || view !== "calico";
      clearScrollReadTimer();
      pendingUnreadAnchorOnVisible = false;

      const isUnreadReturnNow = !anchorWin && !!skippedUnreadReturn && !skippedUnreadReturn.returning && computeUnreadInfo().count > 0;
      if (!isUnreadReturnNow && jumpReturnOrigin && !jumpReturnOrigin.returning) {
        const origin = jumpReturnOrigin;
        origin.returning = true;
        superJumpHiding = true;
        updateSuperJump();
        try {
          let switchedWin = false;
          if (anchorWin && !origin.fromAnchorWin) {
            exitAnchorWindowToTail();
            renderSuper({ noEnterAnim: true });
            switchedWin = true;
            if (isCanceled()) return;
          }
          let originEl = origin.entryId ? document.querySelector(entrySelector(origin.entryId)) : null;
          if (!originEl && origin.anchor) {
            // A far jump dropped the loaded page holding the anchor; reload it around the anchor.
            if (await loadAnchorWindow(origin.entryId, isCanceled)) switchedWin = true;
            if (isCanceled()) return;
            originEl = document.querySelector(entrySelector(origin.entryId));
          }
          if (origin.fromBottom && !origin.fromAnchorWin) {
            ScrollController.armBottomStick();
            if (switchedWin) {
              finishBottomJump();
            } else {
              const bottomTarget = Math.max(0, sc.scrollHeight - sc.clientHeight);
              await smartScrollCalico(sc, bottomTarget, {
                seq,
                isCanceled: () => jumpReturnOrigin !== origin,
                remeasureTarget: () => Math.max(0, sc.scrollHeight - sc.clientHeight),
              });
              if (isCanceled()) return;
              finishBottomJump();
            }
            maybeTrimOlderAtBottom(sc);
          } else if (originEl) {
            ScrollController.releaseBottomStick();
            const originTop = () => {
              if (origin.anchor) return jumpReturnOriginTop(sc, origin);
              const cur = origin.entryId ? document.querySelector(entrySelector(origin.entryId)) : null;
              return cur ? measureJumpTargetTop(sc, cur, "", origin.entryId) : origin.scrollTop;
            };
            const wantTop = originTop();
            if (switchedWin) {
              ScrollController.writeTop(sc, wantTop, { seq, markMs: 240, behavior: "auto" });
            } else {
              await smartScrollCalico(sc, wantTop, {
                seq,
                isCanceled: () => jumpReturnOrigin !== origin,
                remeasureTarget: originTop,
              });
              if (isCanceled()) return;
            }
            if (origin.anchor) applyCalicoAnchor(sc, origin.anchor);
            captureViewScroll("calico", null, navCur);
            syncCalicoResizeBaseline();
          } else if (origin.entryId && origin.fromAnchorWin) {
            if (jumpReturnOrigin === origin) jumpReturnOrigin = null;
            superJumpHiding = false;
            await jumpToEntry(origin.entryId, { soft: true });
            return;
          } else {
            ScrollController.releaseBottomStick();
            await smartScrollCalico(sc, origin.scrollTop, {
              seq,
              isCanceled: () => jumpReturnOrigin !== origin,
            });
            if (isCanceled()) return;
            captureViewScroll("calico", null, navCur);
            syncCalicoResizeBaseline();
          }
          if (jumpReturnOrigin === origin) jumpReturnOrigin = null;
          superJumpHiding = false;
          updateSuperJump(origin.fromBottom && !origin.fromAnchorWin ? { dist: 0 } : undefined);
          if (origin.entryId) triggerJumpFlash(origin.entryId, "", { soft: true, focus: false });
        } finally {
          if (jumpReturnOrigin === origin && !isCanceled()) {
            jumpReturnOrigin = null;
            superJumpHiding = false;
            updateSuperJump();
          }
        }
        return;
      }

      if (anchorWin) {
        ScrollController.armBottomStick();
        superJumpHiding = true;
        updateSuperJump();
        try {
          exitAnchorWindowToTail();
          renderSuper({ noEnterAnim: true, scrollBottom: true, scrollSeq: seq });
          if (isCanceled()) return;
          finishBottomJump();
        } finally {
          if (!isCanceled()) {
            superJumpHiding = false;
            updateSuperJump({ dist: 0 });
          }
        }
        return;
      }

      if (skippedUnreadReturn && !anchorWin) {
        const ret = skippedUnreadReturn;
        const unreadNow = computeUnreadInfo();
        if (unreadNow.count <= 0) {
          skippedUnreadReturn = null;
          updateSuperJump();
          return;
        }
        const box = $("#super-thread");
        const resolveReturnTarget = () => {
          const r = resolveSkippedUnreadTarget(sc, ret, computeUnreadInfo());
          return r?.el ? r : null;
        };
        const initTarget = resolveSkippedUnreadTarget(sc, ret, unreadNow);
        const targetId = initTarget?.targetId || ret.anchorId || unreadNow.firstUnreadId;
        const resolved = initTarget?.el ? initTarget : null;
        if (!resolved) {
          skippedUnreadReturn = null;
          updateSuperJump();
          if (targetId) await jumpToEntry(targetId);
          return;
        }
        ret.returning = true;
        ScrollController.releaseBottomStick();
        superJumpHiding = false;
        updateSuperJump();
        let res = "canceled";
        try {
          res = await smartScrollCalico(sc, resolved.wantTop, {
            seq,
            isCanceled: () => skippedUnreadReturn !== ret,
            markMs: 420,
            remeasureTarget: () => resolveReturnTarget()?.wantTop,
          });
        } catch {
          res = "canceled";
        }
        const interrupted = res === "canceled" || isCanceled();
        if (interrupted) {
          if (!isCanceled() && skippedUnreadReturn === ret) {
            if (!anchorWin && hasReachedSkippedUnreadAnchor(sc, box)) {
              skippedUnreadReturn = null;
            } else {
              ret.returning = false;
            }
            updateSuperJump();
          }
          return;
        }
        if (skippedUnreadReturn === ret) skippedUnreadReturn = null;
        captureViewScroll("calico", null, navCur);
        syncCalicoResizeBaseline();
        updateSuperJump();
        pulseUnreadLanded(resolveReturnTarget()?.el || resolved.el);
        return;
      }

      const box = $("#super-thread");
      const target = computeUnreadJumpTarget(sc, box);
      if (target?.isStage1) {
        ScrollController.releaseBottomStick();
        superJumpHiding = false;
        await smartScrollCalico(sc, target.wantTop, {
          seq,
          markMs: 420,
          remeasureTarget: () => computeUnreadJumpTarget(sc, box)?.wantTop,
        });
        if (isCanceled()) return;
        captureViewScroll("calico", null, navCur);
        syncCalicoResizeBaseline();
        updateSuperJump();
        pulseUnreadLanded(computeUnreadJumpTarget(sc, box)?.anchorEl || target.anchorEl);
        return;
      }

      cancelOlderRecheckRAF();
      olderCommitChainLatch = false;
      ScrollController.armBottomStick();
      superJumpHiding = true;
      updateSuperJump();
      try {
        const bottomTarget = Math.max(0, sc.scrollHeight - sc.clientHeight);
        await smartScrollCalico(sc, bottomTarget, {
          seq,
          remeasureTarget: () => Math.max(0, sc.scrollHeight - sc.clientHeight),
        });
        if (isCanceled()) return;
        finishBottomJump();
        superJumpHiding = false;
        maybeTrimOlderAtBottom(sc);
      } finally {
        if (!isCanceled()) {
          superJumpHiding = false;
          updateSuperJump();
        }
      }
    });
  }

