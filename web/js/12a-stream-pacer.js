  // ───────────────────────────── P0 streaming pacer + damped bottom follow + O(1) msg fingerprint
  const STREAM_PACER_MIN_CPS = 45;
  const STREAM_PACER_MAX_CPS = 650;
  const STREAM_PACER_CATCHUP_SEC = 0.24;
  const STREAM_PACER_WRITING_SEC = 0.7; // of a reply still being written, which comes a line at a time: typed on till the next
  const STREAM_PACER_FAST_BACKLOG = 1200;
  const STREAM_PACER_FAST_CATCHUP_SEC = 1.2;
  const STREAM_PACER_FAST_MIN_CPS = 1400;
  const STREAM_PACER_FAST_MAX_CPS = 3200;
  const STREAM_PACER_SNAP_BACKLOG = 6000;
  const STREAM_PACER_BIRTH_THRESHOLD = 120;
  const STREAM_PACER_BIRTH_LINE = 24; // a line past this is typed out from its first few words, a shorter one shown whole
  const STREAM_PACER_BIRTH_SEED_MIN = 80;
  const STREAM_PACER_BIRTH_SEED_MAX = 120;
  const STREAM_PACER_BIRTH_BLOCK_MIN = 36;
  const STREAM_PACER_BIRTH_BLOCK_MAX = 140;
  const STREAM_PACER_MAX_DT_SEC = 0.05;
  const STREAM_SCROLL_DAMPING = 0.35;
  const STREAM_WHOLE_RE = /^[ \t]*(?:(?:[-*+>]|#{1,6}|\d{1,3}[.)])[ \t]+|(?:```|~~~|\|)[^\n]*\n?)|\[[^\]\n]*\]\([^)\s]*\)/g;
  const activeStreamPacers = new Set();
  const _msgSigCache = typeof WeakMap === "function" ? new WeakMap() : null;
  let _streamVisBound = false;

  function fnv1aFold(h, str) {
    const s = String(str || "");
    for (let i = 0; i < s.length; i++) {
      h ^= s.charCodeAt(i);
      h = Math.imul(h, 16777619);
    }
    return h >>> 0;
  }

  function djb2Fold(h, str) {
    const s = String(str || "");
    for (let i = 0; i < s.length; i++) {
      h = (Math.imul(h, 33) ^ s.charCodeAt(i)) >>> 0;
    }
    return h >>> 0;
  }

  function computeDualTextHash(str) {
    const s = String(str || "");
    return { len: s.length, h1: fnv1aFold(2166136261, s), h2: djb2Fold(5381, s) };
  }

  // O(delta) associative hash extension called by applyPatch on append_text deltas.
  function extendDeltaTextHash(prevMsg, nextMsg, appendText) {
    if (!prevMsg || !nextMsg || !_msgSigCache) return;
    const prevEntry = _msgSigCache.get(prevMsg);
    const prevText = String(prevMsg.text || "");
    const base = (prevEntry && prevEntry.textHash && prevEntry.textHash.len === prevText.length)
      ? prevEntry.textHash
      : computeDualTextHash(prevText);
    const delta = String(appendText || "");
    const nextHash = {
      len: base.len + delta.length,
      h1: fnv1aFold(base.h1, delta),
      h2: djb2Fold(base.h2, delta),
    };
    const metaSig = prevEntry && prevEntry.metaSig ? prevEntry.metaSig : computeMsgMetaSig(nextMsg);
    const fp = `${metaSig}|t:${nextHash.len}:${nextHash.h1.toString(16)}:${nextHash.h2.toString(16)}`;
    _msgSigCache.set(nextMsg, {
      fp,
      metaSig,
      textHash: nextHash,
      textLen: nextHash.len,
      outLen: String(nextMsg.output || "").length,
      status: nextMsg.status || "",
      phase: nextMsg.phase || "",
    });
  }

  function hashField(str) {
    if (!str) return "0";
    const h = computeDualTextHash(str);
    return `${h.len}:${h.h1.toString(16)}:${h.h2.toString(16)}`;
  }

  function computeMsgMetaSig(m) {
    const optsSig = m.name === "wrap_up" ? hashField(JSON.stringify([m.options, m.actions, m.blocked]))
      : Array.isArray(m.options) && m.options.length ? hashField(m.options.join("\u001f")) : "";
    const sub = m.subagent;
    const subSig = sub ? `${sub.type || ""}:${sub.role || ""}:${sub.model || ""}:${sub.id || ""}:${hashField(sub.prompt || "")}` : "";
    const ds = m.diff_stat;
    const dsSig = ds ? `${ds.added || 0}/${ds.removed || 0}` : "";
    // The hub's read metadata (chat_turns.go); work whole, so a summary field it gains is never missed.
    const hubSig = `${m.line || 0}|${m.plan_steps ? hashField(JSON.stringify(m.plan_steps)) : ""}|${m.block || ""}|${m.err_kind || ""}|${m.repeats || 0}|${m.first ? 1 : 0}|${m.qa || m.replies ? hashField(JSON.stringify([m.qa, m.replies])) : ""}|${m.idle ? 1 : 0}|${m.pre_tokens || 0}|${hashField(m.label)}|${m.work ? hashField(JSON.stringify(m.work)) : ""}`;
    return `${m.kind || ""}|${m.phase || ""}|${m.turn_id || ""}|${m.step_id || ""}|${m.name || ""}|${m.category || ""}|${m.status || ""}|${m.error ? 1 : 0}|${m.truncated ? 1 : 0}|${m.started_at || 0}|${m.duration_ms || 0}|i:${hashField(m.input)}|d:${hashField(m.detail)}|o:${hashField(m.output)}|s:${hashField(m.summary)}|df:${hashField(m.diff)}|op:${optsSig}|sb:${subSig}|ds:${dsSig}|h:${hubSig}`;
  }

  function msgContentFingerprint(m) {
    if (!m || typeof m !== "object") return "null";
    const text = String(m.text || "");
    const outLen = String(m.output || "").length;
    const status = m.status || "";
    const phase = m.phase || "";
    const cached = _msgSigCache?.get(m);
    if (cached && cached.textLen === text.length && cached.outLen === outLen && cached.status === status && cached.phase === phase) {
      return cached.fp;
    }
    const metaSig = computeMsgMetaSig(m);
    const textHash = computeDualTextHash(text);
    const fp = `${metaSig}|t:${textHash.len}:${textHash.h1.toString(16)}:${textHash.h2.toString(16)}`;
    _msgSigCache?.set(m, { fp, metaSig, textHash, textLen: text.length, outLen, status, phase });
    return fp;
  }

  // Per live view's list (threadMsgs): the dual hash of its fingerprints up to each message signed so far, cut back by
  // applyPatch to where it writes the list, so a sign folds only what changed since. Any other list is signed whole;
  // a fresh list of the same messages signs the same.
  function workerMsgsRawSig(msgs, earlier = 0, plan = null) {
    try {
      const list = Array.isArray(msgs) ? msgs : [];
      const planSig = plan ? msgContentFingerprint(plan) : "";
      if (!list.length) return `${earlier}|${planSig}|0`;
      const st = _rawSigPrefix.get(list), from = st ? st.h1.length : 0;
      let h1 = from ? st.h1[from - 1] : 2166136261, h2 = from ? st.h2[from - 1] : 5381;
      for (let i = from; i < list.length; i++) {
        const fp = msgContentFingerprint(list[i]) + "\u001e";
        h1 = fnv1aFold(h1, fp);
        h2 = djb2Fold(h2, fp);
        if (st) { st.h1.push(h1); st.h2.push(h2); }
      }
      return `${earlier}|${planSig}|${list.length}|${h1.toString(16)}:${h2.toString(16)}`;
    } catch {
      return "";
    }
  }

  // A grouped turn never changes once groupThreadMsgs is done with it, and drawThread keeps the unchanged ones from
  // draw to draw: what is reckoned from a turn's messages is kept with it, reckoned again only for one grouped anew.
  const _turnMemo = new WeakMap();
  function turnMemo(turn) {
    let m = _turnMemo.get(turn);
    if (!m) _turnMemo.set(turn, (m = {}));
    return m;
  }
  function forgetTurns(turns) {
    for (const t of turns) _turnMemo.delete(t);
  }
  // Its data (tlTurnDataSig) and its messages' fingerprints, each as a short hash.
  function turnDataHash(turn) {
    const m = turnMemo(turn);
    if (m.data === undefined) m.data = hashField(tlTurnDataSig(turn));
    return m.data;
  }
  function turnMsgsFp(turn) {
    const m = turnMemo(turn);
    if (m.fp === undefined) {
      let h1 = 2166136261, h2 = 5381;
      const fold = (msg) => {
        const fp = msgContentFingerprint(msg) + "\u001f";
        h1 = fnv1aFold(h1, fp);
        h2 = djb2Fold(h2, fp);
      };
      if (turn.user?.msg) fold(turn.user.msg);
      for (const it of turn.rawItems || []) if (it?.msg) fold(it.msg);
      m.fp = `fp:${h1.toString(16)}:${h2.toString(16)}`;
    }
    return m.fp;
  }
  function turnContentKey(turn) {
    const m = turnMemo(turn);
    if (m.key === undefined) m.key = tlTurnContentKey(turn);
    return m.key;
  }
  // The turns before end as one hash, each turn's folded on the one before it: a kept turn keeps its place and the
  // turn before it, so a chat that grew hashes its new turns only.
  function turnsPrefixHash(groups, end) {
    let i = end;
    while (i > 0) {
      const m = _turnMemo.get(groups[i - 1]);
      if (m?.prefix !== undefined && m.after === (groups[i - 2] || null)) break;
      i--;
    }
    let h = i > 0 ? _turnMemo.get(groups[i - 1]).prefix : "";
    for (; i < end; i++) {
      const m = turnMemo(groups[i]);
      m.prefix = h = hashField(`${h}|${groups[i].id}|${turnDataHash(groups[i])}`);
      m.after = groups[i - 1] || null;
    }
    return h;
  }

  function computeStreamPacerCps(backlog, fastCatchup = false, catchupSec = STREAM_PACER_CATCHUP_SEC) {
    if (backlog <= 0) return STREAM_PACER_MIN_CPS;
    if (backlog > STREAM_PACER_FAST_BACKLOG) {
      return Math.min(
        STREAM_PACER_FAST_MAX_CPS,
        Math.max(STREAM_PACER_FAST_MIN_CPS, backlog / STREAM_PACER_FAST_CATCHUP_SEC)
      );
    }
    const maxCps = fastCatchup ? STREAM_PACER_FAST_MIN_CPS : STREAM_PACER_MAX_CPS;
    return Math.max(STREAM_PACER_MIN_CPS, Math.min(maxCps, backlog / catchupSec));
  }

  function advanceStreamPosSafely(text, curPos, step) {
    const len = text.length;
    let nextPos = Math.min(len, curPos + Math.max(0, step));
    if (nextPos > curPos && nextPos < len) {
      const prevCode = text.charCodeAt(nextPos - 1);
      const nextCode = text.charCodeAt(nextPos);
      // Never split a UTF-16 surrogate pair (emoji / astral CJK).
      if (prevCode >= 0xD800 && prevCode <= 0xDBFF && nextCode >= 0xDC00 && nextCode <= 0xDFFF) {
        nextPos++;
      }
      // Keep trailing emoji presentation selector attached.
      if (nextPos < len && text.charCodeAt(nextPos) === 0xFE0F) {
        nextPos++;
      }
      // Half of a line's mark (a list's, a heading's, a quote's, a fence, a table's row) or of a link shows as text: it
      // comes whole.
      const at = text.lastIndexOf("\n", nextPos - 1) + 1, end = text.indexOf("\n", nextPos - 1);
      const line = text.slice(at, end < 0 ? len : end + 1);
      for (const m of line.matchAll(STREAM_WHOLE_RE)) {
        if (at + m.index < nextPos) nextPos = Math.max(nextPos, at + m.index + m[0].length);
      }
    }
    return nextPos;
  }

  function computeStreamBirthSeedPos(rawText) {
    const text = String(rawText || "");
    const len = text.length;
    if (len <= STREAM_PACER_BIRTH_LINE) return len;
    if (len <= STREAM_PACER_BIRTH_THRESHOLD) return advanceStreamPosSafely(text, 0, STREAM_PACER_BIRTH_LINE / 3);

    const scanLen = Math.min(len, STREAM_PACER_BIRTH_BLOCK_MAX + 2);
    let split = splitSafeMarkdownStream(text.slice(0, scanLen));
    while (split.splitAt > 0) {
      const trimmed = split.frozenPrefix.trimEnd();
      const lastLine = trimmed.slice(trimmed.lastIndexOf("\n") + 1).trim();
      if (!/^#{1,6}\s/.test(lastLine)) break;
      const cut = trimmed.lastIndexOf("\n");
      split = cut > 0 ? splitSafeMarkdownStream(trimmed.slice(0, cut + 1)) : { splitAt: 0, frozenPrefix: "" };
    }
    if (split.splitAt >= STREAM_PACER_BIRTH_BLOCK_MIN && split.splitAt <= STREAM_PACER_BIRTH_BLOCK_MAX) {
      let rawPos = split.splitAt;
      if (text.indexOf("\r") >= 0) {
        rawPos = 0;
        for (let norm = 0; rawPos < len && norm < split.splitAt; rawPos++) {
          if (text.charCodeAt(rawPos) === 13 && text.charCodeAt(rawPos + 1) === 10) rawPos++;
          norm++;
        }
      }
      if (rawPos > 0 && rawPos < len) return advanceStreamPosSafely(text, 0, rawPos);
    }

    const lo = STREAM_PACER_BIRTH_SEED_MIN;
    const hi = Math.min(len - 1, STREAM_PACER_BIRTH_SEED_MAX);
    let pick = 0;
    for (let i = hi; i >= lo; i--) {
      if (text.charCodeAt(i - 1) === 10) { pick = i; break; }
    }
    if (!pick) {
      for (let i = hi; i >= lo; i--) {
        if (/[。！？；，、.!?;,]/.test(text[i - 1])) { pick = i; break; }
      }
    }
    if (!pick) {
      for (let i = hi; i >= lo; i--) {
        const c = text.charCodeAt(i - 1);
        if (c === 32 || c === 9) { pick = i; break; }
      }
    }
    if (!pick) pick = Math.min(hi, 100);
    return advanceStreamPosSafely(text, 0, pick);
  }

  function bindStreamVisibilityFlush() {
    if (_streamVisBound || typeof document === "undefined" || typeof document.addEventListener !== "function") return;
    _streamVisBound = true;
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) flushAllThreadStreamPacers();
    });
  }

  function stopStreamBottomFollow(el, opts = null) {
    if (!el) return;
    if (el._streamScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._streamScrollRAF);
    }
    el._streamScrollRAF = 0;
    el._streamFollowBottom = false;
    el._streamHasWrittenST = false;
    if (opts?.userAction && el.id === "wd-thread") {
      el._trackedAtBottom = false;
    }
  }

  function stepStreamBottomFollow(el) {
    if (!el || !el._streamFollowBottom) return false;
    if (el.id === "wd-thread" && (el._trackedAtBottom === false || el._restore)) {
      stopStreamBottomFollow(el);
      return false;
    }
    const sc = scroller(el);
    if (!sc || el.isConnected === false || sc.isConnected === false) {
      stopStreamBottomFollow(el);
      return false;
    }
    const sh = sc.scrollHeight;
    const ch = sc.clientHeight;
    if (ch <= 0 || sh <= ch) return false;
    const st = sc.scrollTop;
    const gap = sh - st - ch;
    if (gap <= 0) {
      el._streamLastWrittenST = st;
      if (el.id === "wd-thread") el._trackedAtBottom = true;
      return false;
    }
    if (el._streamHasWrittenST && st < el._streamLastWrittenST - 4 && gap > 8) {
      stopStreamBottomFollow(el, { userAction: true });
      return false;
    }
    const reduced = prefersReducedMotion();
    const targetST = sh - ch;
    let nextST;
    if (reduced || gap <= 2) {
      nextST = targetST;
    } else {
      const stepped = st + Math.ceil(gap * STREAM_SCROLL_DAMPING);
      nextST = (targetST - stepped) <= 2 ? targetST : stepped;
    }
    el._streamScrollApplying = true;
    markProgrammaticScroll(80);
    try {
      sc.scrollTop = nextST;
    } finally {
      el._streamScrollApplying = false;
    }
    el._streamLastWrittenST = sc.scrollTop;
    el._streamHasWrittenST = true;
    if (el.id === "wd-thread") el._trackedAtBottom = true;
    return (sc.scrollHeight - sc.scrollTop - sc.clientHeight) > 0;
  }

  function scheduleStreamBottomFollowRAF(el) {
    if (!el || !el._streamFollowBottom || el._streamScrollRAF) return;
    if (el._streamPacer?.rafId) return; // Piggyback on the single active pacer rAF frame.
    if (typeof requestAnimationFrame !== "function") {
      stepStreamBottomFollow(el);
      return;
    }
    el._streamScrollRAF = requestAnimationFrame(() => {
      el._streamScrollRAF = 0;
      if (!el._streamFollowBottom) return;
      const more = stepStreamBottomFollow(el);
      if (more && el._streamFollowBottom && !el._streamPacer?.rafId) {
        scheduleStreamBottomFollowRAF(el);
      }
    });
  }

  function startStreamBottomFollow(el) {
    if (!el) return;
    const sc = scroller(el);
    if (!sc) return;
    if (el._scrollPin || chatGlide?.el === el) cancelThreadScrollPin(el);
    bindThreadScrollPinAbort(sc);
    sc._activeStreamEl = el;
    el._streamFollowBottom = true;
    if (!el._streamHasWrittenST) {
      el._streamLastWrittenST = sc.scrollTop || 0;
    }
    if (el.id === "wd-thread") el._trackedAtBottom = true;
    if (prefersReducedMotion()) {
      stepStreamBottomFollow(el);
      return;
    }
    if (!el._streamPacer?.rafId) {
      scheduleStreamBottomFollowRAF(el);
    }
  }

  function getTrailingAssistantTarget(groups) {
    if (!Array.isArray(groups) || !groups.length) return null;
    const lastGroup = groups[groups.length - 1];
    const segs = lastGroup?.segments;
    if (!segs || !segs.length) return null;
    const lastSeg = segs[segs.length - 1];
    if (!lastSeg || (lastSeg.kind !== "reply" && lastSeg.kind !== "interim")) return null;
    const msg = lastSeg.item?.msg;
    if (!msg || msg.kind !== "assistant") return null;
    const segKey = `rep:${segs.filter((s) => s.kind === "reply" || s.kind === "interim").length - 1}`;
    return {
      turn: lastGroup,
      turnId: lastGroup.id,
      seg: lastSeg,
      segKey,
      msg,
      text: String(msg.text || ""),
    };
  }

  function buildStreamAnchorSig(groups, target) {
    const parts = [String(groups.length), turnsPrefixHash(groups, groups.length - 1)];
    const lg = target.turn;
    const segs = lg.segments || [];
    parts.push(lg.id, lg.status, lg.user ? `${lg.user.index}:${String(lg.user.msg.text || "").length}` : "");
    parts.push(String(segs.length), target.segKey, target.msg.phase || "", target.msg.status || "", lg.cardSig || ""); // cardSig: turnCards (12f)
    for (let i = 0; i < segs.length - 1; i++) {
      const s = segs[i];
      parts.push(`${s.kind}:${s.segKey || ""}:${s.status || ""}:${s.steps ? s.steps.length : 1}`);
    }
    return parts.join("|");
  }

  function findTrailingAssistantEl(el, turnId, segKey) {
    const turnNodes = getThreadTurnNodes(el);
    if (!turnNodes.length) return null;
    const lastTurn = turnNodes[turnNodes.length - 1];
    if (!lastTurn || lastTurn.dataset?.turnId !== turnId) return null;
    const kids = lastTurn.children ? Array.from(lastTurn.children) : [];
    for (let i = kids.length - 1; i >= 0; i--) {
      if (kids[i].dataset?.segKey === segKey && kids[i].classList?.contains?.("assistant")) {
        return kids[i];
      }
    }
    return null;
  }

  function mayIncludeReplyFile(text) {
    return text?.includes("](") || (text?.includes("/") && text.includes("."));
  }
  function recordThreadStreamMeta(el, groups, basePath = "") {
    if (!el || (el.id !== "wd-thread" && el.id !== "thread")) return null;
    const target = getTrailingAssistantTarget(groups);
    if (!target || !target.text) {
      el._streamMeta = null;
      return null;
    }
    const assistantEl = findTrailingAssistantEl(el, target.turnId, target.segKey);
    if (!assistantEl) {
      el._streamMeta = null;
      return null;
    }
    const anchorSig = buildStreamAnchorSig(groups, target);
    const prevMeta = el._streamMeta;
    if (prevMeta?.assistantEl && prevMeta.assistantEl !== assistantEl) {
      prevMeta.assistantEl.classList?.remove?.("is-stream-pacing");
    }
    if (!el._streamSeenSegs) el._streamSeenSegs = new Map();
    const slotKey = `${target.turnId}|${target.segKey}`; // not its time: the log's own word of a reply shown as it was written has another
    const prevPrefix = el._streamSeenSegs.get(slotKey);
    // Under any number: a long turn's front goes out of view, and what is left is numbered anew.
    const sameAsSeen = [...el._streamSeenSegs].some(([k, seen]) => k.startsWith(target.turnId + "|") && (target.text.startsWith(seen) || seen.startsWith(target.text)));
    const isFirstSeen = !sameAsSeen;
    if (isFirstSeen || target.text.length > (prevPrefix?.length || 0)) {
      el._streamSeenSegs.set(slotKey, target.text.slice(0, 48));
      if (el._streamSeenSegs.size > 64) {
        el._streamSeenSegs.delete(el._streamSeenSegs.keys().next().value);
      }
    }
    assistantEl._streamCommittedText = target.text;
    const meta = {
      turnId: target.turnId,
      segKey: target.segKey,
      segKind: target.seg.kind,
      anchorSig,
      assistantEl,
      text: target.text,
      basePath,
      isFirstSeen,
      hasOutput: mayIncludeReplyFile(target.text) && !!assistantEl.querySelector?.("[data-output-at]"),
      writing: target.msg.status === "running", // the hub's word: not in the log yet
    };
    el._streamMeta = meta;
    return meta;
  }

  function finishStreamPacerLoop(el, pacer) {
    if (pacer.rafId && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(pacer.rafId);
    }
    pacer.rafId = 0;
    pacer.active = false;
    pacer.fastCatchup = false;
    pacer.lastTs = 0;
    pacer.carry = 0;
    pacer.assistantEl?.classList?.remove?.("is-stream-pacing");
    activeStreamPacers.delete(el);
  }

  // A draw that would cut a reply short as it is typed out (a step after it, its phase, the turn's end) waits till it is
  // typed, a second at most, and is then drawn as things stand (settleStreamPacer).
  function holdDrawForStreamPacer(el, groups, liveCtx) {
    const pacer = el._streamPacer, tail = groups[groups.length - 1];
    if (!pacer?.active || liveCtx?.isEnded || tail?.id !== pacer.turnId) return false;
    const seg = tail.segments.findLast((s) => (s.kind === "reply" || s.kind === "interim") && String(s.item.msg.text || "").startsWith(pacer.targetText));
    if (!seg) return false;
    pacer.targetText = String(seg.item.msg.text);
    settleOnceTyped(el);
    return true;
  }
  function settleOnceTyped(el) {
    const pacer = el?._streamPacer;
    if (pacer?.active) Object.assign(pacer, { settle: true, writing: false });
  }
  function settleStreamPacer(el, pacer) {
    if (!pacer.settle || el._streamPacer !== pacer) return;
    pacer.settle = false;
    el._rawMsgsSig = el._tailRawSig = "";
    el._redraw?.();
  }

  function cancelThreadStreamPacer(el, opts = null) {
    if (!el) return;
    const pacer = el._streamPacer;
    if (pacer) {
      const committed = pacer.shownText || "";
      finishStreamPacerLoop(el, pacer);
      el._streamPacer = null;
      if (opts?.keepMeta && el._streamMeta && el._streamMeta.assistantEl === pacer.assistantEl) {
        el._streamMeta.text = committed;
      }
    }
    if (el._streamMeta?.assistantEl) {
      el._streamMeta.assistantEl.classList?.remove?.("is-stream-pacing");
    }
    if (!opts?.keepMeta) {
      el._streamMeta = null;
    }
  }

  function flushThreadStreamPacer(el, opts = null) {
    if (!el) return false;
    const pacer = el._streamPacer;
    if (!pacer) return false;
    const assistantEl = pacer.assistantEl;
    const targetText = pacer.targetText;
    const keepStreaming = !!opts?.keepStreaming;
    finishStreamPacerLoop(el, pacer);
    if (!keepStreaming) el._streamPacer = null;
    if (!assistantEl || assistantEl.isConnected === false) {
      el._streamPacer = null;
      return false;
    }
    const dirtyNodes = [];
    commitAssistantStreamText(assistantEl, targetText, {
      streaming: keepStreaming,
      animateNew: false,
      basePath: pacer.basePath,
      dirtyNodes,
      force: !keepStreaming,
    });
    pacer.shownPos = targetText.length;
    pacer.shownText = targetText;
    if (dirtyNodes.length) hydrateRichNodes(el, dirtyNodes);
    if (!opts?.skipScroll && el._streamFollowBottom && !el._skipAutoStick) {
      if (keepStreaming) {
        if (stepStreamBottomFollow(el)) scheduleStreamBottomFollowRAF(el);
      } else {
        stopStreamBottomFollow(el);
        armThreadBottomPin(el);
      }
    }
    return true;
  }

  function flushAllThreadStreamPacers() {
    for (const el of [...activeStreamPacers]) {
      const pacer = el._streamPacer;
      flushThreadStreamPacer(el, { keepStreaming: true });
      if (pacer) settleStreamPacer(el, pacer);
    }
  }

  function scheduleStreamPacerFrame(el) {
    const pacer = el?._streamPacer;
    if (!pacer || !pacer.active || pacer.rafId) return;
    if (typeof requestAnimationFrame !== "function") {
      flushThreadStreamPacer(el, { keepStreaming: true });
      return;
    }
    if (el._streamScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._streamScrollRAF);
      el._streamScrollRAF = 0;
    }
    pacer.rafId = requestAnimationFrame((ts) => {
      pacer.rafId = 0;
      if (el._streamPacer !== pacer || !pacer.active) return;
      const assistantEl = pacer.assistantEl;
      if (!assistantEl || assistantEl.isConnected === false || el.isConnected === false) {
        cancelThreadStreamPacer(el);
        return;
      }
      const now = typeof ts === "number" && ts > 0
        ? ts
        : (typeof performance !== "undefined" ? performance.now() : Date.now());
      const targetText = pacer.targetText;
      const backlog = targetText.length - pacer.shownPos;
      if (backlog <= 0) {
        finishStreamPacerLoop(el, pacer);
        if (el._streamFollowBottom && stepStreamBottomFollow(el)) {
          scheduleStreamBottomFollowRAF(el);
        }
        settleStreamPacer(el, pacer);
        return;
      }

      const hidden = typeof document !== "undefined" && !!document.hidden;
      const reduced = prefersReducedMotion();
      let nextPos;
      if (backlog > STREAM_PACER_SNAP_BACKLOG || hidden || reduced) {
        nextPos = targetText.length;
        pacer.carry = 0;
      } else {
        if (backlog > STREAM_PACER_FAST_BACKLOG) pacer.fastCatchup = true;
        const dtSec = pacer.lastTs > 0
          ? Math.min(STREAM_PACER_MAX_DT_SEC, Math.max(0.004, (now - pacer.lastTs) / 1000))
          : (1 / 60);
        const cps = computeStreamPacerCps(backlog, !!pacer.fastCatchup, pacer.writing ? STREAM_PACER_WRITING_SEC : undefined);
        pacer.carry += cps * dtSec;
        const step = Math.floor(pacer.carry);
        pacer.carry -= step;
        nextPos = step > 0 ? advanceStreamPosSafely(targetText, pacer.shownPos, step) : pacer.shownPos;
      }
      pacer.lastTs = now;

      if (nextPos > pacer.shownPos) {
        const nextShown = nextPos >= targetText.length ? targetText : targetText.slice(0, nextPos);
        const dirtyNodes = [];
        const res = commitAssistantStreamText(assistantEl, nextShown, {
          streaming: true,
          animateNew: false,
          basePath: pacer.basePath,
          dirtyNodes,
        });
        pacer.shownPos = nextPos;
        pacer.shownText = nextShown;
        if (!res.fastPath && dirtyNodes.length) {
          hydrateRichNodes(el, dirtyNodes);
        }
      }

      const moreScroll = el._streamFollowBottom ? stepStreamBottomFollow(el) : false;
      if (pacer.shownPos < targetText.length) {
        scheduleStreamPacerFrame(el);
      } else {
        finishStreamPacerLoop(el, pacer);
        if (moreScroll && el._streamFollowBottom) {
          scheduleStreamBottomFollowRAF(el);
        }
        settleStreamPacer(el, pacer);
      }
    });
  }

  function activateThreadStreamPacer(el, meta, targetText, shownText, shownPos, backlog, shouldFollow) {
    const assistantEl = meta.assistantEl;
    const pacer = el._streamPacer;
    bindStreamVisibilityFlush();
    let nextPacer = (pacer && pacer.assistantEl === assistantEl) ? pacer : null;
    if (!nextPacer) {
      if (pacer) finishStreamPacerLoop(el, pacer);
      nextPacer = {
        turnId: meta.turnId,
        segKey: meta.segKey,
        assistantEl,
        basePath: meta.basePath || "",
        targetText,
        shownText,
        shownPos,
        carry: 0,
        rafId: 0,
        lastTs: 0,
        active: true,
        fastCatchup: backlog > STREAM_PACER_FAST_BACKLOG,
      };
      el._streamPacer = nextPacer;
    } else {
      nextPacer.targetText = targetText;
      nextPacer.active = true;
      if (backlog > STREAM_PACER_FAST_BACKLOG) nextPacer.fastCatchup = true;
    }
    nextPacer.writing = !!meta.writing;
    assistantEl.classList?.add?.("is-stream-pacing");
    activeStreamPacers.add(el);
    if (shouldFollow) startStreamBottomFollow(el);
    scheduleStreamPacerFrame(el);
  }

  function tryFeedThreadStreamPacer(el, groups, msgs, liveCtx, opts = null) {
    if (!el || (el.id !== "wd-thread" && el.id !== "thread")) return false;
    if (!liveCtx?.isLiveWorking || liveCtx.isEnded) return false;
    if (opts?.skipSyncScroll || opts?.shouldReveal || el._animateEarlierPrepend) return false;
    if (el._restore && !el._restore.atBottom) return false;

    const meta = el._streamMeta;
    if (!meta || !meta.assistantEl || meta.assistantEl.isConnected === false) return false;
    const target = getTrailingAssistantTarget(groups);
    if (!target || target.turnId !== meta.turnId || target.segKey !== meta.segKey) return false;

    const anchorSig = buildStreamAnchorSig(groups, target);
    if (anchorSig !== meta.anchorSig) return false;

    const pacer = el._streamPacer;
    const prevTarget = (pacer && pacer.assistantEl === meta.assistantEl) ? pacer.targetText : meta.text;
    const targetText = target.text;
    if (!prevTarget || !targetText.startsWith(prevTarget)) return false;

    const drawOpts = opts?.drawOpts;
    if (drawOpts?.rawSig) {
      el._rawMsgsSig = drawOpts.rawSig;
      el._tailRawSig = drawOpts.rawSig;
    }
    if (opts?.prevChunkState) {
      const cs = opts.prevChunkState;
      cs.msgs = msgs;
      cs.groups = groups;
      if (drawOpts?.rawSig) cs.rawSig = drawOpts.rawSig;
      cs.turnDataSigs[groups.length - 1] = "";
      cs.turnContentKeys[groups.length - 1] = turnContentKey(target.turn);
    }

    if (targetText === prevTarget) {
      if (pacer?.active) return true;
      return false;
    }

    meta.text = targetText;
    meta.hasOutput = false;
    meta.writing = target.msg.status === "running";
    el._sig = "";
    el._dataSigAll = "";

    const assistantEl = meta.assistantEl;
    const curShownPos = (pacer && pacer.assistantEl === assistantEl)
      ? pacer.shownPos
      : prevTarget.length;
    const backlog = targetText.length - curShownPos;
    const hidden = typeof document !== "undefined" && !!document.hidden;
    const reduced = prefersReducedMotion();
    const shouldFollow = !el._skipAutoStick && (!!opts?.was || !!el._streamFollowBottom);

    if (backlog > STREAM_PACER_SNAP_BACKLOG || hidden || reduced || typeof requestAnimationFrame !== "function") {
      if (pacer) finishStreamPacerLoop(el, pacer);
      el._streamPacer = null;
      const dirtyNodes = [];
      commitAssistantStreamText(assistantEl, targetText, {
        streaming: true,
        animateNew: false,
        basePath: meta.basePath || "",
        dirtyNodes,
      });
      if (dirtyNodes.length) hydrateRichNodes(el, dirtyNodes);
      if (shouldFollow) startStreamBottomFollow(el);
      return true;
    }

    activateThreadStreamPacer(el, meta, targetText, prevTarget, prevTarget.length, backlog, shouldFollow);
    return true;
  }

  function tryBirthThreadStreamPacer(el, groups, liveCtx, opts = null) {
    if (!el || (el.id !== "wd-thread" && el.id !== "thread")) return false;
    if (!liveCtx?.isLiveWorking || liveCtx.isEnded) return false;
    if (opts?.noBirthPace || opts?.skipSyncScroll || opts?.didPrependPatch || el._animateEarlierPrepend || el._backfilling) return false;
    if (!opts?.was || el._skipAutoStick) return false;
    if (el._restore && !el._restore.atBottom) return false;
    if (el.id === "wd-thread" && el._trackedAtBottom === false) return false;
    if ((typeof document !== "undefined" && !!document.hidden) || prefersReducedMotion() || typeof requestAnimationFrame !== "function") return false;

    const meta = el._streamMeta;
    if (!meta || !meta.isFirstSeen || meta.hasOutput) return false;
    const assistantEl = meta.assistantEl;
    if (!assistantEl || assistantEl.isConnected === false) return false;

    const targetText = meta.text;
    const seedPos = computeStreamBirthSeedPos(targetText);
    if (seedPos <= 0 || seedPos >= targetText.length) return false;
    const backlog = targetText.length - seedPos;
    if (backlog > STREAM_PACER_SNAP_BACKLOG) return false;

    const seedText = targetText.slice(0, seedPos);
    const dirtyNodes = [];
    resetAssistantStreamFreeze(assistantEl);
    assistantEl._streamCommittedText = "";
    commitAssistantStreamText(assistantEl, seedText, {
      streaming: true,
      animateNew: false,
      basePath: meta.basePath || "",
      dirtyNodes,
      force: true,
    });

    el._sig = "";
    el._dataSigAll = "";
    if (opts?.chunkState?.turnDataSigs?.length) {
      opts.chunkState.turnDataSigs[opts.chunkState.turnDataSigs.length - 1] = "";
    }
    if (el._streamPacer) {
      finishStreamPacerLoop(el, el._streamPacer);
      el._streamPacer = null;
    }
    meta.isFirstSeen = false;
    if (dirtyNodes.length && opts?.hydrateTargets) {
      for (const n of dirtyNodes) opts.hydrateTargets.push(n);
    }
    activateThreadStreamPacer(el, meta, targetText, seedText, seedPos, backlog, true);
    return true;
  }
