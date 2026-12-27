  let openInlineDecisionId = null;
  let lastInlineFocusMeta = null;
  const inlineDecisionDrafts = new Map();
  const inlineCommentQuotes = new Map();
  function getInlineCommentQuote(id) {
    return id ? (inlineCommentQuotes.get(id) || "") : "";
  }
  function setInlineCommentQuote(id, raw) {
    if (!id) return "";
    const cleaned = typeof cleanSelectionQuoteText === "function" ? cleanSelectionQuoteText(raw) : String(raw || "").trim();
    if (cleaned) inlineCommentQuotes.set(id, cleaned);
    else inlineCommentQuotes.delete(id);
    return cleaned;
  }
  function clearInlineCommentQuote(id) {
    if (!id) return;
    inlineCommentQuotes.delete(id);
  }
  function readDraftMapFromStore(key) {
    const out = new Map();
    const raw = typeof store !== "undefined" ? store.get(key, null) : null;
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return out;
    for (const [k, v] of Object.entries(raw)) {
      if (!k || typeof v !== "string" || !v.trim()) continue;
      out.set(k, v.slice(0, 32768));
      if (out.size >= 24) break;
    }
    return out;
  }
  function writeDraftMapToStore(key, map) {
    if (typeof store === "undefined" || !map) return;
    while (map.size > 24) {
      const oldest = map.keys().next().value;
      if (oldest === undefined) break;
      map.delete(oldest);
    }
    const obj = {};
    let count = 0;
    for (const [k, v] of map.entries()) {
      if (!k || typeof v !== "string" || !v.trim()) continue;
      obj[k] = v.slice(0, 32768);
      count++;
    }
    if (count > 0) store.set(key, obj);
    else store.del(key);
  }
  function hydrateInlineDraftsFromStore() {
    const saved = readDraftMapFromStore("draft.inline");
    for (const [k, v] of saved.entries()) inlineDecisionDrafts.set(k, v);
  }
  function persistInlineDrafts() {
    writeDraftMapToStore("draft.inline", inlineDecisionDrafts);
  }
  function clearInlineDraft(id) {
    if (!id) return;
    if (inlineDecisionDrafts.delete(id)) persistInlineDrafts();
  }
  function getMainComposerDraft() {
    if (typeof store === "undefined") return "";
    const raw = store.get("draft.main", "");
    return typeof raw === "string" && raw.trim() ? raw.slice(0, 32768) : "";
  }
  function setMainComposerDraft(val) {
    if (typeof store === "undefined") return;
    const s = String(val || "");
    if (s.trim()) store.set("draft.main", s.slice(0, 32768));
    else store.del("draft.main");
  }
  hydrateInlineDraftsFromStore();
  const isInlineInputEl = (el) => !!(el?.dataset?.inlineInput);
  const inlineScope = (d) => d ? $("#td-list") : $("#super-thread");
  const inlineScroller = (d) => d ? $("#td-body") : ($("#super-thread")?.parentElement || null);
  const isVoidInlineFocus = (ae, sc) => !ae || ae === document.body || ae === sc || ae === $("#super-thread") || ae === $("#td-list");
  function getActiveInlineFocus() {
    const ae = document.activeElement;
    const inp = isInlineInputEl(ae) ? ae : ae?.closest?.("[data-inline-input]");
    if (!isInlineInputEl(inp) || !inp.isConnected || inp.closest?.("[data-inline-box]")?.hidden) return null;
    const inDrawer = !!inp.closest?.("#thread-drawer");
    return { inp, entryId: inp.dataset.inlineInput, inDrawer, scroller: inlineScroller(inDrawer) };
  }
  const INLINE_FOCUS_HOLD_MS = 450;
  const INLINE_POINTER_HOLD_MAX_MS = 2000;
  let calicoInlineFocusHoldUntil = 0;
  let calicoInlineFocusHoldTimer = 0;
  let calicoInlinePointerDown = false;
  function findVisibleMainInlineBox(el) {
    if (!el || typeof el.closest !== "function") return null;
    const box = el.closest("form.reply-inline[data-inline-box]");
    if (!box || box.hidden || box.isConnected === false) return null;
    if (box.closest?.("#thread-drawer")) return null;
    if (!box.closest?.("#super-thread")) return null;
    return box;
  }
  function isMainInlineFocused(targetEl) {
    const el = targetEl !== undefined ? targetEl : document.activeElement;
    return !!findVisibleMainInlineBox(el);
  }
  function clearCalicoInlineFocusHold() {
    calicoInlinePointerDown = false;
    calicoInlineFocusHoldUntil = 0;
    if (calicoInlineFocusHoldTimer) {
      clearTimeout(calicoInlineFocusHoldTimer);
      calicoInlineFocusHoldTimer = 0;
    }
  }
  function isCalicoInlineFocusHeld() {
    return calicoInlineFocusHoldUntil > performance.now() && !!openInlineDecisionId;
  }
  function holdCalicoInlineFocus(ms = INLINE_FOCUS_HOLD_MS) {
    calicoInlineFocusHoldUntil = performance.now() + ms;
    if (calicoInlineFocusHoldTimer) clearTimeout(calicoInlineFocusHoldTimer);
    calicoInlineFocusHoldTimer = setTimeout(() => {
      calicoInlineFocusHoldTimer = 0;
      calicoInlineFocusHoldUntil = 0;
      calicoInlinePointerDown = false;
      syncCalicoInlineFocus();
    }, ms + 16);
  }
  function syncCalicoInlineFocus(opts = {}) {
    const vc = $("#v-calico");
    if (!vc || !vc.classList) return false;
    const active = !opts.forceClear
      && view === "calico"
      && !vc.hidden
      && !vc.classList.contains("is-parked")
      && (isMainInlineFocused(opts.targetEl) || (!opts.ignoreHold && isCalicoInlineFocusHeld()));
    const prev = vc.classList.contains("is-inline-focus");
    if (prev !== active) {
      vc.classList.toggle("is-inline-focus", active);
      if (!active && view === "calico" && typeof updateSuperJump === "function") {
        if (typeof requestAnimationFrame === "function") {
          requestAnimationFrame(() => { if (view === "calico") updateSuperJump(); });
        } else {
          updateSuperJump();
        }
      }
    }
    if (isSuperCiteSuggestOpen()) placeCiteSuggest(); // a comment's list keeps to its box, or shuts with it
    return active;
  }
  function focusInlineDecisionInput(id, opts = {}) {
    if (!id) return null;
    const inDrawer = !!opts.inDrawer;
    const scEl = inlineScope(inDrawer);
    const escId = CSS.escape(id);
    const boxes = [...(scEl?.querySelectorAll?.(`form.reply-inline[data-inline-box="${escId}"]`) || [])];
    const visBox = boxes.find((b) => b && !b.hidden) || null;
    const inp = visBox?.querySelector?.(`[data-inline-input="${escId}"]`)
      || scEl?.querySelector?.(`[data-inline-input="${escId}"]`);
    if (!inp || inp.closest?.("[data-inline-box]")?.hidden) return null;
    trackIME(inp);
    bindCompositionGuard(inp);
    inp.focus?.({ preventScroll: true });
    const max = String(inp.value || "").length;
    const hr = typeof opts.selectionStart === "number" && typeof opts.selectionEnd === "number";
    const s = hr ? Math.max(0, Math.min(max, opts.selectionStart)) : max;
    const e = hr ? Math.max(0, Math.min(max, opts.selectionEnd)) : max;
    try { hr && opts.selectionDirection ? inp.setSelectionRange?.(s, e, opts.selectionDirection) : inp.setSelectionRange?.(s, e); }
    catch { try { inp.setSelectionRange?.(s, e); } catch {} }
    const box = inp.closest?.("[data-inline-box]");
    if (box && typeof inp.offsetHeight === "number" && inp.offsetHeight > 0) box._riLastH = inp.offsetHeight;
    lastInlineFocusMeta = { id, inDrawer, at: performance.now() };
    if (!inDrawer) syncCalicoInlineFocus({ targetEl: inp });
    return inp;
  }
  function captureInlineInputFocus(scope) {
    const ae = document.activeElement;
    if (!scope || !isInlineInputEl(ae) || (typeof scope.contains === "function" && !scope.contains(ae))) return null;
    return {
      id: ae.dataset.inlineInput, el: ae, value: String(ae.value || ""),
      selectionStart: typeof ae.selectionStart === "number" ? ae.selectionStart : null,
      selectionEnd: typeof ae.selectionEnd === "number" ? ae.selectionEnd : null,
      selectionDirection: ae.selectionDirection || "none",
      inDrawer: scope.id === "td-list" || !!scope.closest?.("#thread-drawer"),
    };
  }
  function restoreInlineInputFocus(scope, snap) {
    if (!snap || !scope || openInlineDecisionId !== snap.id) return false;
    if (snap.el?.isConnected && document.activeElement === snap.el) return true;
    const escId = CSS.escape(snap.id);
    const boxes = [...(scope.querySelectorAll?.(`form.reply-inline[data-inline-box="${escId}"]`) || [])];
    const visBox = boxes.find((b) => b && !b.hidden) || null;
    const inp = visBox?.querySelector?.(`[data-inline-input="${escId}"]`)
      || scope.querySelector?.(`[data-inline-input="${escId}"]`);
    const box = inp?.closest?.("[data-inline-box]");
    if (!inp || box?.hidden) return false;
    if (inp.value !== snap.value) {
      inp.value = snap.value;
      if (!window.CSS?.supports?.("field-sizing", "content") && inp.parentElement?.dataset) inp.parentElement.dataset.replicatedValue = snap.value;
      const sb = box?.querySelector?.("[data-inline-send]");
      if (sb) sb.disabled = !snap.value.trim();
    }
    return !!focusInlineDecisionInput(snap.id, snap);
  }
  function patchReplyReceiptInPlace(oldR, newR) {
    if (!oldR || !newR || oldR.nodeType !== 1 || newR.nodeType !== 1) return null;
    if (!oldR.classList?.contains?.("reply-receipt") || !newR.classList?.contains?.("reply-receipt")) return null;
    const id = oldR.dataset?.entry || "";
    if (!id || id !== newR.dataset?.entry) return null;
    const oldPicked = oldR.querySelector?.(".rr-orig-opt.is-picked");
    const newPicked = newR.querySelector?.(".rr-orig-opt.is-picked");
    const oldVal = oldR.querySelector?.(".rr-val");
    const newVal = newR.querySelector?.(".rr-val");
    if (oldPicked && newPicked) {
      const pickedTextOf = (el) => String(el.textContent || "").replace(/^✓\s*/, "").trim();
      const oldOptText = pickedTextOf(oldPicked);
      const newOptText = pickedTextOf(newPicked);
      if (!oldOptText || oldOptText !== newOptText) return null;
      if (oldVal && newVal && (oldVal.textContent || "") !== (newVal.textContent || "")) return null;
    } else if (!oldPicked && !newPicked && oldR.classList.contains("is-replied") === newR.classList.contains("is-replied")
      && !oldR.classList.contains("is-dismissed") && !newR.classList.contains("is-dismissed")
      && !oldR.classList.contains("is-superseded") && !newR.classList.contains("is-superseded")) {
      const ov = (oldVal?.textContent || "").trim();
      const nv = (newVal?.textContent || "").trim();
      if (!ov || ov !== nv) return null;
    } else {
      return null;
    }
    const wasSending = !!oldR.classList?.contains?.("is-sending");
    const wasProcessing = !!oldR.classList?.contains?.("is-processing");
    for (const cls of ["is-sending", "is-replied", "is-dismissed", "is-superseded", "is-processing", "is-retrying", "is-queued"]) {
      if (newR.classList.contains(cls)) oldR.classList.add(cls);
      else oldR.classList.remove(cls);
    }
    if (((wasSending && !newR.classList.contains("is-sending")) || (wasProcessing && !newR.classList.contains("is-processing")))
      && oldR.getAttribute?.("data-just-settled") === "1") {
      oldR.setAttribute?.("data-paw-breathed", "1");
    }
    for (const attr of ["data-msg-state", "data-msg-reason"]) {
      const nv = newR.getAttribute?.(attr);
      if (nv != null && nv !== "") oldR.setAttribute?.(attr, nv);
      else oldR.removeAttribute?.(attr);
    }
    const oldSum = oldR.querySelector?.(":scope > summary") || oldR.querySelector?.("summary");
    const newSum = newR.querySelector?.(":scope > summary") || newR.querySelector?.("summary");
    if (oldSum && newSum) {
      const nt = newSum.getAttribute?.("title");
      if (nt != null && nt !== "") oldSum.setAttribute?.("title", nt);
      else oldSum.removeAttribute?.("title");
    }
    const syncSpan = (sel) => {
      const a = oldR.querySelector?.(sel);
      const b = newR.querySelector?.(sel);
      if (a && b && a.textContent !== b.textContent) a.textContent = b.textContent;
    };
    syncSpan(".rr-lbl");
    syncSpan(".rr-val");
    syncSpan(".rr-time");
    for (const b of oldR.querySelectorAll?.("button.rr-orig-opt") || []) b.disabled = newR.classList.contains("is-sending");
    const oldNote = oldR.querySelector?.(".rr-custom-note");
    const newNote = newR.querySelector?.(".rr-custom-note");
    if (oldNote && newNote && oldNote.textContent !== newNote.textContent) oldNote.textContent = newNote.textContent;
    return { layoutChanged: false };
  }
  function patchInPlaceReplyLinkEl(hostEl, oRep, nRep) {
    if (!hostEl) return false;
    if (!oRep && nRep) {
      hostEl.appendChild(nRep);
      return true;
    }
    if (oRep && !nRep) {
      if (oRep.parentNode === hostEl) hostEl.removeChild(oRep);
      return true;
    }
    if (oRep && nRep) {
      const oRt = oRep.querySelector?.(".ir-reply-time");
      const nRt = nRep.querySelector?.(".ir-reply-time");
      if (!!oRt !== !!nRt) {
        hostEl.replaceChild(nRep, oRep);
      } else {
        for (const attr of ["href", "data-goto", "data-reply-for", "title", "aria-label"]) {
          const nv = nRep.getAttribute?.(attr);
          if (nv != null && nv !== "") oRep.setAttribute?.(attr, nv);
          else oRep.removeAttribute?.(attr);
        }
        for (const sel of [".ir-reply-who", ".ir-reply-sum"]) {
          const o = oRep.querySelector?.(sel);
          const n = nRep.querySelector?.(sel);
          if (o && n && o.textContent !== n.textContent) o.textContent = n.textContent;
        }
        if (oRt && nRt && oRt.textContent !== nRt.textContent) oRt.textContent = nRt.textContent;
      }
    }
    return false;
  }
  function renderInPlaceCalicoReplyLinkHtml(colReply, replyFor = "") {
    if (!colReply || !colReply.id || !colReply.summary) return "";
    const repAtStr = colReply.at ? hhmm(colReply.at) : "";
    const who = identityDisplayName();
    const repTip = tx("calico.inPlaceReplyTitle", "查看 {assistant} 的回复：{snip}", { assistant: who, snip: colReply.summary });
    const forAttr = replyFor ? ` data-reply-for="${esc(replyFor)}"` : "";
    return `<a class="inplace-reply" href="#${esc(colReply.id)}" data-goto="${esc(colReply.id)}"${forAttr} title="${esc(repTip)}" aria-label="${esc(repTip)}">${ICON_INPLACE_REPLY}<span class="ir-reply-who">${esc(who)}</span><span class="ir-reply-sum">${esc(colReply.summary)}</span>${repAtStr ? `<span class="ir-reply-time">· ${esc(repAtStr)}</span>` : ""}<span class="ir-reply-chev" aria-hidden="true">${ICON_RE_CHEV}</span></a>`;
  }
  function sameInPlaceReceiptKey(oKey, nKey) {
    if (!oKey || !nKey) return oKey === nKey;
    if (oKey === nKey) return true;
    return promotedPendingKeys.get(nKey) === oKey;
  }
  function getInPlaceReceiptRow(pair) {
    if (!pair) return null;
    if (pair.classList?.contains?.("inplace-threadlet")) {
      return pair.querySelector?.(":scope > .inplace-receipt-row") || null;
    }
    return pair.classList?.contains?.("inplace-receipt-row") ? pair : null;
  }
  function getInPlaceReceiptBtn(pair) {
    if (!pair) return null;
    if (pair.classList?.contains?.("inplace-receipt")) return pair;
    return pair.querySelector?.(":scope > .inplace-receipt")
      || pair.querySelector?.(":scope > .inplace-receipt-row > .inplace-receipt")
      || pair.querySelector?.("button.inplace-receipt")
      || null;
  }
  function canPatchInPlaceItem(ok, nk) {
    if (!ok || !nk) return false;
    const oIsPair = !!ok.classList?.contains?.("inplace-threadlet");
    const nIsPair = !!nk.classList?.contains?.("inplace-threadlet");
    if (oIsPair !== nIsPair) return false;
    const oRow = getInPlaceReceiptRow(ok);
    const nRow = getInPlaceReceiptRow(nk);
    if (!oIsPair && !!oRow !== !!nRow) return false;
    const ob = getInPlaceReceiptBtn(ok), nb = getInPlaceReceiptBtn(nk);
    if (!ob || !nb) return false;
    if (!sameInPlaceReceiptKey(ob.dataset?.focusMsg || "", nb.dataset?.focusMsg || "")) return false;
    if ((ob.querySelector?.(".ir-val")?.textContent || "") !== (nb.querySelector?.(".ir-val")?.textContent || "")) return false;
    if ((ob.querySelector?.(".ir-quote")?.textContent || "") !== (nb.querySelector?.(".ir-quote")?.textContent || "")) return false;
    if (!!ob.querySelector?.(".ir-lbl") !== !!nb.querySelector?.(".ir-lbl")) return false;
    if (!!ob.querySelector?.(".ir-time") !== !!nb.querySelector?.(".ir-time")) return false;
    if (!!ob.querySelector?.(".ir-chev") !== !!nb.querySelector?.(".ir-chev")) return false;
    if (oIsPair) {
      const oMed = ok.querySelector?.(":scope > .ip-media") || null;
      const nMed = nk.querySelector?.(":scope > .ip-media") || null;
      if (!!oMed !== !!nMed) return false;
      if (oMed && nMed && oMed.innerHTML !== nMed.innerHTML) return false;
    }
    return true;
  }
  function applyInPlaceItemPatch(ok, nk) {
    let layoutChanged = false;
    const oIsPair = !!ok.classList?.contains?.("inplace-threadlet");
    const ob = getInPlaceReceiptBtn(ok), nb = getInPlaceReceiptBtn(nk);
    const nextFocus = nb.getAttribute?.("data-focus-msg") || nb.dataset?.focusMsg || "";
    if (nextFocus) {
      if ((ob.getAttribute?.("data-focus-msg") || ob.dataset?.focusMsg || "") !== nextFocus) {
        ob.setAttribute?.("data-focus-msg", nextFocus);
      }
      if (oIsPair && (ok.getAttribute?.("data-focus-msg") || ok.dataset?.focusMsg || "") !== nextFocus) {
        ok.setAttribute?.("data-focus-msg", nextFocus);
      }
    }
    for (const cls of ["is-sending", "is-processing", "is-retrying", "is-queued"]) {
      ob.classList?.toggle?.(cls, !!nb.classList?.contains?.(cls));
    }
    for (const attr of ["data-open-thread", "data-msg-state", "data-msg-reason", "title"]) {
      const nv = nb.getAttribute?.(attr);
      if (nv != null && nv !== "") ob.setAttribute?.(attr, nv);
      else ob.removeAttribute?.(attr);
    }
    const ol = ob.querySelector?.(".ir-lbl"), nl = nb.querySelector?.(".ir-lbl");
    if (ol && nl && ol.textContent !== nl.textContent) ol.textContent = nl.textContent;
    const ot = ob.querySelector?.(".ir-time"), nt = nb.querySelector?.(".ir-time");
    if (ot && nt && ot.textContent !== nt.textContent) ot.textContent = nt.textContent;
    const oRow = getInPlaceReceiptRow(ok);
    const nRow = getInPlaceReceiptRow(nk);
    if (oRow && nRow) {
      if (nextFocus && (oRow.getAttribute?.("data-focus-msg") || oRow.dataset?.focusMsg || "") !== nextFocus) {
        oRow.setAttribute?.("data-focus-msg", nextFocus);
      }
      const oSlot = oRow.querySelector?.(":scope > .silent-ack-slot");
      const nSlot = nRow.querySelector?.(":scope > .silent-ack-slot");
      if (oSlot && nSlot) {
        patchReceiptReactionSlotEl(oRow, oSlot, nSlot);
      } else if (nSlot && !oSlot) {
        oRow.appendChild(nSlot);
        layoutChanged = true;
      } else if (oSlot && !nSlot && oSlot.parentNode === oRow) {
        oRow.removeChild(oSlot);
        layoutChanged = true;
      }
    } else if (oIsPair && !oRow && nRow && ob.parentNode === ok) {
      // Reaction arrived: wrap the live receipt node in-place without replaying its entrance fade.
      ob.removeAttribute?.("data-just-sent");
      ok.insertBefore(nRow, ob);
      nRow.replaceChild(ob, nb);
      layoutChanged = true;
    } else if (oIsPair && oRow && !nRow && oRow.parentNode === ok) {
      // Reaction cleared: unwrap the live receipt node in-place without replaying its entrance fade.
      ob.removeAttribute?.("data-just-sent");
      ok.insertBefore(ob, oRow);
      ok.removeChild(oRow);
      layoutChanged = true;
    }
    if (oIsPair) {
      const oRep = ok.querySelector?.(":scope > a.inplace-reply") || null;
      const nRep = nk.querySelector?.(":scope > a.inplace-reply") || null;
      ok.classList?.toggle?.("has-reply", !!nRep);
      if (patchInPlaceReplyLinkEl(ok, oRep, nRep)) layoutChanged = true;
    }
    return layoutChanged;
  }
  function patchInPlaceReceiptsInPlace(oldWrap, newWrap) {
    if (!oldWrap || !newWrap) return null;
    const isDecNode = (el) => !!(el && (el.classList?.contains?.("reply-receipt") || el.classList?.contains?.("reply-receipt-wrap")));
    const oKids = [...(oldWrap.children || [])];
    const nKids = [...(newWrap.children || [])];
    if (!oKids.length || !nKids.length) return null;
    const oHasDec = isDecNode(oKids[0]);
    const nHasDec = isDecNode(nKids[0]);
    if (oHasDec !== nHasDec) return null;
    const startIdx = oHasDec ? 1 : 0;
    const syncWrapMeta = () => {
      for (const cls of ["has-decision-receipt", "has-older", "is-expanded"]) {
        oldWrap.classList?.toggle?.(cls, !!newWrap.classList?.contains?.(cls));
      }
      for (const attr of ["aria-label", "data-ip-parent"]) {
        const nv = newWrap.getAttribute?.(attr);
        if (nv != null && nv !== "") oldWrap.setAttribute?.(attr, nv);
        else oldWrap.removeAttribute?.(attr);
      }
    };
    const replaceTailPreservingDec = () => {
      const decRes = patchDecisionWrapInPlace(oKids[0], nKids[0]);
      if (!decRes) return null;
      syncWrapMeta();
      for (let i = startIdx; i < oKids.length; i++) {
        if (oKids[i] && oKids[i].parentNode === oldWrap) oldWrap.removeChild(oKids[i]);
      }
      for (let i = startIdx; i < nKids.length; i++) {
        if (nKids[i]) {
          oldWrap.appendChild(nKids[i]);
          if (typeof observeThumbs === "function") observeThumbs(nKids[i]);
        }
      }
      return { patched: true, layoutChanged: true };
    };
    const oHasOlder = !!oldWrap.classList?.contains?.("has-older");
    const nHasOlder = !!newWrap.classList?.contains?.("has-older");
    if (oHasOlder !== nHasOlder) {
      return oHasDec ? replaceTailPreservingDec() : null;
    }
    if (oHasOlder) {
      const oMore = oldWrap.querySelector?.(":scope > button.ip-more") || null;
      const nMore = newWrap.querySelector?.(":scope > button.ip-more") || null;
      const oOlder = oldWrap.querySelector?.(":scope > .ip-older") || null;
      const nOlder = newWrap.querySelector?.(":scope > .ip-older") || null;
      const oOlderInner = oOlder?.querySelector?.(":scope > .ip-older-inner") || null;
      const nOlderInner = nOlder?.querySelector?.(":scope > .ip-older-inner") || null;
      const oLatest = oldWrap.querySelector?.(":scope > .inplace-threadlet") || null;
      const nLatest = newWrap.querySelector?.(":scope > .inplace-threadlet") || null;
      let canPatchFolded = !!(oMore && nMore && oOlder && nOlder && oOlderInner && nOlderInner && oLatest && nLatest);
      const oOldKids = canPatchFolded ? [...(oOlderInner.children || [])] : [];
      const nOldKids = canPatchFolded ? [...(nOlderInner.children || [])] : [];
      if (canPatchFolded && oOldKids.length !== nOldKids.length) canPatchFolded = false;
      if (canPatchFolded) {
        for (let i = 0; i < oOldKids.length; i++) {
          if (!canPatchInPlaceItem(oOldKids[i], nOldKids[i])) { canPatchFolded = false; break; }
        }
      }
      if (canPatchFolded && !canPatchInPlaceItem(oLatest, nLatest)) canPatchFolded = false;
      if (!canPatchFolded) {
        return oHasDec ? replaceTailPreservingDec() : null;
      }
      let layoutChanged = false;
      if (oHasDec) {
        const decRes = patchDecisionWrapInPlace(oKids[0], nKids[0]);
        if (!decRes) return null;
        if (decRes.layoutChanged) layoutChanged = true;
      }
      const wantExpanded = !!newWrap.classList?.contains?.("is-expanded");
      if (!!oldWrap.classList?.contains?.("is-expanded") !== wantExpanded) layoutChanged = true;
      syncWrapMeta();
      const nextCount = nMore.getAttribute?.("data-ip-count");
      if (nextCount != null && oMore.getAttribute?.("data-ip-count") !== nextCount) {
        oMore.setAttribute?.("data-ip-count", nextCount);
      }
      const wantExpAttr = nMore.getAttribute?.("aria-expanded") || (wantExpanded ? "true" : "false");
      if (oMore.getAttribute?.("aria-expanded") !== wantExpAttr) oMore.setAttribute?.("aria-expanded", wantExpAttr);
      const oMoreTxt = oMore.querySelector?.(".ip-more-txt"), nMoreTxt = nMore.querySelector?.(".ip-more-txt");
      if (oMoreTxt && nMoreTxt && oMoreTxt.textContent !== nMoreTxt.textContent) oMoreTxt.textContent = nMoreTxt.textContent;
      if (wantExpanded) {
        oOlder.removeAttribute?.("inert");
        oOlder.inert = false;
      } else {
        oOlder.setAttribute?.("inert", "");
        oOlder.inert = true;
      }
      for (let i = 0; i < oOldKids.length; i++) {
        if (applyInPlaceItemPatch(oOldKids[i], nOldKids[i])) layoutChanged = true;
      }
      if (applyInPlaceItemPatch(oLatest, nLatest)) layoutChanged = true;
      return { patched: true, layoutChanged };
    }
    let canPatchTail = oKids.length === nKids.length;
    if (canPatchTail) {
      for (let i = startIdx; i < oKids.length; i++) {
        if (!canPatchInPlaceItem(oKids[i], nKids[i])) { canPatchTail = false; break; }
      }
    }
    if (!canPatchTail) {
      return oHasDec ? replaceTailPreservingDec() : null;
    }
    let layoutChanged = false;
    if (oHasDec) {
      const decRes = patchDecisionWrapInPlace(oKids[0], nKids[0]);
      if (!decRes) return null;
      if (decRes.layoutChanged) layoutChanged = true;
    }
    syncWrapMeta();
    for (let i = startIdx; i < oKids.length; i++) {
      if (applyInPlaceItemPatch(oKids[i], nKids[i])) layoutChanged = true;
    }
    return { patched: true, layoutChanged };
  }
  function patchReceiptReactionSlotEl(hostEl, oldSlot, newSlot) {
    if (!hostEl || !oldSlot || !newSlot) return false;
    const oBtns = [...(oldSlot.querySelectorAll?.("button.silent-ack") || [])];
    const nBtns = [...(newSlot.querySelectorAll?.("button.silent-ack") || [])];
    const oPop = oldSlot.querySelector?.(".mine-ack-pop");
    const nPop = newSlot.querySelector?.(".mine-ack-pop");
    const oAsk = oPop?.querySelector?.(".ack-ask-btn") || null;
    const nAsk = nPop?.querySelector?.(".ack-ask-btn") || null;
    const sameShape = oBtns.length > 0 && oBtns.length === nBtns.length
      && !!oPop && !!nPop && (!!oAsk === !!nAsk)
      && (oldSlot.dataset?.msgState || "") === (newSlot.dataset?.msgState || "")
      && oBtns.every((b, idx) => (b.dataset?.reaction || "ack") === (nBtns[idx].dataset?.reaction || "ack")
        && (b.dataset?.reactionBy || "calico") === (nBtns[idx].dataset?.reactionBy || "calico"));
    if (sameShape) {
      for (let idx = 0; idx < oBtns.length; idx++) {
        const ob = oBtns[idx], nb = nBtns[idx];
        if (ob.title !== nb.title) ob.title = nb.title;
        const ar = nb.getAttribute?.("aria-label");
        if (ar != null && ob.getAttribute?.("aria-label") !== ar) ob.setAttribute?.("aria-label", ar);
        if (nb.dataset?.silentAck && ob.dataset) ob.dataset.silentAck = nb.dataset.silentAck;
      }
      const pAr = nPop.getAttribute?.("aria-label");
      if (pAr != null && oPop.getAttribute?.("aria-label") !== pAr) oPop.setAttribute?.("aria-label", pAr);
      const pRole = nPop.getAttribute?.("role");
      if (pRole && oPop.getAttribute?.("role") !== pRole) oPop.setAttribute?.("role", pRole);
      const ot = oPop.querySelector?.(".ack-reveal-txt"), nt = nPop.querySelector?.(".ack-reveal-txt");
      if (ot && nt && ot.textContent !== nt.textContent) ot.textContent = nt.textContent;
      if (oAsk && nAsk) {
        if (oAsk.textContent !== nAsk.textContent) oAsk.textContent = nAsk.textContent;
        oAsk.disabled = !!nAsk.disabled;
        if (nAsk.dataset?.msgAskReply && oAsk.dataset) oAsk.dataset.msgAskReply = nAsk.dataset.msgAskReply;
      }
      return false;
    }
    if (oldSlot.parentNode === hostEl) {
      hostEl.replaceChild(newSlot, oldSlot);
      return true;
    }
    return false;
  }
  function hideInlineAck(btn) {
    if (!btn || btn.hidden || btn.hasAttribute?.("data-closing")) return;
    const gen = (btn._closingGen = (btn._closingGen || 0) + 1);
    btn.disabled = true;
    btn.setAttribute?.("disabled", "");
    if (canTransitionDisplay()) {
      btn.hidden = true;
      btn.setAttribute?.("hidden", "");
    } else {
      btn.setAttribute?.("data-closing", "");
    }
    const anims = typeof btn.getAnimations === "function" ? btn.getAnimations() : [];
    const finish = () => {
      if (btn._closingGen !== gen) return;
      btn.removeAttribute?.("data-closing");
      btn.hidden = true;
      btn.setAttribute?.("hidden", "");
      if (btn.parentNode) btn.parentNode.removeChild(btn);
    };
    if (!anims.length) {
      finish();
      return;
    }
    Promise.race([
      Promise.allSettled(anims.map((a) => a.finished)),
      new Promise((r) => setTimeout(r, 320)),
    ]).then(finish);
  }
  function patchCopyOpenCheckRowInPlace(oldOpts, newOpts) {
    if (!oldOpts?.classList?.contains?.("reply-check-co") || !newOpts?.classList?.contains?.("reply-check-co")) {
      return null;
    }
    const id = oldOpts.dataset?.entry || "";
    if (!id || id !== (newOpts.dataset?.entry || "")) return null;
    const oldBtn = oldOpts.querySelector?.(".copy-open-btn");
    const newBtn = newOpts.querySelector?.(".copy-open-btn");
    if (!oldBtn || !newBtn || oldBtn.parentNode !== oldOpts) return null;
    if ((oldBtn.dataset?.copyOpen || "") !== (newBtn.dataset?.copyOpen || "")
      || (oldBtn.dataset?.sourceUrl || "") !== (newBtn.dataset?.sourceUrl || "")
      || (oldBtn.dataset?.sourceHandoff === "1") !== (newBtn.dataset?.sourceHandoff === "1")
      || (oldBtn.dataset?.sourceLabel || "") !== (newBtn.dataset?.sourceLabel || "")) {
      return null;
    }
    const wantPending = !!newOpts.classList?.contains?.("is-pending");
    oldOpts.classList?.toggle?.("is-pending", wantPending);
    oldOpts.classList?.toggle?.("is-done", !wantPending);
    oldBtn.classList?.toggle?.("is-check-primary", wantPending);
    const wantUsed = newBtn.dataset?.copyOpenUsed === "1" || !!newBtn.classList?.contains?.("is-copied");
    applyCopyOpenBtnState(oldBtn, wantUsed, { label: newBtn.dataset?.sourceLabel || "" }, false);

    const oldAck = oldOpts.querySelector?.(".reply-ack-inline");
    const newAck = newOpts.querySelector?.(".reply-ack-inline");
    if (newAck) {
      if (oldAck && oldAck.parentNode === oldOpts) {
        oldAck._closingGen = (oldAck._closingGen || 0) + 1;
        oldAck.removeAttribute?.("data-closing");
        oldAck.hidden = false;
        oldAck.removeAttribute?.("hidden");
        oldAck.disabled = false;
        oldAck.removeAttribute?.("disabled");
        if (oldAck.textContent !== newAck.textContent) oldAck.textContent = newAck.textContent;
      } else {
        oldOpts.appendChild(newAck);
      }
    } else if (oldAck && oldAck.parentNode === oldOpts) {
      if (typeof document !== "undefined" && document.activeElement === oldAck && oldAck.matches?.(":focus-visible")) {
        try { oldBtn.focus?.({ preventScroll: true }); } catch {}
      }
      hideInlineAck(oldAck);
    }
    return { layoutChanged: false };
  }
  function patchDecisionWrapInPlace(oldOpts, newOpts) {
    if (oldOpts?.classList?.contains?.("reply-receipt-wrap") && newOpts?.classList?.contains?.("reply-receipt-wrap")) {
      const oldInner = oldOpts.querySelector?.(":scope > .reply-receipt") || oldOpts.querySelector?.(".reply-receipt");
      const newInner = newOpts.querySelector?.(":scope > .reply-receipt") || newOpts.querySelector?.(".reply-receipt");
      const innerRes = oldInner && newInner ? patchReplyReceiptInPlace(oldInner, newInner) : null;
      if (!innerRes) return null;
      oldOpts.classList?.toggle?.("has-silent-ack", !!newOpts.classList?.contains?.("has-silent-ack"));
      oldOpts.classList?.toggle?.("has-reaction", !!newOpts.classList?.contains?.("has-reaction"));
      oldOpts.classList?.toggle?.("has-msg-state", !!newOpts.classList?.contains?.("has-msg-state"));
      oldOpts.classList?.toggle?.("has-reply", !!newOpts.classList?.contains?.("has-reply"));
      let layoutChanged = !!innerRes.layoutChanged;
      const findDirectSlot = (parent, isReact) => {
        for (const ch of parent?.children || []) {
          if (!ch?.classList?.contains?.("silent-ack-slot")) continue;
          if (!!ch.classList.contains("is-receipt-react") === isReact) return ch;
        }
        return null;
      };
      const findDirectReply = (parent) => {
        for (const ch of parent?.children || []) {
          if (ch?.classList?.contains?.("reply-receipt-reply")) return ch;
        }
        return null;
      };
      const oldReact = findDirectSlot(oldOpts, true);
      const newReact = findDirectSlot(newOpts, true);
      const oldState = findDirectSlot(oldOpts, false);
      const newState = findDirectSlot(newOpts, false);
      const oldReply = findDirectReply(oldOpts);
      const newReply = findDirectReply(newOpts);
      if (newReact && !oldReact) {
        const beforeReact = (oldState && oldState.parentNode === oldOpts) ? oldState
          : (oldReply && oldReply.parentNode === oldOpts) ? oldReply : null;
        if (beforeReact) oldOpts.insertBefore(newReact, beforeReact);
        else oldOpts.appendChild(newReact);
        layoutChanged = true;
      } else if (!newReact && oldReact && oldReact.parentNode === oldOpts) {
        oldOpts.removeChild(oldReact);
        layoutChanged = true;
      } else if (newReact && oldReact) {
        patchReceiptReactionSlotEl(oldOpts, oldReact, newReact);
      }
      if (newState && !oldState) {
        if (oldReply && oldReply.parentNode === oldOpts) oldOpts.insertBefore(newState, oldReply);
        else oldOpts.appendChild(newState);
        layoutChanged = true;
      } else if (!newState && oldState && oldState.parentNode === oldOpts) {
        oldOpts.removeChild(oldState);
        layoutChanged = true;
      } else if (newState && oldState) {
        const ob = oldState.querySelector?.(".silent-ack"), nb = newState.querySelector?.(".silent-ack");
        if (ob && nb) {
          if (ob.title !== nb.title) ob.title = nb.title;
          const ar = nb.getAttribute?.("aria-label");
          if (ar != null && ob.getAttribute?.("aria-label") !== ar) ob.setAttribute?.("aria-label", ar);
          const ot = ob.querySelector?.(".ack-reveal-txt"), nt = nb.querySelector?.(".ack-reveal-txt");
          if (ot && nt && ot.textContent !== nt.textContent) ot.textContent = nt.textContent;
          const oa = oldState.querySelector?.(".ack-ask-btn"), na = newState.querySelector?.(".ack-ask-btn");
          if (oa && na) {
            if (oa.textContent !== na.textContent) oa.textContent = na.textContent;
            oa.disabled = !!na.disabled;
            if (na.dataset?.msgAskReply && oa.dataset) oa.dataset.msgAskReply = na.dataset.msgAskReply;
          } else if (na && !oa) {
            oldOpts.replaceChild(newState, oldState);
          }
        } else if (oldState.outerHTML !== newState.outerHTML) {
          oldOpts.replaceChild(newState, oldState);
        }
      }
      if (newReply && !oldReply) {
        oldOpts.appendChild(newReply);
        layoutChanged = true;
      } else if (!newReply && oldReply && oldReply.parentNode === oldOpts) {
        oldOpts.removeChild(oldReply);
        layoutChanged = true;
      } else if (newReply && oldReply) {
        const oLink = oldReply.querySelector?.(":scope > a.inplace-reply") || oldReply.querySelector?.("a.inplace-reply");
        const nLink = newReply.querySelector?.(":scope > a.inplace-reply") || newReply.querySelector?.("a.inplace-reply");
        if (oLink && nLink) {
          if (patchInPlaceReplyLinkEl(oldReply, oLink, nLink)) layoutChanged = true;
        } else if (oldReply.outerHTML !== newReply.outerHTML) {
          oldOpts.replaceChild(newReply, oldReply);
          layoutChanged = true;
        }
      }
      return { layoutChanged };
    }
    if (oldOpts?.classList?.contains?.("reply-receipt") && newOpts?.classList?.contains?.("reply-receipt-wrap")) {
      const newInner = newOpts.querySelector?.(":scope > .reply-receipt") || newOpts.querySelector?.(".reply-receipt");
      if (newInner && oldOpts.parentNode && patchReplyReceiptInPlace(oldOpts, newInner)) {
        // Re-parenting an already-mounted receipt disconnects/reconnects it;
        // clear data-just-settled so cm-receipt-in never replays to opacity:0.
        oldOpts.removeAttribute?.("data-just-settled");
        const parent = oldOpts.parentNode;
        parent.insertBefore(newOpts, oldOpts);
        newOpts.replaceChild(oldOpts, newInner);
        return { layoutChanged: true };
      }
      if (newInner && oldOpts.open) {
        newInner.open = true;
        newInner.setAttribute?.("open", "");
      }
      return null;
    }
    if (oldOpts?.classList?.contains?.("reply-receipt-wrap") && newOpts?.classList?.contains?.("reply-receipt")) {
      const oldInner = oldOpts.querySelector?.(":scope > .reply-receipt") || oldOpts.querySelector?.(".reply-receipt");
      if (oldInner && oldOpts.parentNode && patchReplyReceiptInPlace(oldInner, newOpts)) {
        oldInner.removeAttribute?.("data-just-settled");
        oldOpts.parentNode.replaceChild(oldInner, oldOpts);
        return { layoutChanged: true };
      }
      if (oldInner?.open) {
        newOpts.open = true;
        newOpts.setAttribute?.("open", "");
      }
      return null;
    }
    if (oldOpts?.classList?.contains?.("reply-receipt") && newOpts?.classList?.contains?.("reply-receipt")) {
      return patchReplyReceiptInPlace(oldOpts, newOpts);
    }
    if (oldOpts?.classList?.contains?.("reply-check-co") && newOpts?.classList?.contains?.("reply-check-co")) {
      return patchCopyOpenCheckRowInPlace(oldOpts, newOpts);
    }
    const id = oldOpts?.dataset?.decision || "";
    if (!id || id !== newOpts?.dataset?.decision) return null;
    const oBtns = oldOpts.querySelectorAll?.(".reply-opt") || [];
    const nBtns = newOpts.querySelectorAll?.(".reply-opt") || [];
    if (oBtns.length !== nBtns.length || [...oBtns].some((b, i) => b.dataset?.opt !== nBtns[i].dataset?.opt || b.textContent !== nBtns[i].textContent)) return null;
    const oBtn = oldOpts.querySelector?.("[data-toggle-inline]"), nBtn = newOpts.querySelector?.("[data-toggle-inline]");
    const oBox = oldOpts.querySelector?.("[data-inline-box]"), nBox = newOpts.querySelector?.("[data-inline-box]");
    const oInp = oBox?.querySelector?.("[data-inline-input]"), nInp = nBox?.querySelector?.("[data-inline-input]");
    if (!oBtn || !nBtn || !oBox || !nBox || !oInp || !nInp || oBox.dataset?.inlineBox !== nBox.dataset?.inlineBox || nBox.hidden) return null;
    const wasOpen = !oBox.hidden;
    if (oBtn.className !== nBtn.className) oBtn.className = nBtn.className;
    const wantHidden = !!nBtn.hidden;
    if (oBtn.hidden !== wantHidden) {
      oBtn.hidden = wantHidden;
      wantHidden ? oBtn.setAttribute?.("hidden", "") : oBtn.removeAttribute?.("hidden");
    }
    const oDel = oldOpts.querySelector?.("[data-delegate-opt]"), nDel = newOpts.querySelector?.("[data-delegate-opt]");
    if (oDel && nDel) {
      const wantDelHidden = !!nDel.hidden;
      if (oDel.hidden !== wantDelHidden) {
        oDel.hidden = wantDelHidden;
        wantDelHidden ? oDel.setAttribute?.("hidden", "") : oDel.removeAttribute?.("hidden");
      }
    }
    const oDis = oldOpts.querySelector?.("[data-dismiss]"), nDis = newOpts.querySelector?.("[data-dismiss]");
    if (!!oDis !== !!nDis) return null;
    if (oDis && oDis.hidden !== !!nDis.hidden) {
      oDis.hidden = !!nDis.hidden;
      oDis.hidden ? oDis.setAttribute?.("hidden", "") : oDis.removeAttribute?.("hidden");
    }
    const wantExp = nBtn.getAttribute?.("aria-expanded") || "true";
    if (oBtn.getAttribute?.("aria-expanded") !== wantExp) oBtn.setAttribute?.("aria-expanded", wantExp);
    oBtn.querySelector?.(".draft-dot")?.remove?.();
    const ph = nInp.getAttribute?.("placeholder");
    if (ph != null && oInp.getAttribute?.("placeholder") !== ph) oInp.setAttribute?.("placeholder", ph);
    for (const sel of ["[data-inline-send]", "[data-inline-attach]"]) {
      const a = oBox.querySelector?.(sel), b = nBox.querySelector?.(sel);
      if (a && b) {
        if (a.title !== b.title) a.title = b.title;
        const ar = b.getAttribute?.("aria-label");
        if (ar != null && a.getAttribute?.("aria-label") !== ar) a.setAttribute?.("aria-label", ar);
      }
    }
    oldOpts.classList?.toggle?.("is-inline-open", !!newOpts.classList?.contains?.("is-inline-open"));
    oldOpts.classList?.toggle?.("is-receded", !!newOpts.classList?.contains?.("is-receded"));
    oldOpts.querySelector?.(".reply-opts")?.classList?.toggle?.("is-receded", !!newOpts.classList?.contains?.("is-receded"));
    if (wasOpen) {
      syncInlineFilesDom(id, oBox);
      return { layoutChanged: false };
    }
    const draft = getInlineDraft(id), pill = inlinePillLayout(draft);
    const hasFiles = getInlineFiles(id).length > 0;
    oBox.classList?.toggle?.("is-multiline", pill.multi);
    oBox.classList?.toggle?.("has-files", hasFiles);
    if (oInp.value !== draft) oInp.value = draft;
    if (oInp.parentElement?.dataset) oInp.parentElement.dataset.replicatedValue = draft;
    const sb = oBox.querySelector?.("[data-inline-send]");
    if (sb) sb.disabled = !draft.trim() && !hasFiles;
    syncInlineFilesDom(id, oBox);
    oBox._riLastH = 0;
    oBox.hidden = false;
    oBox.removeAttribute?.("hidden");
    return { layoutChanged: true };
  }
  const inlineDecisionFiles = new Map();
  const getInlineFiles = (id) => (id ? (inlineDecisionFiles.get(id) || []) : []);
  function renderInlineFilesHtml(id) {
    const files = getInlineFiles(id);
    if (!files.length) return "";
    return files.map((f, i) => {
      const thumb = f.isImage && f.thumb
        ? draftImgButton(f, `<img src="${esc(f.thumb)}" alt="">`)
        : `<span class="ri-file-name">${esc(shortFileName(f.name))}</span>`;
      const st = f.err ? ` title="${esc(f.err)}"` : f.uploading ? ` title="${esc(tx("up.uploading", "上传中…"))}"` : "";
      const nameHtml = f.isImage && f.thumb
        ? (f.uploading ? `<span class="ri-file-name">${esc(f.pct ? f.pct + "%" : "…")}</span>` : f.err ? `<span class="ri-file-name">${esc(f.errTag || tx("up.failTag", "失败"))}</span>` : "")
        : "";
      return `<span class="ri-file-chip${f.err ? " err" : f.uploading ? " up" : ""}"${st}>${thumb}${nameHtml}<button type="button" class="ri-file-rm" data-inline-file-rm="${i}" data-inline-file-entry="${esc(id)}" aria-label="${esc(tx("common.remove", "移除"))}">×</button></span>`;
    }).join("");
  }
  function syncInlineFilesDom(id, boxEl = null) {
    if (!id) return;
    const files = getInlineFiles(id);
    const boxes = boxEl
      ? [boxEl]
      : [...document.querySelectorAll?.(`form.reply-inline[data-inline-box="${CSS.escape(id)}"]`) || []];
    for (const box of boxes) {
      const strip = box.querySelector?.(".ri-files");
      if (strip) {
        const html = renderInlineFilesHtml(id);
        if (strip.innerHTML !== html) strip.innerHTML = html;
        strip.hidden = !files.length;
      }
      box.classList?.toggle?.("has-files", files.length > 0);
      const inp = box.querySelector?.("[data-inline-input]");
      const btn = box.querySelector?.("[data-inline-send]");
      if (btn) btn.disabled = !String(inp?.value || "").trim() && !files.length;
    }
  }
  const getInlineDraft = (id) => (id ? (inlineDecisionDrafts.get(id) || "") : "");
  const ICON_PLUS_MINI = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>`;
  // Unified in-place comment primitive for ordinary Calico cards: the same
  // form.reply-inline[data-inline-box] contract as the decision card custom
  // reply (paste / attach / Enter / Esc / thumbnails all reuse its handlers),
  // rendered borderless with a 1px underline below the card's action bar.
  function renderInlineCommentFormHtml(id) {
    if (!id) return "";
    const draft = getInlineDraft(id);
    const files = getInlineFiles(id);
    const quote = getInlineCommentQuote(id);
    const pill = inlinePillLayout(draft);
    const taId = "ric-" + id;
    const canSend = !!(draft.trim() || files.length);
    const ph = tx("calico.commentPlaceholder", "评论一句，支持贴图…");
    const attachTip = tx("calico.commentAttachTip", "添加图片或文件，也可直接粘贴或拖入");
    const clearTip = tx("calico.commentQuoteClear", "取消引用摘录");
    const quoteHtml = quote
      ? `<div class="ri-quote"><span class="ri-quote-txt" title="${esc(quote)}">${esc(formatExcerptQuotes(quote))}</span><button type="button" class="ri-quote-x" data-inline-quote-clear="${esc(id)}" title="${esc(clearTip)}" aria-label="${esc(clearTip)}">×</button></div>`
      : "";
    return `<form class="reply-inline is-comment${pill.multi ? " is-multiline" : ""}${quote ? " has-quote" : ""}${files.length ? " has-files" : ""}" data-inline-box="${esc(id)}" data-inline-comment="1" autocomplete="off"><label for="${esc(taId)}" class="visually-hidden">${esc(tx("calico.comment", "评论"))}</label>${quoteHtml}<div class="ri-files"${files.length ? "" : " hidden"}>${renderInlineFilesHtml(id)}</div><div class="ri-row"><div class="ri-ta-wrap" data-replicated-value="${esc(draft)}"><textarea id="${esc(taId)}" class="ri-ta" data-inline-input="${esc(id)}" rows="1" placeholder="${esc(ph)}" enterkeyhint="send">${esc(draft)}</textarea></div><div class="ri-acts"><button type="button" class="reply-inline-attach" data-inline-attach="${esc(id)}" title="${esc(attachTip)}" aria-label="${esc(attachTip)}">${ICON_PLUS_MINI}</button><button type="submit" class="reply-inline-send" data-inline-send="${esc(id)}" title="${esc(tx("common.sendEnter", "发送 (Enter)"))}" aria-label="${esc(tx("common.send", "发送"))}"${canSend ? "" : " disabled"}>${ICON_SEND_UP}</button></div></div></form>`;
  }
  function setInlineDraft(id, val) {
    if (!id) return;
    const s = String(val || "");
    if (s.trim()) {
      inlineDecisionDrafts.delete(id);
      inlineDecisionDrafts.set(id, s.slice(0, 32768));
    } else {
      inlineDecisionDrafts.delete(id);
    }
    persistInlineDrafts();
  }
  const inlineDraftDotsFingerprint = () => {
    if (!inlineDecisionDrafts.size && !inlineDecisionFiles.size) return "";
    const supp = replyTo?.mode === "supplement" ? (replyTo.entry || "") : "";
    const ids = [];
    for (const [k, v] of inlineDecisionDrafts) {
      if (v && v.trim() && k !== openInlineDecisionId && k !== supp) ids.push(k);
    }
    for (const [k, v] of inlineDecisionFiles) {
      if (Array.isArray(v) && v.length && k !== openInlineDecisionId && k !== supp && !inlineDecisionDrafts.get(k)?.trim()) ids.push(k + ":f");
    }
    return ids.sort().join(",");
  };
  const ICON_EDIT_MINI = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>`;
  const PAW_SVG_INNER = `<g transform="rotate(-16 12 12)"><ellipse cx="4.1" cy="11.5" rx="2.1" ry="2.55" transform="rotate(-16 4.1 11.5)"/><ellipse cx="8.7" cy="6.2" rx="2.1" ry="2.65" transform="rotate(-6 8.7 6.2)"/><ellipse cx="15.3" cy="6.2" rx="2.1" ry="2.65" transform="rotate(6 15.3 6.2)"/><ellipse cx="19.9" cy="11.5" rx="2.1" ry="2.55" transform="rotate(16 19.9 11.5)"/><path d="M12 11.5c2.6 0 5.3 2.4 5.6 5.1.25 2.1-1.25 3.6-3.4 3.6h-4.4c-2.15 0-3.65-1.5-3.4-3.6.3-2.7 3-5.1 5.6-5.1Z"/></g>`;
  const ICON_RECEIPT_PAW = `<svg class="rr-ico" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  const ICON_DELEGATE_PAW = `<svg class="reply-delegate-paw" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  const ICON_SILENT_PAW = `<svg class="ack-paw" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  const ICON_MSG_PAW = `<svg class="ms-paw" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  const ICON_MSG_PAW_BREATH = `<svg class="ms-paw is-breathing" viewBox="0 0 24 24" aria-hidden="true">${PAW_SVG_INNER}</svg>`;
  // Three orthogonal monochrome hand-drawn reactions (14px optical clarity, pure
  // currentColor, zero OS native emoji). "ack" unifies directly onto Calico's
  // signature monochrome paw (ICON_SILENT_PAW).
  const REACTION_SVG = {
    ack: ICON_SILENT_PAW,
    watching: `<svg class="react-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.2 10.1C1.9 7.1 2.2 4.4 3.2 2.3c1.3 1.1 2.2 2.6 2.9 4.3a5.4 5.4 0 0 1 3.8 0c.7-1.7 1.6-3.2 2.9-4.3 1 2.1 1.3 4.8 1 7.8"/><circle cx="5.6" cy="11.7" r="1.25" fill="currentColor" stroke="none"/><circle cx="10.4" cy="11.7" r="1.25" fill="currentColor" stroke="none"/></svg>`,
    approved: `<svg class="react-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 8.6q1.9 1.65 3.65 3.65Q9.6 7.35 13.6 3.6"/></svg>`,
  };
  function normalizeReactionKind(raw) {
    const k = String(raw || "").trim().toLowerCase();
    // Backend is the single source of truth for reaction aliases; only retain
    // legacy cached "noted" -> "ack" read fallback for the 3 monochrome stamps.
    if (k === "noted") return "ack";
    return Object.prototype.hasOwnProperty.call(REACTION_SVG, k) ? k : "";
  }
  function normalizeEntryReactions(entry) {
    if (!entry || !Array.isArray(entry.reactions) || !entry.reactions.length) return [];
    const byMap = new Map();
    for (const r of entry.reactions) {
      if (!r || typeof r !== "object") continue;
      const kind = normalizeReactionKind(r.kind);
      if (!kind) continue;
      const by = String(r.by || "").trim().toLowerCase() === "you" ? "you" : "calico";
      const note = typeof r.note === "string" ? r.note.replace(/\s+/g, " ").trim() : "";
      byMap.set(by, { kind, by, note, implicitSilentAck: false });
    }
    const out = [];
    if (byMap.has("calico")) out.push(byMap.get("calico"));
    if (byMap.has("you")) out.push(byMap.get("you"));
    return out;
  }
  function resolveUnifiedEntryReactions(entry, opts = null) {
    const out = normalizeEntryReactions(entry);
    const silentAck = !!(entry?.silent_ack && !opts?.suppressSilentAck);
    if (silentAck) {
      const calicoIdx = out.findIndex((r) => r.by === "calico");
      if (calicoIdx >= 0) {
        out[calicoIdx] = { ...out[calicoIdx], canAskReply: true };
      } else {
        out.unshift({ kind: "ack", by: "calico", note: "", implicitSilentAck: true, canAskReply: true });
      }
    }
    return out;
  }
  function reactionIconHtml(kind) {
    return REACTION_SVG[normalizeReactionKind(kind)] || ICON_SILENT_PAW;
  }
  function reactionShortLabel(kind) {
    const k = normalizeReactionKind(kind);
    if (k === "watching") return tx("calico.react.watching", "在盯");
    if (k === "approved") return tx("calico.react.approved", "通过");
    return tx("calico.react.ack", "收到");
  }
  function reactionDefaultLabel(kind) {
    const k = normalizeReactionKind(kind);
    if (k === "watching") return tx("calico.react.watchingDefault", "在盯 · 推进中");
    if (k === "approved") return tx("calico.react.approvedDefault", "通过 · 赞");
    return tx("calico.react.ackDefault", "收到 · 已记下");
  }
  function reactionAriaBase(kind) {
    const k = normalizeReactionKind(kind);
    if (k === "watching") return tx("calico.react.watchingAria", "Calico 正在盯进这条消息");
    if (k === "approved") return tx("calico.react.approvedAria", "Calico 表示通过");
    return tx("calico.react.ackAria", "Calico 已收到");
  }
  function reactionDisplayCopy(r) {
    if (!r || r.implicitSilentAck) {
      const noted = tx("calico.silentAck.noted", "已记下");
      const aria = tx("calico.silentAck.aria", "Calico 已静默记下");
      return { text: noted, title: noted, aria };
    }
    const text = r.note || reactionDefaultLabel(r.kind);
    const baseAria = reactionAriaBase(r.kind);
    const aria = r.note ? `${baseAria}：${r.note}` : baseAria;
    return { text, title: text, aria };
  }
  function reactionsSig(reactions) {
    if (!Array.isArray(reactions) || !reactions.length) return "";
    return reactions.map((r) => `${r.kind}:${r.by}:${r.implicitSilentAck ? 1 : 0}:${r.canAskReply ? 1 : 0}:${r.note || ""}`).join("|");
  }
  function computeMsgStateContext(entries, opts = null) {
    const inDrawer = !!opts?.inDrawer;
    const atBottom = opts?.atBottom !== undefined ? !!opts.atBottom : true;
    const retryingInBanner = !!opts?.retryingInBanner;
    const msMap = sup.msg_states && typeof sup.msg_states === "object" ? sup.msg_states : {};
    const now = Date.now();
    const list = Array.isArray(entries) ? entries : [];
    let activeCount = 0;
    let lastVisibleId = "";
    for (let i = 0; i < list.length; i++) {
      const e = list[i];
      if (!e || (!inDrawer && isHiddenSuperEntry(e))) continue;
      if (e.id) lastVisibleId = e.id;
      const raw = e.id ? msMap[e.id] : null;
      if ((e.role === "user" || e.role === "calico") && raw && (raw.state === "queued" || raw.state === "processing")) {
        activeCount++;
      }
    }
    const isBurst = activeCount > 1;
    const inFlightSig = msgActionInFlight.size ? [...msgActionInFlight].sort().join(",") : "";
    const queuedRevealBits = [];
    for (const [id, st] of Object.entries(msMap)) {
      if (st && st.state === "queued" && !st.reason) {
        queuedRevealBits.push(`${id}:${queuedEntryElapsedMs(id, st, now) >= MSG_QUEUED_REVEAL_MS ? 1 : 0}`);
      }
    }
    queuedRevealBits.sort();
    return {
      inDrawer,
      atBottom,
      retryingInBanner,
      msMap,
      now,
      activeCount,
      isBurst,
      lastVisibleId,
      sig: `${msgStatesFingerprint(msMap)}|ab:${atBottom ? 1 : 0}|rb:${retryingInBanner ? 1 : 0}|bu:${isBurst ? 1 : 0}|lv:${lastVisibleId}|qr:${queuedRevealBits.join(",")}|af:${inFlightSig}|rs:${msgResumeInFlight ? 1 : 0}`,
    };
  }
  function resolveEntryMicroState(entry, ctx, opts = null) {
    if (!entry || !entry.id) return null;
    const id = entry.id;
    const raw = ctx?.msMap ? ctx.msMap[id] : (sup.msg_states?.[id] || null);
    if (raw && raw.state) {
      if (raw.state === "missed") {
        return {
          kind: "missed",
          entryId: id,
          reason: raw.reason || "",
          busy: msgActionInFlight.has("resend:" + id),
          switchable: !!raw.switch,
        };
      }
      const isUser = entry.role === "user";
      if (raw.state === "queued") {
        const reason = raw.reason || "";
        if (!isUser) {
          const inDrawer = !!ctx?.inDrawer;
          const isBurst = !!ctx?.isBurst;
          if (!reason && !inDrawer && !isBurst) {
            const elapsed = queuedEntryElapsedMs(id, raw, ctx?.now || Date.now());
            if (elapsed < MSG_QUEUED_REVEAL_MS) return null;
          }
        }
        return {
          kind: "queued",
          entryId: id,
          reason,
          busy: reason === "paused" && msgResumeInFlight,
        };
      }
      if (raw.state === "processing") {
        const reason = raw.reason || "";
        if (!isUser) {
          const inDrawer = !!ctx?.inDrawer;
          const isBurst = !!ctx?.isBurst;
          const atBottom = ctx?.atBottom !== undefined ? !!ctx.atBottom : true;
          const isLastVisible = !ctx?.lastVisibleId || id === ctx.lastVisibleId;
          const showProcessing = inDrawer || isBurst || !atBottom || !isLastVisible || (reason === "retrying" && !ctx?.retryingInBanner);
          if (!showProcessing) return null;
        }
        return {
          kind: "processing",
          entryId: id,
          reason,
          busy: false,
        };
      }
    }
    const reactions = resolveUnifiedEntryReactions(entry, opts);
    if (reactions.length > 0) {
      if (entry.silent_ack && !opts?.suppressSilentAck) {
        return {
          kind: "silent_ack",
          entryId: id,
          reason: "",
          busy: msgActionInFlight.has("ask:" + id),
          reactions,
        };
      }
      return {
        kind: "reaction",
        entryId: id,
        reason: "",
        busy: false,
        reactions,
      };
    }
    return null;
  }
  function msgStateSlotSig(ms) {
    if (!ms) return "";
    const rSig = reactionsSig(ms.reactions);
    return `${copyLang()}:${ms.kind}:${ms.entryId || ""}:${ms.reason || ""}:${ms.busy ? 1 : 0}:${ms.switchable ? 1 : 0}${rSig ? ":" + rSig : ""}`;
  }
  // A missed message still blocked on a failed engine continues after an engine switch.
  function missedSwitchHtml(ms) {
    if (!ms.switchable) return "";
    return `<span class="ms-sep" aria-hidden="true">·</span><button type="button" class="ms-act" data-act="open-engine-pop">${esc(tx("calico.authNotice.switchEngine", "切换引擎"))}</button>`;
  }
  function userHasLeftPaw(ms) {
    return !!(ms && (ms.kind === "queued" || ms.kind === "processing" || ms.kind === "silent_ack" || ms.kind === "reaction"));
  }
  function userHasBelowStateBar(ms) {
    return !!(ms && (ms.kind === "missed" || (ms.kind === "queued" && ms.reason === "paused")));
  }
  function userLeftPawSig(ms) {
    if (!userHasLeftPaw(ms)) return "";
    if (ms.kind === "silent_ack" || ms.kind === "reaction") {
      return `${copyLang()}:${ms.kind}:${ms.entryId || ""}:${ms.busy ? 1 : 0}:${reactionsSig(ms.reactions)}`;
    }
    return `${copyLang()}:${ms.kind}:${ms.reason || ""}`;
  }
  function userBelowBarSig(ms) {
    if (!userHasBelowStateBar(ms)) return "";
    return `${curLang()}:${ms.kind}:${ms.entryId || ""}:${ms.reason || ""}:${ms.busy ? 1 : 0}`;
  }
  function userQueuedStateLabel(reason) {
    if (reason === "paused") return tx("calico.msgState.paused", "已暂停");
    if (reason === "updating") return tx("calico.msgState.updating", "更新重启后处理");
    if (reason === "rotating") return tx("calico.msgState.rotating", "交接后处理");
    if (reason === "auth") return tx("calico.msgState.auth", "待登录");
    return tx("calico.msgState.queued", "排队中");
  }
  function alignMineAckPop(slot) {
    if (!slot || typeof slot.querySelector !== "function" || typeof slot.getBoundingClientRect !== "function") return;
    const pop = slot.querySelector(".mine-ack-pop");
    if (!pop || !pop.classList) return;
    pop.style?.removeProperty?.("--ack-pop-max-w");
    pop.style?.removeProperty?.("--ack-pop-shift");
    pop.classList.remove("is-pop-above");
    const inDrawer = !!slot.classList?.contains?.("is-td-inline") || !!slot.closest?.("#thread-drawer");
    const box = inDrawer
      ? (slot.closest?.("#td-body") || slot.closest?.("#thread-drawer") || null)
      : (slot.closest?.("#super-thread")?.parentElement || slot.closest?.("#v-calico") || null);
    const sr = slot.getBoundingClientRect();
    const rawBr = box && typeof box.getBoundingClientRect === "function"
      ? box.getBoundingClientRect()
      : { left: 0, right: window.innerWidth || 1024, top: 0, bottom: window.innerHeight || 768 };
    const vw = window.innerWidth || 1024;
    const brLeft = Math.max(0, Number.isFinite(rawBr.left) ? rawBr.left : 0);
    const brRight = Math.min(vw, Number.isFinite(rawBr.right) && rawBr.right > 0 ? rawBr.right : vw);
    const pad = 8;
    const gap = 6;
    const hasGeom = Number.isFinite(sr.left) && Number.isFinite(sr.right) && (sr.right > sr.left || sr.left > 0);
    if (!hasGeom) return;
    const spaceLeft = Math.max(0, Math.floor(sr.left - gap - (brLeft + pad)));
    const spaceRight = Math.max(0, Math.floor((brRight - pad) - (sr.right + gap)));
    const popW = Math.max(pop.scrollWidth || 0, pop.offsetWidth || 0, 96);
    const defaultLeftExpand = !!slot.classList?.contains?.("is-corner-paw")
      || (!!slot.classList?.contains?.("is-receipt-react") && !!slot.closest?.(".mine > .inplace-receipts, .mine > .mine-reply-row"));
    let availSide = 0;
    if (defaultLeftExpand) {
      const flipRight = spaceLeft < popW && spaceRight > spaceLeft;
      pop.classList.toggle("is-align-left", flipRight);
      pop.classList.remove("is-align-right");
      availSide = flipRight ? spaceRight : spaceLeft;
    } else {
      const flipLeft = spaceRight < popW && spaceLeft > spaceRight;
      pop.classList.toggle("is-align-right", flipLeft);
      pop.classList.remove("is-align-left");
      availSide = flipLeft ? spaceLeft : spaceRight;
    }
    const maxW = Math.max(88, Math.min(380, availSide));
    pop.style?.setProperty?.("--ack-pop-max-w", `${maxW}px`);
  }
  function renderReceiptReactionSlotHtml(entryId, reactions, opts = null) {
    if (!Array.isArray(reactions) || !reactions.length) return "";
    const id = entryId || "";
    const primary = reactions[0];
    const hasAskReply = !!(opts?.silentAck && id);
    const enterAttr = opts?.entering ? ' data-ack-enter="1"' : "";
    const idAttr = id ? ` data-silent-ack="${esc(id)}"` : "";
    const askLbl = opts?.busy ? tx("calico.silentAck.asking", "已提醒…") : tx("calico.silentAck.askReply", "让它回一句");
    const askHtml = hasAskReply
      ? `<span class="ms-sep ack-ask-sep" aria-hidden="true">·</span><button type="button" class="ms-act ack-ask-btn" data-msg-ask-reply="${esc(id)}" tabindex="-1"${opts?.busy ? " disabled" : ""}>${esc(askLbl)}</button>`
      : "";
    const copies = reactions.map((r) => reactionDisplayCopy(r));
    const popText = copies.map((c) => c.text).join(" · ");
    const popAria = copies.map((c) => c.aria).join(" · ");
    const multiCls = reactions.length > 1 ? " has-multi-reaction" : "";
    const btnsHtml = reactions.map((r, i) => {
      const c = copies[i];
      return `<button type="button" class="silent-ack react-stamp is-react-${esc(r.kind)}"${idAttr}${enterAttr} data-reaction="${esc(r.kind)}" data-reaction-by="${esc(r.by)}" aria-label="${esc(c.aria)}" aria-expanded="false">${reactionIconHtml(r.kind)}</button>`;
    }).join("");
    const popRole = hasAskReply ? "group" : "tooltip";
    const popHtml = `<span class="mine-ack-pop" role="${popRole}" aria-label="${esc(popAria)}"><span class="ack-reveal-txt">${esc(popText)}</span>${askHtml}</span>`;
    return `<div class="silent-ack-slot is-receipt-react has-reaction${multiCls}${hasAskReply ? " has-ask-reply" : ""}" data-msg-state="${hasAskReply ? "silent_ack" : "reaction"}" data-reaction="${esc(primary.kind)}">${btnsHtml}${popHtml}</div>`;
  }
  function findDecisionInPlaceReply(e, res, allEntries, inPlaceReplies = null) {
    if (!e || !e.id || !res || res.state !== "custom" || !res.inPlace) return null;
    const pickNorm = receiptSummaryText(res.text || "");
    const ipList = Array.isArray(inPlaceReplies) ? inPlaceReplies : null;
    if (ipList && ipList.length) {
      const hit = ipList.find((r) => r && (!pickNorm || receiptSummaryText(r.text) === pickNorm)) || null;
      if (hit) return hit;
    }
    if (Array.isArray(allEntries)) {
      const cand = getEntryGraph(allEntries).replyByTarget.get(e.id);
      if (cand && cand.in_place && (!pickNorm || receiptSummaryText(cand.text) === pickNorm)) {
        return cand;
      }
    }
    return null;
  }
  function isPickQuoteWho(who) {
    const w = String(who || "").trim();
    return w === "你选择了" || w === "You picked";
  }
  function isAllowedDecisionReplyWho(who) {
    const w = String(who || "").trim();
    return !w || w === "你选择了" || w === "You picked" || w === "你" || w === "You" || w === "Calico";
  }
  function resolveDecisionReceiptCalicoReply(e, res, allEntries, opts = null) {
    if (!e || !e.id || !res || res.sending || opts?.inDrawer) return null;
    if (res.state !== "picked" && !(res.state === "custom" && res.inPlace)) return null;
    const replyMap = opts?.inPlaceCalicoReplies;
    if (!replyMap || typeof replyMap.get !== "function") return null;

    const matchedReply = res.state === "custom" && res.inPlace
      ? findDecisionInPlaceReply(e, res, allEntries, opts?.inPlaceReplies)
      : null;

    if (matchedReply?.id) {
      const direct = replyMap.get(matchedReply.id);
      if (direct && direct.id && direct.id !== e.id && direct.summary) {
        if (direct.id === opts?.nextVisibleId) return null;
        return {
          id: direct.id,
          summary: direct.summary,
          at: direct.at || "",
          replyFor: matchedReply.id,
        };
      }
    }

    const bucket = replyMap.get(e.id);
    const cands = Array.isArray(bucket?.all) ? bucket.all : (bucket?.id ? [bucket] : null);
    if (!cands || !cands.length) return null;

    const eNum = entryIdNum(e.id);
    const pickAtMs = res.at ? (+new Date(res.at) || 0) : 0;

    let cutoffNum = 0;
    let cutoffAtMs = 0;
    const considerUserCutoff = (u) => {
      if (!u || u.role !== "user" || u.re?.entry !== e.id) return;
      if (matchedReply && (u === matchedReply || (matchedReply.id && u.id === matchedReply.id))) return;
      const uNum = entryIdNum(u.id);
      const uAtMs = u.at ? (+new Date(u.at) || 0) : 0;
      if (eNum > 0 && uNum > 0 && uNum <= eNum) return;
      if (pickAtMs > 0 && uAtMs > 0 && uAtMs < pickAtMs) return;
      if (uNum > 0 && (!cutoffNum || uNum < cutoffNum)) cutoffNum = uNum;
      if (uAtMs > 0 && (!cutoffAtMs || uAtMs < cutoffAtMs)) cutoffAtMs = uAtMs;
    };
    if (Array.isArray(opts?.inPlaceReplies)) {
      for (let i = 0; i < opts.inPlaceReplies.length; i++) considerUserCutoff(opts.inPlaceReplies[i]);
    }
    if (Array.isArray(allEntries)) {
      for (let i = 0; i < allEntries.length; i++) considerUserCutoff(allEntries[i]);
    }

    let bestPickTier = null;
    let bestGenericTier = null;
    for (let i = 0; i < cands.length; i++) {
      const cand = cands[i];
      if (!cand || !cand.id || cand.id === e.id || !cand.summary) continue;
      if (cand.excerpt) continue;
      if (eNum > 0 && cand.num > 0 && cand.num <= eNum) continue;
      if (isPickQuoteWho(cand.who)) {
        bestPickTier = cand;
        continue;
      }
      if (!isAllowedDecisionReplyWho(cand.who)) continue;
      if (matchedReply?.id) continue;
      if (pickAtMs > 0 && cand.atMs > 0 && cand.atMs < pickAtMs) continue;
      if (cutoffNum > 0 && cand.num > 0 && cand.num > cutoffNum) continue;
      if (!cutoffNum && cutoffAtMs > 0 && cand.atMs > 0 && cand.atMs >= cutoffAtMs) continue;
      bestGenericTier = cand;
    }

    const chosen = bestPickTier || bestGenericTier;
    // A reply shown right below the card needs no summary; never fall back to another candidate.
    if (!chosen || chosen.id === opts?.nextVisibleId) return null;
    return {
      id: chosen.id,
      summary: chosen.summary,
      at: chosen.at || "",
      replyFor: matchedReply?.id || e.id,
    };
  }
  function resolveDecisionReceiptReactions(e, res, allEntries, opts = null) {
    if (!e || !e.id || !res) return null;
    if (res.state === "dismissed" || res.state === "superseded") return null;
    const matchedReply = !opts?.inDrawer
      ? findDecisionInPlaceReply(e, res, allEntries, opts?.inPlaceReplies)
      : null;
    const byMap = new Map();
    for (const r of normalizeEntryReactions(e)) byMap.set(r.by, r);
    if (matchedReply) {
      for (const r of normalizeEntryReactions(matchedReply)) byMap.set(r.by, r);
    }
    const out = [];
    if (byMap.has("calico")) out.push(byMap.get("calico"));
    if (byMap.has("you")) out.push(byMap.get("you"));
    if (!out.length) return null;
    const entryId = matchedReply?.id || e.id;
    const silentAck = !!(matchedReply?.silent_ack || e.silent_ack);
    return {
      entryId,
      reactions: out,
      silentAck,
      busy: msgActionInFlight.has("ask:" + entryId),
    };
  }
  function resolveReceiptMicroState(entry, ctx) {
    if (!entry || !entry.id) return null;
    const id = entry.id;
    const raw = ctx?.msMap ? ctx.msMap[id] : (sup.msg_states?.[id] || null);
    if (!raw || !raw.state) return null;
    const reason = raw.reason || "";
    if (raw.state === "missed") {
      return { kind: "missed", entryId: id, reason, busy: msgActionInFlight.has("resend:" + id), switchable: !!raw.switch };
    }
    if (raw.state === "queued") {
      return { kind: "queued", entryId: id, reason, busy: reason === "paused" && msgResumeInFlight };
    }
    if (raw.state === "processing") {
      return { kind: "processing", entryId: id, reason, busy: false };
    }
    return null;
  }
  function receiptHasActionSlot(ms) {
    return !!(ms && (ms.kind === "missed" || (ms.kind === "queued" && ms.reason === "paused")));
  }
  function renderReceiptActionSlotHtml(ms) {
    if (!receiptHasActionSlot(ms)) return "";
    const id = ms.entryId || "";
    if (ms.kind === "queued" && ms.reason === "paused") {
      const lbl = tx("calico.msgState.paused", "已暂停");
      const actLbl = ms.busy ? tx("calico.msgState.resuming", "恢复中…") : tx("calico.msgState.resume", "恢复投递");
      return `<div class="silent-ack-slot is-msg-state" data-msg-state="queued" data-msg-reason="paused"><span class="msg-state is-queued is-paused"><span class="ms-txt">${esc(lbl)}</span><span class="ms-sep" aria-hidden="true">·</span><button type="button" class="ms-act" data-msg-resume="1"${ms.busy ? " disabled" : ""}>${esc(actLbl)}</button></span></div>`;
    }
    if (ms.kind === "missed") {
      const lbl = tx("calico.msgState.missed", "未处理");
      const actLbl = ms.busy ? tx("calico.msgState.resending", "重送中…") : tx("calico.msgState.resend", "重送");
      const reasonAttr = ms.reason ? ` data-msg-reason="${esc(ms.reason)}"` : "";
      return `<div class="silent-ack-slot is-msg-state" data-msg-state="missed"${reasonAttr}><span class="msg-state is-missed" role="status"><span class="ms-txt">${esc(lbl)}</span><span class="ms-sep" aria-hidden="true">·</span><button type="button" class="ms-act" data-msg-resend="${esc(id)}"${ms.busy ? " disabled" : ""}>${esc(actLbl)}</button>${missedSwitchHtml(ms)}</span></div>`;
    }
    return "";
  }
  function renderUserLeftPawSlotHtml(ms, opts = null) {
    if (!userHasLeftPaw(ms)) return "";
    const varCls = opts?.variant === "drawer" ? "is-td-inline" : "is-corner-paw";
    const id = ms.entryId || "";
    if (ms.kind === "silent_ack" || ms.kind === "reaction") {
      const reactions = Array.isArray(ms.reactions) && ms.reactions.length
        ? ms.reactions
        : (ms.kind === "silent_ack" ? [{ kind: "ack", by: "calico", note: "", implicitSilentAck: true, canAskReply: true }] : []);
      if (!reactions.length) return "";
      const isPureImplicit = reactions.length === 1 && !!reactions[0].implicitSilentAck;
      const hasAskReply = ms.kind === "silent_ack" && !!id;
      const enterAttr = opts?.entering ? ' data-ack-enter="1"' : "";
      const idAttr = id ? ` data-silent-ack="${esc(id)}"` : "";
      const askLbl = ms.busy ? tx("calico.silentAck.asking", "已提醒…") : tx("calico.silentAck.askReply", "让它回一句");
      const askHtml = hasAskReply
        ? `<span class="ms-sep ack-ask-sep" aria-hidden="true">·</span><button type="button" class="ms-act ack-ask-btn" data-msg-ask-reply="${esc(id)}" tabindex="-1"${ms.busy ? " disabled" : ""}>${esc(askLbl)}</button>`
        : "";
      if (isPureImplicit) {
        const copy = reactionDisplayCopy(reactions[0]);
        const popHtml = `<span class="mine-ack-pop" role="group" aria-label="${esc(copy.aria)}"><span class="ack-reveal-txt">${esc(copy.text)}</span>${askHtml}</span>`;
        return `<div class="silent-ack-slot ${varCls}${hasAskReply ? " has-ask-reply" : ""}" data-msg-state="silent_ack" data-reaction="ack"><button type="button" class="silent-ack react-stamp is-react-ack"${idAttr}${enterAttr} data-reaction="ack" data-reaction-by="calico" title="${esc(copy.title)}" aria-label="${esc(copy.aria)}" aria-expanded="false">${ICON_SILENT_PAW}</button>${popHtml}</div>`;
      }
      const primary = reactions[0];
      const copies = reactions.map((r) => reactionDisplayCopy(r));
      const popText = copies.map((c) => c.text).join(" · ");
      const popAria = copies.map((c) => c.aria).join(" · ");
      const multiCls = reactions.length > 1 ? " has-multi-reaction" : "";
      const btnsHtml = reactions.map((r, i) => {
        const c = copies[i];
        return `<button type="button" class="silent-ack react-stamp is-react-${esc(r.kind)}"${idAttr}${enterAttr} data-reaction="${esc(r.kind)}" data-reaction-by="${esc(r.by)}" aria-label="${esc(c.aria)}" aria-expanded="false">${reactionIconHtml(r.kind)}</button>`;
      }).join("");
      const popRole = hasAskReply ? "group" : "tooltip";
      const popHtml = `<span class="mine-ack-pop" role="${popRole}" aria-label="${esc(popAria)}"><span class="ack-reveal-txt">${esc(popText)}</span>${askHtml}</span>`;
      return `<div class="silent-ack-slot ${varCls} has-reaction${multiCls}${hasAskReply ? " has-ask-reply" : ""}" data-msg-state="${esc(ms.kind)}" data-reaction="${esc(primary.kind)}">${btnsHtml}${popHtml}</div>`;
    }
    if (ms.kind === "queued") {
      const reason = ms.reason || "";
      const lbl = userQueuedStateLabel(reason);
      const reasonAttr = reason ? ` data-msg-reason="${esc(reason)}"` : "";
      const clsExtra = reason ? ` is-${esc(reason)}` : "";
      return `<div class="silent-ack-slot is-msg-state ${varCls}" data-msg-state="queued"${reasonAttr}><span class="msg-state is-queued is-paw-only${clsExtra}" role="status" aria-label="${esc(lbl)}" title="${esc(lbl)}">${ICON_MSG_PAW}</span></div>`;
    }
    if (ms.kind === "processing") {
      const retrying = ms.reason === "retrying";
      const aria = retrying
        ? tx("calico.msgState.retryingAria", "Calico 正在重试")
        : tx("calico.msgState.processingAria", "Calico 正在处理");
      const reasonAttr = retrying ? ' data-msg-reason="retrying"' : "";
      const clsExtra = retrying ? " is-retrying" : "";
      return `<div class="silent-ack-slot is-msg-state ${varCls}" data-msg-state="processing"${reasonAttr}><span class="msg-state is-processing is-paw-only${clsExtra}" role="status" aria-label="${esc(aria)}" title="${esc(aria)}">${ICON_MSG_PAW_BREATH}</span></div>`;
    }
    return "";
  }
  function renderUserBelowStateBarHtml(ms) {
    if (!userHasBelowStateBar(ms)) return "";
    const id = ms.entryId || "";
    if (ms.kind === "queued" && ms.reason === "paused") {
      const lbl = tx("calico.msgState.paused", "已暂停");
      const actLbl = ms.busy ? tx("calico.msgState.resuming", "恢复中…") : tx("calico.msgState.resume", "恢复投递");
      return `<div class="mine-state-bar" data-msg-state="queued" data-msg-reason="paused"><span class="msg-state is-queued is-paused"><span class="ms-txt">${esc(lbl)}</span><span class="ms-sep" aria-hidden="true">·</span><button type="button" class="ms-act" data-msg-resume="1"${ms.busy ? " disabled" : ""}>${esc(actLbl)}</button></span></div>`;
    }
    if (ms.kind === "missed") {
      const lbl = tx("calico.msgState.missed", "未处理");
      const actLbl = ms.busy ? tx("calico.msgState.resending", "重送中…") : tx("calico.msgState.resend", "重送");
      const reasonAttr = ms.reason ? ` data-msg-reason="${esc(ms.reason)}"` : "";
      return `<div class="mine-state-bar" data-msg-state="missed"${reasonAttr}><span class="msg-state is-missed" role="status"><span class="ms-txt">${esc(lbl)}</span><span class="ms-sep" aria-hidden="true">·</span><button type="button" class="ms-act" data-msg-resend="${esc(id)}"${ms.busy ? " disabled" : ""}>${esc(actLbl)}</button>${missedSwitchHtml(ms)}</span></div>`;
    }
    return "";
  }
  function fadeOutLeftPawSlot(hostEl, slot) {
    if (!hostEl || !slot || slot.parentNode !== hostEl) return;
    if (slot.hasAttribute?.("data-closing")) return;
    const gen = (slot._closingGen = (slot._closingGen || 0) + 1);
    slot.setAttribute?.("data-closing", "");
    slot.setAttribute?.("aria-hidden", "true");
    const anims = (!prefersReducedMotion() && !document.hidden && typeof slot.getAnimations === "function")
      ? slot.getAnimations()
      : [];
    const finish = () => {
      if (slot._closingGen !== gen) return;
      if (slot.parentNode === hostEl) hostEl.removeChild(slot);
    };
    if (!anims.length) {
      finish();
      return;
    }
    Promise.race([
      Promise.allSettled(anims.map((a) => a.finished)),
      new Promise((r) => setTimeout(r, 260)),
    ]).then(finish);
  }
  function patchUserLeftPawSlotInPlace(hostEl, curSlot, ms, insertBeforeEl = null, opts = null) {
    if (!hostEl) return { layoutChanged: false };
    const want = userHasLeftPaw(ms);
    if (!want) {
      if (curSlot && curSlot.parentNode === hostEl) {
        if (opts?.immediate) hostEl.removeChild(curSlot);
        else fadeOutLeftPawSlot(hostEl, curSlot);
      }
      return { layoutChanged: false };
    }
    const nextSig = userLeftPawSig(ms);
    if (curSlot && curSlot.parentNode === hostEl && !curSlot.hasAttribute?.("data-closing") && curSlot._msSig === nextSig) {
      return { layoutChanged: false };
    }
    if (curSlot && curSlot.parentNode === hostEl) {
      if (curSlot.hasAttribute?.("data-closing")) {
        curSlot._closingGen = (curSlot._closingGen || 0) + 1;
        curSlot.removeAttribute?.("data-closing");
        curSlot.removeAttribute?.("aria-hidden");
      }
      if (ms.kind === "silent_ack" || ms.kind === "reaction") {
        const reactions = Array.isArray(ms.reactions) && ms.reactions.length
          ? ms.reactions
          : (ms.kind === "silent_ack" ? [{ kind: "ack", by: "calico", note: "", implicitSilentAck: true, canAskReply: true }] : []);
        const isPureImplicit = reactions.length === 1 && !!reactions[0].implicitSilentAck;
        const wantHasReaction = !isPureImplicit;
        const curHasReaction = !!curSlot.classList?.contains?.("has-reaction");
        const curBtns = curSlot.querySelectorAll?.("button.silent-ack") || [];
        const sameShape = curHasReaction === wantHasReaction
          && curBtns.length === reactions.length
          && curSlot.dataset?.msgState === ms.kind
          && reactions.every((r, i) => (curBtns[i]?.dataset?.reaction || "ack") === r.kind && (curBtns[i]?.dataset?.reactionBy || "calico") === r.by);
        const pop = curSlot.querySelector?.(".mine-ack-pop");
        if (sameShape && pop) {
          const copies = reactions.map((r) => reactionDisplayCopy(r));
          for (let i = 0; i < reactions.length; i++) {
            const btn = curBtns[i], c = copies[i];
            if (ms.entryId && btn.dataset) btn.dataset.silentAck = ms.entryId;
            if (isPureImplicit) {
              if (btn.title !== c.title) btn.title = c.title;
            } else if (btn.hasAttribute?.("title")) {
              btn.removeAttribute("title");
            }
            if (btn.getAttribute?.("aria-label") !== c.aria) btn.setAttribute?.("aria-label", c.aria);
          }
          const popText = copies.map((c) => c.text).join(" · ");
          const popAria = copies.map((c) => c.aria).join(" · ");
          if (pop.getAttribute?.("aria-label") !== popAria) pop.setAttribute?.("aria-label", popAria);
          const txt = pop.querySelector?.(".ack-reveal-txt");
          if (txt && txt.textContent !== popText) txt.textContent = popText;
          const wantAsk = ms.kind === "silent_ack" && !!ms.entryId;
          const askBtn = pop.querySelector?.(".ack-ask-btn");
          if (wantAsk && askBtn) {
            if (askBtn.dataset) askBtn.dataset.msgAskReply = ms.entryId;
            const askLbl = ms.busy ? tx("calico.silentAck.asking", "已提醒…") : tx("calico.silentAck.askReply", "让它回一句");
            if (askBtn.textContent !== askLbl) askBtn.textContent = askLbl;
            askBtn.disabled = !!ms.busy;
            curSlot._msSig = nextSig;
            return { layoutChanged: false };
          }
          if (!wantAsk && !askBtn) {
            curSlot._msSig = nextSig;
            return { layoutChanged: false };
          }
        }
      } else if (ms.kind === "queued" || ms.kind === "processing") {
        const span = curSlot.querySelector?.(".msg-state.is-paw-only");
        const paw = span?.querySelector?.("svg.ms-paw");
        if (span && paw) {
          const isProc = ms.kind === "processing";
          const reason = ms.reason || "";
          const retrying = isProc && reason === "retrying";
          const lbl = isProc
            ? (retrying ? tx("calico.msgState.retryingAria", "Calico 正在重试") : tx("calico.msgState.processingAria", "Calico 正在处理"))
            : userQueuedStateLabel(reason);
          if (curSlot.dataset) {
            curSlot.dataset.msgState = ms.kind;
            if (reason) curSlot.dataset.msgReason = reason;
            else delete curSlot.dataset.msgReason;
          }
          const spanCls = isProc
            ? `msg-state is-processing is-paw-only${retrying ? " is-retrying" : ""}`
            : `msg-state is-queued is-paw-only${reason ? " is-" + reason : ""}`;
          if (span.className !== spanCls) span.className = spanCls;
          if (span.title !== lbl) span.title = lbl;
          if (span.getAttribute?.("aria-label") !== lbl) span.setAttribute?.("aria-label", lbl);
          paw.classList?.toggle?.("is-breathing", isProc);
          curSlot._msSig = nextSig;
          return { layoutChanged: false };
        }
      }
    }
    const hadCurSlot = !!(curSlot && curSlot.parentNode === hostEl);
    let prevPawOpacity = "";
    if (hadCurSlot && (ms.kind === "silent_ack" || ms.kind === "reaction" || ms.kind === "queued") && !prefersReducedMotion() && !document.hidden && typeof getComputedStyle === "function") {
      const prevVisual = curSlot.querySelector?.("svg.ms-paw") || curSlot.querySelector?.(".silent-ack");
      if (prevVisual) {
        const op = parseFloat(getComputedStyle(prevVisual)?.opacity);
        if (Number.isFinite(op)) prevPawOpacity = String(op);
      }
    }
    const entering = !hadCurSlot && (ms.kind === "silent_ack" || ms.kind === "reaction") && typeof isSilentAckEntering === "function" && isSilentAckEntering(ms.entryId || "");
    const nextEl = parseSuperNode(renderUserLeftPawSlotHtml(ms, { entering, variant: opts?.variant }));
    if (!nextEl) return { layoutChanged: false };
    if (!hadCurSlot && !entering) nextEl.setAttribute?.("data-paw-enter", "1");
    nextEl._msSig = nextSig;
    if (hadCurSlot) {
      hostEl.replaceChild(nextEl, curSlot);
      if (prevPawOpacity) {
        const nextVisual = (ms.kind === "silent_ack" || ms.kind === "reaction")
          ? nextEl.querySelector?.(".silent-ack")
          : nextEl.querySelector?.("svg.ms-paw");
        if (nextVisual && nextVisual.style) {
          nextVisual.style.opacity = prevPawOpacity;
          requestAnimationFrame(() => {
            requestAnimationFrame(() => {
              if (nextVisual.isConnected) nextVisual.style.opacity = "";
            });
          });
        }
      }
      return { layoutChanged: false };
    }
    if (insertBeforeEl && insertBeforeEl.parentNode === hostEl) hostEl.insertBefore(nextEl, insertBeforeEl);
    else hostEl.appendChild(nextEl);
    return { layoutChanged: false };
  }
  function patchUserBelowStateBarInPlace(hostEl, curBar, ms, insertBeforeEl = null) {
    if (!hostEl) return { layoutChanged: false };
    if (!userHasBelowStateBar(ms)) {
      if (curBar && curBar.parentNode === hostEl) {
        hostEl.removeChild(curBar);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const nextSig = userBelowBarSig(ms);
    if (curBar && curBar._barSig === nextSig) return { layoutChanged: false };
    const nextEl = parseSuperNode(renderUserBelowStateBarHtml(ms));
    if (!nextEl) return { layoutChanged: false };
    nextEl._barSig = nextSig;
    if (curBar && curBar.parentNode === hostEl) {
      hostEl.replaceChild(nextEl, curBar);
      return { layoutChanged: false };
    }
    if (insertBeforeEl && insertBeforeEl.parentNode === hostEl) hostEl.insertBefore(nextEl, insertBeforeEl);
    else hostEl.appendChild(nextEl);
    return { layoutChanged: true };
  }
  const CROSS_FLOOR_REPLY_GAP = 3;
  const ICON_REPLY_JUMP_DOWN = `<svg class="mrj-arrow" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 3.25v9.5M4.5 9.25 8 12.75l3.5-3.5"/></svg>`;
  function computeCrossFloorReplyMap(entries, knownEntries = null) {
    const out = new Map();
    const list = Array.isArray(entries) ? entries : [];
    const hasKnown = Array.isArray(knownEntries) && knownEntries !== list;
    const scan = (arr, renderedU, renderedIds) => {
      const seenU = new Map();
      let talkIdx = 0;
      for (const e of arr) {
        if (!e || isHiddenSuperEntry(e) || (e.role !== "user" && e.role !== "calico")) continue;
        const idx = talkIdx++;
        if (e.role === "user") {
          if (e.id) seenU.set(e.id, idx);
        } else if (e.id && (!renderedIds || !renderedIds.has(e.id))) {
          const tid = e.re?.entry || "";
          if (!tid || out.has(tid) || (renderedU ? !renderedU.has(tid) : !seenU.has(tid))) continue;
          const uIdx = seenU.get(tid);
          const ok = renderedU
            ? (uIdx === undefined || idx > uIdx)
            : (idx > uIdx && (idx - uIdx - 1) >= CROSS_FLOOR_REPLY_GAP);
          out.set(tid, ok ? { replyId: e.id, snippet: plainLine(e.text || "").slice(0, 64) } : null);
        }
      }
      return seenU;
    };
    const renderedU = scan(list, null, null);
    if (hasKnown && renderedU.size > 0) {
      const renderedIds = new Set();
      for (const e of list) if (e?.id) renderedIds.add(e.id);
      scan(knownEntries, renderedU, renderedIds);
    }
    for (const [k, v] of [...out.entries()]) if (!v) out.delete(k);
    return out;
  }
  function replyJumpSig(replyJump) {
    if (!replyJump || !replyJump.replyId) return "";
    return `${curLang()}:${replyJump.replyId}:${replyJump.snippet || ""}`;
  }
  function renderUserReplyJumpHtml(replyJump) {
    if (!replyJump || !replyJump.replyId) return "";
    const lbl = tx("calico.jumpToReply", "查看回复");
    const snip = (replyJump.snippet || "").trim();
    const tip = snip ? tx("calico.jumpToReplyTitle", "查看回复：{snip}", { snip }) : lbl;
    return `<a class="mine-reply-jump" href="#" data-goto="${esc(replyJump.replyId)}" data-jump-reply="${esc(replyJump.replyId)}" title="${esc(tip)}" aria-label="${esc(tip)}"><span class="mrj-lbl">${esc(lbl)}</span>${ICON_REPLY_JUMP_DOWN}</a>`;
  }
  function patchUserReplyJumpInPlace(hostEl, curJump, replyJump, insertBeforeEl = null) {
    if (!hostEl) return { layoutChanged: false };
    if (!replyJump || !replyJump.replyId) {
      if (curJump && curJump.parentNode === hostEl) {
        hostEl.removeChild(curJump);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const nextSig = replyJumpSig(replyJump);
    if (curJump && curJump._rjSig === nextSig) return { layoutChanged: false };
    if (curJump && curJump.parentNode === hostEl) {
      const lbl = tx("calico.jumpToReply", "查看回复");
      const snip = (replyJump.snippet || "").trim();
      const tip = snip ? tx("calico.jumpToReplyTitle", "查看回复：{snip}", { snip }) : lbl;
      if (curJump.dataset) {
        curJump.dataset.goto = replyJump.replyId;
        curJump.dataset.jumpReply = replyJump.replyId;
      }
      if (curJump.title !== tip) curJump.title = tip;
      if (curJump.getAttribute?.("aria-label") !== tip) curJump.setAttribute?.("aria-label", tip);
      const lblEl = curJump.querySelector?.(".mrj-lbl");
      if (lblEl && lblEl.textContent !== lbl) lblEl.textContent = lbl;
      curJump._rjSig = nextSig;
      return { layoutChanged: false };
    }
    const nextEl = parseSuperNode(renderUserReplyJumpHtml(replyJump));
    if (!nextEl) return { layoutChanged: false };
    nextEl._rjSig = nextSig;
    if (insertBeforeEl && insertBeforeEl.parentNode === hostEl) hostEl.insertBefore(nextEl, insertBeforeEl);
    else hostEl.appendChild(nextEl);
    return { layoutChanged: true };
  }
  function renderUserReplyRowHtml(replyJump, ms = null, opts = null) {
    if (!replyJump || !replyJump.replyId) return "";
    const jumpHtml = renderUserReplyJumpHtml(replyJump);
    const hasRowReact = !!(ms && ms.kind === "reaction" && Array.isArray(ms.reactions) && ms.reactions.length);
    const reactHtml = hasRowReact
      ? renderReceiptReactionSlotHtml(ms.entryId || "", ms.reactions, { entering: !!opts?.entering })
      : "";
    return `<div class="mine-reply-row${hasRowReact ? " has-reaction" : ""}">${jumpHtml}${reactHtml}</div>`;
  }
  function patchUserReplyRowInPlace(hostEl, curRow, replyJump, ms = null, insertBeforeEl = null) {
    if (!hostEl) return { layoutChanged: false };
    if (!replyJump || !replyJump.replyId) {
      if (curRow && curRow.parentNode === hostEl) {
        hostEl.removeChild(curRow);
        return { layoutChanged: true };
      }
      return { layoutChanged: false };
    }
    const hasRowReact = !!(ms && ms.kind === "reaction" && Array.isArray(ms.reactions) && ms.reactions.length);
    if (curRow && curRow.parentNode === hostEl) {
      curRow.classList?.toggle?.("has-reaction", hasRowReact);
      const curJump = curRow.querySelector?.(":scope > .mine-reply-jump") || null;
      patchUserReplyJumpInPlace(curRow, curJump, replyJump, curRow.firstElementChild || null);
      const curSlot = curRow.querySelector?.(":scope > .silent-ack-slot") || null;
      if (!hasRowReact) {
        if (curSlot && curSlot.parentNode === curRow) fadeOutLeftPawSlot(curRow, curSlot);
        return { layoutChanged: false };
      }
      const nextSig = userLeftPawSig(ms);
      if (curSlot && curSlot.parentNode === curRow && !curSlot.hasAttribute?.("data-closing") && curSlot._msSig === nextSig) {
        return { layoutChanged: false };
      }
      if (curSlot && curSlot.parentNode === curRow && curSlot.hasAttribute?.("data-closing")) {
        curSlot._closingGen = (curSlot._closingGen || 0) + 1;
        curSlot.removeAttribute?.("data-closing");
        curSlot.removeAttribute?.("aria-hidden");
      }
      const entering = !curSlot && typeof isSilentAckEntering === "function" && isSilentAckEntering(ms.entryId || "");
      const nextSlot = parseSuperNode(renderReceiptReactionSlotHtml(ms.entryId || "", ms.reactions, { entering }));
      if (!nextSlot) return { layoutChanged: false };
      if (curSlot && curSlot.parentNode === curRow) {
        const replaced = patchReceiptReactionSlotEl(curRow, curSlot, nextSlot);
        if (replaced) nextSlot._msSig = nextSig;
        else curSlot._msSig = nextSig;
      } else {
        if (!entering) nextSlot.setAttribute?.("data-paw-enter", "1");
        nextSlot._msSig = nextSig;
        curRow.appendChild(nextSlot);
      }
      return { layoutChanged: false };
    }
    const entering = hasRowReact && typeof isSilentAckEntering === "function" && isSilentAckEntering(ms.entryId || "");
    const nextEl = parseSuperNode(renderUserReplyRowHtml(replyJump, hasRowReact ? ms : null, { entering }));
    if (!nextEl) return { layoutChanged: false };
    const nextJump = nextEl.querySelector?.(":scope > .mine-reply-jump") || null;
    if (nextJump) nextJump._rjSig = replyJumpSig(replyJump);
    const nextSlot = nextEl.querySelector?.(":scope > .silent-ack-slot") || null;
    if (nextSlot && hasRowReact) nextSlot._msSig = userLeftPawSig(ms);
    if (insertBeforeEl && insertBeforeEl.parentNode === hostEl) hostEl.insertBefore(nextEl, insertBeforeEl);
    else hostEl.appendChild(nextEl);
    return { layoutChanged: true };
  }
  const ICON_CHECK_BOX = `<svg class="reply-ack-box" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="8"/></svg>`;
  const ICON_ACK_DONE = `<svg class="reply-ack-done-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>`;
  const ICON_SEND_UP = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7"/></svg>`;
  const ICON_DOC_MINI = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/><path d="M9 13h6M9 17h4"/></svg>`;
  function entryPendingNow(allEntries, idx, id, pendIds = null) {
    if (!id) return false;
    if (dismissedLocal.has(id) || pickedReplyOpts.has(id)) return false;
    const entry = allEntries?.[idx];
    if (entry?.pick) return false;
    if (sup.hasPending) return (pendIds || activeCardPendingIdSet()).has(id);
    if (getEntryGraph(allEntries).replyByTarget.has(id)) return false;
    return true;
  }
  function isPureCheckEntry(entry) {
    if (!entry || entry.role !== "calico" || !entry.id || !entry.check) return false;
    if (Array.isArray(entry.options) && entry.options.some((o) => typeof o === "string" && o.trim())) return false;
    return true;
  }
  function isPendingCheckOnlyEntry(entry, allEntries = null, pendIds = null) {
    if (!isPureCheckEntry(entry)) return false;
    if (entry.pick || sup.dismissed?.[entry.id]) return false;
    const list = Array.isArray(allEntries) ? allEntries : chatEntries();
    const idx = list.findIndex((x) => x?.id === entry.id);
    if (idx >= 0) return entryPendingNow(list, idx, entry.id, pendIds);
    if (dismissedLocal.has(entry.id) || pickedReplyOpts.has(entry.id)) return false;
    if (sup.hasPending) return (pendIds || activeCardPendingIdSet()).has(entry.id);
    return false;
  }
  const dismissedAt = new Map();
  function resolveDecisionInfo(e, idx, allEntries) {
    if (!e || !e.id) return null;
    const localPick = pickedReplyOpts.get(e.id);
    if (localPick) {
      return {
        state: localPick.state || "picked",
        text: localPick.text || "",
        at: localPick.at || "",
        sending: !!localPick.sending,
        inPlace: !!localPick.inPlace,
      };
    }
    if (e.pick && e.pick.state) {
      let inPlace = !!e.pick.in_place;
      if (!inPlace && e.pick.state === "custom" && Array.isArray(allEntries) && idx >= 0) {
        const next = getEntryGraph(allEntries).replyByTarget.get(e.id);
        if (next?.in_place) inPlace = true;
      }
      return {
        state: e.pick.state,
        text: e.pick.text || "",
        at: e.pick.at || "",
        sending: false,
        inPlace,
      };
    }
    if (dismissedLocal.has(e.id)) {
      return { state: "dismissed", text: "", at: dismissedAt.get(e.id) || "", sending: false, inPlace: false };
    }
    if (Array.isArray(allEntries) && idx >= 0) {
      const next = getEntryGraph(allEntries).replyByTarget.get(e.id);
      if (next) {
        const txt = threadEntryPlainText(next).trim();
        const matchedOpt = (e.options || []).some((o) => o === txt);
        return {
          state: matchedOpt ? "picked" : "custom",
          text: matchedOpt ? txt : next.text || "",
          at: next.at || "",
          sending: false,
          inPlace: !!next.in_place,
        };
      }
    }
    return { state: "dismissed", text: "", at: "", sending: false, inPlace: false };
  }
  const INLINE_PILL_FIXED_W = 340;
  const DELEGATE_DECISION_MAX_RUNES = 24;
  const DELEGATE_DECISION_COPY = Object.freeze({
    key: "calico.delegateDecision",
    zh: "就决定交给你了",
    en: "Your call",
  });
  const DELEGATE_OPT_DUP_RE = /^(?:(?:(?:(?:都可以|都行|无所谓|随便|好的|好|行|可以)[，,\s]+)?(?:那|好|行|直接|还是|干脆|就){0,2}(?:就决定交给你了|决定交给你|全权交给你|交给你(?:了|吧|办|来定|决定|来决定|判断|来判断|处理|安排|拿主意|看着办|定)?|你来定|由你(?:来定|定|决定|来决定|判断|拿主意|做主|来做主)|你看着办|你看着定|看着办|你来判断|你判断|你来决定|你决定|你拿主意|你拍板|你来做主|你做主|都?听你的|听你安排|随你(?:定|决定|便)?)(?:吧|了|就行|就好|即可)?)|(?:(?:(?:ok|okay|sure|fine|either way|any is fine|all good)[,.\s]+)?(?:just\s+)?(?:you\s+(?:decide|choose|pick|handle\s+it|make\s+the\s+call)|your\s+(?:call|choice|judgment|discretion)|(?:it'?s\s+)?up\s+to\s+you|leave\s+it\s+to\s+you|dealer'?s\s+choice|whatever\s+you\s+(?:think|prefer|recommend))(?:\s*(?:is\s+fine|works))?))(?:\s*[（(\[【]?(?:推荐|recommended)[）)\]】]?)?$/i;
  var _delegateDecisionPref = null;
  function cleanDelegateDecisionRaw(raw) {
    return String(raw ?? "")
      .replace(/[\r\n\t]+/g, " ")
      .replace(/[\u0000-\u001F\u007F-\u009F\u200B-\u200F\u202A-\u202E\u2066-\u2069\uFEFF]+/g, "")
      .replace(/\s+/g, " ")
      .trim();
  }
  function validateDelegateDecisionLabel(raw) {
    const value = cleanDelegateDecisionRaw(raw);
    const runes = Array.from(value).length;
    return { ok: runes <= DELEGATE_DECISION_MAX_RUNES, value, runes };
  }
  function sanitizeDelegateDecisionLabel(raw) {
    const clean = cleanDelegateDecisionRaw(raw);
    if (!clean) return "";
    const chars = Array.from(clean);
    return chars.length <= DELEGATE_DECISION_MAX_RUNES
      ? clean
      : chars.slice(0, DELEGATE_DECISION_MAX_RUNES).join("").trim();
  }
  function getDelegateDecisionPref() {
    if (!_delegateDecisionPref) {
      const enabled = typeof store !== "undefined" ? store.get("delegateDecisionEnabled", true) !== false : true;
      const label = typeof store !== "undefined" ? sanitizeDelegateDecisionLabel(store.get("delegateDecisionLabel", "")) : "";
      _delegateDecisionPref = { enabled, label };
    }
    return _delegateDecisionPref;
  }
  function delegateDecisionEnabled() {
    return getDelegateDecisionPref().enabled !== false;
  }
  function delegateDecisionCustomLabel() {
    return getDelegateDecisionPref().label || "";
  }
  function delegateDecisionPrefSig() {
    const p = getDelegateDecisionPref();
    return `${p.enabled ? 1 : 0}:${p.label || ""}`;
  }
  function applyDelegateDecisionPref(next, opts = {}) {
    if (!next || typeof next !== "object") return false;
    const cur = getDelegateDecisionPref();
    const enabled = Object.prototype.hasOwnProperty.call(next, "enabled")
      ? next.enabled !== false
      : cur.enabled;
    const label = Object.prototype.hasOwnProperty.call(next, "label")
      ? sanitizeDelegateDecisionLabel(next.label)
      : cur.label;
    const changed = cur.enabled !== enabled || cur.label !== label;
    _delegateDecisionPref = { enabled, label };
    if (opts.persist !== false && typeof store !== "undefined") {
      store.set("delegateDecisionEnabled", enabled);
      store.set("delegateDecisionLabel", label);
    }
    if (changed && opts.rerender) {
      if (typeof renderSuper === "function" && typeof view !== "undefined" && view === "calico") {
        renderSuper({ force: true, noEnterAnim: true });
      }
      if (typeof renderThreadDrawer === "function" && typeof activeThreadRoot !== "undefined" && activeThreadRoot) {
        renderThreadDrawer();
      }
      if (typeof renderPrefs === "function" && typeof view !== "undefined" && view === "prefs" && document.activeElement?.id !== "prefs-delegate-label") {
        renderPrefs();
      }
    }
    return changed;
  }
  function delegateDecisionDefaultLabel() {
    const fallback = curLang() === "en" ? DELEGATE_DECISION_COPY.en : DELEGATE_DECISION_COPY.zh;
    return tx(DELEGATE_DECISION_COPY.key, fallback);
  }
  function delegateDecisionLabel() {
    return delegateDecisionCustomLabel() || delegateDecisionDefaultLabel();
  }
  function normalizeDecisionOptionText(raw) {
    return String(raw || "")
      .replace(/[*_`~]/g, "")
      .trim()
      .replace(/^[「『"'\[\(（【]+|[」』"'\])）】.。!！?？:：;；…~～]+$/g, "")
      .replace(/\s+/g, " ")
      .trim()
      .toLowerCase();
  }
  function isDelegateDecisionOption(raw) {
    const norm = normalizeDecisionOptionText(raw);
    if (!norm) return false;
    if (norm === normalizeDecisionOptionText(DELEGATE_DECISION_COPY.zh)
      || norm === normalizeDecisionOptionText(DELEGATE_DECISION_COPY.en)
      || norm === normalizeDecisionOptionText(delegateDecisionDefaultLabel())
      || norm === normalizeDecisionOptionText(delegateDecisionLabel())) {
      return true;
    }
    return DELEGATE_OPT_DUP_RE.test(norm);
  }
  function hasExplicitExternalApproval(entry) {
    if (!entry || typeof entry !== "object") return false;
    if (String(entry.approval_action || "").trim()) return true;
    if (String(entry.approval_target || "").trim()) return true;
    if (Array.isArray(entry.approval_options) && entry.approval_options.some((o) => String(o || "").trim())) return true;
    return false;
  }
  function hasExternalApprovalContext(e, allEntries = null) {
    if (!e || typeof e !== "object") return false;
    if (hasExplicitExternalApproval(e)) return true;
    if (hasExplicitExternalApproval(e.re)) return true;
    const reId = String(e.re?.entry || "").trim();
    if (reId && Array.isArray(allEntries)) {
      const refEntry = allEntries.find((x) => x && x.id === reId);
      if (hasExplicitExternalApproval(refEntry)) {
        return true;
      }
    }
    return false;
  }
  // A card answered in words keeps its options clickable: canRepickCustomDecisionLocked in smart_pending.go.
  function canRepick(e, res, allEntries) {
    return res.state === "custom" && !e.switch_options?.length && e.tone !== "quota-switch" && e.tone !== "peer-note" && !hasExternalApprovalContext(e, allEntries);
  }
  function shouldShowDelegateDecisionBtn(e, optList, allEntries = null) {
    if (!delegateDecisionEnabled()) return false;
    if (!e || e.role !== "calico" || !e.id) return false;
    if (!Array.isArray(optList) || optList.length < 2) return false;
    if (Array.isArray(e.switch_options) && e.switch_options.length > 0) return false;
    if (e.tone === "quota-switch" || e.tone === "peer-note") return false;
    if (optList.some((o) => isDelegateDecisionOption(o))) return false;
    if (hasExternalApprovalContext(e, allEntries)) return false;
    return true;
  }
  function inlinePillLayout(text) {
    const raw = String(text || "");
    const lines = raw.split("\n");
    let maxUnits = 0;
    for (const ln of lines) {
      let u = 0;
      for (const ch of ln) u += ch.charCodeAt(0) > 0x7f ? 1 : 0.58;
      if (u > maxUnits) maxUnits = u;
    }
    const multi = lines.length > 1 || maxUnits * 13 > 230;
    return { width: INLINE_PILL_FIXED_W, multi };
  }
  function replyOptsSig(e, idx, allEntries, pendIds = null, opts = null) {
    if (!e || e.role !== "calico" || !e.id) return "";
    const optList = Array.isArray(e.options) ? e.options.filter((o) => typeof o === "string" && o.trim()) : [];
    if (optList.length) {
      const isPending = entryPendingNow(allEntries, idx, e.id, pendIds, true);
      const isReceded = !isPending && !dismissedLocal.has(e.id) && !pickedReplyOpts.has(e.id)
        && e.pick?.state === "receded";
      if (isPending || isReceded) {
        const isSwitchCard = Array.isArray(e.switch_options) && e.switch_options.length > 0;
        const showDelegate = !isSwitchCard && shouldShowDelegateDecisionBtn(e, optList, allEntries);
        const showDismiss = !isSwitchCard && isPending && isTopicOnlyPendingId(e.id);
        const inDrawer = !!opts?.inDrawer;
        const isMobileTarget = !inDrawer && replyTo?.entry === e.id && replyTo?.mode === "supplement";
        const inlineOpen = !isSwitchCard && openInlineDecisionId === e.id && !getInlineCommentQuote(e.id) && (inDrawer || !narrow());
        const savedDraft = getInlineDraft(e.id);
        const savedFiles = getInlineFiles(e.id);
        const hasDraft = !isSwitchCard && !inlineOpen && !isMobileTarget && (savedDraft.trim().length > 0 || savedFiles.length > 0);
        const filesSig = savedFiles.length
          ? savedFiles.map((f) => `${f.id || ""}:${f.uploading ? 1 : 0}:${f.pct || 0}:${f.err || ""}:${f.thumb ? 1 : 0}`).join(",")
          : "";
        return `dec|${curLang()}|${e.id}|sw:${isSwitchCard ? 1 : 0}|del:${showDelegate ? 1 : 0}:${showDelegate ? delegateDecisionLabel() : ""}|dis:${showDismiss ? 1 : 0}|${optList.join("\x1e")}|${isPending ? 1 : 0}|${isReceded ? 1 : 0}|${inDrawer ? 1 : 0}|${isMobileTarget ? 1 : 0}|${inlineOpen ? 1 : 0}|${hasDraft ? 1 : 0}|${filesSig}`;
      }
      const res = resolveDecisionInfo(e, idx, allEntries);
      if (res) {
        const atStr = res.at ? hhmm(res.at) : "";
        const allowSlot = res.state !== "dismissed" && res.state !== "superseded";
        const slotMs = allowSlot ? resolveReceiptMicroState(e, opts?.msgCtx || null) : null;
        const slotSig = msgStateSlotSig(slotMs);
        const rxInfo = allowSlot ? resolveDecisionReceiptReactions(e, res, allEntries, opts) : null;
        const rxSig = rxInfo ? `${rxInfo.entryId}:${rxInfo.silentAck ? 1 : 0}:${rxInfo.busy ? 1 : 0}:${reactionsSig(rxInfo.reactions)}` : "";
        const colReply = allowSlot ? resolveDecisionReceiptCalicoReply(e, res, allEntries, opts) : null;
        const colReplySig = colReply ? `${colReply.id}:${colReply.replyFor || ""}:${colReply.at || ""}:${identityDisplayName()}:${colReply.summary}` : "";
        return `rec|${curLang()}|${e.id}|${res.state}|${res.text || ""}|${atStr}|${res.sending ? 1 : 0}|${res.inPlace ? 1 : 0}|${canRepick(e, res, allEntries) ? 1 : 0}|${e.pick?.by || ""}|ms:${slotSig}|rx:${rxSig}|cr:${colReplySig}|${optList.join("\x1e")}`;
      }
      return "";
    }
    return replyOptsMarkup(e, idx, allEntries, pendIds, opts);
  }
  function replyOptsMarkup(e, idx, allEntries, pendIds = null, opts = null) {
    if (!e || e.role !== "calico" || !e.id) return "";
    const optList = Array.isArray(e.options) ? e.options.filter((o) => typeof o === "string" && o.trim()) : [];
    if (optList.length) {
      const isPending = entryPendingNow(allEntries, idx, e.id, pendIds, true);
      const isReceded = !isPending && !dismissedLocal.has(e.id) && !pickedReplyOpts.has(e.id)
        && e.pick?.state === "receded";
      if (isPending || isReceded) {
        const switchOpts = Array.isArray(e.switch_options) && e.switch_options.length ? e.switch_options : null;
        if (switchOpts) {
          const recCls = isReceded ? " is-receded" : "";
          return `<div class="decision-wrap is-switch-card${recCls}" data-decision="${esc(e.id)}"><div class="reply-opts is-switch-opts${recCls}" data-entry="${esc(e.id)}">${optList.map((o, i) => {
            const dispOpt = curLang() === "en" ? locEv(o) : o;
            return `<button type="button" class="reply-opt is-switch-opt${i === 0 ? " is-primary-switch" : ""}" data-opt="${esc(o)}" data-switch-opt-idx="${i}"><span class="reply-opt-txt">${esc(dispOpt)}</span></button>`;
          }).join("")}</div></div>`;
        }
        const inDrawer = !!opts?.inDrawer;
        const isMobileTarget = !inDrawer && replyTo?.entry === e.id && replyTo?.mode === "supplement";
        const inlineOpen = openInlineDecisionId === e.id && !getInlineCommentQuote(e.id) && (inDrawer || !narrow());
        const savedDraft = getInlineDraft(e.id);
        const savedFiles = getInlineFiles(e.id);
        const hasDraft = !inlineOpen && !isMobileTarget && (savedDraft.trim().length > 0 || savedFiles.length > 0);
        const taId = (inDrawer ? "ri-td-" : "ri-") + e.id;
        const pill = inlinePillLayout(savedDraft);
        const recCls = isReceded ? " is-receded" : "";
        const filesHtml = renderInlineFilesHtml(e.id);
        const canSend = !!(savedDraft.trim() || savedFiles.length);
        const showDelegate = shouldShowDelegateDecisionBtn(e, optList, allEntries);
        const delegateLbl = showDelegate ? delegateDecisionLabel() : "";
        const delegateHtml = showDelegate
          ? `<button type="button" class="reply-opt reply-opt-delegate" data-opt="${esc(delegateLbl)}" data-delegate-opt="1"${inlineOpen ? " hidden" : ""}>${ICON_DELEGATE_PAW}<span class="reply-opt-txt">${esc(delegateLbl)}</span></button>`
          : "";
        const showDismiss = isPending && isTopicOnlyPendingId(e.id);
        const dismissHtml = showDismiss
          ? `<button type="button" class="reply-more-btn reply-dismiss-btn" data-dismiss="${esc(e.id)}"${inlineOpen ? " hidden" : ""} title="${esc(tx("calico.markHandled", "标为已处理"))}" aria-label="${esc(tx("calico.markHandled", "标为已处理"))}">${esc(tx("calico.receiptDismissedVal", "暂不处理"))}</button>`
          : "";
        return `<div class="decision-wrap${recCls}${inlineOpen ? " is-inline-open" : ""}" data-decision="${esc(e.id)}"><div class="reply-opts${recCls}" data-entry="${esc(e.id)}">${optList.map((o) =>
          `<button type="button" class="reply-opt" data-opt="${esc(o)}"><span class="reply-opt-txt">${esc(o)}</span></button>`).join("")}<div class="reply-opts-aux"><button type="button" class="reply-more-btn${isMobileTarget ? " is-active-target" : ""}" data-toggle-inline="${esc(e.id)}" aria-expanded="${inlineOpen || isMobileTarget ? "true" : "false"}"${inlineOpen ? " hidden" : ""}>${ICON_EDIT_MINI}<span>${esc(tx("calico.addNote", "补充一句"))}</span>${hasDraft ? `<span class="draft-dot" aria-label="${esc(tx("calico.hasDraft", "有草稿"))}"></span>` : ""}</button><form class="reply-inline${pill.multi ? " is-multiline" : ""}${savedFiles.length ? " has-files" : ""}" data-inline-box="${esc(e.id)}"${inlineOpen ? "" : " hidden"}><label for="${esc(taId)}" class="visually-hidden">${esc(tx("calico.addNote", "补充一句"))}</label><div class="ri-files"${savedFiles.length ? "" : " hidden"}>${filesHtml}</div><div class="ri-row"><div class="ri-ta-wrap" data-replicated-value="${esc(savedDraft)}"><textarea id="${esc(taId)}" class="ri-ta" data-inline-input="${esc(e.id)}" rows="1" placeholder="${esc(tx("calico.addNotePlaceholder", "补充一句…"))}" enterkeyhint="send">${esc(savedDraft)}</textarea></div><div class="ri-acts"><button type="button" class="reply-inline-attach" data-inline-attach="${esc(e.id)}" title="${esc(tx("common.attach", "添加图片或文件"))}" aria-label="${esc(tx("common.attach", "添加图片或文件"))}">${ICON_PLUS_MINI}</button><button type="submit" class="reply-inline-send" data-inline-send="${esc(e.id)}" title="${esc(tx("common.sendEnter", "发送 (Enter)"))}" aria-label="${esc(tx("common.send", "发送"))}"${canSend ? "" : " disabled"}>${ICON_SEND_UP}</button></div></div></form>${delegateHtml}${dismissHtml}</div></div></div>`;
      }
      const res = resolveDecisionInfo(e, idx, allEntries);
      if (res) {
        const isDismissed = res.state === "dismissed";
        const isSuperseded = res.state === "superseded";
        const isCustom = res.state === "custom";
        const isInPlaceCustom = isCustom && !!res.inPlace;
        const lbl = isSuperseded ? tx("calico.receiptSuperseded", "已被新选项顶替")
          : isDismissed ? tx("calico.receiptDismissed", "已划掉")
          : isInPlaceCustom ? "" : isCustom ? tx("calico.receiptReplied", "已文字回复") : tx("calico.receiptPicked", "已选：");
        const rawVal = isSuperseded ? ""
          : isDismissed ? tx("calico.receiptDismissedVal", "暂不处理")
          : isInPlaceCustom ? receiptSummaryText(res.text) : isCustom ? "" : (res.text || "");
        const val = (e.tone === "quota-switch" && curLang() === "en" && rawVal && !isDismissed && !isSuperseded && !isCustom) ? locEv(rawVal) : rawVal;
        const atStr = res.at ? hhmm(res.at) : "";
        const repick = canRepick(e, res, allEntries);
        const isPicked = !isDismissed && !isSuperseded && !isCustom;
        const origHtml = optList.map((o) => {
          const hit = isPicked && o === res.text;
          const oDisp = (e.tone === "quota-switch" && curLang() === "en") ? locEv(o) : o;
          return repick
            ? `<button type="button" class="rr-orig-opt" data-opt="${esc(o)}"${res.sending ? " disabled" : ""}>${esc(oDisp)}</button>`
            : `<span class="rr-orig-opt${hit ? " is-picked" : ""}">${hit ? "✓ " : ""}${esc(oDisp)}</span>`;
        }).join("") + (isPicked && val && !e.switch_options?.length && !optList.includes(res.text) // not one it listed: left to Calico
          ? `<span class="rr-orig-opt is-picked is-delegate">${ICON_DELEGATE_PAW}<span>${esc(val)}</span></span>` : "");
        const lblHtml = lbl ? `<span class="rr-lbl">${esc(lbl)}</span>` : "";
        const valHtml = val ? `<span class="rr-val">${esc(val)}</span>` : "";
        const gotoHtml = isSuperseded && e.pick && e.pick.by
          ? `<button type="button" class="rr-goto-new" data-superseded-goto="${esc(e.pick.by)}">${esc(tx("calico.receiptGotoNew", "查看新提问"))}<span class="rr-goto-arrow" aria-hidden="true">${ICON_RE_CHEV}</span></button>`
          : "";
        const settleRequested = !isDismissed && !isSuperseded && justSettledDecisions.has(e.id);
        const justSettled = settleRequested && !receiptAnimSeen.has(e.id);
        if (justSettled) markReceiptAnimSeen(e.id);
        const note = isInPlaceCustom ? parseUserParts(res.text) : null;
        const notePlain = note ? note.bodyRaw.trim() : "";
        const noteHtml = (notePlain ? `<div class="rr-custom-note">${esc(notePlain)}</div>` : "") + (note ? receiptMediaHtml(note) : "");
        const allowSlot = !isDismissed && !isSuperseded;
        const slotMs = allowSlot ? resolveReceiptMicroState(e, opts?.msgCtx || null) : null;
        const stateClass = isSuperseded ? " is-superseded" : isDismissed ? " is-dismissed" : isCustom ? " is-replied" : "";
        const msClass = slotMs?.kind === "processing"
          ? (slotMs.reason === "retrying" ? " is-processing is-retrying" : " is-processing")
          : slotMs?.kind === "queued" ? " is-queued" : "";
        const msAttrs = slotMs && (slotMs.kind === "processing" || slotMs.kind === "queued")
          ? ` data-msg-state="${esc(slotMs.kind)}"${slotMs.reason ? ` data-msg-reason="${esc(slotMs.reason)}"` : ""}`
          : "";
        const sumTitle = slotMs?.kind === "processing"
          ? (slotMs.reason === "retrying" ? tx("calico.msgState.retryingAria", "Calico 正在重试") : tx("calico.msgState.processingAria", "Calico 正在处理"))
          : slotMs?.kind === "queued" ? userQueuedStateLabel(slotMs.reason || "") : "";
        const sumTitleAttr = sumTitle ? ` title="${esc(sumTitle)}"` : "";
        const receiptHtml = `<details class="reply-receipt${stateClass}${msClass}${res.sending ? " is-sending" : ""}" data-entry="${esc(e.id)}"${msAttrs}${justSettled ? ' data-just-settled="1"' : ""}><summary${sumTitleAttr}>${ICON_RECEIPT_PAW}${lblHtml}${valHtml}${atStr ? `<span class="rr-time">· ${esc(atStr)}</span>` : ""}${gotoHtml}</summary><div class="rr-body">${noteHtml}<div class="rr-body-cap">${esc(tx("calico.origOptions", "原候选选项"))}</div><div class="rr-orig-list">${origHtml}</div></div></details>`;
        const rxInfo = allowSlot ? resolveDecisionReceiptReactions(e, res, allEntries, opts) : null;
        const reactSlotHtml = rxInfo ? renderReceiptReactionSlotHtml(rxInfo.entryId, rxInfo.reactions, { silentAck: rxInfo.silentAck, busy: rxInfo.busy }) : "";
        const actionSlotHtml = receiptHasActionSlot(slotMs) ? renderReceiptActionSlotHtml(slotMs) : "";
        const colReply = allowSlot ? resolveDecisionReceiptCalicoReply(e, res, allEntries, opts) : null;
        const colReplyLinkHtml = colReply ? renderInPlaceCalicoReplyLinkHtml(colReply, colReply.replyFor || e.id) : "";
        const colReplyHtml = colReplyLinkHtml ? `<div class="reply-receipt-reply">${colReplyLinkHtml}</div>` : "";
        if (reactSlotHtml || actionSlotHtml || colReplyHtml) {
          return `<div class="reply-receipt-wrap${reactSlotHtml ? " has-reaction" : ""}${actionSlotHtml ? " has-msg-state" : ""}${colReplyHtml ? " has-reply" : ""}" data-entry="${esc(e.id)}">${receiptHtml}${reactSlotHtml}${actionSlotHtml}${colReplyHtml}</div>`;
        }
        return receiptHtml;
      }
      return "";
    }
    if (e.check) {
      const isPending = entryPendingNow(allEntries, idx, e.id, pendIds, false);
      const coTarget = opts?.copyOpenTarget || null;
      if (coTarget) {
        const coBtnHtml = renderCopyOpenBtnHtml(e.id, coTarget, "check", { primary: isPending });
        if (coBtnHtml) {
          const ackHtml = isPending
            ? `<button type="button" class="reply-ack-inline" data-ack="${esc(e.id)}">${esc(tx("calico.markHandled", "标为已处理"))}</button>`
            : "";
          return `<div class="reply-opts reply-check-co${isPending ? " is-pending" : " is-done"}" data-entry="${esc(e.id)}">${coBtnHtml}${ackHtml}</div>`;
        }
      }
      if (isPending) {
        return `<div class="reply-opts reply-check" data-entry="${esc(e.id)}"><button type="button" class="reply-ack" data-ack="${esc(e.id)}">${ICON_CHECK_BOX}<span class="reply-ack-label">${esc(tx("calico.markHandled", "标为已处理"))}</span></button></div>`;
      }
      const isReplied = e.pick?.state === "custom"
        || (!dismissedLocal.has(e.id) && e.pick?.state !== "dismissed" && (
          getEntryGraph(allEntries).replyByTarget.has(e.id)
          || pendingSays.some((m) => userReplyResolvesEntry(m, e, allEntries))
        ));
      const doneLbl = isReplied ? tx("calico.receiptReplied", "已文字回复") : tx("calico.handledBtn", "已处理");
      const checkRx = normalizeEntryReactions(e);
      const checkRxHtml = checkRx.length ? renderReceiptReactionSlotHtml(e.id, checkRx, { silentAck: !!e.silent_ack, busy: msgActionInFlight.has("ask:" + e.id) }) : "";
      return `<div class="reply-opts reply-check is-done${isReplied ? " is-replied" : ""}${checkRxHtml ? " has-reaction" : ""}" data-entry="${esc(e.id)}"><span class="reply-ack-done">${ICON_ACK_DONE}<span>${esc(doneLbl)}</span></span>${checkRxHtml}</div>`;
    }
    return "";
  }
  const SNAP_PATH_RE = /(?:^|[\s（(【\[「『"'`,:;：；、])((?:~\/|\/[A-Za-z0-9._-]+\/)[A-Za-z0-9._/@+\-\u4e00-\u9fff]+\.(?:html?|csv|tsv))(?::\d+(?:-\d+)?)?/gi;
  const MAX_INLINE_HTML_CARDS = 3;
  const MAX_INLINE_FILE_IMAGES = 6;
  const _artifactExtractCache = new WeakMap();
  const _artifactRenderCache = new WeakMap();
  const failedFileGalleryImgs = new Set();
  let failedFileGalleryVer = 0;
  function markFileGalleryImgFailed(p) {
    if (!p || failedFileGalleryImgs.has(p)) return;
    if (failedFileGalleryImgs.size >= 500) {
      const oldest = failedFileGalleryImgs.values().next().value;
      if (oldest !== undefined) failedFileGalleryImgs.delete(oldest);
    }
    failedFileGalleryImgs.add(p);
    failedFileGalleryVer++;
  }
  function clearFileGalleryImgFailed(p) {
    if (!p || !failedFileGalleryImgs.delete(p)) return;
    failedFileGalleryVer++;
  }
  const failedMediaVideos = new Set();
  let failedMediaVideosVer = 0;
  const videoDims = new Map();
  const videoBlobs = new Map();
  function markMediaVideoFailed(p) {
    if (!p || failedMediaVideos.has(p)) return;
    if (failedMediaVideos.size >= 300) {
      const oldest = failedMediaVideos.values().next().value;
      if (oldest !== undefined) failedMediaVideos.delete(oldest);
    }
    failedMediaVideos.add(p);
    failedMediaVideosVer++;
  }
  function clearMediaVideoFailed(p) {
    if (!p || !failedMediaVideos.delete(p)) return;
    failedMediaVideosVer++;
  }
  function cleanAttachName(rawPath) {
    const base = String(rawPath || "").split(/[?#]/)[0].split("/").pop() || String(rawPath || "");
    return base.replace(/^[0-9a-f]{6}-(?=.+)/i, "");
  }
  const ATT_ICO_DOC = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/><path d="M9 13h6M9 17h4"/></svg>`;
  const ATT_ICO_SHEET = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="4.5" width="17" height="15" rx="2"/><path d="M3.5 9.5h17M9.5 9.5v10"/></svg>`;
  const ATT_ICO_CODE = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m8 8-4 4 4 4"/><path d="m16 8 4 4-4 4"/><path d="m13.5 5.5-3 13"/></svg>`;
  const ATT_ICO_ARCHIVE = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="4.5" width="17" height="4" rx="1.2"/><path d="M5.5 8.5v9.5a2 2 0 0 0 2 2h9a2 2 0 0 0 2-2V8.5"/><path d="M10 12.5h4"/></svg>`;
  const ATT_ICO_AUDIO = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 10v4M9 7v10M13 5v14M17 8v8M21 11v2"/></svg>`;
  const ATT_ICO_VIDEO = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="5" width="17" height="14" rx="2.5"/><path d="M10 9.5l5 2.5-5 2.5z"/></svg>`;
  const ATT_ICO_HTML = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="8.5"/><path d="M3.8 12h16.4"/><path d="M12 3.5a12.5 12.5 0 0 1 0 17M12 3.5a12.5 12.5 0 0 0 0 17"/></svg>`;
  const ATT_ICO_IMG = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><circle cx="8.5" cy="9.5" r="1.4"/><path d="M20.5 15.5l-4.5-4.5L7.5 19.5"/></svg>`;
  const ATT_ICO_FILE = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/></svg>`;
  function fileCategoryInfo(name, extHint = "") {
    const clean = cleanAttachName(name);
    const rawExt = String(extHint || (clean.includes(".") ? clean.split(".").pop() : "")).trim().toLowerCase();
    const extLabel = (rawExt ? rawExt.slice(0, 6) : "file").toUpperCase();
    if (rawExt === "html" || rawExt === "htm") return { kind: "html", icon: ATT_ICO_HTML, extLabel };
    if (IMG_EXT.test(clean) || IMG_EXT.test("." + rawExt)) return { kind: "img", icon: ATT_ICO_IMG, extLabel };
    if (VIDEO_EXT.test(clean) || VIDEO_EXT.test("." + rawExt)) return { kind: "video", icon: ATT_ICO_VIDEO, extLabel };
    if (AUDIO_EXT.test(clean) || AUDIO_EXT.test("." + rawExt)) return { kind: "audio", icon: ATT_ICO_AUDIO, extLabel };
    if (ARCHIVE_EXT.test(clean) || ARCHIVE_EXT.test("." + rawExt)) return { kind: "archive", icon: ATT_ICO_ARCHIVE, extLabel };
    if (SHEET_EXT.test(clean) || SHEET_EXT.test("." + rawExt)) return { kind: "sheet", icon: ATT_ICO_SHEET, extLabel };
    if (CODE_EXT.test(clean) || CODE_EXT.test("." + rawExt)) return { kind: "code", icon: ATT_ICO_CODE, extLabel };
    if (DOC_EXT.test(clean) || DOC_EXT.test("." + rawExt)) return { kind: "doc", icon: ATT_ICO_DOC, extLabel };
    return { kind: "file", icon: ATT_ICO_FILE, extLabel };
  }
  function extractEntryArtifacts(e) {
    if (!e || e.role !== "calico") return [];
    const text = e.text || "";
    const files = Array.isArray(e.files) ? e.files : null;
    const filesKey = files && files.length ? files.join("\0") : "";
    const cached = _artifactExtractCache.get(e);
    if (cached && cached.text === text && cached.filesKey === filesKey) {
      return cached.items;
    }
    const seen = new Set();
    const out = [];
    const add = (raw, explicit = false) => {
      const p = String(raw || "").trim();
      if (!p || /^https?:\/\//i.test(p)) return;
      if (new RegExp(String.raw`\/\.(?:calico|${globalThis.__calicoPreviousApp || "calico"})\/router\/(?:memory|dreams)\/`, "i").test(p)) return;
      if (!explicit && new RegExp(String.raw`\/\.(?:calico|${globalThis.__calicoPreviousApp || "calico"})\/(?:uploads|images)\/`, "i").test(p)) return;
      const key = p.toLowerCase();
      if (seen.has(key)) {
        if (explicit) {
          const prevItem = out.find((x) => x.path.toLowerCase() === key);
          if (prevItem) prevItem.explicit = true;
        }
        return;
      }
      seen.add(key);
      const name = p.split("/").pop() || p;
      const ext = (name.includes(".") ? name.split(".").pop() : "").toLowerCase();
      if (!ext && !explicit) return;
      out.push({
        path: p,
        name: cleanAttachName(name),
        ext,
        explicit: !!explicit,
        isHtml: ext === "html" || ext === "htm",
        isCsv: ext === "csv" || ext === "tsv",
        isImg: IMG_EXT.test(name),
        isVideo: VIDEO_EXT.test(name),
      });
    };
    if (files) {
      for (const fp of files) add(fp, true);
    }
    if (text) {
      for (const m of String(text).matchAll(SNAP_PATH_RE)) {
        if (m[1]) add(m[1], false);
      }
    }
    _artifactExtractCache.set(e, { text, filesKey, items: out });
    return out;
  }
  const ARTIFACT_CHEV_SVG = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>`;
  function renderArtifactChipHtml(it, activeMatch = "") {
    const act = !!(activeMatch && activeMatch === it.path);
    const displayName = cleanAttachName(it.name || it.path);
    const { kind, icon, extLabel } = fileCategoryInfo(displayName, it.ext);
    const isHtml = !!(it.isHtml || kind === "html");
    return `<button type="button" class="snap-chip${isHtml ? " is-html" : ""}${act ? " is-active" : ""}" data-kind="${kind}" data-open-file="${esc(it.path)}" title="${esc(it.path)}" aria-label="${esc(act ? tx("file.snapPreviewing", "正在预览 {name}", { name: displayName }) : tx("file.snapPreview", "预览 {name}", { name: displayName }))}"><span class="snap-chip-ico" aria-hidden="true">${icon}</span><span class="snap-chip-name">${esc(displayName)}</span><span class="snap-chip-ext">${esc(extLabel)}</span><span class="snap-chip-chev" aria-hidden="true">${act ? `<span class="snap-act-dot"></span>` : ""}${ARTIFACT_CHEV_SVG}</span></button>`;
  }
  function renderUserFileChipHtml(path, activeMatch = "") {
    const name = cleanAttachName(path);
    const ext = (name.includes(".") ? name.split(".").pop() : "").toLowerCase();
    return renderArtifactChipHtml({ path, name, ext, isHtml: ext === "html" || ext === "htm" }, activeMatch);
  }
  function renderVideoCardHtml(path, name = "") {
    const displayName = cleanAttachName(name || path);
    const ext = (displayName.includes(".") ? displayName.split(".").pop() : "mp4").toLowerCase();
    const ep = esc(path);
    const en = esc(displayName);
    const dim = videoDims.get(path);
    const w = dim?.w || 640;
    const h = dim?.h || 360;
    const readyCls = dim ? " is-ready" : "";
    const openTip = tx("file.videoOpenTip", "在文件抽屉打开视频 {name}", { name: displayName });
    return `<figure class="att-video-card${readyCls}" data-video-card="${ep}" data-file-name="${en}" data-file-ext="${esc(ext)}"><video class="att-video-el" controls playsinline webkit-playsinline preload="metadata" loading="lazy" width="${w}" height="${h}" data-video-path="${ep}" aria-label="${esc(tx("file.videoAria", "视频 {name}", { name: displayName }))}"></video><div class="att-video-acts" role="toolbar" aria-label="${esc(tx("file.snapOpsAria", "{name} 操作", { name: displayName }))}"><button type="button" class="rv-ico" data-open-file="${ep}" title="${esc(openTip)}" aria-label="${esc(openTip)}">${ICON_RV_DRAWER}</button></div></figure>`;
  }
  function renderVideoGroupHtml(videoPaths, extraCls = "", activeMatch = "") {
    if (!videoPaths?.length) return "";
    const active = videoPaths.filter((p) => !failedMediaVideos.has(p));
    const failed = videoPaths.filter((p) => failedMediaVideos.has(p));
    const listHtml = active.length
      ? `<div class="att-video-list" data-count="${active.length}">${active.map((p) => renderVideoCardHtml(p)).join("")}</div>`
      : "";
    const fallbackHtml = failed.length
      ? `<div class="msg-files att-video-fallbacks">${failed.map((p) => renderUserFileChipHtml(p, activeMatch)).join("")}</div>`
      : "";
    return `<div class="att-video-wrap${extraCls ? " " + extraCls : ""}" data-video-wrap>${listHtml}${fallbackHtml}</div>`;
  }
  function degradeVideoCard(card) {
    if (!card || card.dataset?.degraded === "1") return;
    if (card.dataset) card.dataset.degraded = "1";
    const path = card.dataset?.videoCard || card.querySelector?.("video")?.dataset?.videoPath || "";
    if (!path) return;
    const name = cleanAttachName(card.dataset?.fileName || path);
    const ext = card.dataset?.fileExt || (name.includes(".") ? name.split(".").pop().toLowerCase() : "mp4");
    markMediaVideoFailed(path);
    const cachedBlob = videoBlobs.get(path);
    if (cachedBlob) {
      videoBlobs.delete(path);
      try { URL.revokeObjectURL(cachedBlob); } catch {}
    }
    withCalicoStreamScrollAnchor(card, () => {
      const list = card.closest?.(".att-video-list") || null;
      const wrap = card.closest?.("[data-video-wrap]") || null;
      card.remove?.();
      if (typeof document !== "undefined" && typeof document.createElement === "function") {
        let fallbacks = wrap?.querySelector?.(".att-video-fallbacks") || null;
        if (!fallbacks) {
          fallbacks = document.createElement("div");
          fallbacks.className = "msg-files att-video-fallbacks";
          if (wrap) wrap.appendChild(fallbacks);
          else if (list?.parentElement) list.parentElement.insertBefore(fallbacks, list.nextSibling);
        }
        const existing = [...(fallbacks.querySelectorAll?.(".snap-chip[data-open-file]") || [])];
        if (!existing.some((el) => el.dataset?.openFile === path)) {
          fallbacks.appendChild(createArtifactChipEl(path, name, ext));
        }
      }
      if (list) {
        const rem = list.querySelectorAll?.(".att-video-card")?.length || 0;
        if (list.dataset) list.dataset.count = String(rem);
        if (rem === 0) list.hidden = true;
      }
    });
  }
  function fileGallerySizeClass(n) {
    return n === 1 ? "is-1" : n === 2 ? "is-2" : n === 3 ? "is-3" : n === 4 ? "is-4" : "is-many";
  }
  function renderFileImageTileHtml(it, idx, total, overflow, aspect = null) {
    const ep = esc(it.path);
    const en = esc(it.name);
    const moreHtml = idx === MAX_INLINE_FILE_IMAGES - 1 && overflow > 0
      ? `<span class="gal-more" aria-hidden="true">+${overflow}</span>`
      : "";
    const aria = moreHtml
      ? esc(tx("file.galMoreAria", "查看大图 {name}，共 {total} 张（还有 {more} 张）", { name: it.name, total, more: overflow }))
      : esc(tx("file.viewImgTip", "查看大图 {name}", { name: it.name }));
    const arStyle = total === 1
      ? thumbSingleArAttr(it.path)
      : (aspect ? ` style="--tile-ar:${Number(aspect.ar.toFixed(6))}"` : "");
    const clampedCls = total > 1 && aspect?.clamped ? " is-clamped" : "";
    const pendAttr = total > 1 && aspect && !aspect.known ? ' data-ar-pending="1"' : "";
    return `<button type="button" class="gal-tile thumb file-gal-tile${clampedCls}" data-img="${ep}" data-img-alt="${en}" data-file-gal-item="1" data-file-name="${en}" data-file-ext="${esc(it.ext)}" title="${ep}" aria-label="${aria}"${pendAttr}${arStyle}><img alt="${en}" loading="lazy" decoding="async" draggable="false"${thumbImgAttrs(it.path, "file-gal-img")}>${moreHtml}</button>`;
  }
  function renderFileImageGallery(imgItems) {
    if (!imgItems?.length) return "";
    const n = imgItems.length;
    const sizeCls = fileGallerySizeClass(n);
    const visible = imgItems.slice(0, MAX_INLINE_FILE_IMAGES);
    const overflow = n - visible.length;
    const hiddenHtml = overflow > 0
      ? imgItems.slice(MAX_INLINE_FILE_IMAGES).map((it) =>
          `<span class="gal-hidden-item" hidden data-img="${esc(it.path)}" data-img-alt="${esc(it.name)}" data-file-name="${esc(it.name)}" data-file-ext="${esc(it.ext)}"></span>`
        ).join("")
      : "";
    if (n === 1) {
      const tilesHtml = renderFileImageTileHtml(visible[0], 0, 1, 0, null);
      return `<div class="file-gallery ${sizeCls}" data-count="1" role="group" aria-label="${esc(tx("md.galleryAria", "图片画廊（{n} 张）", { n: 1 }))}">${tilesHtml}</div>`;
    }
    const { html: rowsHtml, layoutSig, width } = buildJustifiedRowsHtml(
      visible,
      (it, idx, aspect) => renderFileImageTileHtml(it, idx, n, overflow, aspect),
      "file",
      "div"
    );
    return `<div class="file-gallery ${sizeCls}" data-count="${n}" data-justified="1" data-gal-kind="file" data-gal-w="${width}" data-gal-layout="${esc(layoutSig)}" role="group" aria-label="${esc(tx("md.galleryAria", "图片画廊（{n} 张）", { n }))}">${rowsHtml}${hiddenHtml}</div>`;
  }
  function createArtifactChipEl(path, name, ext) {
    const el = document.createElement("button");
    el.type = "button";
    const displayName = cleanAttachName(name || path);
    const { kind, icon, extLabel } = fileCategoryInfo(displayName, ext);
    el.className = "snap-chip" + (kind === "html" ? " is-html" : "");
    el.dataset.kind = kind;
    el.dataset.openFile = path;
    el.title = path;
    el.setAttribute("aria-label", tx("file.snapPreview", "预览 {name}", { name: displayName }));
    el.innerHTML = `<span class="snap-chip-ico" aria-hidden="true">${icon}</span><span class="snap-chip-name">${esc(displayName)}</span><span class="snap-chip-ext">${esc(extLabel)}</span><span class="snap-chip-chev" aria-hidden="true">${ARTIFACT_CHEV_SVG}</span>`;
    return el;
  }
  function createPromotedFileTileEl(path, name, ext) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "gal-tile thumb file-gal-tile";
    btn.dataset.img = path;
    btn.dataset.imgAlt = name;
    btn.dataset.fileGalItem = "1";
    btn.dataset.fileName = name;
    btn.dataset.fileExt = ext;
    btn.title = path;
    btn.setAttribute("aria-label", tx("file.viewImgTip", "查看大图 {name}", { name }));
    const img = document.createElement("img");
    img.className = "file-gal-img";
    img.alt = name;
    img.setAttribute("loading", "lazy");
    img.setAttribute("decoding", "async");
    img.setAttribute("draggable", "false");
    const cachedSrc = thumbs.get(path);
    const dim = thumbDims.get(path);
    if (cachedSrc) {
      if (!decodedThumbs.has(path)) img.classList.add("is-img-loading");
      img.src = cachedSrc;
    }
    if (dim) { img.width = dim.w; img.height = dim.h; }
    btn.appendChild(img);
    return btn;
  }
  function degradeFileGalleryTile(btn) {
    if (!btn || btn.dataset?.degraded === "1") return;
    if (btn.dataset) btn.dataset.degraded = "1";
    const path = btn.dataset?.img || "";
    if (!path) return;
    const name = btn.dataset?.fileName || path.split("/").pop() || path;
    const ext = btn.dataset?.fileExt || (name.includes(".") ? name.split(".").pop().toLowerCase() : "img");
    markFileGalleryImgFailed(path);

    withCalicoStreamScrollAnchor(btn, () => {
      const gal = btn.closest?.(".file-gallery") || null;
      const wrap = gal?.closest?.("[data-file-gallery-wrap]") || null;
      btn.remove?.();

      if (typeof document !== "undefined" && typeof document.createElement === "function") {
        let fallbacks = wrap?.querySelector?.(".file-gallery-fallbacks") || null;
        if (!fallbacks) {
          fallbacks = document.createElement("div");
          fallbacks.className = "msg-files file-gallery-fallbacks";
          if (wrap) wrap.appendChild(fallbacks);
          else if (gal?.parentElement) gal.parentElement.insertBefore(fallbacks, gal.nextSibling);
        }
        const existing = [...(fallbacks.querySelectorAll?.(".snap-chip[data-open-file]") || [])];
        if (!existing.some((el) => el.dataset?.openFile === path)) {
          fallbacks.appendChild(createArtifactChipEl(path, name, ext));
        }
      }

      if (!gal) return;
      const hiddenNodes = () => [...(gal.querySelectorAll?.(".gal-hidden-item") || [])];
      const tileNodes = () => [...(gal.querySelectorAll?.(".gal-tile") || [])];

      if (typeof document !== "undefined" && typeof document.createElement === "function") {
        while (tileNodes().length < MAX_INLINE_FILE_IMAGES) {
          const nextHidden = hiddenNodes().find((el) => {
            const hp = el.dataset?.img || "";
            if (!hp || failedFileGalleryImgs.has(hp)) {
              el.remove?.();
              return false;
            }
            return true;
          });
          if (!nextHidden) break;
          const hp = nextHidden.dataset?.img || "";
          const hn = nextHidden.dataset?.fileName || nextHidden.dataset?.imgAlt || hp.split("/").pop() || hp;
          const he = nextHidden.dataset?.fileExt || (hn.includes(".") ? hn.split(".").pop().toLowerCase() : "img");
          const promoted = createPromotedFileTileEl(hp, hn, he);
          gal.insertBefore(promoted, nextHidden);
          nextHidden.remove?.();
          const promotedImg = promoted.querySelector?.("img");
          if (promotedImg) observeThumbImg(promotedImg);
        }
      }

      const tiles = tileNodes();
      const hidden = hiddenNodes();
      for (const t of tiles) {
        t.querySelector?.(".gal-more")?.remove?.();
        const tn = t.dataset?.fileName || t.dataset?.imgAlt || (t.dataset?.img || "").split("/").pop() || "";
        if (tn) t.setAttribute?.("aria-label", tx("file.viewImgTip", "查看大图 {name}", { name: tn }));
      }
      const total = tiles.length + hidden.length;
      if (tiles.length === 0) {
        for (const r of [...(gal.querySelectorAll?.(".gal-row") || [])]) r.remove?.();
        gal.hidden = true;
        if (gal.dataset) {
          gal.dataset.count = "0";
          delete gal.dataset.justified;
          delete gal.dataset.galLayout;
          delete gal.dataset.galW;
        }
        gal.removeAttribute?.("data-justified");
      } else {
        gal.hidden = false;
        if (gal.dataset) gal.dataset.count = String(total);
        gal.setAttribute?.("aria-label", tx("md.galleryAria", "图片画廊（{n} 张）", { n: total }));
        gal.classList?.remove("is-1", "is-2", "is-3", "is-4", "is-many");
        gal.classList?.add(fileGallerySizeClass(total));
        if (total === 1 && tiles.length === 1) {
          const soleTile = tiles[0];
          const oldRows = [...(gal.querySelectorAll?.(".gal-row") || [])];
          if (soleTile.parentElement !== gal) gal.appendChild?.(soleTile);
          for (const r of oldRows) r.remove?.();
          if (gal.dataset) {
            delete gal.dataset.justified;
            delete gal.dataset.galLayout;
            delete gal.dataset.galW;
          }
          gal.removeAttribute?.("data-justified");
          soleTile.classList?.remove?.("is-clamped");
          soleTile.removeAttribute?.("data-ar-pending");
          soleTile.style?.removeProperty?.("--tile-ar");
          const soleImg = soleTile.querySelector?.("img");
          const sp = soleTile.dataset?.img || "";
          const sw = soleImg?.naturalWidth || thumbDims.get(sp)?.w || 0;
          const sh = soleImg?.naturalHeight || thumbDims.get(sp)?.h || 0;
          if (soleImg && sw > 0 && sh > 0) syncThumbAspect(soleImg, sw, sh);
        } else if (tiles.length >= 2) {
          if (gal.dataset) {
            gal.dataset.justified = "1";
            gal.dataset.galKind = "file";
            delete gal.dataset.galLayout;
          }
          gal.setAttribute?.("data-justified", "1");
          if (hidden.length > 0 && typeof document !== "undefined" && typeof document.createElement === "function") {
            const lastTile = tiles[tiles.length - 1];
            const more = document.createElement("span");
            more.className = "gal-more";
            more.setAttribute("aria-hidden", "true");
            more.textContent = `+${hidden.length}`;
            lastTile.appendChild(more);
            const ln = lastTile.dataset?.fileName || lastTile.dataset?.imgAlt || "";
            lastTile.setAttribute?.("aria-label", tx("file.galMoreAria", "查看大图 {name}，共 {total} 张（还有 {more} 张）", { name: ln, total, more: hidden.length }));
          }
          relayoutJustifiedGallery(gal);
        }
      }
    });
  }
  function entryArtifactsSig(e) {
    const items = extractEntryArtifacts(e);
    if (!items.length) return "";
    const hasExplicit = Array.isArray(e.files) && e.files.length > 0 ? 1 : 0;
    return `${curLang()}|${hasExplicit}|${items.map((it) => `${it.path}\x1f${it.explicit ? 1 : 0}\x1f${failedFileGalleryImgs.has(it.path) ? 1 : 0}\x1f${failedMediaVideos.has(it.path) ? 1 : 0}`).join("\x1e")}`;
  }
  function renderEntryArtifacts(e, openPathOverride) {
    const items = extractEntryArtifacts(e);
    if (!items.length) return "";
    const openPath = openPathOverride !== undefined
      ? openPathOverride
      : (!$("#file-view")?.hidden ? (fvCur?.reqPath || "") : "");
    const activeMatch = openPath && items.some((it) => it.path === openPath) ? openPath : "";
    const hasExplicit = Array.isArray(e.files) && e.files.length > 0;
    const lang = curLang();
    const inlineImgItems = items.filter((it) => it.isImg && it.explicit);
    const imgDimsSig = inlineImgItems.slice(0, MAX_INLINE_FILE_IMAGES).map((it) => {
      const d = thumbDims.get(it.path);
      return d ? `${d.w}x${d.h}` : "";
    }).join(",") + (inlineImgItems.length > 1 ? `@${Math.round(estimateGalleryWidth("file"))}` : "");
    const cached = _artifactRenderCache.get(e);
    if (cached && cached.items === items && cached.activeMatch === activeMatch && cached.hasExplicit === hasExplicit && cached.failVer === failedFileGalleryVer && cached.vidFailVer === failedMediaVideosVer && cached.lang === lang && cached.imgDimsSig === imgDimsSig) {
      return cached.html;
    }
    const renderChip = (it) => renderArtifactChipHtml(it, activeMatch);
    const renderHtmlCards = (htmlItems, companionChips) => {
      const extraChips = companionChips.length ? `<div class="snap-files">${companionChips.map(renderChip).join("")}</div>` : "";
      return htmlItems.map((it, idx) => {
        const act = activeMatch === it.path;
        const hash = richVisualHash("html-file:" + it.path);
        const chipsHere = idx === htmlItems.length - 1 ? extraChips : "";
        return `<section class="snap-card rv-card rv-html-card is-pending" data-rv-kind="html-file" data-rv-path="${esc(it.path)}" data-rv-hash="${hash}" aria-label="${esc(it.name)}"><div class="rv-float-acts" role="toolbar" aria-label="${esc(tx("file.snapOpsAria", "{name} 操作", { name: it.name }))}"><button type="button" class="rv-ico" data-open-file="${esc(it.path)}" title="${esc(tx("file.snapOpenDrawer", "在抽屉打开"))}" aria-label="${esc(tx("file.snapOpenDrawerName", "在抽屉打开 {name}", { name: it.name }))}">${ICON_RV_DRAWER}</button><button type="button" class="rv-ico" data-rv-open-win="${esc(it.path)}" title="${esc(tx("file.snapOpenNewWin", "在新窗口打开"))}" aria-label="${esc(tx("file.snapOpenNewWinName", "在新窗口打开 {name}", { name: it.name }))}">${ICON_RV_NEWWIN}</button></div><div class="rv-html-stage" data-rv-stage><div class="rv-html-skeleton" aria-hidden="true"><span>${esc(tx("file.snapLoading", "加载预览中…"))}</span></div></div><div class="rv-html-foot"><button type="button" class="snap-head${act ? " is-active" : ""}" data-open-file="${esc(it.path)}" title="${esc(it.path)}" aria-label="${esc(act ? tx("file.snapPreviewing", "正在预览 {name}", { name: it.name }) : tx("file.snapOpenDrawerName", "在抽屉打开 {name}", { name: it.name }))}"><span class="rv-foot-name">${esc(it.name)}</span><span class="rv-foot-sep" aria-hidden="true">·</span><span class="rv-foot-act">${esc(tx("file.snapOpenDrawer", "在抽屉打开"))}</span><span class="snap-chev" aria-hidden="true">${act ? `<span class="snap-act-dot"></span>` : ""}${ARTIFACT_CHEV_SVG}</span></button></div>${chipsHere}</section>`;
      }).join("");
    };
    const inlineVideoItems = items.filter((it) => it.isVideo && it.explicit);
    const inlineHtmlItems = items.filter((it) => it.isHtml && it.explicit).slice(0, MAX_INLINE_HTML_CARDS);
    let html;
    if (inlineImgItems.length > 0 || inlineVideoItems.length > 0 || inlineHtmlItems.length > 0) {
      const inlineSet = new Set([
        ...inlineImgItems.map((it) => it.path),
        ...inlineVideoItems.map((it) => it.path),
        ...inlineHtmlItems.map((it) => it.path),
      ]);
      const otherItems = items.filter((it) => !inlineSet.has(it.path));
      let galleryHtml = "";
      if (inlineImgItems.length > 0) {
        const activeImgs = inlineImgItems.filter((it) => !failedFileGalleryImgs.has(it.path));
        const failedImgs = inlineImgItems.filter((it) => failedFileGalleryImgs.has(it.path));
        const fallbackHtml = failedImgs.length
          ? `<div class="msg-files file-gallery-fallbacks">${failedImgs.map(renderChip).join("")}</div>`
          : "";
        const galSig = `${activeImgs.map((it) => it.path).join("\x1f")}|${failedImgs.map((it) => it.path).join("\x1f")}`;
        galleryHtml = activeImgs.length > 0
          ? `<div class="file-gallery-wrap" data-file-gallery-wrap data-gallery-sig="${esc(galSig)}">${renderFileImageGallery(activeImgs)}${fallbackHtml}</div>`
          : fallbackHtml;
      }
      const videoHtml = inlineVideoItems.length > 0
        ? renderVideoGroupHtml(inlineVideoItems.map((it) => it.path), "file-videos", activeMatch)
        : "";
      let restHtml = "";
      if (inlineHtmlItems.length > 0) {
        restHtml = renderHtmlCards(inlineHtmlItems, otherItems);
      } else if (otherItems.length > 0) {
        restHtml = `<div class="msg-files">${otherItems.map(renderChip).join("")}</div>`;
      }
      html = galleryHtml + videoHtml + restHtml;
    } else {
      const primaryHtml = items.find((x) => x.isHtml);
      if (primaryHtml) {
        const primaryAct = activeMatch === primaryHtml.path;
        const metaTag = tx("file.snapHtmlReport", "HTML 交互报告");
        const rest = items.filter((it) => it.path !== primaryHtml.path);
        const extraChips = rest.length ? `<div class="snap-files">${rest.map(renderChip).join("")}</div>` : "";
        html = `<section class="snap-card" aria-label="${esc(primaryHtml.name)}"><button type="button" class="snap-head${primaryAct ? " is-active" : ""}" data-open-file="${esc(primaryHtml.path)}" title="${esc(primaryHtml.path)}" aria-label="${esc(primaryAct ? tx("file.snapPreviewing", "正在预览 {name}", { name: primaryHtml.name }) : tx("file.snapPreview", "预览 {name}", { name: primaryHtml.name }))}"><span class="snap-head-main"><span class="snap-ico" aria-hidden="true">${ICON_DOC_MINI}</span><span class="snap-titles"><span class="snap-title">${esc(primaryHtml.name)}</span><span class="snap-meta">${esc(metaTag)} · ${esc(primaryHtml.path)}</span></span></span><span class="snap-chev" aria-hidden="true">${primaryAct ? `<span class="snap-act-dot"></span>` : ""}${ARTIFACT_CHEV_SVG}</span></button>${extraChips}</section>`;
      } else {
        html = `<div class="msg-files">${items.map(renderChip).join("")}</div>`;
      }
    }
    _artifactRenderCache.set(e, { items, activeMatch, hasExplicit, failVer: failedFileGalleryVer, vidFailVer: failedMediaVideosVer, lang, imgDimsSig, html });
    return html;
  }
