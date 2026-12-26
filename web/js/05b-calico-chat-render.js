  // ───────────────────────────── Calico main conversation: initial anchor & in-place DOM patch
  function cancelInitialAnchor() {
    if (!ScrollController.initialAnchor) return;
    clearTimeout(ScrollController.initialAnchor.timer);
    try { ScrollController.initialAnchor.ro?.disconnect?.(); } catch {}
    ScrollController.initialAnchor = null;
  }
  function hasPendingUnreadImages(box, sepEl) {
    if (!box || !sepEl || typeof box.querySelectorAll !== "function") return false;
    const canCompare = typeof sepEl.compareDocumentPosition === "function";
    const afterSep = (el) => !canCompare || !!(sepEl.compareDocumentPosition(el) & 4);
    for (const img of box.querySelectorAll("img") || []) {
      if (!img) continue;
      const hasSrc = !!img.getAttribute?.("src");
      const pendingThumb = !hasSrc && !!img.parentElement?.classList?.contains?.("thumb") && !img.parentElement.classList.contains("broken");
      if (!pendingThumb && !(hasSrc && img.complete === false)) continue;
      if (afterSep(img)) return true;
    }
    for (const el of box.querySelectorAll(".rv-mermaid.is-pending, .rv-svg.is-pending, .md-math-pending, video.att-video-el") || []) {
      if (!el) continue;
      if (el.tagName === "VIDEO" && ((el.readyState || 0) >= 1 || el.closest?.(".att-video-card")?.classList?.contains("is-ready"))) continue;
      if (afterSep(el)) return true;
    }
    return false;
  }
  function placeUnreadAnchor(scroller, sepEl, preRead = null) {
    const sh = preRead ? preRead.scrollHeight : scroller.scrollHeight;
    const ch = preRead ? preRead.clientHeight : scroller.clientHeight;
    const curST = preRead ? preRead.scrollTop : scroller.scrollTop;
    const maxTop = Math.max(0, sh - ch);
    const sr = preRead?.scRect || scroller.getBoundingClientRect();
    const sepRect = preRead?.sepRect || sepEl.getBoundingClientRect();
    const sepTop = curST + (sepRect.top - sr.top);
    const wantTop = Math.max(0, Math.min(maxTop, sepTop - UNREAD_TOP_PAD));
    // Whenever scrolling all the way to bottom already keeps #unread-sep
    // completely inside the viewport, all unread messages fit in one screen.
    const fitsAtBottom = maxTop <= 0 || sepTop - UNREAD_TOP_PAD >= maxTop;
    if (fitsAtBottom) {
      ScrollController.clearRestore();
      ScrollController.setBottomStick(true);
      ScrollController.snapToBottom(scroller, 120, preRead ? sh : -1, preRead ? ch : -1);
      return { fitsAtBottom: true, wantTop: maxTop };
    }
    ScrollController.setBottomStick(false);
    ScrollController.writeTop(scroller, wantTop, { markMs: 240, knownTop: preRead ? wantTop : null });
    return { fitsAtBottom: false, wantTop };
  }
  function applyInitialAnchor(fromResize = false) {
    if (!calicoInitialAnchor) return;
    if (view !== "calico") { cancelInitialAnchor(); return; }
    if (isMainOverlayBlocked() || pendingUnreadAnchorOnVisible) return;
    if (performance.now() > calicoInitialAnchor.until) { cancelInitialAnchor(); return; }
    if (activeThreadRoot || calicoLayoutLock || olderBusy) return;
    const box = $("#super-thread"), sc = box?.parentElement;
    if (!sc || sc.clientHeight <= 0) return;
    if (isCalicoAutoScrollLocked(box)) { cancelInitialAnchor(); return; }
    const sh = sc.scrollHeight, ch = sc.clientHeight;
    if (fromResize && sh === calicoInitialAnchor.lastH && ch === calicoInitialAnchor.lastCH) {
      if (calicoInitialAnchor.mode === "bottom" && sh - sc.scrollTop - ch <= 1) return;
    }
    calicoInitialAnchor.lastH = sh;
    calicoInitialAnchor.lastCH = ch;
    if (calicoInitialAnchor.mode === "bottom") {
      ScrollController.snapToBottom(sc, 120);
      const snap = { routeKey: "calico", atBottom: true, scrollTop: sc.scrollTop, anchorId: "", anchorOffset: 0, readCursorId: readCursorId || "", wasUnreadAnchor: false };
      if (typeof navCur === "number") scrollByIdx.set(navCur, snap);
      scrollByRoute.set("calico", snap);
      updateSuperJump();
      maybeScheduleReadAtBottom(computeUnreadInfo().count > 0 ? { deferCursor: true } : undefined);
      if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
      return;
    }
    const sepEl = sessionUnreadMarkerId ? $("#unread-sep", box) : null;
    if (!sepEl) { cancelInitialAnchor(); return; }
    const placed = placeUnreadAnchor(sc, sepEl);
    if (placed.fitsAtBottom) {
      // Keep mode as "unread-auto" rather than locking one-way to "bottom" so
      // late-loading images expanding below #unread-sep can flip back cleanly.
      calicoInitialAnchor.mode = "unread-auto";
      calicoInitialAnchor.atBottom = true;
      ScrollController.clearRestore();
      const snap = { routeKey: "calico", atBottom: true, scrollTop: sc.scrollTop, anchorId: "", anchorOffset: 0, readCursorId: readCursorId || "", wasUnreadAnchor: false };
      if (typeof navCur === "number") scrollByIdx.set(navCur, snap);
      scrollByRoute.set("calico", snap);
      if (!hasPendingUnreadImages(box, sepEl)) {
        maybeScheduleReadAtBottom({ deferCursor: true });
      }
    } else {
      calicoInitialAnchor.mode = "unread";
      calicoInitialAnchor.atBottom = false;
      if (pendingReadDeferCursor || readSyncTimer) cancelPendingChatRead();
      ScrollController.setRestore({
        unreadSep: true,
        anchorId: sessionUnreadMarkerId,
        anchorOffset: UNREAD_TOP_PAD,
        atBottom: false,
        scrollTop: placed.wantTop,
        until: calicoInitialAnchor.until,
      });
      captureViewScroll("calico", null, navCur);
    }
    updateSuperJump();
    if (_hasAnyTopicUnread) syncTopicReadFromMainViewport({ allowDwellArm: true });
  }
  function beginInitialAnchor(mode, opts = {}) {
    cancelInitialAnchor();
    const box = $("#super-thread"), sc = box?.parentElement;
    if (!box || !sc) return;
    const until = performance.now() + INITIAL_ANCHOR_MS;
    let ro = null;
    if (typeof ResizeObserver === "function") {
      ro = new ResizeObserver(() => { applyInitialAnchor(true); });
      try { ro.observe(box); } catch {}
      try { ro.observe(sc); } catch {}
    }
    const timer = setTimeout(() => {
      const wasAutoBottom = calicoInitialAnchor?.mode === "unread-auto" && calicoInitialAnchor.atBottom;
      cancelInitialAnchor();
      syncCalicoResizeBaseline();
      if (wasAutoBottom) maybeScheduleReadAtBottom({ deferCursor: true });
    }, INITIAL_ANCHOR_MS);
    calicoInitialAnchor = { mode, atBottom: mode === "bottom" || !!opts.atBottom, until, timer, ro, lastH: sc.scrollHeight, lastCH: sc.clientHeight };
  }

  let superBodyKey = "", superDomGen = 0;
  let _superPatchTpl = null;
  function canPatchSuperDom(box) {
    if (!box || typeof box.insertBefore !== "function" || typeof box.replaceChild !== "function"
      || typeof box.removeChild !== "function" || typeof box.appendChild !== "function") {
      return false;
    }
    if (typeof document?.createElement !== "function") return false;
    if (!_superPatchTpl) {
      const tpl = document.createElement("template");
      if (!tpl || !tpl.content) return false;
      _superPatchTpl = tpl;
    }
    return true;
  }
  function parseSuperNode(html) {
    if (!_superPatchTpl && typeof document?.createElement === "function") {
      const tpl = document.createElement("template");
      if (tpl && tpl.content) _superPatchTpl = tpl;
    }
    if (!_superPatchTpl) return null;
    _superPatchTpl.innerHTML = html;
    return _superPatchTpl.content.firstElementChild;
  }
  const PIN_EYEBROW_FALLBACK_MS = 260;
  function renderPinEyebrowHtml(open = true) {
    const lbl = esc(tx("calico.pinned", "书签"));
    return `<div class="pin-eyebrow${open ? " is-open" : ""}"${open ? "" : ' aria-hidden="true"'}><div class="pin-eyebrow-inner"><div class="pin-ind">${ICON_PIN}<span>${lbl}</span></div></div></div>`;
  }
  function findDirectPinEyebrow(hostEl) {
    if (!hostEl) return null;
    for (let ch = hostEl.firstElementChild; ch; ch = ch.nextElementSibling) {
      if (ch.classList?.contains?.("pin-eyebrow")) return ch;
    }
    return null;
  }
  function cancelPinEyebrowTimers(pinEl) {
    if (!pinEl) return;
    pinEl._pinAnimGen = (pinEl._pinAnimGen || 0) + 1;
    if (pinEl._pinOpenRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(pinEl._pinOpenRAF);
      pinEl._pinOpenRAF = 0;
    }
    if (pinEl._pinCloseTimer) {
      clearTimeout(pinEl._pinCloseTimer);
      pinEl._pinCloseTimer = 0;
    }
    if (pinEl._pinCloseOnEnd && typeof pinEl.removeEventListener === "function") {
      pinEl.removeEventListener("transitionend", pinEl._pinCloseOnEnd);
      pinEl._pinCloseOnEnd = null;
    }
  }
  function syncPinEyebrowLabel(pinEl) {
    const span = pinEl?.querySelector?.(".pin-ind span");
    if (!span) return;
    const want = tx("calico.pinned", "书签");
    if (span.textContent !== want) span.textContent = want;
  }
  function patchPinEyebrowInPlace(hostEl, wantPinned, opts = null) {
    if (!hostEl) return { layoutChanged: false };
    const want = !!wantPinned;
    const animate = opts?.animate !== false && !prefersReducedMotion();
    const curPin = findDirectPinEyebrow(hostEl);
    if (want) {
      if (curPin && curPin.parentNode === hostEl) {
        syncPinEyebrowLabel(curPin);
        if (curPin.classList?.contains?.("is-closing")) {
          cancelPinEyebrowTimers(curPin);
          curPin.classList?.remove?.("is-closing");
          curPin.removeAttribute?.("aria-hidden");
          curPin.classList?.add?.("is-open");
          return { layoutChanged: true };
        }
        if (!curPin.classList?.contains?.("is-open")) {
          if (!animate || !curPin._pinOpenRAF) {
            cancelPinEyebrowTimers(curPin);
            curPin.removeAttribute?.("aria-hidden");
            curPin.classList?.add?.("is-open");
            return { layoutChanged: true };
          }
        }
        return { layoutChanged: false };
      }
      const pinEl = parseSuperNode(renderPinEyebrowHtml(!animate));
      if (!pinEl) return { layoutChanged: false };
      const refEl = hostEl.firstElementChild || null;
      if (refEl && refEl.parentNode === hostEl) hostEl.insertBefore(pinEl, refEl);
      else hostEl.insertBefore(pinEl, hostEl.firstChild || null);
      if (animate) {
        const gen = (pinEl._pinAnimGen = (pinEl._pinAnimGen || 0) + 1);
        const openNow = () => {
          pinEl._pinOpenRAF = 0;
          if (pinEl._pinAnimGen !== gen || pinEl.parentNode !== hostEl) return;
          pinEl.removeAttribute?.("aria-hidden");
          pinEl.classList?.add?.("is-open");
        };
        if (typeof requestAnimationFrame === "function") {
          pinEl._pinOpenRAF = requestAnimationFrame(() => {
            pinEl._pinOpenRAF = 0;
            if (pinEl._pinAnimGen !== gen || pinEl.parentNode !== hostEl) return;
            pinEl._pinOpenRAF = requestAnimationFrame(openNow);
          });
        } else {
          openNow();
        }
      }
      return { layoutChanged: true };
    }
    if (!curPin || curPin.parentNode !== hostEl) return { layoutChanged: false };
    if (curPin.classList?.contains?.("is-closing")) {
      if (!animate) {
        cancelPinEyebrowTimers(curPin);
        if (curPin.parentNode === hostEl) hostEl.removeChild(curPin);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const wasOpen = !!curPin.classList?.contains?.("is-open");
    cancelPinEyebrowTimers(curPin);
    if (!animate || !wasOpen) {
      hostEl.removeChild(curPin);
      return { layoutChanged: true };
    }
    const gen = curPin._pinAnimGen;
    curPin.classList?.remove?.("is-open");
    curPin.classList?.add?.("is-closing");
    curPin.setAttribute?.("aria-hidden", "true");
    let done = false;
    const finish = () => {
      if (done || curPin._pinAnimGen !== gen) return;
      done = true;
      cancelPinEyebrowTimers(curPin);
      if (curPin.parentNode === hostEl) hostEl.removeChild(curPin);
    };
    if (typeof curPin.addEventListener === "function") {
      const onEnd = (ev) => {
        if (ev && ev.target && ev.target !== curPin) return;
        if (ev && ev.propertyName && ev.propertyName !== "opacity") return;
        finish();
      };
      curPin._pinCloseOnEnd = onEnd;
      curPin.addEventListener("transitionend", onEnd);
    }
    curPin._pinCloseTimer = setTimeout(finish, PIN_EYEBROW_FALLBACK_MS);
    return { layoutChanged: true };
  }
  function findDirectQuoteEl(hostEl) {
    if (!hostEl) return null;
    for (let ch = hostEl.firstElementChild; ch; ch = ch.nextElementSibling) {
      if (ch.classList?.contains?.("re")) return ch;
    }
    return null;
  }
  function findQuoteInsertBefore(hostEl) {
    if (!hostEl) return null;
    for (let ch = hostEl.firstElementChild; ch; ch = ch.nextElementSibling) {
      if (ch.classList?.contains?.("pin-eyebrow") || ch.classList?.contains?.("pin-ind") || ch.classList?.contains?.("src-badge")) continue;
      return ch;
    }
    return null;
  }
  function patchQuoteNodeInPlace(hostEl, item, onBeforeMutate) {
    if (!hostEl || !item) return { layoutChanged: false };
    const oldRe = findDirectQuoteEl(hostEl);
    const wantQuote = !!item.hasQuote;
    if (!wantQuote) {
      if (oldRe && oldRe.parentNode === hostEl) {
        if (typeof onBeforeMutate === "function") onBeforeMutate();
        hostEl.removeChild(oldRe);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const quoteHtml = typeof item.renderQuote === "function" ? item.renderQuote() : "";
    const freshRe = quoteHtml ? parseSuperNode(quoteHtml) : null;
    if (!freshRe) {
      if (oldRe && oldRe.parentNode === hostEl) {
        if (typeof onBeforeMutate === "function") onBeforeMutate();
        hostEl.removeChild(oldRe);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    if (oldRe && oldRe.parentNode === hostEl) {
      if (oldRe.tagName === freshRe.tagName
        && oldRe.classList?.contains("is-ext-quote")
        && freshRe.classList?.contains("is-ext-quote")
        && (oldRe.dataset?.extQuoteToggle || "") === (freshRe.dataset?.extQuoteToggle || "")
        && (oldRe.querySelector?.(".re-ext-main")?.textContent || "") === (freshRe.querySelector?.(".re-ext-main")?.textContent || "")) {
        return { layoutChanged: false };
      }
      if (oldRe.tagName === freshRe.tagName
        && oldRe.tagName === "BUTTON"
        && oldRe.dataset?.openThread === freshRe.dataset?.openThread
        && !!oldRe.classList?.contains("is-topic-bar") === !!freshRe.classList?.contains("is-topic-bar")
        && !!oldRe.classList?.contains("is-topic-cont") === !!freshRe.classList?.contains("is-topic-cont")
        && (oldRe.dataset?.topicTone || "") === (freshRe.dataset?.topicTone || "")) {
        const oldTopic = oldRe.querySelector?.(".re-topic")?.textContent || "";
        const newTopic = freshRe.querySelector?.(".re-topic")?.textContent || "";
        const oldSnip = oldRe.querySelector?.(".re-snip")?.textContent || "";
        const newSnip = freshRe.querySelector?.(".re-snip")?.textContent || "";
        if (oldTopic === newTopic && oldSnip === newSnip) {
          const nextFocus = freshRe.dataset?.focusMsg || "";
          if (nextFocus && oldRe.dataset) oldRe.dataset.focusMsg = nextFocus;
          const nextGoto = freshRe.dataset?.goto || "";
          if (oldRe.dataset) {
            if (nextGoto) oldRe.dataset.goto = nextGoto;
            else delete oldRe.dataset.goto;
          }
          const nextTitle = freshRe.getAttribute?.("title") || "";
          if (nextTitle && oldRe.getAttribute?.("title") !== nextTitle) oldRe.setAttribute("title", nextTitle);
          const oldTail = oldRe.querySelector?.(".re-tail");
          const newTail = freshRe.querySelector?.(".re-tail");
          if (oldTail && newTail) {
            if (oldTail.innerHTML !== newTail.innerHTML) oldTail.innerHTML = newTail.innerHTML;
          } else if (oldTail && !newTail && oldTail.parentNode === oldRe) {
            oldRe.removeChild(oldTail);
          } else if (!oldTail && newTail) {
            oldRe.appendChild(newTail);
          }
          return { layoutChanged: false };
        }
      }
      if (typeof onBeforeMutate === "function") onBeforeMutate();
      hostEl.replaceChild(freshRe, oldRe);
      return { layoutChanged: true };
    }
    if (typeof onBeforeMutate === "function") onBeforeMutate();
    const refEl = findQuoteInsertBefore(hostEl);
    if (refEl && refEl.parentNode === hostEl) hostEl.insertBefore(freshRe, refEl);
    else hostEl.insertBefore(freshRe, hostEl.firstChild);
    return { layoutChanged: true };
  }
  function promoteUserNodeInPlace(el, item, onBeforeMutate, onCaptureFlip) {
    const bubbleRow = el.querySelector?.(":scope > .mine-bubble-row") || null;
    const msgEl = bubbleRow ? bubbleRow.querySelector?.(".msg.user") : el.querySelector?.(".msg.user");
    if (!msgEl) return null;
    const prevPinned = !!el.classList?.contains("is-pinned");
    const ms = item.msgState !== undefined ? item.msgState : (item.silentAck ? { kind: "silent_ack", entryId: item.entryId || "", reason: "", busy: false } : null);
    const wantSilentAck = ms?.kind === "silent_ack";
    const wantReaction = !!(item.hasReaction || (ms && (ms.kind === "reaction" || (ms.kind === "silent_ack" && Array.isArray(ms.reactions) && ms.reactions.some((r) => !r.implicitSilentAck)))));
    const wantMsgState = !!ms && ms.kind !== "silent_ack" && ms.kind !== "reaction";
    const curBar = el.querySelector?.(":scope > .mine-state-bar") || null;
    const curReplyRow = el.querySelector?.(":scope > .mine-reply-row") || null;
    const prevBelowBar = !!curBar;
    const wantBelowBar = userHasBelowStateBar(ms);
    const prevReplyJump = !!curReplyRow;
    const wantReplyJump = !!(item.replyJump && item.replyJump.replyId);
    const hasMedia = el.classList?.contains("has-media");
    const prevHasQuote = !!el.classList?.contains("has-quote");
    const hasQuote = item.hasQuote !== undefined ? !!item.hasQuote : prevHasQuote;
    const isMediaOnly = el.classList?.contains("is-media-only");
    const isQuoteOnly = el.classList?.contains("is-quote-only");
    const quoteChanged = item.quoteSig !== undefined && el._calicoQuoteSig !== item.quoteSig;
    const inPlaceChanged = item.inPlaceHtml !== undefined && el._calicoInPlaceHtml !== item.inPlaceHtml;
    const cmtChanged = item.cmtSig !== undefined && el._calicoCmtSig !== item.cmtSig;
    const structuralLayoutDelta = prevPinned !== !!item.pinned || prevHasQuote !== hasQuote || prevBelowBar !== wantBelowBar || prevReplyJump !== wantReplyJump || cmtChanged;
    if ((structuralLayoutDelta || inPlaceChanged) && typeof onBeforeMutate === "function") onBeforeMutate();
    const keepParked = !!el.classList?.contains("is-layout-parked");
    const nextCls = `mine${hasMedia ? " has-media" : ""}${hasQuote ? " has-quote" : ""}${isMediaOnly ? " is-media-only" : ""}${isQuoteOnly ? " is-quote-only" : ""}${item.pinned ? " is-pinned" : ""}${wantSilentAck ? " has-silent-ack" : ""}${wantReaction ? " has-reaction" : ""}${wantMsgState ? " has-msg-state" : ""}${keepParked ? " is-layout-parked" : ""}`;
    if (el.className !== nextCls) el.className = nextCls;
    if (item.rootId) el.dataset.threadRoot = item.rootId;
    else delete el.dataset.threadRoot;
    if (msgEl.dataset.id !== (item.entryId || "")) msgEl.dataset.id = item.entryId || "";
    if (msgEl.classList?.contains("is-user-fold")) {
      const prevFk = msgEl.dataset.foldKey || "";
      const nextFk = item.entryId || item.key || "";
      if (nextFk && nextFk !== prevFk) {
        msgEl.dataset.foldKey = nextFk;
        if (msgEl.classList.contains("is-expanded") || (prevFk && expandedUserFoldKeys.has(prevFk))) {
          if (prevFk) expandedUserFoldKeys.delete(prevFk);
          expandedUserFoldKeys.add(nextFk);
        }
      }
    }
    let layoutChanged = structuralLayoutDelta;
    if (quoteChanged) {
      const qRes = patchQuoteNodeInPlace(el, item, onBeforeMutate);
      if (qRes.layoutChanged) layoutChanged = true;
      el._calicoQuoteSig = item.quoteSig;
    }
    const curExtRe = el.querySelector?.(":scope > .re.is-ext-quote[data-ext-quote-toggle]");
    if (curExtRe && item.entryId) {
      const prevTk = curExtRe.dataset?.extQuoteToggle || "";
      const nextTk = `main:${item.entryId}`;
      if (nextTk !== prevTk) {
        curExtRe.dataset.extQuoteToggle = nextTk;
        if (curExtRe.classList.contains("is-expanded") || (prevTk && expandedExternalQuoteKeys.has(prevTk))) {
          if (prevTk) expandedExternalQuoteKeys.delete(prevTk);
          expandedExternalQuoteKeys.add(nextTk);
        }
      }
    }
    const curRe = el.querySelector?.(":scope > .re[data-focus-msg]") || el.querySelector?.(".re[data-focus-msg]");
    if (curRe && item.entryId && curRe.dataset.focusMsg !== item.entryId) curRe.dataset.focusMsg = item.entryId;
    const nextTitle = item.at ? fullTime(item.at) : "";
    if (nextTitle) msgEl.setAttribute("title", nextTitle);
    else msgEl.removeAttribute("title");
    const pinRes = patchPinEyebrowInPlace(el, item.pinned);
    if (pinRes.layoutChanged) layoutChanged = true;
    if (bubbleRow) {
      const curPawSlot = bubbleRow.querySelector?.(":scope > .silent-ack-slot");
      patchUserLeftPawSlotInPlace(bubbleRow, curPawSlot, wantReplyJump ? null : ms, null, { immediate: wantReplyJump });
    }
    const barRefEl = curReplyRow || el.querySelector?.(":scope > .inplace-receipts") || el.querySelector?.(":scope > .msg-acts") || null;
    const barRes = patchUserBelowStateBarInPlace(el, curBar, ms, barRefEl);
    if (barRes.layoutChanged) layoutChanged = true;
    const jumpRefEl = el.querySelector?.(":scope > .inplace-receipts") || el.querySelector?.(":scope > .msg-acts") || null;
    const jumpRes = patchUserReplyRowInPlace(el, curReplyRow, item.replyJump || null, wantReplyJump ? ms : null, jumpRefEl);
    if (jumpRes.layoutChanged) layoutChanged = true;
    const oldActs = el.querySelector?.(":scope > .msg-acts") || null;
    const closingCmtForm = !item.cmt?.open ? (el.querySelector?.(":scope > form.reply-inline.is-comment") || null) : null;
    if (closingCmtForm && closingCmtForm.parentNode === el && typeof onCaptureFlip === "function") {
      onCaptureFlip(el, closingCmtForm, null);
    }
    if (inPlaceChanged) {
      const oldInPlace = el.querySelector?.(":scope > .inplace-receipts");
      if (item.inPlaceHtml) {
        const newInPlace = parseSuperNode(item.inPlaceHtml);
        if (newInPlace) {
          if (oldInPlace && oldInPlace.parentNode === el) {
            const ipPatch = patchInPlaceReceiptsInPlace(oldInPlace, newInPlace);
            if (!ipPatch) {
              el.replaceChild(newInPlace, oldInPlace);
              layoutChanged = true;
            } else if (ipPatch.layoutChanged) {
              layoutChanged = true;
            }
          } else if (oldActs && oldActs.parentNode === el) {
            el.insertBefore(newInPlace, oldActs);
            layoutChanged = true;
          } else {
            el.appendChild(newInPlace);
            layoutChanged = true;
          }
        }
      } else if (oldInPlace && oldInPlace.parentNode === el) {
        el.removeChild(oldInPlace);
        layoutChanged = true;
      }
      el._calicoInPlaceHtml = item.inPlaceHtml;
    }
    if (oldActs && oldActs.parentNode === el && el._calicoEntryId === (item.entryId || "") && item.entryId) {
      const wantFocusRoot = item.rootId || "";
      const oldFocusBtn = oldActs.querySelector?.(".focus-btn");
      const copyBtn = oldActs.querySelector?.("[data-copy]");
      if (!wantFocusRoot) {
        if (oldFocusBtn && oldFocusBtn.parentNode === oldActs) oldActs.removeChild(oldFocusBtn);
      } else if (oldFocusBtn && oldFocusBtn.parentNode === oldActs) {
        if (oldFocusBtn.dataset) {
          if (oldFocusBtn.dataset.openThread !== wantFocusRoot) oldFocusBtn.dataset.openThread = wantFocusRoot;
          if (oldFocusBtn.dataset.focusMsg !== item.entryId) oldFocusBtn.dataset.focusMsg = item.entryId;
        }
      } else {
        const nextFocusBtn = parseSuperNode(focusActBtn(item.entryId, wantFocusRoot));
        if (nextFocusBtn) oldActs.insertBefore(nextFocusBtn, copyBtn || null);
      }
      const oldShareBtn = oldActs.querySelector?.(".share-btn[data-share]");
      if (oldShareBtn && oldShareBtn.parentNode === oldActs) oldActs.removeChild(oldShareBtn);
      const citeBtn = oldActs.querySelector?.(".cite-act-btn[data-cite]");
      if (citeBtn) {
        const citeLbl = tx("calico.citeInsert", "插入 # 引用");
        if (citeBtn.getAttribute?.("title") !== citeLbl) {
          citeBtn.setAttribute?.("title", citeLbl);
          citeBtn.setAttribute?.("aria-label", citeLbl);
        }
      }
      const pinBtn = oldActs.querySelector?.(".pin-btn[data-pin]");
      if (pinBtn) {
        const wantPin = !!item.pinned;
        pinBtn.classList?.toggle?.("on", wantPin);
        pinBtn.setAttribute?.("aria-pressed", String(wantPin));
        const pinLbl = wantPin ? tx("calico.unpin", "取消书签") : tx("calico.pin", "加入书签");
        if (pinBtn.getAttribute?.("title") !== pinLbl) {
          pinBtn.setAttribute?.("title", pinLbl);
          pinBtn.setAttribute?.("aria-label", pinLbl);
        }
      }
    } else {
      const footHtml = item.renderFoot ? item.renderFoot() : "";
      if (footHtml) {
        const newFoot = parseSuperNode(footHtml);
        if (newFoot) {
          if (oldActs && oldActs.parentNode === el) el.replaceChild(newFoot, oldActs);
          else {
            const cmtForm = el.querySelector?.(":scope > form.reply-inline.is-comment") || null;
            if (cmtForm && cmtForm.parentNode === el) el.insertBefore(newFoot, cmtForm);
            else el.appendChild(newFoot);
          }
        }
        if (!oldActs || oldActs.className !== newFoot?.className) layoutChanged = true;
      } else if (oldActs && oldActs.parentNode === el) {
        el.removeChild(oldActs);
        layoutChanged = true;
      }
    }
    if (typeof patchInlineCommentFormInPlace === "function" && patchInlineCommentFormInPlace(el, el, item)) layoutChanged = true;
    el._calicoSig = item.sig;
    el._calicoKey = item.key;
    el._calicoEntryId = item.entryId || "";
    return { layoutChanged };
  }
  function findCalicoFootEl(msgEl) {
    if (!msgEl) return null;
    const lastCh = msgEl.lastElementChild;
    if (lastCh && lastCh.classList?.contains("msg-acts")) return lastCh;
    const found = msgEl.querySelector?.(":scope > .msg-acts") || null;
    return found && found.parentNode === msgEl ? found : null;
  }
  // The in-place comment rail (1px threadlets + inline comment input) lives
  // after .msg-acts so the action bar stays right under the body text.
  const isCalicoTailEl = (n) => !!(n && (n.classList?.contains?.("inplace-receipts")
    || (n.classList?.contains?.("reply-inline") && n.classList?.contains?.("is-comment"))));
  function calicoTailOnly(foot) {
    for (let n = foot?.nextElementSibling; n; n = n.nextElementSibling) {
      if (!isCalicoTailEl(n)) return false;
    }
    return true;
  }
  function patchInlineCommentFormInPlace(el, hostEl, item) {
    if (!hostEl || !item || item.cmtSig === undefined || el._calicoCmtSig === item.cmtSig) return false;
    let layoutChanged = false;
    const oldForm = hostEl.querySelector?.(":scope > form.reply-inline.is-comment") || null;
    const hasOld = !!(oldForm && oldForm.parentNode === hostEl);
    const wantForm = !!item.cmt?.open;
    if (hasOld && !wantForm) {
      hostEl.removeChild(oldForm);
      layoutChanged = true;
    } else if (wantForm && !hasOld) {
      const html = typeof item.renderCmt === "function" ? item.renderCmt() : "";
      const newForm = html ? parseSuperNode(html) : null;
      if (newForm) {
        hostEl.appendChild(newForm);
        layoutChanged = true;
      }
    } else if (wantForm && hasOld) {
      const html = typeof item.renderCmt === "function" ? item.renderCmt() : "";
      const freshForm = html ? parseSuperNode(html) : null;
      if (freshForm) {
        const oldQ = oldForm.querySelector?.(":scope > .ri-quote") || null;
        const freshQ = freshForm.querySelector?.(":scope > .ri-quote") || null;
        oldForm.classList?.toggle?.("has-quote", !!freshQ);
        if (freshQ && !oldQ) {
          const ref = oldForm.querySelector?.(":scope > .ri-files, :scope > .ri-row") || null;
          if (ref && ref.parentNode === oldForm) oldForm.insertBefore(freshQ, ref);
          else oldForm.insertBefore(freshQ, oldForm.firstElementChild || null);
          layoutChanged = true;
        } else if (!freshQ && oldQ && oldQ.parentNode === oldForm) {
          oldForm.removeChild(oldQ);
          layoutChanged = true;
        } else if (freshQ && oldQ) {
          const ot = oldQ.querySelector?.(".ri-quote-txt"), nt = freshQ.querySelector?.(".ri-quote-txt");
          if (ot && nt) {
            if (ot.textContent !== nt.textContent) ot.textContent = nt.textContent;
            const nTitle = nt.getAttribute?.("title") || "";
            if (ot.getAttribute?.("title") !== nTitle) ot.setAttribute?.("title", nTitle);
          }
          const ox = oldQ.querySelector?.(".ri-quote-x"), nx = freshQ.querySelector?.(".ri-quote-x");
          if (ox && nx) {
            const xTitle = nx.getAttribute?.("title") || "";
            if (ox.getAttribute?.("title") !== xTitle) {
              ox.setAttribute?.("title", xTitle);
              ox.setAttribute?.("aria-label", xTitle);
            }
          }
        }
        const oTa = oldForm.querySelector?.("[data-inline-input]"), nTa = freshForm.querySelector?.("[data-inline-input]");
        if (oTa && nTa) {
          const ph = nTa.getAttribute?.("placeholder");
          if (ph != null && oTa.getAttribute?.("placeholder") !== ph) oTa.setAttribute?.("placeholder", ph);
        }
        for (const sel of ["[data-inline-attach]", "[data-inline-send]"]) {
          const oa = oldForm.querySelector?.(sel), na = freshForm.querySelector?.(sel);
          if (oa && na) {
            if (oa.title !== na.title) oa.title = na.title;
            const ar = na.getAttribute?.("aria-label");
            if (ar != null && oa.getAttribute?.("aria-label") !== ar) oa.setAttribute?.("aria-label", ar);
          }
        }
      }
    }
    el._calicoCmtSig = item.cmtSig;
    return layoutChanged;
  }
  function patchCalicoTailInPlace(el, msgEl, foot, item, onCaptureFlip = null, pendingRemoveOptsEl = null) {
    let layoutChanged = false;
    const findForm = () => {
      const f = msgEl.querySelector?.(":scope > form.reply-inline.is-comment") || null;
      return f && f.parentNode === msgEl ? f : null;
    };
    let removedPending = false;
    const removePendingOpts = () => {
      if (!removedPending && pendingRemoveOptsEl && pendingRemoveOptsEl.parentNode === msgEl) {
        msgEl.removeChild(pendingRemoveOptsEl);
        removedPending = true;
        layoutChanged = true;
      }
    };
    if (item.inPlaceHtml !== undefined && el._calicoInPlaceHtml !== item.inPlaceHtml) {
      const oldInPlace = msgEl.querySelector?.(":scope > .inplace-receipts");
      if (item.inPlaceHtml) {
        const newInPlace = parseSuperNode(item.inPlaceHtml);
        if (newInPlace) {
          if (pendingRemoveOptsEl && typeof onCaptureFlip === "function") {
            onCaptureFlip(el, pendingRemoveOptsEl, newInPlace);
          }
          removePendingOpts();
          if (oldInPlace && oldInPlace.parentNode === msgEl) {
            const ipPatch = patchInPlaceReceiptsInPlace(oldInPlace, newInPlace);
            if (!ipPatch) {
              const oldRr = oldInPlace.querySelector?.("details.reply-receipt");
              const newRr = newInPlace.querySelector?.("details.reply-receipt");
              if (oldRr && newRr && oldRr.open) newRr.open = true;
              msgEl.replaceChild(newInPlace, oldInPlace);
              if (typeof observeThumbs === "function") observeThumbs(newInPlace);
              layoutChanged = true;
            } else if (ipPatch.layoutChanged) {
              layoutChanged = true;
            }
          } else {
            const ref = findForm() || (foot && foot.parentNode === msgEl ? foot.nextElementSibling : null);
            if (ref) msgEl.insertBefore(newInPlace, ref);
            else msgEl.appendChild(newInPlace);
            if (typeof observeThumbs === "function") observeThumbs(newInPlace);
            layoutChanged = true;
          }
        }
      } else if (oldInPlace && oldInPlace.parentNode === msgEl) {
        msgEl.removeChild(oldInPlace);
        layoutChanged = true;
      }
      el._calicoInPlaceHtml = item.inPlaceHtml;
    }
    removePendingOpts();
    if (patchInlineCommentFormInPlace(el, msgEl, item)) layoutChanged = true;
    return layoutChanged;
  }
  function patchCalicoActsInPlace(actsEl, item) {
    if (!actsEl || !item?.entryId) return false;
    const reBtn = actsEl.querySelector?.(".re-btn[data-re]");
    const copyBtn = actsEl.querySelector?.("[data-copy]");
    const clapBtn = actsEl.querySelector?.(".clap-btn[data-clap]");
    const downvoteBtn = actsEl.querySelector?.(".downvote-btn[data-downvote]");
    const dvNoteBtn = actsEl.querySelector?.(".dv-note-btn[data-dv-note]");
    if (!reBtn || reBtn.parentNode !== actsEl || reBtn.dataset?.re !== item.entryId) return false;
    if (!copyBtn || copyBtn.parentNode !== actsEl || !clapBtn || clapBtn.parentNode !== actsEl || !downvoteBtn || downvoteBtn.parentNode !== actsEl || !dvNoteBtn || dvNoteBtn.parentNode !== actsEl) return false;

    const oldGroundingBtn = actsEl.querySelector?.(":scope > .grounding-btn") || actsEl.querySelector?.(".grounding-btn");
    const wantGroundingSig = item.hasGrounding ? (item.groundingSig || "") : "";
    if (!wantGroundingSig) {
      if (oldGroundingBtn && oldGroundingBtn.parentNode === actsEl) actsEl.removeChild(oldGroundingBtn);
    } else if (!oldGroundingBtn || oldGroundingBtn.parentNode !== actsEl || (oldGroundingBtn.dataset?.groundingSig || "") !== wantGroundingSig) {
      const grEntry = item.entry || findChatEntryById(item.entryId);
      if (oldGroundingBtn && oldGroundingBtn.parentNode === actsEl
        && (oldGroundingBtn.dataset?.groundingVerify || "") === (item.entryId || "")
        && grEntry && typeof applyGroundingHintBtnState === "function"
        && applyGroundingHintBtnState(oldGroundingBtn, grEntry)) {
        // Updated in-place to preserve keyboard focus and CSS transitions.
      } else {
        const nextGrHtml = grEntry && typeof renderGroundingHintBtnHtml === "function" ? renderGroundingHintBtnHtml(grEntry, "main") : "";
        const nextGrBtn = nextGrHtml ? parseSuperNode(nextGrHtml) : null;
        if (nextGrBtn) {
          if (oldGroundingBtn && oldGroundingBtn.parentNode === actsEl) actsEl.replaceChild(nextGrBtn, oldGroundingBtn);
          else actsEl.insertBefore(nextGrBtn, actsEl.firstElementChild || clapBtn);
        } else if (oldGroundingBtn && oldGroundingBtn.parentNode === actsEl) {
          actsEl.removeChild(oldGroundingBtn);
        }
      }
    }

    const oldCopyOpenBtn = actsEl.querySelector?.(".copy-open-btn");
    const wantCopyOpenTarget = item.hasCoCheck ? null : item.copyOpenTarget;
    const wantCopyOpenUrl = item.hasCoCheck ? "" : (item.copyOpenUrl || "");
    const wantCopyOpenHandoff = item.hasCoCheck ? false : !!item.copyOpenHandoff;
    const wantCopyOpenLabel = wantCopyOpenTarget?.label || "";
    if (!wantCopyOpenUrl) {
      if (oldCopyOpenBtn && oldCopyOpenBtn.parentNode === actsEl) actsEl.removeChild(oldCopyOpenBtn);
    } else if (oldCopyOpenBtn && oldCopyOpenBtn.parentNode === actsEl
      && (oldCopyOpenBtn.dataset?.sourceUrl || "") === wantCopyOpenUrl
      && (oldCopyOpenBtn.dataset?.sourceHandoff === "1") === wantCopyOpenHandoff
      && (oldCopyOpenBtn.dataset?.sourceLabel || "") === wantCopyOpenLabel) {
      applyCopyOpenBtnState(oldCopyOpenBtn, !!item.copyOpenUsed, wantCopyOpenTarget || null);
    } else {
      const targetObj = wantCopyOpenTarget || { url: wantCopyOpenUrl, handoff: wantCopyOpenHandoff, label: wantCopyOpenLabel };
      const nextCopyOpenHtml = renderCopyOpenBtnHtml(item.entryId, targetObj, "main");
      const nextCopyOpenBtn = nextCopyOpenHtml ? parseSuperNode(nextCopyOpenHtml) : null;
      if (nextCopyOpenBtn) {
        if (oldCopyOpenBtn && oldCopyOpenBtn.parentNode === actsEl) actsEl.replaceChild(nextCopyOpenBtn, oldCopyOpenBtn);
        else actsEl.insertBefore(nextCopyOpenBtn, clapBtn || actsEl.firstElementChild);
      } else if (oldCopyOpenBtn && oldCopyOpenBtn.parentNode === actsEl) {
        actsEl.removeChild(oldCopyOpenBtn);
      }
    }

    applyClapBtnState(clapBtn, item.claps);
    applyDownvoteBtnState(downvoteBtn, !!item.downvoted, !!item.dvNote, dvNoteBtn);

    const copyLbl = tx("common.copy", "复制");
    if (copyBtn.getAttribute?.("title") !== copyLbl) {
      copyBtn.setAttribute?.("title", copyLbl);
      copyBtn.setAttribute?.("aria-label", copyLbl);
    }
    const reLbl = tx("calico.comment", "评论");
    if (reBtn.getAttribute?.("title") !== reLbl) {
      reBtn.setAttribute?.("title", reLbl);
      reBtn.setAttribute?.("aria-label", reLbl);
    }
    if (typeof applyCommentBtnState === "function") applyCommentBtnState(reBtn, item.cmt || null);
    const citeBtn = actsEl.querySelector?.(".cite-act-btn[data-cite]");
    if (citeBtn && citeBtn.parentNode === actsEl) {
      const citeLbl = tx("calico.citeInsert", "插入 # 引用");
      if (citeBtn.getAttribute?.("title") !== citeLbl) {
        citeBtn.setAttribute?.("title", citeLbl);
        citeBtn.setAttribute?.("aria-label", citeLbl);
      }
    }
    const shareBtn = actsEl.querySelector?.(".share-btn[data-share]");
    if (shareBtn && shareBtn.parentNode === actsEl) {
      const shareLbl = tx("share.btnTitle", "生成分享图");
      if (shareBtn.getAttribute?.("title") !== shareLbl) {
        shareBtn.setAttribute?.("title", shareLbl);
        shareBtn.setAttribute?.("aria-label", shareLbl);
      }
    }

    const wantFocusRoot = item.rootId || "";
    const oldFocusBtn = actsEl.querySelector?.(".focus-btn");
    const oldPinBtn = actsEl.querySelector?.(".pin-btn[data-pin]");
    const oldTimeRef = actsEl.querySelector?.(".t");
    if (!wantFocusRoot) {
      if (oldFocusBtn && oldFocusBtn.parentNode === actsEl) actsEl.removeChild(oldFocusBtn);
    } else if (oldFocusBtn && oldFocusBtn.parentNode === actsEl) {
      if (oldFocusBtn.dataset) {
        if (oldFocusBtn.dataset.openThread !== wantFocusRoot) oldFocusBtn.dataset.openThread = wantFocusRoot;
        if (oldFocusBtn.dataset.focusMsg !== item.entryId) oldFocusBtn.dataset.focusMsg = item.entryId;
      }
      const focusLbl = tx("calico.focusThread", "话题专注");
      if (oldFocusBtn.getAttribute?.("title") !== focusLbl) {
        oldFocusBtn.setAttribute?.("title", focusLbl);
        oldFocusBtn.setAttribute?.("aria-label", focusLbl);
      }
    } else {
      const nextFocusBtn = parseSuperNode(focusActBtn(item.entryId, wantFocusRoot));
      if (nextFocusBtn) actsEl.insertBefore(nextFocusBtn, oldPinBtn || oldTimeRef || null);
    }

    const wantPinned = !!item.pinned;
    if (oldPinBtn && oldPinBtn.parentNode === actsEl) {
      oldPinBtn.classList?.toggle?.("on", wantPinned);
      const wantPressed = String(wantPinned);
      if (oldPinBtn.getAttribute?.("aria-pressed") !== wantPressed) oldPinBtn.setAttribute?.("aria-pressed", wantPressed);
      const pinLbl = wantPinned ? tx("calico.unpin", "取消书签") : tx("calico.pin", "加入书签");
      if (oldPinBtn.getAttribute?.("title") !== pinLbl) {
        oldPinBtn.setAttribute?.("title", pinLbl);
        oldPinBtn.setAttribute?.("aria-label", pinLbl);
      }
    } else {
      const nextPinBtn = parseSuperNode(pinActBtn(item.entryId, wantPinned));
      if (nextPinBtn) actsEl.insertBefore(nextPinBtn, oldTimeRef || null);
    }

    if (item.at !== undefined) {
      const oldTime = actsEl.querySelector?.(".t");
      const wantTime = item.at ? sepTime(item.at) : "";
      if (!wantTime) {
        if (oldTime && oldTime.parentNode === actsEl) actsEl.removeChild(oldTime);
      } else if (oldTime && oldTime.parentNode === actsEl) {
        if (oldTime.textContent !== wantTime) oldTime.textContent = wantTime;
      } else {
        const nextTime = parseSuperNode(`<span class="t">${esc(wantTime)}</span>`);
        if (nextTime) actsEl.appendChild(nextTime);
      }
    }
    return true;
  }
  function patchCalicoFootInPlace(msgEl, oldFoot, item) {
    if (oldFoot && oldFoot.parentNode === msgEl && item.entryId
      && oldFoot.classList?.contains?.("msg-acts") && patchCalicoActsInPlace(oldFoot, item)) {
      return { layoutChanged: false };
    }
    const footHtml = item.renderFoot ? item.renderFoot() : "";
    if (footHtml) {
      const newFoot = parseSuperNode(footHtml);
      if (newFoot) {
        if (oldFoot && oldFoot.parentNode === msgEl) msgEl.replaceChild(newFoot, oldFoot);
        else {
          let firstTail = null;
          for (const ch of msgEl.children || []) { if (isCalicoTailEl(ch)) { firstTail = ch; break; } }
          if (firstTail) msgEl.insertBefore(newFoot, firstTail);
          else msgEl.appendChild(newFoot);
        }
      }
      return { layoutChanged: !oldFoot || oldFoot.className !== newFoot?.className };
    }
    if (oldFoot && oldFoot.parentNode === msgEl) {
      msgEl.removeChild(oldFoot);
      return { layoutChanged: true };
    }
    return { layoutChanged: false };
  }
  function patchCalicoContentInPlace(el, item, onBeforeMutate) {
    if (!el || !item?.canPromoteCalicoInPlace) return null;
    const msgEl = el.querySelector?.(".msg.assistant");
    if (!msgEl || msgEl.parentNode !== el) return null;
    const oldFoot = findCalicoFootEl(msgEl);
    if (!oldFoot || oldFoot.parentNode !== msgEl || !calicoTailOnly(oldFoot)) return null;

    const fresh = parseSuperNode(item.render());
    if (!fresh) return null;
    const freshMsg = fresh.querySelector?.(".msg.assistant");
    if (!freshMsg || freshMsg.parentNode !== fresh || !freshMsg.firstChild) return null;
    const freshFoot = findCalicoFootEl(freshMsg);
    if (freshFoot && !calicoTailOnly(freshFoot)) return null;

    if (typeof onBeforeMutate === "function") onBeforeMutate();
    if (typeof el._finishEnter === "function") el._finishEnter();

    const keepParked = !!el.classList?.contains("is-layout-parked");
    const wantCls = keepParked ? `${fresh.className} is-layout-parked` : fresh.className;
    if (el.className !== wantCls) el.className = wantCls;
    if (item.rootId) el.dataset.threadRoot = item.rootId;
    else delete el.dataset.threadRoot;
    const oldAv = el.querySelector?.(":scope > .avatar") || el.querySelector?.(".avatar");
    const freshAv = fresh.querySelector?.(":scope > .avatar") || fresh.querySelector?.(".avatar");
    if (oldAv && oldAv.parentNode === el && freshAv && oldAv.innerHTML !== freshAv.innerHTML) {
      oldAv.innerHTML = freshAv.innerHTML;
    }
    patchPinEyebrowInPlace(el, item.pinned);

    if (msgEl.dataset && msgEl.dataset.id !== (item.entryId || "")) msgEl.dataset.id = item.entryId || "";
    const nextTitle = freshMsg.getAttribute?.("title") || "";
    if (nextTitle) {
      if (msgEl.getAttribute?.("title") !== nextTitle) msgEl.setAttribute("title", nextTitle);
    } else if (msgEl.hasAttribute?.("title")) {
      msgEl.removeAttribute("title");
    }

    carryRichVisualState(msgEl, freshMsg);

    const liveAnchorKey = (node, isLive) => {
      if (!node || node.nodeType !== 1) return "";
      if (node.classList?.contains?.("re")) {
        return "re:" + (node.outerHTML || "");
      }
      if (node.hasAttribute?.("data-file-gallery-wrap") && node.dataset?.gallerySig) {
        return "gal:" + node.dataset.gallerySig;
      }
      if (node.classList?.contains?.("rv-html-card") && node.dataset?.rvHash) {
        if (isLive && node.dataset.rvMountedHash !== node.dataset.rvHash && node.dataset.rvMounting !== node.dataset.rvHash && node.dataset.rvDeferredHash !== node.dataset.rvHash) return "";
        return "html:" + node.dataset.rvHash;
      }
      if (node.classList?.contains?.("decision-wrap") && node.dataset?.decision) {
        if (isLive && node.querySelector?.("[data-inline-box]")?.hidden !== false) return "";
        return "dec:" + node.dataset.decision;
      }
      return "";
    };
    const oldChildren = [];
    for (let ch = msgEl.firstChild; ch && ch !== oldFoot; ch = ch.nextSibling) oldChildren.push(ch);
    const freshChildren = [];
    for (let ch = freshMsg.firstChild; ch && ch !== freshFoot; ch = ch.nextSibling) freshChildren.push(ch);
    const liveBuckets = new Map();
    for (let i = 0; i < oldChildren.length; i++) {
      const k = liveAnchorKey(oldChildren[i], true);
      if (!k) continue;
      if (!liveBuckets.has(k)) liveBuckets.set(k, []);
      liveBuckets.get(k).push(i);
    }
    const pairs = [];
    let lastOldIdx = -1;
    if (liveBuckets.size > 0) {
      for (let fi = 0; fi < freshChildren.length; fi++) {
        const k = liveAnchorKey(freshChildren[fi], false);
        const q = k ? liveBuckets.get(k) : null;
        if (!q || !q.length) continue;
        let hitIdx = -1;
        while (q.length) {
          const cand = q.shift();
          if (cand > lastOldIdx) { hitIdx = cand; break; }
        }
        if (hitIdx >= 0) {
          pairs.push({ oldIdx: hitIdx, freshIdx: fi, key: k });
          lastOldIdx = hitIdx;
        }
      }
    }
    if (pairs.length > 0) {
      let oi = 0, fi = 0;
      for (let pi = 0; pi <= pairs.length; pi++) {
        const endOld = pi < pairs.length ? pairs[pi].oldIdx : oldChildren.length;
        const endFresh = pi < pairs.length ? pairs[pi].freshIdx : freshChildren.length;
        const refNode = pi < pairs.length ? oldChildren[endOld] : oldFoot;
        for (; oi < endOld; oi++) {
          const rm = oldChildren[oi];
          disposeHtmlCardsIn(rm);
          if (rm.parentNode === msgEl) msgEl.removeChild(rm);
        }
        if (fi < endFresh) {
          const frag = document.createDocumentFragment();
          for (; fi < endFresh; fi++) frag.appendChild(freshChildren[fi]);
          if (frag.firstChild) msgEl.insertBefore(frag, refNode);
        }
        if (pi < pairs.length) {
          const keptOld = oldChildren[endOld];
          const matchFresh = freshChildren[endFresh];
          if (pairs[pi].key.startsWith("dec:")) {
            patchDecisionWrapInPlace(keptOld, matchFresh);
          } else if (pairs[pi].key.startsWith("html:")) {
            const nt = matchFresh.dataset?.rvTitle;
            if (nt !== undefined && keptOld.dataset?.rvTitle !== nt) keptOld.dataset.rvTitle = nt;
            const nal = matchFresh.getAttribute?.("aria-label");
            if (nal && keptOld.getAttribute?.("aria-label") !== nal) keptOld.setAttribute("aria-label", nal);
            for (const sel of [".rv-html-foot", ".snap-files"]) {
              const oSub = keptOld.querySelector?.(sel);
              const nSub = matchFresh.querySelector?.(sel);
              if (oSub && nSub) {
                if (oSub.innerHTML !== nSub.innerHTML) oSub.innerHTML = nSub.innerHTML;
              } else if (oSub && !nSub) {
                oSub.remove?.();
              } else if (!oSub && nSub) {
                keptOld.appendChild(nSub);
              }
            }
          }
          oi = endOld + 1;
          fi = endFresh + 1;
        }
      }
    } else {
      while (msgEl.firstChild && msgEl.firstChild !== oldFoot) {
        const ch = msgEl.firstChild;
        disposeHtmlCardsIn(ch);
        msgEl.removeChild(ch);
        if (msgEl.firstChild === ch) break;
      }
      const frag = document.createDocumentFragment();
      while (freshMsg.firstChild && freshMsg.firstChild !== freshFoot) {
        const ch = freshMsg.firstChild;
        freshMsg.removeChild(ch);
        if (freshMsg.firstChild === ch) break;
        frag.appendChild(ch);
      }
      if (frag.firstChild) msgEl.insertBefore(frag, oldFoot);
    }

    patchCalicoFootInPlace(msgEl, oldFoot, item);
    patchCalicoTailInPlace(el, msgEl, findCalicoFootEl(msgEl), item);

    el._calicoKey = item.key;
    el._calicoSig = item.sig;
    if (item.msgSig !== undefined) el._calicoMsgSig = item.msgSig;
    if (item.quoteSig !== undefined) el._calicoQuoteSig = item.quoteSig;
    if (item.workersSig !== undefined) el._calicoWorkersSig = item.workersSig;
    if (item.attachedWorkers !== undefined) el._calicoWorkersCount = item.attachedWorkers.length;
    if (item.optsHtml !== undefined) el._calicoOptsHtml = item.optsHtml;
    if (item.optsSig !== undefined) el._calicoOptsSig = item.optsSig;
    if (item.groundingMetaSig !== undefined) el._calicoGroundingMetaSig = item.groundingMetaSig;
    if (item.inPlaceHtml !== undefined) el._calicoInPlaceHtml = item.inPlaceHtml;
    if (item.cmtSig !== undefined) el._calicoCmtSig = item.cmtSig;
    if (item.entryId !== undefined) el._calicoEntryId = item.entryId;
    return { layoutChanged: true };
  }
  function patchMsgWorkersInPlace(containerEl, workers, beforeEl) {
    if (!containerEl) return { layoutChanged: false };
    const list = Array.isArray(workers) ? workers : [];
    const oldBlock = containerEl.querySelector?.(":scope > .msg-workers") || null;
    if (!list.length) {
      if (oldBlock && oldBlock.parentNode === containerEl) {
        containerEl.removeChild(oldBlock);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const existingRows = oldBlock && oldBlock.parentNode === containerEl ? [...(oldBlock.children || [])] : null;
    if (existingRows && existingRows.length === list.length) {
      let canPatchRows = true;
      for (let i = 0; i < list.length; i++) {
        const row = existingRows[i], w = list[i];
        if (!row || (row.tagName || "").toLowerCase() !== w.evTagName
          || (row.dataset?.id || "") !== (w.id || "")
          || (row.dataset?.ref || "") !== (w.ref || "")) {
          canPatchRows = false;
          break;
        }
        if (!row.querySelector?.(".wk-ind") || !row.querySelector?.(".dl-label") || !row.querySelector?.(".dl-state")) {
          canPatchRows = false;
          break;
        }
      }
      if (canPatchRows) {
        const groupLbl = tx("dispatch.attachedGroup", "关联任务");
        if (oldBlock.getAttribute?.("aria-label") !== groupLbl) oldBlock.setAttribute?.("aria-label", groupLbl);
        for (let i = 0; i < list.length; i++) {
          const row = existingRows[i], w = list[i];
          const keepFlash = !!row.classList?.contains?.("flash");
          const wantCls = `msg-worker-row state-${w.dState}${keepFlash ? " flash" : ""}`;
          if (row.className !== wantCls) row.className = wantCls;
          if (w.evTagName === "a") {
            if (w.evHref) {
              if (row.getAttribute?.("href") !== w.evHref) row.setAttribute("href", w.evHref);
            } else if (row.hasAttribute?.("href")) {
              row.removeAttribute("href");
            }
            if (w.ref) {
              if (row.dataset && row.dataset.openWorker !== w.ref) row.dataset.openWorker = w.ref;
            } else if (row.dataset) {
              delete row.dataset.openWorker;
            }
          }
          if (w.dlTitle) {
            if (row.getAttribute?.("title") !== w.dlTitle) row.setAttribute("title", w.dlTitle);
          } else if (row.hasAttribute?.("title")) {
            row.removeAttribute("title");
          }
          const ind = row.querySelector(".wk-ind");
          const lbl = row.querySelector(".dl-label");
          const st = row.querySelector(".dl-state");
          const chev = row.querySelector(".dl-chev");
          if (ind && ind.innerHTML !== w.dlIndHtml) ind.innerHTML = w.dlIndHtml;
          if (lbl && lbl.textContent !== w.dlLabel) lbl.textContent = w.dlLabel;
          const wantStCls = "dl-state" + (w.dlStateCls || "");
          if (st && st.className !== wantStCls) st.className = wantStCls;
          if (st && st.textContent !== w.dlStateText) st.textContent = w.dlStateText;
          if (w.evHref) {
            if (!chev) {
              const chevEl = parseSuperNode(`<svg class="dl-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.75L10.25 8 6 12.25"/></svg>`);
              if (chevEl) row.appendChild(chevEl);
            }
          } else if (chev && chev.parentNode === row) {
            row.removeChild(chev);
          }
        }
        return { layoutChanged: false };
      }
    }
    const freshBlock = parseSuperNode(renderAttachedWorkersHtml(list));
    if (!freshBlock) return { layoutChanged: false };
    if (oldBlock && oldBlock.parentNode === containerEl) {
      containerEl.replaceChild(freshBlock, oldBlock);
    } else if (beforeEl && beforeEl.parentNode === containerEl) {
      containerEl.insertBefore(freshBlock, beforeEl);
    } else {
      containerEl.appendChild(freshBlock);
    }
    return { layoutChanged: true };
  }
  function promoteCalicoNodeInPlace(el, item, onBeforeMutate, onCaptureFlip) {
    const msgEl = el.querySelector?.(".msg.assistant");
    if (!msgEl) return null;
    const prevPinned = !!el.classList?.contains("is-pinned");
    const prevCont = !!el.classList?.contains("cont");
    const prevSameTopic = !!el.classList?.contains("is-same-topic");
    const prevTopicSwitch = !!el.classList?.contains("is-topic-switch");
    const prevHasQuote = !!el.classList?.contains("has-quote");
    const prevHasCopyOpen = !!el.classList?.contains("has-copy-open");
    const prevHasCoCheck = !!el.classList?.contains("has-co-check");
    const quoteChanged = item.quoteSig !== undefined && el._calicoQuoteSig !== item.quoteSig;
    const workersChanged = item.workersSig !== undefined && el._calicoWorkersSig !== item.workersSig;
    const nextWorkersCount = Array.isArray(item.attachedWorkers) ? item.attachedWorkers.length : 0;
    const workersCountChanged = workersChanged && el._calicoWorkersCount !== nextWorkersCount;
    const prevGroundingMetaSig = el._calicoGroundingMetaSig || "";
    const nextGroundingMetaSig = item.groundingMetaSig || "";
    const groundingMetaChanged = item.groundingMetaSig !== undefined && prevGroundingMetaSig !== nextGroundingMetaSig;
    const groundingMetaPresenceChanged = groundingMetaChanged && (!!prevGroundingMetaSig !== !!nextGroundingMetaSig);
    const mayLayoutMutate = prevPinned !== !!item.pinned || prevCont !== !!item.cont || prevSameTopic !== !!item.sameTopic || prevTopicSwitch !== !!item.topicSwitch || prevHasQuote !== !!item.hasQuote
      || prevHasCopyOpen !== !!item.copyOpenUrl || prevHasCoCheck !== !!item.hasCoCheck
      || workersCountChanged || groundingMetaPresenceChanged
      || (item.inPlaceHtml !== undefined && el._calicoInPlaceHtml !== item.inPlaceHtml)
      || (item.cmtSig !== undefined && el._calicoCmtSig !== item.cmtSig)
      || (item.optsSig !== undefined ? el._calicoOptsSig !== item.optsSig : (item.optsHtml !== undefined && el._calicoOptsHtml !== item.optsHtml));
    if (mayLayoutMutate && typeof onBeforeMutate === "function") onBeforeMutate();
    const keepParked = !!el.classList?.contains("is-layout-parked");
    const nextCls = `say${item.cont ? " cont" : ""}${item.sameTopic ? " is-same-topic" : ""}${item.topicSwitch ? " is-topic-switch" : ""}${item.hasQuote ? " has-quote" : ""}${item.pinned ? " is-pinned" : ""}${item.claps > 0 ? " has-claps" : ""}${item.downvoted ? " has-downvote" : ""}${item.copyOpenUrl ? " has-copy-open" : ""}${item.hasCoCheck ? " has-co-check" : ""}${item.hasGrounding ? " has-grounding" : ""}${keepParked ? " is-layout-parked" : ""}`;
    if (el.className !== nextCls) el.className = nextCls;
    if (prevCont !== !!item.cont) {
      const av = el.querySelector?.(":scope > .avatar") || el.querySelector?.(".avatar");
      if (av) {
        if (item.cont) {
          av.innerHTML = "";
        } else {
          const entry = item.entryId ? findChatEntryById(item.entryId) : null;
          av.innerHTML = calicoAvatarImgHTML();
        }
      }
    } else {
      const av = el.querySelector?.(":scope > .avatar") || el.querySelector?.(".avatar");
      if (av && !item.cont) {
        const entry = item.entryId ? findChatEntryById(item.entryId) : null;
        const wantAv = calicoAvatarImgHTML();
        if (av.innerHTML !== wantAv) av.innerHTML = wantAv;
      }
    }
    if (item.rootId) el.dataset.threadRoot = item.rootId;
    else delete el.dataset.threadRoot;
    let layoutChanged = prevPinned !== !!item.pinned || prevCont !== !!item.cont || prevSameTopic !== !!item.sameTopic || prevTopicSwitch !== !!item.topicSwitch || prevHasQuote !== !!item.hasQuote || prevHasCopyOpen !== !!item.copyOpenUrl || prevHasCoCheck !== !!item.hasCoCheck;
    const pinRes = patchPinEyebrowInPlace(el, item.pinned);
    if (pinRes.layoutChanged) layoutChanged = true;
    if (quoteChanged) {
      const qRes = patchQuoteNodeInPlace(msgEl, item, onBeforeMutate);
      if (qRes.layoutChanged) layoutChanged = true;
      el._calicoQuoteSig = item.quoteSig;
    }
    const oldFoot = findCalicoFootEl(msgEl);
    const beforeFoot = msgEl.querySelector?.(":scope > .msg-suggest-row") || oldFoot;
    if (workersChanged) {
      const beforeWorkersEl = msgEl.querySelector?.(":scope > .grounding-meta, :scope > .decision-wrap, :scope > .reply-opts, :scope > .reply-receipt, :scope > .reply-receipt-wrap") || beforeFoot;
      const wkRes = patchMsgWorkersInPlace(msgEl, item.attachedWorkers, beforeWorkersEl);
      if (wkRes.layoutChanged) layoutChanged = true;
      el._calicoWorkersSig = item.workersSig;
      el._calicoWorkersCount = nextWorkersCount;
    }
    if (groundingMetaChanged) {
      const oldMeta = msgEl.querySelector?.(":scope > .grounding-meta");
      if (!nextGroundingMetaSig) {
        if (oldMeta && oldMeta.parentNode === msgEl) {
          msgEl.removeChild(oldMeta);
          layoutChanged = true;
        }
      } else {
        const grEntry = item.entry || findChatEntryById(item.entryId);
        const oldMetaBtn = oldMeta?.querySelector?.(":scope > .grounding-btn") || oldMeta?.querySelector?.(".grounding-btn");
        if (oldMeta && oldMeta.parentNode === msgEl && oldMetaBtn
          && (oldMetaBtn.dataset?.groundingVerify || "") === (item.entryId || "")
          && grEntry && typeof applyGroundingHintBtnState === "function"
          && applyGroundingHintBtnState(oldMetaBtn, grEntry)) {
          // Updated in-place to preserve keyboard focus and CSS transitions.
        } else {
          const nextMetaHtml = grEntry && typeof renderGroundingMetaHtml === "function" ? renderGroundingMetaHtml(grEntry) : "";
          const nextMetaEl = nextMetaHtml ? parseSuperNode(nextMetaHtml) : null;
          if (nextMetaEl) {
            if (oldMeta && oldMeta.parentNode === msgEl) {
              msgEl.replaceChild(nextMetaEl, oldMeta);
            } else {
              const beforeMetaEl = msgEl.querySelector?.(":scope > .decision-wrap, :scope > .reply-opts, :scope > .reply-receipt, :scope > .reply-receipt-wrap") || beforeFoot;
              if (beforeMetaEl && beforeMetaEl.parentNode === msgEl) msgEl.insertBefore(nextMetaEl, beforeMetaEl);
              else msgEl.appendChild(nextMetaEl);
              layoutChanged = true;
            }
          } else if (oldMeta && oldMeta.parentNode === msgEl) {
            msgEl.removeChild(oldMeta);
            layoutChanged = true;
          }
        }
      }
      el._calicoGroundingMetaSig = nextGroundingMetaSig;
    }
    const optsChanged = item.optsSig !== undefined
      ? el._calicoOptsSig !== item.optsSig
      : (item.optsHtml !== undefined && el._calicoOptsHtml !== item.optsHtml);
    let removedOptsForFlip = null;
    if (optsChanged) {
      const nextOptsHtml = typeof item.renderOpts === "function" ? item.renderOpts() : item.optsHtml;
      const oldOpts = msgEl.querySelector?.(":scope > .decision-wrap, :scope > .reply-opts, :scope > .reply-receipt, :scope > .reply-receipt-wrap");
      const beforeEl = oldFoot;
      if (nextOptsHtml) {
        const newOpts = parseSuperNode(nextOptsHtml);
        if (newOpts) {
          const patched = patchDecisionWrapInPlace(oldOpts, newOpts);
          if (patched) {
            if (patched.layoutChanged) layoutChanged = true;
          } else {
            if (oldOpts && oldOpts.parentNode === msgEl) {
              if (typeof onCaptureFlip === "function") onCaptureFlip(el, oldOpts, newOpts);
              msgEl.replaceChild(newOpts, oldOpts);
            } else if (beforeEl && beforeEl.parentNode === msgEl) {
              msgEl.insertBefore(newOpts, beforeEl);
            } else {
              msgEl.appendChild(newOpts);
            }
            layoutChanged = true;
          }
        }
      } else if (oldOpts && oldOpts.parentNode === msgEl) {
        const deferForFlip = !!(
          (oldOpts.classList?.contains?.("decision-wrap") || oldOpts.classList?.contains?.("reply-opts"))
          && item.inPlaceHtml && item.inPlaceHtml !== el._calicoInPlaceHtml
        );
        if (deferForFlip) {
          removedOptsForFlip = oldOpts;
        } else {
          msgEl.removeChild(oldOpts);
          layoutChanged = true;
        }
      }
      if (item.optsSig !== undefined) el._calicoOptsSig = item.optsSig;
      if (nextOptsHtml !== undefined) el._calicoOptsHtml = nextOptsHtml;
    }
    const footRes = patchCalicoFootInPlace(msgEl, oldFoot, item);
    if (footRes.layoutChanged) layoutChanged = true;
    const closingCmtForm = !item.cmt?.open ? (msgEl.querySelector?.(":scope > form.reply-inline.is-comment") || null) : null;
    if (closingCmtForm && closingCmtForm.parentNode === msgEl && typeof onCaptureFlip === "function") {
      onCaptureFlip(el, closingCmtForm, null);
    }
    if (patchCalicoTailInPlace(el, msgEl, findCalicoFootEl(msgEl), item, onCaptureFlip, removedOptsForFlip)) layoutChanged = true;
    el._calicoSig = item.sig;
    el._calicoKey = item.key;
    if (item.entryId !== undefined) el._calicoEntryId = item.entryId;
    return { layoutChanged };
  }
  function promoteEventInPlace(el, item) {
    if (!el || (el.tagName || "").toLowerCase() !== item.tagName) return null;
    const keepParked = !!el.classList?.contains("is-layout-parked");
    const wantEvtCls = keepParked ? `${item.cls} is-layout-parked` : item.cls;
    if (el.className !== wantEvtCls) el.className = wantEvtCls;
    if (item.tagName === "a") {
      if (item.href) el.setAttribute("href", item.href);
      else el.removeAttribute("href");
      if (item.title) el.setAttribute("title", item.title);
      else el.removeAttribute("title");
    } else if (item.title) {
      el.setAttribute("title", item.title);
    }
    if (item.isDispatch) {
      const spine = el.querySelector?.(".dl-spine");
      const lblEl = el.querySelector?.(".dl-label");
      const stEl = el.querySelector?.(".dl-state");
      if (!spine || !lblEl || !stEl) return null;
      if (spine.innerHTML !== item.dlIndHtml) spine.innerHTML = item.dlIndHtml;
      if (lblEl.textContent !== item.dlLabel) lblEl.textContent = item.dlLabel;
      const wantStCls = "dl-state" + (item.dlStateCls || "");
      if (stEl.className !== wantStCls) stEl.className = wantStCls;
      if (stEl.textContent !== item.dlStateText) stEl.textContent = item.dlStateText;
      el._calicoSig = item.sig;
      el._calicoKey = item.key;
      return { layoutChanged: false };
    }
    const dot = el.querySelector?.(".dot");
    if (!dot) return null;
    const nextDotCls = `dot ${item.tone}`;
    if (dot.className !== nextDotCls) dot.className = nextDotCls;
    const ws = el.querySelector?.(".wstate");
    const chev = el.querySelector?.(".ev-chev");
    if (item.wstate) {
      if (ws) {
        if (ws.textContent !== item.wstate) ws.textContent = item.wstate;
      } else {
        const wsEl = parseSuperNode(`<span class="wstate">${esc(item.wstate)}</span>`);
        if (wsEl) {
          if (chev && chev.parentNode === el) el.insertBefore(wsEl, chev);
          else el.appendChild(wsEl);
        }
      }
    } else if (ws && ws.parentNode === el) {
      el.removeChild(ws);
    }
    if (item.hasEvChev) {
      if (!chev) {
        const chevEl = parseSuperNode(`<span class="ev-chev" aria-hidden="true">›</span>`);
        if (chevEl) el.appendChild(chevEl);
      }
    } else if (chev && chev.parentNode === el) {
      el.removeChild(chev);
    }
    el._calicoSig = item.sig;
    el._calicoKey = item.key;
    return { layoutChanged: false };
  }
