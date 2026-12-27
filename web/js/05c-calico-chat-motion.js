  // ───────────────────────────── Calico main conversation: reveal/FLIP motion, thread patch & busy indicator
  const CM_SHORT_MAX_CHARS = 120;
  const CM_SHORT_MIN_DUR_MS = 680;
  const CM_SHORT_MID_DUR_MS = 720;
  const CM_SHORT_MAX_DUR_MS = 750;
  const CM_LIST_MAX_STAGGER = 8;
  const CM_BLOCK_DUR_MS = 600;
  const CM_LINE_DUR_MS = 560;
  const CM_LONG_SINGLE_DUR_MS = 750;
  const CM_RICH_DUR_MS = 280;
  const CM_OPT_DUR_MS = 260;
  const CM_MAX_DELAY_MS = 960;
  const CM_OPT_MAX_DELAY_MS = 240;
  const CM_MAX_TOTAL_MS = 1560;
  const CM_OPT_FLIP_DUR_MS = 240;
  const CM_OPT_FLIP_CURVE = "cubic-bezier(0.22, 1, 0.36, 1)";
  const CM_RICH_TAGS = new Set(["PRE", "TABLE", "FIGURE", "IMG", "SVG", "DETAILS"]);
  const CM_RICH_CLASSES = [
    "code-block", "md-code", "md-table", "md-table-card", "md-math-block",
    "rv-card", "md-metrics", "md-steps", "thumbs", "md-img-btn", "snap-card", "artifact-chips",
    "file-gallery-wrap", "file-gallery", "md-gallery", "att-video-wrap", "att-video-card", "msg-files",
    "md-callout", "md-fold", "mem-ins-card",
  ];

  function isExpandableRevealList(el) {
    if (!el || (el.tagName !== "UL" && el.tagName !== "OL")) return false;
    if (el.classList?.contains("md-steps") || el.classList?.contains("md-metrics")) return false;
    let liCount = 0;
    for (const ch of (el.children || [])) {
      if (ch.tagName === "LI") liCount++;
    }
    return liCount > 0;
  }
  function isRichRevealBlock(el) {
    if (!el) return false;
    if (CM_RICH_TAGS.has(el.tagName)) return true;
    const cl = el.classList;
    if (!cl || typeof cl.contains !== "function") return false;
    for (let i = 0; i < CM_RICH_CLASSES.length; i++) {
      if (cl.contains(CM_RICH_CLASSES[i])) return true;
    }
    return false;
  }
  function isInteractiveRevealBlock(el) {
    return !!(el?.classList?.contains("decision-wrap") || el?.classList?.contains("reply-opts") || el?.classList?.contains("reply-receipt") || el?.classList?.contains("reply-receipt-wrap"));
  }
  function isFooterRevealBlock(el) {
    return !!(el?.classList?.contains("inplace-receipts") || el?.classList?.contains("msg-workers"));
  }
  function isChromeRevealBlock(el) {
    return !!(el?.classList?.contains("pin-eyebrow") || el?.classList?.contains("pin-ind") || el?.classList?.contains("src-badge") || el?.classList?.contains("re"));
  }
  function stripSuperEnterStyles(rowEl) {
    rowEl.removeAttribute?.("data-enter");
    const msgEl = rowEl.querySelector?.(".msg.assistant");
    if (msgEl?.children) {
      for (const ch of msgEl.children) {
        ch.style?.removeProperty?.("--sibling-index");
        ch.style?.removeProperty?.("--cm-delay");
        ch.style?.removeProperty?.("--cm-dur");
        if (ch.hasAttribute?.("data-cm-list")) {
          ch.removeAttribute("data-cm-list");
          for (const li of (ch.children || [])) {
            li.style?.removeProperty?.("--cm-delay");
            li.style?.removeProperty?.("--cm-dur");
          }
        }
      }
    }
  }
  function clearSuperEnterMarks(box) {
    if (!box || typeof box.querySelectorAll !== "function") return;
    for (const el of box.querySelectorAll("[data-enter]")) {
      if (typeof el._finishEnter === "function") {
        el._finishEnter();
        continue;
      }
      if (el._enterTimer) { clearTimeout(el._enterTimer); el._enterTimer = 0; }
      if (el._enterOnEnd && typeof el.removeEventListener === "function") {
        el.removeEventListener("animationend", el._enterOnEnd);
        el._enterOnEnd = null;
      }
      if (el._enterOnTap && typeof el.removeEventListener === "function") {
        el.removeEventListener("click", el._enterOnTap, true);
        el._enterOnTap = null;
      }
      stripSuperEnterStyles(el);
    }
  }
  let superRowFlipCount = 0;
  function isSuperRowFlipActive() {
    return superRowFlipCount > 0;
  }
  function clearFlipClip(el, mode) {
    if (!el?.style || !mode) return;
    if (mode === "y") {
      el.style.overflowY = "";
      el.style.removeProperty?.("overflow-y");
    } else {
      el.style.overflow = "";
      el.style.removeProperty?.("overflow");
    }
  }
  function cancelSuperRowFlip(el) {
    if (!el) return;
    if (el._cmFlipActive) {
      el._cmFlipActive = false;
      if (superRowFlipCount > 0) superRowFlipCount--;
    }
    if (el._cmFlipTimer) { clearTimeout(el._cmFlipTimer); el._cmFlipTimer = 0; }
    if (el._cmFlipOnEnd && typeof el.removeEventListener === "function") {
      el.removeEventListener("transitionend", el._cmFlipOnEnd);
      el._cmFlipOnEnd = null;
    }
    el._cmFlipCleanup = null;
    if (el._cmFlipClipRefs > 0 && el.children) {
      for (const ch of el.children) {
        if (ch && ch._cmFlipClipHost === el) cancelSuperRowFlip(ch);
      }
      el._cmFlipClipRefs = 0;
    }
    if (el.style) {
      el.style.transition = "";
      el.style.transform = "";
      el.style.willChange = "";
      el.style.removeProperty?.("transition");
      el.style.removeProperty?.("transform");
      el.style.removeProperty?.("will-change");
      clearFlipClip(el, el._cmFlipClipOverflow);
    }
    el._cmFlipClipOverflow = false;
    if (el._cmFlipClipHost) {
      const host = el._cmFlipClipHost;
      el._cmFlipClipHost = null;
      if (host._cmFlipClipRefs > 0) host._cmFlipClipRefs--;
      if (!host._cmFlipClipRefs) {
        const prevClip = host._cmFlipClipOverflow;
        host._cmFlipClipOverflow = false;
        clearFlipClip(host, prevClip);
        if (host.dataset) delete host.dataset.cmFlip;
      }
    }
    if (el.dataset) delete el.dataset.cmFlip;
  }
  function clearSuperFlipMarks(box) {
    if (!box || typeof box.querySelectorAll !== "function") return;
    for (const el of box.querySelectorAll("[data-cm-flip]")) {
      cancelSuperRowFlip(el);
    }
    if (box.dataset?.cmFlip || box._cmFlipCleanup || box._cmFlipClipRefs || box._cmFlipClipOverflow) {
      cancelSuperRowFlip(box);
    }
    const wk = $("#super-working");
    if (wk && wk !== box) {
      if (typeof wk.querySelectorAll === "function") {
        for (const el of wk.querySelectorAll("[data-cm-flip]")) {
          cancelSuperRowFlip(el);
        }
      }
      if (wk.dataset?.cmFlip || wk._cmFlipCleanup || wk._cmFlipClipRefs || wk._cmFlipClipOverflow) {
        cancelSuperRowFlip(wk);
      }
    }
  }
  function appendWorkingFlipTargets(active, wk, dy) {
    if (!wk || wk.hidden || !dy || Math.abs(dy) < 2) return;
    // Its children move, not #super-working itself: its own transform is the notes' shift (.has-notes), and moved down
    // it would extend past .viewer.chatbg's bottom edge and inflate scrollHeight, so then it clips them too.
    const kids = [...(wk.children || [])].filter((c) => c?.style);
    for (const el of kids) active.push({ el, dy, clipHost: dy > 0 ? wk : null });
    if (!kids.length && wk.style) active.push({ el: wk, dy, clipHost: null });
  }
  function runSuperGpuFlip(box, active) {
    if (!active || !active.length) return 0;
    for (let i = 0; i < active.length; i++) {
      const { el, dy, clipHost, clipAxis } = active[i];
      cancelSuperRowFlip(el);
      if (clipHost) {
        if (!clipHost._cmFlipClipRefs) {
          clipHost._cmFlipClipRefs = 0;
          clipHost._cmFlipClipOverflow = clipAxis === "y" ? "y" : true;
          if (clipHost.dataset) clipHost.dataset.cmFlip = "1";
          if (clipHost.style) {
            if (clipAxis === "y") {
              clipHost.style.overflowY = "clip";
              clipHost.style.setProperty?.("overflow-y", "clip");
            } else {
              clipHost.style.overflow = "clip";
            }
          }
        }
        clipHost._cmFlipClipRefs++;
        el._cmFlipClipHost = clipHost;
      }
      if (el.dataset) el.dataset.cmFlip = "1";
      el._cmFlipActive = true;
      superRowFlipCount++;
      el.style.willChange = "transform";
      el.style.transition = "none";
      el.style.transform = `translate3d(0, ${dy.toFixed(2)}px, 0)`;
    }
    if (typeof getComputedStyle === "function") {
      for (let i = 0; i < active.length; i++) {
        void getComputedStyle(active[i].el)?.transform;
      }
    } else if (box) {
      void box.offsetHeight;
    }
    for (let i = 0; i < active.length; i++) {
      const { el } = active[i];
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        cancelSuperRowFlip(el);
      };
      el._cmFlipCleanup = finish;
      if (typeof el.addEventListener === "function") {
        const onEnd = (ev) => {
          if (ev && ev.target && ev.target !== el) return;
          if (ev && ev.propertyName && ev.propertyName !== "transform") return;
          finish();
        };
        el._cmFlipOnEnd = onEnd;
        el.addEventListener("transitionend", onEnd);
      }
      el._cmFlipTimer = setTimeout(finish, CM_OPT_FLIP_DUR_MS + 60);
      el.style.transition = `transform ${CM_OPT_FLIP_DUR_MS}ms ${CM_OPT_FLIP_CURVE}`;
      el.style.transform = "translate3d(0, 0, 0)";
    }
    return active.length;
  }
  function captureOptCollapseFlip(box, scroller, rowEl, oldOptsEl, newOptsEl) {
    if (!box || !scroller || !rowEl || !oldOptsEl) return null;
    if (prefersReducedMotion() || document.hidden) return null;
    if (rowEl.parentNode !== box) return null;
    const isCommentFormClose = !!(oldOptsEl.classList?.contains("reply-inline") && oldOptsEl.classList?.contains("is-comment"));
    const isOptToReceipt = !!(
      newOptsEl
      && (oldOptsEl.classList?.contains("decision-wrap") || oldOptsEl.classList?.contains("reply-opts"))
      && (newOptsEl.classList?.contains("reply-receipt") || newOptsEl.classList?.contains("reply-receipt-wrap") || newOptsEl.classList?.contains("inplace-receipts"))
    );
    if (!isOptToReceipt && !isCommentFormClose) return null;
    if (typeof scroller.getBoundingClientRect !== "function" || typeof oldOptsEl.getBoundingClientRect !== "function") return null;
    const sr = scroller.getBoundingClientRect();
    if (!sr || sr.height <= 0) return null;
    const oldRect = oldOptsEl.getBoundingClientRect();
    const oldHeight = (oldRect && oldRect.height > 0) ? oldRect.height : (oldOptsEl.offsetHeight || 0);
    if (oldHeight < (isCommentFormClose ? 16 : 20)) return null;
    const rowRect = typeof rowEl.getBoundingClientRect === "function" ? rowEl.getBoundingClientRect() : null;
    const beforeRowH = (rowRect && rowRect.height > 0) ? rowRect.height : (rowEl.offsetHeight || 0);
    const beforeClientH = typeof scroller.clientHeight === "number" && scroller.clientHeight > 0 ? scroller.clientHeight : sr.height;
    const isBottomRow = !rowEl.nextElementSibling;
    const followers = [];
    if (isBottomRow) {
      const lookaheadTop = sr.top - Math.max(oldHeight, 180) - 40;
      let cur = rowEl;
      while (cur) {
        if (typeof cur.getBoundingClientRect === "function") {
          const r = cur.getBoundingClientRect();
          if (r.bottom <= lookaheadTop) break;
          if (r.top < sr.bottom + 40) {
            followers.push({ el: cur, beforeTop: r.top });
          }
        }
        cur = prevSuperRowEl(box, cur);
      }
    } else {
      const lookaheadBottom = sr.bottom + Math.max(oldHeight, 180) + 40;
      let sib = rowEl.nextElementSibling;
      while (sib) {
        if (typeof sib.getBoundingClientRect === "function") {
          const r = sib.getBoundingClientRect();
          if (r.top >= lookaheadBottom) break;
          if (r.bottom > sr.top - 40) {
            followers.push({ el: sib, beforeTop: r.top });
          }
        }
        sib = sib.nextElementSibling;
      }
    }
    if (!followers.length) return null;
    for (let i = 0; i < followers.length; i++) {
      if (typeof followers[i].el._cmFlipCleanup === "function") followers[i].el._cmFlipCleanup();
    }
    return { rowEl, newOptsEl: newOptsEl || null, isCommentFormClose, oldHeight, beforeRowH, beforeClientH, isBottomRow, followers };
  }
  function playOptCollapseFlips(box, scroller, flips, opts = {}) {
    if (!box || !scroller || !flips || !flips.length) return 0;
    if (prefersReducedMotion() || document.hidden) return 0;
    if (typeof scroller.getBoundingClientRect !== "function") return 0;
    const sr = scroller.getBoundingClientRect();
    if (!sr || sr.height <= 0) return 0;
    const wk = opts?.wk || null;
    const wkMountedNow = !!(opts?.wkMountedNow && wk && !wk.hidden);
    const wkRect = wkMountedNow && typeof wk.getBoundingClientRect === "function" ? wk.getBoundingClientRect() : null;
    const wkGrow = wkMountedNow ? Math.max(0, (wkRect && wkRect.height > 0) ? wkRect.height : (wk.offsetHeight || 0)) : 0;
    const afterClientH = typeof scroller.clientHeight === "number" && scroller.clientHeight > 0 ? scroller.clientHeight : sr.height;
    const byEl = new Map();
    let bottomRowEl = null;
    for (let i = 0; i < flips.length; i++) {
      const f = flips[i];
      if (!f || !f.rowEl || f.rowEl.parentNode !== box) continue;
      if (!f.isCommentFormClose && !f.newOptsEl) continue;
      const afterRowRect = typeof f.rowEl.getBoundingClientRect === "function" ? f.rowEl.getBoundingClientRect() : null;
      const afterRowH = (afterRowRect && afterRowRect.height > 0) ? afterRowRect.height : (f.rowEl.offsetHeight || 0);
      const clientHGrow = f.beforeClientH > 0 ? Math.max(0, afterClientH - f.beforeClientH) : 0;
      let effectiveDrop = 0;
      let effectiveGrow = 0;
      let effectiveUp = f.isBottomRow ? wkGrow : 0;
      if (f.isCommentFormClose) {
        const rowDelta = f.beforeRowH > 0 ? (f.beforeRowH - afterRowH) : 0;
        effectiveDrop = f.isBottomRow ? (Math.max(0, rowDelta) + clientHGrow) : Math.max(0, rowDelta);
        effectiveGrow = f.isBottomRow ? 0 : Math.max(0, -rowDelta);
      } else {
        const targetRectEl = f.newOptsEl.classList?.contains?.("inplace-receipts")
          ? (f.newOptsEl.querySelector?.(".reply-receipt") || f.newOptsEl)
          : f.newOptsEl;
        const newRect = typeof targetRectEl.getBoundingClientRect === "function" ? targetRectEl.getBoundingClientRect() : null;
        const newHeight = (newRect && newRect.height > 0) ? newRect.height : (targetRectEl.offsetHeight || 0);
        const heightDrop = Math.max(0, f.oldHeight - newHeight);
        const rowHeightDrop = f.beforeRowH > 0 ? Math.max(0, f.beforeRowH - afterRowH) : 0;
        effectiveDrop = f.isBottomRow
          ? (Math.max(heightDrop, rowHeightDrop) + clientHGrow)
          : Math.max(heightDrop, rowHeightDrop);
      }
      if (effectiveDrop < 2 && effectiveGrow < 2 && effectiveUp < 2) continue;
      if (f.isBottomRow) bottomRowEl = f.rowEl;
      for (let j = 0; j < f.followers.length; j++) {
        const item = f.followers[j];
        let entry = byEl.get(item.el);
        if (!entry) {
          entry = { el: item.el, beforeTop: item.beforeTop, maxUp: 0, maxDown: 0 };
          byEl.set(item.el, entry);
        }
        if (f.isBottomRow) {
          entry.maxDown += effectiveDrop;
          entry.maxUp += effectiveUp;
        } else {
          entry.maxUp += effectiveDrop;
          entry.maxDown += effectiveGrow;
        }
      }
    }
    if (!byEl.size) return 0;
    const active = [];
    let bottomRowDy = 0;
    for (const info of byEl.values()) {
      const el = info.el;
      if (el.parentNode !== box || typeof el.getBoundingClientRect !== "function") continue;
      const r = el.getBoundingClientRect();
      if (r.bottom < sr.top - 40 || r.top > sr.bottom + 40) continue;
      const rawDy = info.beforeTop - r.top;
      let dy = 0;
      if (rawDy >= 2 && info.maxUp > 0) {
        dy = Math.min(rawDy, info.maxUp + 8);
      } else if (rawDy <= -2 && info.maxDown > 0) {
        dy = Math.max(rawDy, -(info.maxDown + 8));
      } else {
        continue;
      }
      if (el === bottomRowEl) bottomRowDy = dy;
      active.push({ el, dy, clipHost: null });
    }
    if (!active.length) return 0;
    if (wkMountedNow && bottomRowDy) {
      appendWorkingFlipTargets(active, wk, bottomRowDy);
    }
    return runSuperGpuFlip(box, active);
  }
  function prevSuperRowEl(box, el) {
    if (!el) return null;
    if ("previousElementSibling" in el) return el.previousElementSibling;
    const cs = box?.children;
    if (!cs || !cs.length) return null;
    const idx = Array.prototype.indexOf.call(cs, el);
    return idx > 0 ? cs[idx - 1] : null;
  }
  function captureWorkingFlipRows(box, scroller) {
    if (!box || !scroller) return null;
    if (prefersReducedMotion() || document.hidden) return null;
    if (typeof scroller.getBoundingClientRect !== "function") return null;
    const sr = scroller.getBoundingClientRect();
    if (!sr || sr.height <= 0) return null;
    const rows = [];
    const lookaheadTop = sr.top - 120;
    const lookaheadBottom = sr.bottom + 40;
    let cur = box.lastElementChild;
    while (cur) {
      if (typeof cur.getBoundingClientRect === "function") {
        const r = cur.getBoundingClientRect();
        if (r.bottom <= lookaheadTop) break;
        if (r.top < lookaheadBottom) {
          rows.push({ el: cur, beforeTop: r.top });
        }
      }
      cur = prevSuperRowEl(box, cur);
    }
    return rows.length ? rows : null;
  }
  function captureWorkingEnterFlip(box, scroller, wk) {
    if (!wk) return null;
    const rows = captureWorkingFlipRows(box, scroller);
    if (!rows) return null;
    return { rows };
  }
  function playWorkingEnterFlip(box, scroller, wk, snap) {
    if (!box || !scroller || !wk || wk.hidden || !snap || !snap.rows?.length) return 0;
    if (prefersReducedMotion() || document.hidden) return 0;
    if (ScrollController.revealActive || ScrollController.smoothScrolling) return 0;
    if (typeof scroller.getBoundingClientRect !== "function") return 0;
    const sr = scroller.getBoundingClientRect();
    if (!sr || sr.height <= 0) return 0;
    const wkRect = typeof wk.getBoundingClientRect === "function" ? wk.getBoundingClientRect() : null;
    const wkH = (wkRect && wkRect.height > 0) ? wkRect.height : (wk.offsetHeight || 0);
    if (wkH < 2) return 0;
    const maxUp = wkH + AT_BOTTOM_PX + 24, maxDown = wkH + 16; // up: also what was left to the bottom
    const active = [];
    let leadDy = 0;
    for (let i = 0; i < snap.rows.length; i++) {
      const info = snap.rows[i];
      const el = info.el;
      if (!el || el.parentNode !== box || typeof el.getBoundingClientRect !== "function") continue;
      if (typeof el._cmFlipCleanup === "function") el._cmFlipCleanup();
      const r = el.getBoundingClientRect();
      if (r.bottom < sr.top - 40 || r.top > sr.bottom + 40) continue;
      const rawDy = info.beforeTop - r.top;
      if (Math.abs(rawDy) < 2) continue;
      const dy = Math.max(-maxDown, Math.min(rawDy, maxUp));
      if (!leadDy) leadDy = dy;
      active.push({ el, dy, clipHost: null });
    }
    if (!active.length) return 0;
    appendWorkingFlipTargets(active, wk, leadDy);
    return runSuperGpuFlip(box, active);
  }
  function captureWorkingExitFlip(box, scroller, wk) {
    if (!box || !scroller || !wk || wk.hidden) return null;
    if (prefersReducedMotion() || document.hidden) return null;
    const wkRect = typeof wk.getBoundingClientRect === "function" ? wk.getBoundingClientRect() : null;
    const wkH = Math.max(0, (wkRect && wkRect.height > 0) ? wkRect.height : (wk.offsetHeight || 0));
    if (wkH < 2) return null;
    const rows = captureWorkingFlipRows(box, scroller);
    if (!rows) return null;
    return { rows, wkH };
  }
  function playWorkingExitFlip(box, scroller, snap, opts = {}) {
    if (!box || !scroller || !snap || !snap.rows?.length || snap.wkH < 2) return 0;
    if (prefersReducedMotion() || document.hidden) return 0;
    if (ScrollController.revealActive || ScrollController.smoothScrolling) return 0;
    if (typeof scroller.getBoundingClientRect !== "function") return 0;
    const sr = scroller.getBoundingClientRect();
    if (!sr || sr.height <= 0) return 0;
    const added = Number(opts?.added) || 0;
    const maxDown = snap.wkH + 16;
    const maxUp = added > 0 ? Math.max(snap.wkH + 16, Math.round(sr.height)) : 0;
    const capturedSet = new Set();
    const active = [];
    let leadUpDy = 0;
    for (let i = 0; i < snap.rows.length; i++) {
      const info = snap.rows[i];
      const el = info.el;
      if (!el || el.parentNode !== box || typeof el.getBoundingClientRect !== "function") continue;
      capturedSet.add(el);
      if (typeof el._cmFlipCleanup === "function") el._cmFlipCleanup();
      const r = el.getBoundingClientRect();
      if (r.bottom < sr.top - 40 || r.top > sr.bottom + 40) continue;
      const rawDy = info.beforeTop - r.top;
      let dy = 0;
      if (rawDy <= -2) {
        dy = Math.max(rawDy, -maxDown);
      } else if (rawDy >= 2 && maxUp > 0) {
        dy = Math.min(rawDy, maxUp);
        if (!leadUpDy) leadUpDy = dy;
      } else {
        continue;
      }
      active.push({ el, dy, clipHost: null });
    }
    if (!active.length) return 0;
    if (added > 0 && leadUpDy > 0) {
      const newTail = [];
      let tail = box.lastElementChild;
      while (tail && !capturedSet.has(tail)) {
        if (tail.style && typeof tail.getBoundingClientRect === "function") {
          const r = tail.getBoundingClientRect();
          if (r.top < sr.bottom + leadUpDy + 40) newTail.push(tail);
        }
        tail = prevSuperRowEl(box, tail);
      }
      if (newTail.length) {
        for (let i = 0; i < active.length; i++) {
          if (active[i].dy > 0) {
            active[i].clipHost = box;
            active[i].clipAxis = "y";
          }
        }
        for (let i = 0; i < newTail.length; i++) {
          active.push({ el: newTail[i], dy: leadUpDy, clipHost: box, clipAxis: "y" });
        }
      }
    }
    return runSuperGpuFlip(box, active);
  }
  function armSuperRowEnter(rowEl, role) {
    if (!rowEl || !rowEl.dataset || prefersReducedMotion()) return false;
    if (typeof rowEl._finishEnter === "function") rowEl._finishEnter();
    let mode = "";
    let fallbackMs = 260;
    let lastTarget = null;
    if (role === "user") {
      mode = "user";
      fallbackMs = 260;
      lastTarget = rowEl.querySelector?.(".msg.user") || rowEl;
    } else if (role === "calico") {
      const msgEl = rowEl.querySelector?.(".msg.assistant");
      const contentChildren = [];
      const seqUnits = [];
      const expandedLists = [];
      const optBlocks = [];
      const footBlocks = [];
      let bodyTextLen = 0;
      let hasMultiLi = false;
      if (msgEl?.children) {
        for (const ch of msgEl.children) {
          if (ch.classList?.contains("msg-acts")) continue;
          contentChildren.push(ch);
          if (isInteractiveRevealBlock(ch)) {
            optBlocks.push(ch);
            continue;
          }
          if (isFooterRevealBlock(ch)) {
            footBlocks.push(ch);
            continue;
          }
          if (!isChromeRevealBlock(ch)) {
            bodyTextLen += String(ch.textContent || "").trim().length;
          }
          if (isExpandableRevealList(ch)) {
            const lis = [...(ch.children || [])].filter((n) => n.tagName === "LI");
            if (lis.length >= 2) hasMultiLi = true;
            if (lis.length > 0) {
              expandedLists.push(ch);
              const capped = lis.slice(0, CM_LIST_MAX_STAGGER);
              const overflow = lis.slice(CM_LIST_MAX_STAGGER);
              for (let j = 0; j < capped.length; j++) {
                seqUnits.push({
                  el: capped[j],
                  isTopLevel: false,
                  isListItem: true,
                  overflowLis: j === capped.length - 1 ? overflow : null,
                });
              }
              continue;
            }
          }
          seqUnits.push({ el: ch, isTopLevel: true, isListItem: false, overflowLis: null });
        }
      }
      const shortProseDur = bodyTextLen <= 36 ? CM_SHORT_MIN_DUR_MS
        : bodyTextLen <= 80 ? CM_SHORT_MID_DUR_MS
        : CM_SHORT_MAX_DUR_MS;
      const isShort = contentChildren.length <= 1 && !hasMultiLi && bodyTextLen <= CM_SHORT_MAX_CHARS;
      mode = isShort ? "calico-short" : "calico";
      if (isShort) {
        const singleEl = contentChildren[0] || null;
        const shortNonProse = singleEl && (isRichRevealBlock(singleEl) || isInteractiveRevealBlock(singleEl) || isFooterRevealBlock(singleEl) || isChromeRevealBlock(singleEl));
        const durMs = shortNonProse ? CM_RICH_DUR_MS : shortProseDur;
        if (singleEl && !shortNonProse) singleEl.style?.setProperty?.("--cm-dur", `${durMs}ms`);
        fallbackMs = durMs + 120;
        lastTarget = singleEl || msgEl || rowEl;
      } else {
        const slotCount = Math.max(1, seqUnits.length);
        const stepMs = slotCount <= 3 ? 150
          : slotCount <= 6 ? 135
          : slotCount <= 9 ? 115
          : slotCount <= 12 ? 95
          : 80;
        let maxDelayMs = 0;
        let maxEndMs = 0;
        const needSiblingIdx = !supportsSiblingIndex();
        let topIdx = 0;
        for (let i = 0; i < seqUnits.length; i++) {
          const u = seqUnits[i];
          const nonProse = !u.isListItem && (isRichRevealBlock(u.el) || isChromeRevealBlock(u.el));
          const durMs = nonProse ? CM_RICH_DUR_MS
            : u.isListItem ? CM_LINE_DUR_MS
            : slotCount === 1 ? (bodyTextLen <= CM_SHORT_MAX_CHARS ? shortProseDur : CM_LONG_SINGLE_DUR_MS)
            : CM_BLOCK_DUR_MS;
          const delayMs = Math.min(i * stepMs, CM_MAX_DELAY_MS, Math.max(0, CM_MAX_TOTAL_MS - durMs));
          u.el.style?.setProperty?.("--cm-delay", `${delayMs}ms`);
          if (!nonProse && !u.isListItem && slotCount === 1) {
            u.el.style?.setProperty?.("--cm-dur", `${durMs}ms`);
          }
          if (needSiblingIdx && u.isTopLevel) {
            u.el.style?.setProperty?.("--sibling-index", String(Math.min(topIdx, 15)));
          }
          if (u.isTopLevel) topIdx++;
          if (u.overflowLis && u.overflowLis.length) {
            for (const ov of u.overflowLis) ov.style?.setProperty?.("--cm-delay", `${delayMs}ms`);
          }
          if (delayMs > maxDelayMs) maxDelayMs = delayMs;
          const endMs = delayMs + durMs;
          if (endMs >= maxEndMs) {
            maxEndMs = endMs;
            lastTarget = u.el;
          }
        }
        for (const listEl of expandedLists) {
          listEl.setAttribute?.("data-cm-list", "1");
        }
        for (const optEl of optBlocks) {
          const optDelay = Math.min(seqUnits.length * stepMs, CM_OPT_MAX_DELAY_MS);
          optEl.style?.setProperty?.("--cm-delay", `${optDelay}ms`);
          const optEndMs = optDelay + CM_OPT_DUR_MS;
          if (!lastTarget || optEndMs > maxEndMs) {
            maxEndMs = Math.max(maxEndMs, optEndMs);
            lastTarget = optEl;
          }
        }
        for (const footEl of footBlocks) {
          const fDelay = Math.min(maxDelayMs, CM_OPT_MAX_DELAY_MS);
          footEl.style?.setProperty?.("--cm-delay", `${fDelay}ms`);
        }
        if (!lastTarget) lastTarget = contentChildren[contentChildren.length - 1] || msgEl || rowEl;
        fallbackMs = Math.min(CM_MAX_TOTAL_MS + 140, Math.max(360, maxEndMs + 120));
      }
    } else {
      return false;
    }
    rowEl.dataset.enter = mode;
    let cleaned = false;
    const cleanup = () => {
      if (cleaned) return;
      cleaned = true;
      if (rowEl._enterTimer) { clearTimeout(rowEl._enterTimer); rowEl._enterTimer = 0; }
      if (rowEl._enterOnEnd && typeof rowEl.removeEventListener === "function") {
        rowEl.removeEventListener("animationend", rowEl._enterOnEnd);
        rowEl._enterOnEnd = null;
      }
      if (rowEl._enterOnTap && typeof rowEl.removeEventListener === "function") {
        rowEl.removeEventListener("click", rowEl._enterOnTap, true);
        rowEl._enterOnTap = null;
      }
      rowEl._finishEnter = null;
      stripSuperEnterStyles(rowEl);
    };
    rowEl._finishEnter = cleanup;
    if (typeof rowEl.addEventListener === "function") {
      const onEnd = (ev) => {
        if (!ev?.animationName || !String(ev.animationName).startsWith("cm-")) return;
        const reduced = prefersReducedMotion();
        if (reduced || !lastTarget || ev.target === lastTarget) {
          cleanup();
          return;
        }
        if (typeof rowEl.getAnimations === "function") {
          const running = rowEl.getAnimations({ subtree: true }).some(
            (a) => a.playState === "running" && String(a.animationName || "").startsWith("cm-")
          );
          if (!running) cleanup();
        }
      };
      rowEl._enterOnEnd = onEnd;
      rowEl.addEventListener("animationend", onEnd);
      if (role === "calico") {
        // Tap/click anywhere on the revealing message body to fast-forward & settle immediately
        // without blocking interactive clicks (--opt, links, buttons).
        const onTap = () => { cleanup(); };
        rowEl._enterOnTap = onTap;
        rowEl.addEventListener("click", onTap, true);
      }
    }
    if (rowEl._enterTimer) clearTimeout(rowEl._enterTimer);
    rowEl._enterTimer = setTimeout(cleanup, fallbackMs);
    return true;
  }
  function patchSuperThread(box, items, opts = {}) {
    const t0 = performance.now();
    const beforeLayout = typeof opts?.onBeforeLayoutMutate === "function" ? opts.onBeforeLayoutMutate : null;
    let layoutNotified = false;
    const noteLayoutMutate = () => {
      if (!layoutNotified) {
        layoutNotified = true;
        if (beforeLayout) beforeLayout();
      }
    };
    const stats = box._calicoPatchStats || (box._calicoPatchStats = {
      renders: 0, fullRebuilds: 0, lastAdded: 0, lastUpdated: 0, lastRemoved: 0, lastReused: 0, lastAnimated: 0, lastEarlierAnimated: 0, lastMs: 0,
    });
    stats.renders++;
    let nodeMap = box._calicoNodes;
    const isInitial = !nodeMap || !nodeMap.size || !box.firstElementChild || items.length === 0;
    if (isInitial) {
      noteLayoutMutate();
      nodeMap = new Map();
      box._calicoNodes = nodeMap;
      if (!items.length) {
        disposeHtmlCardsIn(box);
        while (box.firstChild) box.removeChild(box.firstChild);
        stats.fullRebuilds++;
        stats.lastAdded = stats.lastUpdated = stats.lastRemoved = stats.lastReused = stats.lastAnimated = stats.lastEarlierAnimated = 0;
        stats.lastMs = performance.now() - t0;
        return { mutated: true, added: 0, updated: 0, removed: 0, reused: 0, animated: 0, earlierAnimated: 0, fullRebuild: true, layoutChanged: true };
      }
      const frag = document.createDocumentFragment();
      const stampInit = (el, it) => {
        el._calicoKey = it.key;
        el._calicoSig = it.sig;
        if (it.msgSig !== undefined) el._calicoMsgSig = it.msgSig;
        if (it.quoteSig !== undefined) el._calicoQuoteSig = it.quoteSig;
        if (it.workersSig !== undefined) el._calicoWorkersSig = it.workersSig;
        if (it.attachedWorkers !== undefined) el._calicoWorkersCount = it.attachedWorkers.length;
        if (it.optsHtml !== undefined) el._calicoOptsHtml = it.optsHtml;
        if (it.optsSig !== undefined) el._calicoOptsSig = it.optsSig;
        if (it.groundingMetaSig !== undefined) el._calicoGroundingMetaSig = it.groundingMetaSig;
        if (it.inPlaceHtml !== undefined) el._calicoInPlaceHtml = it.inPlaceHtml;
        if (it.cmtSig !== undefined) el._calicoCmtSig = it.cmtSig;
        if (it.entryId !== undefined) el._calicoEntryId = it.entryId;
        markSuperAnimatedKey(it.key);
        if (it.entryId) markSuperAnimatedKey(it.entryId);
        nodeMap.set(it.key, el);
        frag.appendChild(el);
      };
      let parsed = null;
      if (items.length > 16) {
        _superPatchTpl.innerHTML = items.map((it) => it.render()).join("");
        const kids = [..._superPatchTpl.content.children];
        if (kids.length === items.length) parsed = kids;
        else _superPatchTpl.innerHTML = "";
      }
      for (let i = 0; i < items.length; i++) {
        const it = items[i], el = parsed ? parsed[i] : parseSuperNode(it.render());
        if (el) stampInit(el, it);
      }
      disposeHtmlCardsIn(box);
      while (box.firstChild) box.removeChild(box.firstChild);
      box.appendChild(frag);
      stats.fullRebuilds++;
      stats.lastAdded = items.length;
      stats.lastUpdated = stats.lastRemoved = stats.lastReused = stats.lastAnimated = stats.lastEarlierAnimated = 0;
      stats.lastMs = performance.now() - t0;
      return { mutated: true, added: items.length, updated: 0, removed: 0, reused: 0, animated: 0, earlierAnimated: 0, fullRebuild: true, layoutChanged: true };
    }

    let added = 0, updated = 0, removed = 0, reused = 0, moved = 0, animated = 0, earlierAnimated = 0, layoutChanged = false;
    const optCollapseFlips = [];
    const onCaptureFlip = opts.allowOptFlip && opts.scroller
      ? (rowEl, oldOptsEl, newOptsEl) => {
          const rec = captureOptCollapseFlip(box, opts.scroller, rowEl, oldOptsEl, newOptsEl);
          if (rec) optCollapseFlips.push(rec);
        }
      : null;
    const nextKeys = new Set();
    for (let i = 0; i < items.length; i++) {
      const k = items[i].key;
      nextKeys.add(k);
      if (!nodeMap.has(k)) {
        let alias = "";
        if (promotedPendingKeys.has(k)) {
          alias = promotedPendingKeys.get(k);
        } else if (k.startsWith("__tsep:")) {
          const idPart = k.slice(7);
          const localPart = promotedPendingKeys.get(idPart);
          if (localPart && nodeMap.has("__tsep:" + localPart)) alias = "__tsep:" + localPart;
        }
        if (alias && nodeMap.has(alias)) {
          const existing = nodeMap.get(alias);
          nodeMap.delete(alias);
          existing._calicoKey = k;
          nodeMap.set(k, existing);
        }
      }
    }

    for (const [k, el] of nodeMap) {
      if (!nextKeys.has(k)) {
        noteLayoutMutate();
        disposeHtmlCardsIn(el);
        if (el.parentNode === box) box.removeChild(el);
        nodeMap.delete(k);
        removed++;
        layoutChanged = true;
      }
    }

    let cursor = box.firstElementChild;
    let pendingNew = null;
    const tailCandidates = [];
    const tailEventCandidates = [];
    const prependCandidates = [];
    const flushFrag = () => {
      if (!pendingNew || !pendingNew.length) return;
      noteLayoutMutate();
      layoutChanged = true;
      const isTailAppend = !cursor || cursor._calicoKey === "__needs__" || cursor._calicoKey === "__mobile_nudge__" || cursor._calicoKey === "__morning_nudge__";
      const frag = document.createDocumentFragment();
      const recordNode = (el, it) => {
        el._calicoKey = it.key;
        el._calicoSig = it.sig;
        if (it.msgSig !== undefined) el._calicoMsgSig = it.msgSig;
        if (it.quoteSig !== undefined) el._calicoQuoteSig = it.quoteSig;
        if (it.workersSig !== undefined) el._calicoWorkersSig = it.workersSig;
        if (it.attachedWorkers !== undefined) el._calicoWorkersCount = it.attachedWorkers.length;
        if (it.optsHtml !== undefined) el._calicoOptsHtml = it.optsHtml;
        if (it.optsSig !== undefined) el._calicoOptsSig = it.optsSig;
        if (it.groundingMetaSig !== undefined) el._calicoGroundingMetaSig = it.groundingMetaSig;
        if (it.inPlaceHtml !== undefined) el._calicoInPlaceHtml = it.inPlaceHtml;
        if (it.cmtSig !== undefined) el._calicoCmtSig = it.cmtSig;
        if (it.entryId !== undefined) el._calicoEntryId = it.entryId;
        nodeMap.set(it.key, el);
        frag.appendChild(el);
        added++;
        if (isTailAppend && (it.role === "user" || it.role === "calico")) {
          const alreadyAnimated = superAnimatedKeys.has(it.key) || !!(it.entryId && superAnimatedKeys.has(it.entryId));
          tailCandidates.push({ el, it, alreadyAnimated });
        } else if (isTailAppend && (it.role === "event" || it.isDispatch)) {
          const alreadyAnimated = superAnimatedKeys.has(it.key) || !!(it.entryId && superAnimatedKeys.has(it.entryId));
          if (!alreadyAnimated) tailEventCandidates.push(el);
        } else if (!isTailAppend && opts.earlierPrepend && it.key !== "__earlier__"
          && (it.role === "user" || it.role === "calico" || it.role === "event" || el.classList?.contains?.("day-sep"))) {
          prependCandidates.push(el);
        }
        markSuperAnimatedKey(it.key);
        if (it.entryId) markSuperAnimatedKey(it.entryId);
      };
      if (pendingNew.length > 8) {
        _superPatchTpl.innerHTML = pendingNew.map((it) => it.render()).join("");
        const parsed = [..._superPatchTpl.content.children];
        if (parsed.length === pendingNew.length) {
          for (let j = 0; j < pendingNew.length; j++) recordNode(parsed[j], pendingNew[j]);
        } else {
          _superPatchTpl.innerHTML = "";
          for (let j = 0; j < pendingNew.length; j++) {
            const it = pendingNew[j], el = parseSuperNode(it.render());
            if (el) recordNode(el, it);
          }
        }
      } else {
        for (let j = 0; j < pendingNew.length; j++) {
          const it = pendingNew[j], el = parseSuperNode(it.render());
          if (el) recordNode(el, it);
        }
      }
      if (frag.firstChild) {
        if (cursor) box.insertBefore(frag, cursor);
        else box.appendChild(frag);
      }
      pendingNew = null;
    };

    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      let el = nodeMap.get(it.key);
      if (!el) {
        if (!pendingNew) pendingNew = [];
        pendingNew.push(it);
        continue;
      }
      flushFrag();
      if (el._calicoSig !== it.sig) {
        let promoted = null;
        if (it.key === "__needs__") {
          noteLayoutMutate();
          promoted = patchNeedsBoxInPlace(el, it);
        } else if (it.key === "__unread__" && el.id === "unread-sep") {
          const fresh = parseSuperNode(it.render());
          if (fresh) {
            const keepPulse = !!el.classList?.contains?.("is-pulse");
            el.className = fresh.className + (keepPulse ? " is-pulse" : "");
            el.setAttribute("aria-label", fresh.getAttribute("aria-label") || "");
            if (fresh.dataset?.firstUnread && el.dataset) el.dataset.firstUnread = fresh.dataset.firstUnread;
            if (fresh.dataset?.unreadCount !== undefined && el.dataset) el.dataset.unreadCount = fresh.dataset.unreadCount;
            const oldTxt = el.querySelector?.(".unread-sep-txt");
            const newTxt = fresh.querySelector?.(".unread-sep-txt");
            if (oldTxt && newTxt) {
              if (oldTxt.textContent !== newTxt.textContent) oldTxt.textContent = newTxt.textContent;
            } else {
              el.innerHTML = fresh.innerHTML;
            }
            el._calicoSig = it.sig;
            promoted = { layoutChanged: false };
          }
        } else if (it.canPromoteInPlace && el._calicoMsgSig && el._calicoMsgSig === it.msgSig) {
          promoted = promoteUserNodeInPlace(el, it, noteLayoutMutate, onCaptureFlip);
        } else if (it.canPromoteCalicoInPlace && el._calicoMsgSig && el._calicoMsgSig === it.msgSig) {
          promoted = promoteCalicoNodeInPlace(el, it, noteLayoutMutate, onCaptureFlip);
        } else if (it.canPromoteEventInPlace && el._calicoMsgSig && el._calicoMsgSig === it.msgSig) {
          promoted = promoteEventInPlace(el, it);
        } else if (it.canPromoteCalicoInPlace) {
          promoted = patchCalicoContentInPlace(el, it, noteLayoutMutate);
        }
        if (promoted) {
          if (promoted.layoutChanged) {
            noteLayoutMutate();
            layoutChanged = true;
          }
          updated++;
        } else {
          noteLayoutMutate();
          layoutChanged = true;
          const fresh = parseSuperNode(it.render());
          if (fresh) {
            fresh._calicoKey = it.key;
            fresh._calicoSig = it.sig;
            if (it.msgSig !== undefined) fresh._calicoMsgSig = it.msgSig;
            if (it.quoteSig !== undefined) fresh._calicoQuoteSig = it.quoteSig;
            if (it.workersSig !== undefined) fresh._calicoWorkersSig = it.workersSig;
            if (it.attachedWorkers !== undefined) fresh._calicoWorkersCount = it.attachedWorkers.length;
            if (it.optsHtml !== undefined) fresh._calicoOptsHtml = it.optsHtml;
            if (it.optsSig !== undefined) fresh._calicoOptsSig = it.optsSig;
            if (it.groundingMetaSig !== undefined) fresh._calicoGroundingMetaSig = it.groundingMetaSig;
            if (it.inPlaceHtml !== undefined) fresh._calicoInPlaceHtml = it.inPlaceHtml;
            if (it.cmtSig !== undefined) fresh._calicoCmtSig = it.cmtSig;
            if (it.entryId !== undefined) fresh._calicoEntryId = it.entryId;
            carryRichVisualState(el, fresh);
            disposeHtmlCardsIn(el);
            const wasCursor = el === cursor;
            if (el.parentNode === box) box.replaceChild(fresh, el);
            el = fresh;
            nodeMap.set(it.key, el);
            if (wasCursor) cursor = el;
            updated++;
          }
        }
      } else {
        reused++;
      }
      if (el === cursor) {
        cursor = el.nextElementSibling;
      } else {
        noteLayoutMutate();
        layoutChanged = true;
        if (cursor) box.insertBefore(el, cursor);
        else box.appendChild(el);
        moved++;
      }
    }
    flushFrag();
    while (cursor) {
      noteLayoutMutate();
      layoutChanged = true;
      const next = cursor.nextElementSibling;
      disposeHtmlCardsIn(cursor);
      box.removeChild(cursor);
      cursor = next;
      removed++;
    }
    let tailCalicoEl = null;
    if (tailCandidates.length > 0) {
      const canAnim = opts.allowEnterAnim && tailCandidates.length <= 2;
      for (const cand of tailCandidates) {
        if (!cand.alreadyAnimated && cand.it.role === "calico" && !tailCalicoEl) {
          tailCalicoEl = cand.el;
        }
        if (canAnim && !cand.alreadyAnimated && armSuperRowEnter(cand.el, cand.it.role)) {
          animated++;
        }
      }
    }
    const firstNewTailEl = tailCalicoEl || tailEventCandidates[0] || null;
    if (opts.earlierPrepend && prependCandidates.length > 0 && !prefersReducedMotion()) {
      const revealSlice = prependCandidates.slice(-8);
      for (const el of revealSlice) {
        markNodeEarlierEntering(el);
        earlierAnimated++;
      }
    }
    stats.lastAdded = added;
    stats.lastUpdated = updated;
    stats.lastRemoved = removed;
    stats.lastReused = reused;
    stats.lastAnimated = animated;
    stats.lastEarlierAnimated = earlierAnimated;
    stats.lastMs = performance.now() - t0;
    return { mutated: added + updated + removed + moved > 0, added, updated, removed, reused, animated, earlierAnimated, fullRebuild: false, layoutChanged, tailCalicoEl, firstNewTailEl, optCollapseFlips };
  }

  const SUPER_BUSY_SHOW_MS = 180;
  const SUPER_BUSY_HIDE_MS = 350;
  const SUPER_WK_ROTATE_MS = 3500;
  const SUPER_WK_FADE_MS = 160;
  var SUPER_LOCAL_SEND_TTL_MS = 5000;
  const SUPER_LOCAL_SEND_HANDOFF_MS = 1200;
  let superBusyShown = null;
  let superBusyShowTimer = 0;
  let superBusyHideTimer = 0;
  let superLastCalicoId = "";
  let superBusyLastScopeKey = "";
  const SUPER_SILENT_ACK_MS = 1200;
  const SUPER_SILENT_ACK_LEAVE_MS = 240;
  // Smooth row-box collapse after the silent-ack fade (see .is-ack-collapsing).
  const SUPER_SILENT_ACK_COLLAPSE_MS = 200;
  let superSilentAckSeeded = false;
  let superSilentAckSeq = 0;
  let superSilentAckUntil = 0;
  let superSilentAckEntries = [];
  let superSilentAckTimer = 0;
  let superSilentAckLeaveTimer = 0;
  let superSilentAckCollapseTimer = 0;
  let superSilentAckCollapsing = false;
  const superSilentAckFreshEntries = new Set();
  function clearSuperSilentAck() {
    if (superSilentAckTimer) { clearTimeout(superSilentAckTimer); superSilentAckTimer = 0; }
    if (superSilentAckLeaveTimer) { clearTimeout(superSilentAckLeaveTimer); superSilentAckLeaveTimer = 0; }
    superSilentAckUntil = 0;
    superSilentAckEntries = [];
  }
  // Abort an in-flight silent-ack collapse (the row is about to be shown again).
  function cancelSuperSilentAckCollapse(wk) {
    if (superSilentAckCollapseTimer) { clearTimeout(superSilentAckCollapseTimer); superSilentAckCollapseTimer = 0; }
    if (!superSilentAckCollapsing) return;
    superSilentAckCollapsing = false;
    wk?.classList?.remove("is-ack-collapsing", "is-ack-collapsed");
    wk?.style?.removeProperty?.("--ack-collapse-h");
  }
  function isSilentAckEntering(entryId) {
    if (!entryId || !superSilentAckFreshEntries.has(entryId)) return false;
    superSilentAckFreshEntries.delete(entryId);
    return true;
  }
  let superWorkingQuipIdx = -1;
  let superWorkingTurnActive = false;
  let superWorkingRotateTimer = 0;
  var superLocalSend = null;
  var superLocalSendSeq = 0;
  function clearSuperLocalSend() {
    if (superLocalSend?.timer) clearTimeout(superLocalSend.timer);
    superLocalSend = null;
  }
  // A timer of the row's ran out. Away from the chat nothing is drawn, so coming back must draw it (route skips a
  // page whose signature is unchanged).
  function superBusyTimerDue(opts = null) {
    if (view === "calico") renderSuper({ busyTimer: true, ...opts });
    else lastSuperFastSig = "";
  }
  function armSuperLocalSend(ms) {
    const ls = superLocalSend;
    clearTimeout(ls.timer);
    ls.timer = setTimeout(() => {
      if (superLocalSend !== ls) return;
      superLocalSend = null;
      if (typeof syncAnimPowerState === "function") syncAnimPowerState();
      superBusyTimerDue();
    }, ms);
  }
  // The Hub shows the message a moment before its queue or turn: the row holds over that gap, no longer.
  function handOffSuperLocalSend(entries) {
    const ls = superLocalSend;
    if (ls.handoff || !ls.entryId || ls.isPick || !entries?.some((e) => e?.id === ls.entryId)) return;
    ls.handoff = true;
    armSuperLocalSend(SUPER_LOCAL_SEND_HANDOFF_MS);
  }
  function beginSuperLocalSend(opts = {}) {
    clearSuperLocalSend();
    if (sup.paused) return 0;
    const token = ++superLocalSendSeq;
    const live = liveChatEntries(), ls = superLocalSend = { // the tail's, though an old window is open
      token,
      at: Date.now(),
      entryId: "",
      isPick: !!opts.isPick,
      fromTopicView: !!opts.rootId,
      topicKey: normalizeTopicKey(opts.topic || ""),
      rootId: String(opts.rootId || "").trim(),
      reEntry: String(opts.reEntry || "").trim(),
      afterNum: entryIdNum(latestPersistedEntryId()),
      baseCalicoId: latestCalicoEntryId(live),
      baseTopicCalicoId: "",
      timer: 0,
    };
    if (ls.fromTopicView) ls.baseTopicCalicoId = live.findLast((e) => e?.role === "calico" && e.id && entryMatchesLocalSend(e, ls))?.id || "";
    armSuperLocalSend(SUPER_LOCAL_SEND_TTL_MS);
    return token;
  }
  function ackSuperLocalSend(token, entryId = "") {
    if (!superLocalSend || superLocalSend.token !== token) return;
    if (entryId) superLocalSend.entryId = String(entryId);
    superLocalSend.ackedAt = Date.now();
    handOffSuperLocalSend(sup.entries); // the live state can be faster than the answer to the send
  }
  function cancelSuperLocalSend(token) {
    if (!superLocalSend || (token && superLocalSend.token !== token)) return;
    clearSuperLocalSend();
    if (superBusyShown?.phase === "queued" || superBusyShown?.phase === "waking") superBusyShown = null; // gone at the next render, unless the Hub has one waiting
  }
  function entryMatchesLocalSend(e, ls = superLocalSend) {
    if (!e || !ls) return false;
    if (ls.topicKey && normalizeTopicKey(e.topic || "") === ls.topicKey) return true;
    const reId = String(e.re?.entry || "").trim();
    return !!(reId && (reId === ls.entryId || reId === ls.reEntry || reId === ls.rootId));
  }
  function hasScopedCalicoReply(entries, ls = superLocalSend) {
    const afterNum = ls?.afterNum || 0;
    for (let i = (entries?.length || 0) - 1; i >= 0; i--) {
      const e = entries[i];
      if (!e || e.role !== "calico" || !e.id) continue;
      if (ls.baseTopicCalicoId && e.id === ls.baseTopicCalicoId) break;
      const n = entryIdNum(e.id);
      if (afterNum > 0 && n > 0 && n <= afterNum) break;
      if (entryMatchesLocalSend(e, ls)) return true;
    }
    return false;
  }
  function hasLocalPendingSend() {
    if (sup.paused || !superLocalSend) return false;
    if (Date.now() - superLocalSend.at > SUPER_LOCAL_SEND_TTL_MS) {
      clearSuperLocalSend();
      return false;
    }
    if (superLocalSend.fromTopicView) {
      if (!hasScopedCalicoReply(liveChatEntries())) return true;
      clearSuperLocalSend();
      return false;
    }
    const curCalico = latestCalicoEntryId(liveChatEntries());
    if (curCalico && curCalico !== superLocalSend.baseCalicoId) {
      clearSuperLocalSend();
      return false;
    }
    return true;
  }
  function resolveActiveTopicScope(activeTopicTh = null, allEntries = null) {
    if (!activeThreadRoot) return null;
    const th = activeTopicTh || (typeof resolveActiveTopicThread === "function" ? resolveActiveTopicThread() : null);
    const ids = new Set([th?.rootId, activeThreadRoot].map((x) => String(x || "").trim()).filter(Boolean));
    for (const id of th?.entryIDs || []) if (id) ids.add(String(id));
    for (const e of allEntries || []) if (e?.id) ids.add(String(e.id));
    const tk = normalizeTopicKey(cleanTopicText(th?.topic || (typeof _topicFilterFallbackTopic === "string" ? _topicFilterFallbackTopic : "") || ""));
    return { th, tk, ids, key: String(activeThreadRoot || th?.rootId || tk || "topic") };
  }
  function thinkingTopicsMatchScope(list, scope) {
    if (!Array.isArray(list) || !list.length || !scope) return false;
    for (let i = 0; i < list.length; i++) {
      const raw = String(list[i] || "").trim(), k = normalizeTopicKey(raw);
      if (raw && (scope.ids.has(raw) || (k && (scope.ids.has(k) || (scope.tk && k === scope.tk))))) return true;
    }
    return false;
  }
  function localSendMatchesScope(scope) {
    if (!scope) return pendingSays.length > 0 || hasLocalPendingSend();
    for (const ps of pendingSays) {
      if (ps && ((scope.tk && normalizeTopicKey(ps.topic) === scope.tk) || (ps.re?.entry && scope.ids.has(String(ps.re.entry))) || (ps.id && scope.ids.has(String(ps.id))))) return true;
    }
    const ls = superLocalSend;
    if (!ls) return false;
    if (!((scope.tk && ls.topicKey === scope.tk) || (ls.rootId && scope.ids.has(ls.rootId)) || (ls.reEntry && scope.ids.has(ls.reEntry)) || (ls.entryId && scope.ids.has(ls.entryId)))) return false;
    return hasLocalPendingSend();
  }
  function resolveTopicScopedBusyFlags(r, scope, rawActive, rawQueued) {
    if (!scope || (!rawActive && !rawQueued)) return { activeWorking: rawActive, serverQueuedChat: rawQueued, scopedOut: false };
    const ms = sup?.msg_states && typeof sup.msg_states === "object" ? sup.msg_states : null;
    let topicProc = false, topicQueued = false;
    if (ms) for (const id of scope.ids) { const s = ms[id]?.state; if (s === "processing") topicProc = true; else if (s === "queued") topicQueued = true; }
    const thBusy = !!scope.th?.routerBusy;
    if (Array.isArray(r?.thinking_topics)) {
      if (!thinkingTopicsMatchScope(r.thinking_topics, scope)) return { activeWorking: false, serverQueuedChat: false, scopedOut: true };
      if (rawActive && topicQueued && !topicProc && !thBusy) return { activeWorking: false, serverQueuedChat: true, scopedOut: false };
      return { activeWorking: rawActive, serverQueuedChat: rawQueued, scopedOut: false };
    }
    let anyAttr = (sup?.topics || []).some((t) => !!t?.router_busy) || (sup?.threads || []).some((t) => !!t?.router_busy);
    if (!anyAttr && ms) for (const k in ms) { const s = ms[k]?.state; if (s === "processing" || s === "queued") { anyAttr = true; break; } }
    if (!anyAttr) return { activeWorking: rawActive, serverQueuedChat: rawQueued, scopedOut: false };
    const nextActive = rawActive && (topicProc || thBusy);
    const nextQueued = (rawQueued && topicQueued) || (rawActive && !nextActive && topicQueued);
    return { activeWorking: nextActive, serverQueuedChat: nextQueued, scopedOut: !nextActive && !nextQueued };
  }
  function reconcileSuperLocalSend(nextSup) {
    if (!superLocalSend) return;
    if (nextSup?.paused) { clearSuperLocalSend(); return; }
    const r = nextSup?.router || {};
    if (r.status === "blocked" || r.status === "dreaming") { clearSuperLocalSend(); return; }
    const ls = superLocalSend, scoped = !!ls.fromTopicView;
    const lsScope = scoped ? { tk: ls.topicKey, ids: new Set([ls.rootId, ls.reEntry, ls.entryId].filter(Boolean)) } : null;
    const serverBusy = !!(r.queued_chat || (r.status === "working" && r.turn_kind === "chat" && !r.replied));
    if (serverBusy && (!scoped || !Array.isArray(r.thinking_topics) || thinkingTopicsMatchScope(r.thinking_topics, lsScope))) { clearSuperLocalSend(); return; }
    if (Number(r.silent_ack?.seq) > 0 && Number(r.silent_ack?.seq) !== superSilentAckSeq) {
      const saIds = Array.isArray(r.silent_ack?.entries) ? r.silent_ack.entries : [];
      if (!scoped || !saIds.length || saIds.some((id) => id && lsScope.ids.has(String(id)))) { clearSuperLocalSend(); return; }
    }
    const entries = Array.isArray(nextSup?.entries) ? nextSup.entries : [];
    const curCalico = latestCalicoEntryId(entries);
    if (scoped ? hasScopedCalicoReply(entries, ls) : curCalico && curCalico !== ls.baseCalicoId) clearSuperLocalSend(); // answered, a first message too
    else handOffSuperLocalSend(entries);
  }
  function isWaitingCalicoReply(r) {
    return !!(r && !r.replied && r.turn_kind === "chat");
  }
  function latestCalicoEntryId(allEntries) {
    for (let i = (allEntries?.length || 0) - 1; i >= 0; i--) {
      const e = allEntries[i];
      if (e?.role === "calico" && e.id) return e.id;
    }
    return "";
  }
  const ROUTER_ACT_COPY = {
    retrying: { key: "calico.banner.act.retrying", zh: "{name} 正在重试…" },
  };
  const SUPER_WK_QUIP_COUNT = 40;
  const THINKING_PHRASE_MAX_RUNES = 48;
  const THINKING_PHRASE_MAX_LINES = 60;
  const THINKING_PHRASE_RAW_MAX_CHARS = 8192;
  const THINKING_PHRASE_PACKS = [
    { id: "calico", name: "三花本猫", desc: "原味三花 · 40 句", count: SUPER_WK_QUIP_COUNT, isDefault: true, keyPrefix: "calico.banner.wk." },
    { id: "minimal", name: "极简克制", desc: "干练严肃 · 办公投屏", count: 16, isDefault: false, keyPrefix: "calico.banner.wkPack.minimal." },
    { id: "neko", name: "猫娘", desc: "软萌利落 · 不油腻", count: 24, isDefault: false, keyPrefix: "calico.banner.wkPack.neko." },
    { id: "anime", name: "二次元", desc: "轻中二热血番剧风", count: 24, isDefault: false, keyPrefix: "calico.banner.wkPack.anime." },
    { id: "worker", name: "打工人实话", desc: "接地气幽默实话", count: 24, isDefault: false, keyPrefix: "calico.banner.wkPack.worker." },
    { id: "custom", name: "自定义", desc: "每行 1 句 · 最多 60 句", count: 0, isDefault: false, keyPrefix: "" },
  ];
  const THINKING_PHRASE_PACK_BY_ID = new Map(THINKING_PHRASE_PACKS.map((p) => [p.id, p]));
  function normalizeThinkingPhrasePack(raw) {
    return typeof raw === "string" && THINKING_PHRASE_PACK_BY_ID.has(raw) ? raw : "calico";
  }
  function normalizeThinkingPhraseRaw(raw) {
    if (typeof raw !== "string") return "";
    return raw.length > THINKING_PHRASE_RAW_MAX_CHARS ? raw.slice(0, THINKING_PHRASE_RAW_MAX_CHARS) : raw;
  }
  function inspectCustomThinkingPhrases(raw) {
    const src = normalizeThinkingPhraseRaw(raw);
    const items = [];
    let truncatedLines = 0;
    let droppedLines = 0;
    if (!src) return { items, truncatedLines, droppedLines };
    const lines = src.split(/\r\n|\r|\n/);
    for (let i = 0; i < lines.length; i++) {
      const cleaned = lines[i]
        .replace(/[\u0000-\u001F\u007F]/g, " ")
        .replace(/[\u0080-\u009F\u200B-\u200F\u202A-\u202E\u2066-\u2069\uFEFF]+/g, "")
        .trim();
      if (!cleaned) continue;
      if (items.length >= THINKING_PHRASE_MAX_LINES) {
        droppedLines++;
        continue;
      }
      const chars = Array.from(cleaned);
      if (chars.length > THINKING_PHRASE_MAX_RUNES) {
        truncatedLines++;
        const cut = chars.slice(0, THINKING_PHRASE_MAX_RUNES).join("").trim();
        if (cut) items.push(cut);
      } else {
        items.push(cleaned);
      }
    }
    return { items, truncatedLines, droppedLines };
  }
  function parseCustomThinkingPhrases(raw) {
    return inspectCustomThinkingPhrases(raw).items;
  }
  function getThinkingPhrasePackPref() {
    return normalizeThinkingPhrasePack(store.get("phrasePack", "calico"));
  }
  function getThinkingPhraseCustomPref() {
    return normalizeThinkingPhraseRaw(store.get("phraseCustom", ""));
  }
  function thinkingPhrasePrefSig() {
    return `${getThinkingPhrasePackPref()}:${getThinkingPhraseCustomPref()}`;
  }
  function resolveThinkingPhrasePool(packId = getThinkingPhrasePackPref(), customRaw = getThinkingPhraseCustomPref()) {
    const id = normalizeThinkingPhrasePack(packId);
    if (id === "custom") {
      const custom = parseCustomThinkingPhrases(customRaw);
      if (custom.length > 0) return { packId: "custom", fallback: false, items: custom };
      const defPack = THINKING_PHRASE_PACK_BY_ID.get("calico");
      const items = [];
      for (let i = 0; i < defPack.count; i++) items.push(tx(defPack.keyPrefix + i, "竖起耳朵琢磨…"));
      return { packId: "calico", fallback: true, items };
    }
    const pack = THINKING_PHRASE_PACK_BY_ID.get(id) || THINKING_PHRASE_PACK_BY_ID.get("calico");
    const items = [];
    for (let i = 0; i < pack.count; i++) {
      items.push(tx(pack.keyPrefix + i, "竖起耳朵琢磨…"));
    }
    return { packId: pack.id, fallback: false, items };
  }
  function drawNextShuffledIdx(deck, prevIdx, count) {
    const n = Math.max(0, Number(count) || 0);
    if (n <= 1) return 0;
    if (!deck.length) {
      for (let i = 0; i < n; i++) deck.push(i);
      for (let i = n - 1; i > 0; i--) {
        const j = Math.floor(Math.random() * (i + 1));
        const tmp = deck[i];
        deck[i] = deck[j];
        deck[j] = tmp;
      }
      if (deck[n - 1] === prevIdx) {
        const k = Math.floor(Math.random() * (n - 1));
        deck[n - 1] = deck[k];
        deck[k] = prevIdx;
      }
    }
    return deck.pop();
  }
  let superWorkingDeck = [];
  let superWorkingDeckKey = "";
  function superWorkingPoolSig(pool) {
    return pool.packId === "custom" ? ("custom:" + pool.items.join("\n")) : (pool.packId + ":" + pool.items.length);
  }
  function syncSuperWorkingDeckForPool(pool) {
    const key = superWorkingPoolSig(pool);
    if (key !== superWorkingDeckKey) {
      superWorkingDeckKey = key;
      superWorkingDeck.length = 0;
      superWorkingQuipIdx = -1;
    }
    return pool;
  }
  function resetSuperWorkingPhraseDeck() {
    superWorkingDeck.length = 0;
    superWorkingDeckKey = "";
    superWorkingQuipIdx = -1;
  }
  function pickNextSuperWorkingIdx(prevIdx, pool = null) {
    const active = syncSuperWorkingDeckForPool(pool || resolveThinkingPhrasePool());
    return drawNextShuffledIdx(superWorkingDeck, prevIdx, active.items.length);
  }
  function hasDistinctThinkingPhrases(items) {
    if (!Array.isArray(items) || items.length <= 1) return false;
    const first = items[0];
    for (let i = 1; i < items.length; i++) {
      if (items[i] !== first) return true;
    }
    return false;
  }
  function stopSuperWorkingRotate() {
    if (superWorkingRotateTimer) { clearTimeout(superWorkingRotateTimer); superWorkingRotateTimer = 0; }
  }
  function scheduleSuperWorkingRotate(delayMs = SUPER_WK_ROTATE_MS) {
    if (superWorkingRotateTimer || !superWorkingTurnActive || view !== "calico" || document.hidden) return;
    const pool = resolveThinkingPhrasePool();
    if (!hasDistinctThinkingPhrases(pool.items)) return;
    superWorkingRotateTimer = setTimeout(() => {
      superWorkingRotateTimer = 0;
      if (!superWorkingTurnActive || view !== "calico" || document.hidden) return;
      if (calicoScrolling || calicoTouchActive) {
        scheduleSuperWorkingRotate(320);
        return;
      }
      const nextPool = resolveThinkingPhrasePool();
      if (!hasDistinctThinkingPhrases(nextPool.items)) return;
      const prevText = nextPool.items[superWorkingQuipIdx];
      let nextIdx = pickNextSuperWorkingIdx(superWorkingQuipIdx, nextPool);
      if (nextPool.items[nextIdx] === prevText) {
        for (let tries = 0; tries < nextPool.items.length; tries++) {
          const cand = pickNextSuperWorkingIdx(nextIdx, nextPool);
          if (nextPool.items[cand] !== prevText) { nextIdx = cand; break; }
        }
      }
      superWorkingQuipIdx = nextIdx;
      renderSuper({ busyTimer: true, wkRotate: true });
    }, delayMs);
  }
  var routerNudgeInFlight = false;
  var routerHealthTickTimer = 0;
  var routerHealthTickDelayMs = 0;
  function isHubDisconnected() {
    return typeof sseStreamOffline === "boolean" && sseStreamOffline;
  }
  function formatCompactDuration(ms, opts = null) {
    const secs = Math.max(1, Math.floor((Number(ms) || 0) / 1000));
    if (secs < 60) return `${secs}s`;
    const mins = Math.floor(secs / 60);
    const rem = secs % 60;
    if (opts?.short || mins >= 10 || rem === 0) return `${mins}m`;
    return `${mins}m ${rem}s`;
  }
  function resolveRouterHealthInfo(r, opts = null) {
    const now = typeof opts?.now === "number" ? opts.now : Date.now();
    const fallbackStartMs = toValidTs(opts?.fallbackSince);
    const startedMs = toValidTs(r?.turn_started_at) || fallbackStartMs;
    const lastProgMs = toValidTs(r?.last_progress_at) || startedMs;
    const elapsedMs = startedMs > 0 ? Math.max(0, now - startedMs) : 0;
    const silentMs = lastProgMs > 0 ? Math.max(0, now - lastProgMs) : 0;
    const isRetrying = !!(r && r.activity === "retrying") || !!opts?.retrying;
    const rawHealth = String(r?.health || "").trim().toLowerCase();
    const health = rawHealth === "stuck"
      ? "stuck"
      : ((rawHealth === "slow" || isRetrying) ? "slow" : "active");
    return {
      health,
      startedMs,
      lastProgMs,
      elapsedMs,
      silentMs,
      isRetrying,
      nudged: !!r?.nudged,
      stallMinutes: Number(r?.stall_minutes) || 0,
      paneId: String(r?.pane_id || "").trim(),
    };
  }
  function stopRouterHealthTick() {
    if (routerHealthTickTimer) {
      clearTimeout(routerHealthTickTimer);
      routerHealthTickTimer = 0;
    }
    routerHealthTickDelayMs = 0;
  }
  function resumeRouterHealthTickIfActive() {
    if (document.hidden || view !== "calico" || isHubDisconnected()) return;
    if (superBusyShown?.health === "slow" || superBusyShown?.health === "stuck") {
      scheduleRouterHealthTick();
    }
  }
  function scheduleRouterHealthTick() {
    if (document.hidden || view !== "calico" || isHubDisconnected()) {
      stopRouterHealthTick();
      return;
    }
    const supHealth = !!(superBusyShown?.health === "slow" || superBusyShown?.health === "stuck");
    if (!supHealth) {
      stopRouterHealthTick();
      return;
    }
    const delayMs = 5000;
    if (routerHealthTickTimer) {
      if (routerHealthTickDelayMs === delayMs) return;
      clearTimeout(routerHealthTickTimer);
      routerHealthTickTimer = 0;
    }
    routerHealthTickDelayMs = delayMs;
    routerHealthTickTimer = setTimeout(() => {
      routerHealthTickTimer = 0;
      routerHealthTickDelayMs = 0;
      if (document.hidden || view !== "calico" || isHubDisconnected()) return;
      const curSupWk = $("#super-working");
      const curSupHealth = !!(curSupWk && !curSupWk.hidden && (superBusyShown?.health === "slow" || superBusyShown?.health === "stuck"));
      if (curSupHealth) renderSuper({ busyTimer: true });
      if (curSupHealth) scheduleRouterHealthTick();
    }, delayMs);
  }
  async function triggerRouterNudge() {
    if (routerNudgeInFlight) return;
    routerNudgeInFlight = true;
    try { if (view === "calico") renderSuper({ busyTimer: true }); } catch {}
    try {
      await api("/api/super/router/nudge", { method: "POST", body: {} });
      toast(tx("calico.typing.nudgeSent", "已向 {name} 发送打断并续跑指令", { name: identityDisplayName() }));
    } catch (err) {
      if (err?.message) toast(err.message, "attn");
    } finally {
      routerNudgeInFlight = false;
      try { if (view === "calico") renderSuper({ busyTimer: true }); } catch {}
    }
  }
  function routerTermLinkHTML(paneId) {
    return paneId ? `<a class="wk-act is-term" href="#/p/${esc(encodeURIComponent(paneId))}" data-router-term="${esc(paneId)}">${esc(tx("calico.typing.viewTerminal", "查看终端"))}<span class="wk-act-chev" aria-hidden="true">›</span></a>` : "";
  }
  function renderRouterStuckActionsHTML(paneId) {
    const nudgeLbl = routerNudgeInFlight
      ? tx("calico.typing.nudging", "正在续跑…")
      : tx("calico.typing.nudge", "打断并续跑");
    const termHtml = paneId ? routerTermLinkHTML(paneId) + '<span class="wk-act-sep" aria-hidden="true">·</span>' : "";
    return `<span class="wk-actions">${termHtml}<button type="button" class="wk-act is-nudge" data-router-nudge="1"${routerNudgeInFlight ? " disabled" : ""}>${esc(nudgeLbl)}</button></span>`;
  }
  function formatSlowTypingMeta(info) {
    if (info.elapsedMs >= 1000) {
      return tx("calico.typing.elapsedMeta", "已 {elapsed}", {
        elapsed: formatCompactDuration(info.elapsedMs, { short: true }),
      });
    }
    return "";
  }
  function formatStuckTypingText(info) {
    const name = identityDisplayName();
    if (info.nudged) {
      return tx("calico.typing.stuckNudged", "{name} 疑似卡住 · 续跑后仍无新输出", { name });
    }
    const silentStr = formatCompactDuration(Math.max(info.silentMs, 60000), { short: true });
    return tx("calico.typing.stuck", "{name} 疑似卡住 · {silent} 无新输出", { name, silent: silentStr });
  }
  function isSuperWorkingRetrying(r) {
    return !!(r && r.turn_kind === "chat" && !r.replied && !r.dreaming && !r.handover && r.activity === "retrying");
  }
  function resolveCurrentThinkingPhrase() {
    const pool = syncSuperWorkingDeckForPool(resolveThinkingPhrasePool());
    const n = pool.items.length;
    if (n <= 0) return tx("calico.banner.wk.0", "竖起耳朵琢磨…");
    if (superWorkingQuipIdx < 0 || superWorkingQuipIdx >= n) {
      superWorkingQuipIdx = pickNextSuperWorkingIdx(superWorkingQuipIdx, pool);
    }
    return pool.items[superWorkingQuipIdx] || tx("calico.banner.wk.0", "竖起耳朵琢磨…");
  }
  function resolveSuperWorkingText(r) {
    if (isSuperWorkingRetrying(r)) {
      const act = ROUTER_ACT_COPY.retrying;
      return tx(act.key, act.zh, { name: identityDisplayName() });
    }
    return resolveCurrentThinkingPhrase();
  }
  // The pane the main assistant is stopped in at a dialog no card shows (unread, or silenced): only its terminal has it.
  function routerUncardedPane(r) {
    return r.status === "blocked" && r.pane_id && state.todo !== undefined && !todoAskPanes().has(r.pane_id) ? r.pane_id : "";
  }
  function resolveSuperBusy(r, allEntries, opts = {}, scopeCtx = null) {
    if (hydratedFromCache && !liveSuperSynced) return null;
    const topicScope = resolveActiveTopicScope(scopeCtx?.activeTopicTh || null, allEntries);
    const scopeKey = topicScope ? topicScope.key : "";
    const scopeChanged = scopeKey !== superBusyLastScopeKey;
    superBusyLastScopeKey = scopeKey;
    const calicoId = latestCalicoEntryId(allEntries);
    const gotNewCalicoReply = !scopeChanged && !!(calicoId && calicoId !== superLastCalicoId && (superLastCalicoId || superBusyShown)); // the row up: a first message's too
    if (calicoId || scopeChanged) superLastCalicoId = calicoId || "";
    const authBlocked = routerAuthBlocked(r);
    const errBlocked = authBlocked || !!routerOutageError(r);
    const persistentState = r.status === "blocked" || r.status === "dreaming";
    const chatTurn = isWaitingCalicoReply(r);
    const localSendActive = !sup.paused && !errBlocked && localSendMatchesScope(topicScope);
    const rawServerQueuedChat = !sup.paused && !errBlocked && !!r.queued_chat;
    const rawActiveWorking = !errBlocked && !r.replied && r.status === "working" && chatTurn;
    const { activeWorking, serverQueuedChat, scopedOut } = resolveTopicScopedBusyFlags(r, topicScope, rawActiveWorking, rawServerQueuedChat);
    const queuedWaiting = !persistentState && !activeWorking && (serverQueuedChat || localSendActive);
    const retrying = activeWorking && isSuperWorkingRetrying(r);

    const saSeq = Number(r?.silent_ack?.seq) || 0;
    const saIdsNow = Array.isArray(r?.silent_ack?.entries) ? r.silent_ack.entries.map((x) => String(x || "")).filter(Boolean) : [];
    const saMatchesScope = (ids) => !topicScope || !ids.length || ids.some((eid) => topicScope.ids.has(eid));
    if (!superSilentAckSeeded) {
      superSilentAckSeeded = true;
      superSilentAckSeq = saSeq;
    } else if (saSeq > 0 && saSeq !== superSilentAckSeq) {
      superSilentAckSeq = saSeq;
      if (!gotNewCalicoReply && !r.replied && !errBlocked && !sup.paused && !persistentState && !activeWorking && !queuedWaiting && saMatchesScope(saIdsNow)) {
        clearSuperSilentAck();
        superSilentAckEntries = saIdsNow;
        for (const eid of saIdsNow) superSilentAckFreshEntries.add(eid);
        superSilentAckUntil = performance.now() + SUPER_SILENT_ACK_MS;
        superSilentAckTimer = setTimeout(() => {
          superSilentAckTimer = 0;
          superSilentAckUntil = 0;
          superBusyTimerDue({ silentAckDone: true });
        }, SUPER_SILENT_ACK_MS);
      }
    }

    if (persistentState) {
      clearSuperSilentAck();
      if (superBusyHideTimer) { clearTimeout(superBusyHideTimer); superBusyHideTimer = 0; }
      if (superBusyShowTimer) { clearTimeout(superBusyShowTimer); superBusyShowTimer = 0; }
      superWorkingTurnActive = false;
      stopSuperWorkingRotate();
      const name = identityDisplayName();
      const termPane = routerUncardedPane(r);
      const text = termPane ? tx("side.routerBlockedSub", "Calico 停在一个对话框上")
        : r.status === "blocked" ? tx("calico.banner.blocked", "{name} 在等你在电脑上确认", { name })
        : tx("calico.banner.dreaming", "{name} 在做梦，整理完记忆会自己醒来", { name });
      superBusyShown = { text, cls: "working-row say " + calicoDot(r.status), rotating: false, phase: r.status, termPane };
      return superBusyShown;
    }

    if (activeWorking) {
      clearSuperSilentAck();
      if (superBusyHideTimer) { clearTimeout(superBusyHideTimer); superBusyHideTimer = 0; }
      const alreadyWorkingPhase = superBusyShown?.phase === "working";
      const offline = isHubDisconnected();
      const hInfo = resolveRouterHealthInfo(r, { retrying });
      const nonNormalHealth = offline || hInfo.health === "stuck" || hInfo.health === "slow";
      if (opts.immediate || opts.busyTimer || scopeChanged || alreadyWorkingPhase || retrying || nonNormalHealth) {
        if (superBusyShowTimer) { clearTimeout(superBusyShowTimer); superBusyShowTimer = 0; }
        const name = identityDisplayName();
        if (offline) {
          superWorkingTurnActive = false;
          stopSuperWorkingRotate();
          superBusyShown = {
            text: tx("calico.typing.offline", "连接已断开，重连后同步 {name} 状态", { name }),
            cls: "working-row say is-offline",
            rotating: false,
            phase: "working",
            health: "offline",
          };
        } else if (hInfo.health === "stuck") {
          superWorkingTurnActive = false;
          stopSuperWorkingRotate();
          const text = formatStuckTypingText(hInfo);
          superBusyShown = {
            text,
            cls: "working-row say is-health-stuck",
            rotating: false,
            phase: "working",
            health: "stuck",
            healthInfo: hInfo,
          };
        } else if (hInfo.health === "slow") {
          superWorkingTurnActive = false;
          stopSuperWorkingRotate();
          const text = retrying
            ? resolveSuperWorkingText(r)
            : tx("calico.typing.slowSilent", "{name} 处理较久 · 暂无新输出", { name });
          superBusyShown = {
            text,
            cls: "working-row say is-health-slow",
            rotating: false,
            phase: "working",
            health: "slow",
            healthInfo: hInfo,
          };
        } else {
          if (!superWorkingTurnActive) {
            superWorkingQuipIdx = pickNextSuperWorkingIdx(superWorkingQuipIdx);
          }
          superWorkingTurnActive = true;
          superBusyShown = { text: resolveCurrentThinkingPhrase(), cls: "working-row say working", rotating: true, phase: "working", health: "active" };
        }
      } else if (!superBusyShowTimer) {
        superBusyShowTimer = setTimeout(() => {
          superBusyShowTimer = 0;
          superBusyTimerDue();
        }, SUPER_BUSY_SHOW_MS);
      }
      return superBusyShown;
    }

    if (queuedWaiting) {
      clearSuperSilentAck();
      if (superBusyHideTimer) { clearTimeout(superBusyHideTimer); superBusyHideTimer = 0; }
      const pickDelay = !superBusyShown
        && !opts.immediate
        && !opts.busyTimer
        && !prefersReducedMotion()
        && !document.hidden
        && pendingSays.length === 0
        && !!superLocalSend?.isPick
        && (Date.now() - superLocalSend.at < SUPER_BUSY_SHOW_MS);
      if (superBusyShowTimer) { clearTimeout(superBusyShowTimer); superBusyShowTimer = 0; }
      superWorkingTurnActive = false;
      stopSuperWorkingRotate();
      const name = identityDisplayName();
      if (isHubDisconnected()) {
        superBusyShown = {
          text: tx("calico.typing.offline", "连接已断开，重连后同步 {name} 状态", { name }),
          cls: "working-row say is-offline",
          rotating: false,
          phase: "queued",
          health: "offline",
        };
        return superBusyShown;
      }
      const waking = !r.alive || r.status === "starting";
      const text = waking
        ? tx("calico.banner.starting", "{name} 正在醒来…", { name })
        : tx("calico.banner.received", "耳朵一动，收到了…");
      superBusyShown = {
        text,
        cls: "working-row say " + (waking ? "starting" : "working"),
        rotating: false,
        phase: waking ? "waking" : "queued",
        ...(pickDelay ? { enterDelay: "pick" } : {}),
      };
      return superBusyShown;
    }

    if (gotNewCalicoReply || r.replied || errBlocked || sup.paused) {
      clearSuperSilentAck();
    }
    if (superSilentAckUntil > 0 && performance.now() < superSilentAckUntil && !opts.silentAckDone && saMatchesScope(superSilentAckEntries)) {
      if (superBusyShowTimer) { clearTimeout(superBusyShowTimer); superBusyShowTimer = 0; }
      if (superBusyHideTimer) { clearTimeout(superBusyHideTimer); superBusyHideTimer = 0; }
      superWorkingTurnActive = false;
      stopSuperWorkingRotate();
      let flashText = tx("calico.silentAck.noted", "已记下");
      let flashIconHtml = ICON_SILENT_PAW;
      let flashReactKind = "ack";
      const saIds = Array.isArray(r?.silent_ack?.entries) ? r.silent_ack.entries : [];
      if (saIds.length && Array.isArray(allEntries)) {
        const lastAckId = String(saIds[saIds.length - 1] || "");
        const ackEntry = lastAckId ? allEntries.find((x) => x && x.id === lastAckId) : null;
        const explicitCalico = ackEntry ? normalizeEntryReactions(ackEntry).find((x) => x.by === "calico") : null;
        if (explicitCalico) {
          flashReactKind = explicitCalico.kind;
          flashIconHtml = reactionIconHtml(explicitCalico.kind);
          flashText = explicitCalico.note || reactionShortLabel(explicitCalico.kind);
        }
      }
      superBusyShown = {
        text: flashText,
        iconHtml: flashIconHtml,
        reactKind: flashReactKind,
        cls: "working-row say is-ack-flash",
        rotating: false,
        phase: "silent-ack",
      };
      return superBusyShown;
    }

    if (superBusyShowTimer) { clearTimeout(superBusyShowTimer); superBusyShowTimer = 0; }
    if (!superBusyShown) {
      superWorkingTurnActive = false;
      stopSuperWorkingRotate();
      return null;
    }
    // A queued message its turn has yet to show for: held like a turn between two states.
    const wasWorking = superBusyShown.phase === "working"
      || ((superBusyShown.phase === "queued" || superBusyShown.phase === "waking") && ["working", "starting", "waiting"].includes(r.status));
    const unknownTurnKind = !r.turn_kind || (r.turn_kind !== "chat" && r.turn_kind !== "background");
    const terminalStatus = r.status === "asleep" || r.status === "failed";
    const hideNow = !!r.replied
      || gotNewCalicoReply
      || scopeChanged
      || scopedOut
      || r.turn_kind === "background"
      || !wasWorking
      || !unknownTurnKind
      || terminalStatus
      || !!sup.paused
      || authBlocked
      || opts.immediate
      || opts.busyTimer;
    if (hideNow) {
      if (superBusyHideTimer) { clearTimeout(superBusyHideTimer); superBusyHideTimer = 0; }
      superBusyShown = null;
      superWorkingTurnActive = false;
      stopSuperWorkingRotate();
      return null;
    }
    if (!superBusyHideTimer) {
      superBusyHideTimer = setTimeout(() => {
        superBusyHideTimer = 0;
        if (view !== "calico") superBusyShown = null;
        superBusyTimerDue();
      }, SUPER_BUSY_HIDE_MS);
    }
    return superBusyShown;
  }

  const THREAD_DESKTOP_MIN = 1280;
  const DESKTOP_DRAWER_MQ = "(min-width: 1281px) and (hover: hover) and (pointer: fine)";
  function snapCalicoStickBottom(sc = viewScroller("calico")) {
    if (view !== "calico" || !sc || isMainOverlayBlocked() || ScrollController.initialAnchor || ScrollController.restore || olderBusy || ScrollController.activeJump) return;
    const af = getActiveInlineFocus();
    if (af) return;
    if (isCalicoAutoScrollLocked()) return;
    if (flashEntry.until > Date.now()) return;
    if (!ScrollController.isStickyBottom() || ScrollController.smoothScrolling) return;
    ScrollController.snapToBottom(sc, 140);
    if (!ScrollController.scheduleSuperRAF(() => {
      if (view !== "calico" || ScrollController.initialAnchor || ScrollController.restore || ScrollController.activeJump || isCalicoAutoScrollLocked()) return;
      if (!ScrollController.isStickyBottom()) return;
      ScrollController.snapToBottom(sc, 120);
      captureViewScroll("calico", null, navCur);
      updateSuperJump();
      maybeScheduleReadAtBottom();
    })) {
      captureViewScroll("calico", null, navCur);
      updateSuperJump();
      maybeScheduleReadAtBottom();
    }
  }

