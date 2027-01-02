  // ───────────────────────────── one agent: conversation
  let showRaw = false;
  { const th = $("#thread"); if (th) th._live = paneLiveCtx; } // its tail is the open pane's
  function clearDetailLive() {
    syncPlan(null);
    lastLive = null;
    const box = $("#live");
    if (box) { box.hidden = true; box.innerHTML = ""; box._html = ""; }
    const th = $("#thread");
    if (th) {
      th.classList?.remove("asking");
      if (typeof stopTlLiveTicker === "function") stopTlLiveTicker(th);
    }
    syncRunLine();
  }
  function resetChat(opts = null) {
    const th = $("#thread");
    th._replySession = null;
    cancelChatDraw(th);
    clearStartupFallback(th);
    stopTlLiveTicker(th);
    if (!opts?.preserveBriefPref) {
      cancelBriefAutoCollapse(th);
      th._taskBriefManualState = null;
      th._startupBriefAutoExpanded = false;
      th._hadRealProgress = false;
    } else if (th._hadRealProgress) {
      cancelBriefAutoCollapse(th);
      th._startupBriefAutoExpanded = false;
    }
    th.innerHTML = "";
    clearDetailLive();
    th._opening = null;
    clearSessCard(sessCardOf(th));
    cancelThreadStreamPacer(th);
    th._streamSeenSegs = null;
    stopStreamBottomFollow(th);
    cancelThreadScrollPin(th);
    clearEarlierLoadTimers(th);
    th._hasInitialTaskAtTop = false;
    th._earlierIdentity = opts?.cacheKey || "";
    th._earlierAhead?.abort();
    th._reading = null;
    th._pendingReconnectAnchor = null;
    const keepTl = opts?.preserveTlState ? th._tlState : null;
    clearTimeout(th._chunkTimer);
    th._chunkTimer = 0;
    th._chunking = false;
    th._backfilling = false;
    th._startBackfill = null;
    th._fillViewportTail = null;
    th._chunkState = null;
    th._renderedCacheKey = "";
    th._rawMsgsSig = "";
    th._tailCacheKey = "";
    th._tailRawSig = "";
    th._sig = ""; th._dataSigAll = ""; th._msgs = null; th._blocks = null; th._turnIds = null; th._turnDataSigs = null; th._turnRunFlags = null; th._turnContentKeys = null; th._tlTurns = null; th._tlState = keepTl; th._copyMsgs = null; th._hasRunningStep = false; th._hasTimedLiveDur = false; th._isEnded = false; th._lastLiveWorking = undefined; th._lastLiveWaiting = undefined; th._older = null; th._restore = null; th._expandedPromptKeys = null; th._openCompactKeys = null; showRaw = false;
    th._tasks = null;
    th._cardsSig = undefined;
    drawPaneEcho(); // the pane now open (or reopened) shows its own echoes only
    ncShowOpening(th);
  }
  // Next-line suggestion for a chat whose pane's actions say suggest (a local herdr Codex / Claude Code)
  // and whose newest turn has a final reply (doneTurn) and is idle. Asked once per turn while its chat is open, kept per pane
  // (paneSuggs), shown as the empty composer's placeholder; a bare → or, where there is a touchscreen, its
  // button (.sugg-take) takes it into the draft, it never sends. A draft or IME hides it (a turn ending on a draft asks once the box is empty) and an
  // emptied box shows it again; taking it or a message sent from the box sets it aside for that turn.
  // A new turn, a question, leaving the chat or its own message still echoing hides it. A failed or
  // empty answer is asked again on the chat's next visit, never polled. Each outcome goes to the hub
  // log by name and req (once each), never text.
  const paneSuggs = new Map(); // pane id -> { pane, key, text, req, off, asked, told, retry }, newest 50 panes
  // The newest turn's key: its turn_id and final reply's time. The reply, not the user line, since
  // a long turn's tail may leave that line out; loading it later keeps the key.
  function doneTurn(msgs) {
    const tid = Array.isArray(msgs) && msgs.at(-1)?.turn_id;
    for (let i = tid ? msgs.length - 1 : -1; i >= 0 && msgs[i]?.turn_id === tid; i--) {
      const m = msgs[i];
      if (m.kind === "assistant" && (m.error || m.err_kind)) return ""; // a turn that failed has no reply to follow
      if (m.kind === "tool" || m.kind === "thought") return ""; // nor one that went on past its reply, or never came to it
      if (m.kind === "assistant" && m.phase !== "interim" && m.text) {
        // Its end-of-turn box (the last one shows) asks what comes next already: nothing more to suggest.
        const box = msgs.findLast((x) => x?.turn_id === tid && x.kind === "ask" && (x.name === "wrap_up" || x.name === "recap"));
        return box?.name === "wrap_up" ? "" : tid + "@" + (m.started_at || 0);
      }
    }
    return "";
  }
  function paneSuggester(input, id, alive) {
    clearPaneSuggestion(input);
    const old = paneSuggs.get(id);
    if (old?.retry && !old.off) paneSuggs.delete(id);
    if (!input._suggBound) {
      input._suggBound = true;
      for (const type of ["input", "compositionstart", "compositionend"]) input.addEventListener(type, () => input._suggSync?.());
      // A message the box sent (bindComposer, once it takes one: files only, an ask card's option) sets it aside.
      input.addEventListener("calico:sent", () => {
        const e = input._suggTurn?.();
        if (e) e.off = true;
        clearPaneSuggestion(input);
      });
      const take = (e) => {
        const s = input._sugg, t = input._suggTurn?.();
        if (!s || !t || input.value || input.placeholder !== s.text) return;
        e.preventDefault();
        t.off = true; // taken
        clearPaneSuggestion(input);
        input.value = s.text;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      };
      input.addEventListener("keydown", (e) => {
        if (e.defaultPrevented || e.key !== "ArrowRight" || e.shiftKey || e.altKey || e.ctrlKey || e.metaKey || e.isComposing || e.keyCode === 229) return;
        take(e);
      });
      const btn = suggButton(input);
      btn?.addEventListener("mousedown", (e) => e.preventDefault()); // the box keeps its focus, and a phone its keyboard
      btn?.addEventListener("click", (e) => {
        const focused = document.activeElement === btn; // reached by keyboard: it hides now
        take(e);
        if (focused) input.focus();
      });
    }
    let status = "", turn = "", run = null;
    const local = () => !!actsOf(find(id)).suggest; // the pane's actions, as listed now
    const idle = () => status === "idle" || status === "done";
    const note = (outcome, req = 0) => api(paneURL(id, "suggestion/outcome"), { body: { outcome, req } }).catch(() => {});
    const tell = (e, outcome) => { if (!e.told.has(outcome)) { e.told.add(outcome); note(outcome, e.req); } };
    const busyBox = () => !!input.value || !!input.form?._notes?.().length || !!input._imeTracker?.composing; // a draft, or IME under way
    const kept = () => { const e = paneSuggs.get(id); return e?.key === turn && e.run === run && run === paneRun(id) ? e : null; };
    input._suggTurn = () => (alive() ? kept() : null);
    // Shows an answer kept for the turn this open chat rests on, or names why not.
    const offer = input._suggOffer = (e) => {
      if (e.pane !== id || !alive()) return "left";
      if (status === "blocked") return "blocked";
      if (e !== kept() || !local() || !idle() || paneEchoes.has(id)) return "turn";
      if (e.off || busyBox()) return "typed";
      if (input._sugg?.text !== e.text) {
        clearPaneSuggestion(input);
        input._sugg = { text: e.text, ph: input.placeholder, req: e.req };
        input.placeholder = e.text;
        const btn = suggButton(input);
        if (btn) btn.hidden = false;
      }
      return "shown";
    };
    // The box decides: a draft or IME hides it (typed, if it showed), an emptied box asks or shows it again.
    input._suggSync = () => {
      if (!busyBox()) return check();
      const e = input._suggTurn();
      if (e && input._sugg) tell(e, "typed");
      clearPaneSuggestion(input);
    };
    const ask = (e) => {
      e.asked = true;
      api(paneURL(id, "suggestion"), { body: {}, timeout: 40000 }).then((r) => {
        e.text = String(r?.text || "").trim();
        e.req = r?.req || 0;
        if (e.text) tell(e, input._suggOffer(e)); // whichever chat the input shows by now
        else e.retry = true; // the hub logged why (busy, timeout, a late native hint)
      }, () => { e.retry = true; note("failed"); });
    };
    const check = () => {
      if (!turn || !idle() || !alive() || !local() || run !== paneRun(id) || paneEchoes.has(id)) return;
      const k = kept();
      if (k) { // show it, or ask once the box is empty, or wait for the answer on its way
        if (k.text) { if (offer(k) === "shown") tell(k, "shown"); } else if (!k.asked && !k.off && !busyBox()) ask(k);
        return;
      }
      const e = { pane: id, run, key: turn, text: "", req: 0, off: false, asked: false, told: new Set(), retry: false };
      paneSuggs.delete(id); // re-set goes last, so the oldest pane's is the one dropped past 50
      paneSuggs.set(id, e);
      if (paneSuggs.size > 50) paneSuggs.delete(paneSuggs.keys().next().value);
      if (busyBox()) tell(e, "draft");
      else ask(e);
    };
    const suggest = (meta) => {
      const was = status;
      status = meta?.status || "";
      if (!idle()) {
        const shown = input._sugg;
        clearPaneSuggestion(input);
        if (status === "blocked" && (shown || (was === "working" && local()))) {
          const k = shown && kept();
          if (k) tell(k, "blocked");
          else note("blocked", shown?.req);
        }
        return;
      }
      check();
    };
    // After each draw of the chat's msgs: the turn it rests on now.
    suggest.turn = (msgs) => {
      const t = doneTurn(msgs);
      if (t === turn && run === paneRun(id)) return;
      run = paneRun(id);
      turn = t;
      clearPaneSuggestion(input);
      check();
    };
    // A fast first reply can precede the listing that enables suggestions.
    suggest.recheck = check;
    return suggest;
  }
  function suggButton(input) { return input.form?.querySelector?.(".sugg-take"); }
  function clearPaneSuggestion(input) {
    if (!input) return;
    const s = input._sugg, btn = suggButton(input);
    input._sugg = null;
    if (btn) btn.hidden = true;
    if (s && input.placeholder === s.text) input.placeholder = s.ph;
  }
  // Context usage below the editor, for a self-built session only (the
  // scope of selfChat in drawThread): a ring and percent when Claude's own
  // status line reported its share (native) or the transcript names the
  // window, the bare token count otherwise, nothing without a report. The
  // stream's latest report is kept so renderHead can re-check scope.
  function clearCtxUsage() {
    const el = $("#ctx-ring");
    if (!el) return;
    el._ctx = null;
    el.hidden = true;
    const pop = $("#d-context"); // what it last showed may be another transcript's
    if (pop) pop._pane = null;
  }
  const ctxTokens = (n) => n < 1000 ? String(n) : n < 99950 ? (n / 1000).toFixed(1) + "k" : chpCompactTokens(n);
  function drawCtxUsage(u, id) {
    const el = $("#ctx-ring");
    if (!el) return;
    el._ctx = u || null;
    const v = view === "pane" && find(id);
    const used = Number(u?.used) || 0, win = Number(u?.window) || 0, at = Number(u?.compacted_at) || 0;
    if (!v || isShell() || isCalicoOwned(v) || (used <= 0 && !at)) { el.hidden = true; return; }
    // Claude's own share counts even at 0. A tiny share reads "<1%", not 0%; past the window the number says so and the ring just fills.
    const ratio = u.native ? (Number(u.pct) || 0) / 100 : used > 0 && win > 0 ? used / win : -1;
    const pct = ratio < 0 ? "" : ratio < 0.01 ? "<1" : String(Math.round(ratio * 100));
    const label = ratio >= 0 ? pct + "%"
      : used > 0 ? tx("detail.ctxTokens", "{used} tokens", { used: chpCompactTokens(used) })
        : tx("detail.ctxCompacted", "已压缩");
    // The share is beside the ring already: pointed at, it only says of how much.
    const cap = win || Number(u.capacity) || 0;
    const tip = used <= 0 ? tx("detail.ctxAwaiting", "刚压缩，等待新的用量")
      : cap > 0 ? tx("detail.ctxUsedOf", "上下文 {used} / {window}", { used: ctxTokens(used), window: ctxTokens(cap) })
        : tx("detail.ctxUsedOnly", "上下文已用 {used}，上限未知", { used: ctxTokens(used) });
    el.classList.toggle("no-pct", ratio < 0);
    el.querySelector(".used").setAttribute("stroke-dasharray", `${Math.min(Math.max(ratio, 0), 1) * 100} 100`);
    el.querySelector(".ctx-ring-lbl").textContent = label;
    el.querySelector(".ctx-ring-tip").textContent = tip;
    el.setAttribute("aria-label", tx("detail.ctxAria", "上下文用量 {label}", { label }));
    el.hidden = false;
  }
  // What fills that context, in the ring's popover: read when it opens, and again with each usage reported while it is open.
  const CTX_PARTS = { messages: "对话消息", tools: "内置工具", system: "系统提示词", skills: "Skills", files: "记忆文件", rules: "规则", mcp: "MCP",
    memory: "记忆", permissions: "权限说明", agents: "子代理", plugins: "插件" };
  async function loadCtxParts() {
    const pop = $("#d-context"), id = current, ask = pop._ask = {};
    if (pop._pane !== id) { pop._pane = id; pop._parts = null; }
    pop._error = "";
    drawCtxParts();
    const r = await api(paneURL(id, "context"), { timeout: 8000 }).catch((err) => { if (pop._ask === ask) pop._error = err.message; });
    if (pop._ask !== ask || id !== current) return;
    if (r) pop._parts = r;
    drawCtxParts();
  }
  function drawCtxParts() {
    const pop = $("#d-context"), r = pop._parts, u = $("#ctx-ring")?._ctx || {};
    const used = r?.used || Number(u.used) || 0, win = r?.window || Number(u.capacity || u.window) || 0, parts = r?.parts || [];
    const share = (n) => { const p = n / (win || used) * 100; return p > 0 && p < .1 ? "&lt;0.1%" : p.toFixed(1) + "%"; };
    // Estimated, what the log lists apart is taken from the total: all else is in the messages.
    const name = (p) => p.name === "messages" && r.estimated ? tx("detail.ctxPartRest", "对话及其他")
      : Object.hasOwn(CTX_PARTS, p.name) ? tx("detail.ctxPart." + p.name, CTX_PARTS[p.name]) : p.name;
    const row = (label, n) => `<i></i><span>${esc(label)}</span><b>${ctxTokens(n)}</b><em>${share(n)}</em>`;
    const open = new Set([...pop.querySelectorAll("details[open]")].map((d) => d.dataset.part));
    const at = pop.querySelector("summary:focus-visible")?.parentElement.dataset.part;
    const list = parts.map((p) => !p.items?.length ? `<div data-part="${esc(p.name)}">${row(name(p), p.tokens)}</div>`
      : `<details data-part="${esc(p.name)}"${open.has(p.name) ? " open" : ""}><summary>${row(name(p), p.tokens)}</summary>${p.items.map((it) =>
        `<div><span title="${esc(it.name || "")}">${esc(it.name ? (p.name === "files" ? base(it.name) : it.name) : tx("detail.ctxListIntro", "说明"))}</span><b>${ctxTokens(it.tokens)}</b></div>`).join("")}</details>`).join("");
    const note = pop._error || (!r ? tx("common.loading", "加载中…")
      : [parts.length ? r.estimated && tx("detail.ctxEstimated", "分项为估算值")
        : used > 0 ? tx("detail.ctxNoParts", "没有分项记录，只有总量") : tx("detail.ctxAwaiting", "刚压缩，等待新的用量"),
      r.no_tools && tx("detail.ctxNoTools", "工具没有记录，算在对话里"),
      u.compacted_at && tx("detail.ctxCompactedAt", "最近一次压缩：{time}", { time: formatCalendarTimeCompact(u.compacted_at) })].filter(Boolean).join(" · "));
    setHTML(pop, `<section class="ctx-breakdown"><h3>${esc(tx("detail.ctxTitle", "上下文"))}<span>${ctxTokens(used)}${win ? " / " + ctxTokens(win) : ""}</span></h3>`
      + (parts.length ? `<div class="ctx-bar" aria-hidden="true">${parts.map((p) => `<i data-part="${esc(p.name)}" style="width:${(p.tokens / (win || used) * 100).toFixed(2)}%"></i>`).join("")}</div>`
        + `<div class="ctx-parts">${list}${win > used ? `<div data-part="free">${row(tx("detail.ctxFree", "剩余"), win - used)}</div>` : ""}</div>` : "")
      + (note ? `<p>${esc(note)}</p>` : "") + "</section>");
    if (at) [...pop.querySelectorAll("details")].find((d) => d.dataset.part === at)?.firstElementChild.focus({ preventScroll: true });
  }
  // A chat whose pane's actions say echo (a self-built Codex / Claude Code): a message sent from #composer
  // while it shows, or a launch's first task where its launch said so (first: its pane, not open yet, has
  // nothing to show, and may not be listed yet), shows at once in #pane-echo
  // (after #thread, in its scroller, outside its msgs and cache) until the transcript's user line arrives. Each
  // user line past the newest one this stream drew (its baseline) takes the oldest echo saying the same, one more per
  // repeat (the Hub folds a question sent again before its answer into its line's repeats), and the
  // baseline line takes one per repeat it gains (none seen first: drawn without its line, those are old). Without
  // a baseline (no user line drawn since the stream opened or reset: history not here yet, an
  // empty or new session, another transcript) a user line takes it only if not older than that
  // echo by more than ECHO_CLOCK_SKEW_MS, so history drawn late stays history. A line the view starts past
  // (a long turn's own) takes its echo from the list beside the chat (takeListedEchoes). A failed send
  // takes back its own (its caller restores the draft); one still unseen PANE_ECHO_TTL_MS after
  // the prompt was accepted (late) stays and says so: while the agent works it waits to be taken
  // (Codex logs a message only then), else nobody saw it land, and it can be put away. Slash commands get none.
  // Claude Code logs what waits in its queue, and the Hub lists it (a patch's queued): each entry shows here
  // as queued, with the words of the echo it takes (item.key) if this page sent it, till it leaves the queue.
  // A line takes an echo by its words (echoWords: agents record attachments their own way), so one typed in the
  // terminal, or the next message's, leaves it. The skew allows second-precision times and small drift; a transcript clock further behind
  // leaves a baseline-less echo to its TTL. bind: the run the message went to (its pane's binding as
  // sent); once the pane lists another run, the echo goes (pruneEchoes), never shown in it or taken by its
  // lines. A send nobody can vouch for (00b's unknown) keeps its echo for the transcript, as an answer cut
  // off does; one whose own line came first was that line, the one message, and settles quietly.
  const ECHO_CLOCK_SKEW_MS = 2000;
  const paneEchoes = new Map(); // pane id -> { after: newest user line's offset, -1 none, reps: its repeats, -1 unseen, lines: line (lineKey) -> its sends that took one, items: [{ text, at, after: newest turn at its send, timer, bind, seen, late, key }] }
  const paneQueues = new Map(); // pane id -> the messages waiting in its agent's queue, as last drawn: [{ text, at }]
  let echoStatus = ""; // the open pane's status, by its stream
  let echoCan = { now: false, back: false }; // what its stream says its waiting messages take: sending now, taking back
  const echoBusy = new Set(); // panes one of these is under way in
  let echoSeen = ""; // the pane whose msgs the open chat's stream has drawn since it opened or reset
  // Where a message's turn starts in its transcript: turn_id is "turn-<byte offset of its user line>" (transcript.add).
  const turnAt = (m) => Number(/^turn-(\d+)$/.exec(m?.turn_id || "")?.[1] ?? -1);
  function echoPaneSend(paneId, text, send, first = null, bind = "") {
    const th = $("#thread"), here = view === "pane" && current === paneId && curMode() === "chat";
    const echo = first ?? (here && !!actsOf(find(paneId)).echo);
    if (here) followSentChat(th);
    if (!text.trim() || /^\s*\/[\w-]+(?:\s|$)/.test(text)) return send();
    if (!echo) return here ? runWhileSending(send) : send();
    let q = paneEchoes.get(paneId);
    const ms = echoSeen === paneId ? threadMsgs(th) : [], after = ms.reduce((a, m) => Math.max(a, turnAt(m)), -1);
    if (!q) {
      const u = ms.find((m) => m?.kind === "user" && turnAt(m) === after);
      paneEchoes.set(paneId, q = { after, reps: u ? u.repeats || 0 : -1, lines: new Map(), items: [] });
    }
    const item = { text, at: Date.now(), after, timer: 0, bind: bind || "", seen: false };
    q.items.push(item);
    drawPaneEcho();
    const wait = () => {
      if (q.items.includes(item)) item.timer = setTimeout(() => {
        item.late = true;
        drawPaneEcho();
      }, PANE_ECHO_TTL_MS);
    };
    return send().then((r) => {
      if (r?.queued) dropPaneEcho(paneId, item); // its round was not over: it waits in the Hub (12j)
      else wait();
      return r;
    }, (err) => {
      if (err?.delivery === "unknown") {
        if (item.seen) return;
        wait();
        throw err;
      }
      dropPaneEcho(paneId, item);
      throw err;
    });
  }
  // Echoes of a run the pane no longer lists (bind): dropped, their sends still answering their own composer.
  function pruneEchoes(id) {
    const q = paneEchoes.get(id), v = q && find(id), b = v?.is_agent && v.binding;
    if (!b) return;
    q.items = q.items.filter((it) => {
      if (!it.bind || it.bind === b) return true;
      clearTimeout(it.timer);
      return false;
    });
    if (!q.items.length) paneEchoes.delete(id);
  }
  function dropPaneEcho(paneId, item) {
    const q = paneEchoes.get(paneId), i = q ? q.items.indexOf(item) : -1;
    if (i < 0) return;
    clearTimeout(item.timer);
    q.items.splice(i, 1);
    if (!q.items.length) paneEchoes.delete(paneId);
    if (paneId === current) runUnsent();
    // An end-of-turn box it answered is back with it gone, and takes an answer again.
    for (const b of $("#thread").querySelectorAll(".ask-card[data-next].open button")) b.disabled = false;
    drawPaneEcho();
  }
  const queueKey = (e) => e.at + "\n" + e.text;
  // A user line, in whichever transcript: its turn's id and its time.
  const lineKey = (id, at) => id + "\n" + (at || 0);
  // What a message says, however its agent logs it: its lines and its files, but no images (Claude Code takes their
  // paths out, leaving marks and a bare "附件："), nor spacing.
  function echoWords(text) {
    const { bodyRaw, files, videos } = parseUserParts(text);
    return [...bodyRaw.replace(/\[Image #\d+\]|\[image\]|\n附件：\s*$|^附件：\s*$/g, "").split("\n"), ...files, ...videos]
      .map((l) => l.replace(/\s+/g, "")).filter(Boolean).join("\n");
  }
  // Whether a message has images: an echo names them, an entry of the queue has them marked, or left as a bare "附件：".
  function echoHasImage(text, marked) {
    return !!(marked || parseUserParts(text).imgs.length || /\[Image #\d+\]|(?:^|\n)附件：\s*$/.test(text));
  }
  // The queue as now listed: an entry new to it takes the oldest echo saying the same; an echo whose entry left goes
  // with it (taken: its line, here or a patch later, is no other's, q.left; or withdrawn), unless it is being sent again
  // (q.resend, withdrawQueued): it waits for its new entry. An entry known to be an ended run's (old) stays so.
  // changed: the queue is another.
  function syncPaneQueue(id, queued) {
    const was = new Map((paneQueues.get(id) || []).map((e) => [queueKey(e), e])), q = paneEchoes.get(id), items = q?.items || [];
    const list = queued.map((e) => was.get(queueKey(e)) || { ...e }), now = new Set(list.map(queueKey));
    if (q) {
      const t = Date.now(), gone = [...was.values()].filter((e) => !e.old && !now.has(queueKey(e)) && !q.resend?.has(queueKey(e))); // an old one's echo is still here for its line
      q.left = [...(q.left || []), ...gone.map((e) => ({ words: echoWords(e.text), t }))];
    }
    list.bind = find(id)?.binding;
    if (list.length) paneQueues.set(id, list);
    else paneQueues.delete(id);
    for (const it of items.filter((x) => x.key && !now.has(x.key))) {
      if (q.resend?.has(it.key)) it.key = "";
      else takeEcho(items, it);
    }
    for (const e of list) {
      const key = queueKey(e), words = echoWords(e.text);
      if (was.has(key) || items.some((x) => x.key === key)) continue;
      const image = echoHasImage(e.text, e.image);
      const same = items.filter((x) => !x.key && echoWords(x.text) === words && echoHasImage(x.text) === image);
      // More images saying the same than this page sent: whose is whose nobody can tell, and a wrong one would be sent again.
      if (!same.length || image && list.filter((x) => !was.has(queueKey(x)) && !items.some((y) => y.key === queueKey(x))
        && echoHasImage(x.text, x.image) && echoWords(x.text) === words).length > same.length) continue;
      const it = same[0];
      it.key = key;
      it.seen = true;
      clearTimeout(it.timer);
    }
    return list.length !== was.size || list.some((e) => !was.has(queueKey(e)));
  }
  function takeEcho(items, it) {
    items.splice(items.indexOf(it), 1);
    it.seen = true;
    clearTimeout(it.timer);
  }
  // Its agent rests, so nothing waits in its queue: what is still listed is an ended run's, never shown again, and an
  // echo of it is one nobody saw land.
  function retireQueue(id) {
    for (const e of paneQueues.get(id) || []) e.old = true;
    for (const it of paneEchoes.get(id)?.items || []) if (it.key) { it.key = ""; it.late = true; }
  }
  const echoResting = () => echoStatus === "idle" || echoStatus === "done";
  // After each draw of pane `id`'s msgs: the user lines that arrived take the echoes saying the same (queued: what
  // waits in its agent's queue).
  function syncPaneEcho(id, msgs, queued = []) {
    const fresh = echoSeen !== id;
    echoSeen = id;
    const n = paneEchoes.get(id)?.items.length || 0;
    pruneEchoes(id);
    const changed = syncPaneQueue(id, queued);
    if (fresh && echoResting()) retireQueue(id);
    const q = paneEchoes.get(id);
    if (!q) { if (n || changed || fresh) drawPaneEcho(); return; }
    if (fresh) { // kept from an earlier stream: maybe another transcript's offsets
      q.after = -1;
      for (const it of q.items) it.after = -1;
    }
    const known = q.after >= 0;
    takeListedEchoes(q, msgs);
    for (const m of msgs) {
      const at = m?.kind === "user" ? turnAt(m) : -1, r = m?.repeats || 0;
      if (at < 0 || at < q.after) continue;
      // Sends it stands for past the baseline: a newer line all 1 + r; the baseline's own, the repeats it gained.
      const key = lineKey(m.turn_id, m.started_at), had = q.lines.get(key) || 0;
      let k = at > q.after ? 1 + r - had : q.reps < 0 ? 0 : r - q.reps;
      q.reps = at > q.after ? r : Math.max(q.reps, r);
      q.after = at;
      if (k <= 0 || !q.items.length) continue;
      const words = echoWords(m.text || ""), sends = k;
      for (let i; k > 0 && (i = q.left.findIndex((x) => x.words === words && Date.now() - x.t < ECHO_CLOCK_SKEW_MS)) >= 0; k--) q.left.splice(i, 1);
      const free = q.items.filter((it) => k && !it.key
        && (known || !(m.started_at > 0 && m.started_at < it.at - ECHO_CLOCK_SKEW_MS)));
      const same = free.filter((it) => echoWords(it.text) === words).slice(0, k);
      // None: several queued ones may have gone as one line.
      const within = (it) => { const w = echoWords(it.text); return w && `\n${words}\n`.includes(`\n${w}\n`); };
      const took = same.length ? same : free.filter(within), used = sends - k + Math.min(took.length, k);
      if (used) q.lines.set(key, had + used);
      for (const it of took) takeEcho(q.items, it);
    }
    if (!q.items.length) paneEchoes.delete(id);
    if (q.items.length !== n || changed || fresh) drawPaneEcho();
  }
  // The Hub reads a long log only so far back, so a view may start past the line of the turn it begins in, or past whole
  // turns. The list beside the chat has every line of the log: those the view starts past take their echoes by it, by the
  // time they were sent. A line takes one only once (q.lines), however often the chat is opened. A long one is listed cut
  // short (the Hub's clip) and told by its start; where echoes of different words start so, only its whole line tells.
  // ponytail: a cut line sent elsewhere passes for this page's with the same first 300 bytes; list a hash if that happens.
  function takeListedEchoes(q, msgs) {
    const ov = sessCardOf($("#thread"))?.ov, turns = ov?.turns || [], head = turnAt(msgs[0]);
    const drawn = msgs.some((m) => m?.kind === "user" && turnAt(m) === head);
    for (const t of turns) {
      const at = turnAt({ turn_id: t.id }), key = lineKey(t.id, t.started_at);
      if (at > head || at === head && drawn) break;
      if (t.reply || q.lines.has(key)) continue;
      const free = q.items.filter((it) => !it.key && at > it.after && t.started_at >= it.at - ECHO_CLOCK_SKEW_MS);
      if (!free.length) continue;
      const cut = t.text.length > 100 && t.text.endsWith(" …"), words = echoWords(cut ? t.text.slice(0, -2) : t.text);
      const says = (w) => cut ? words && w.startsWith(words) : w === words;
      const same = free.filter((it) => says(echoWords(it.text)));
      if (!same.length) continue;
      const left = q.left.findIndex((x) => says(x.words)); // one that left the queue, its echo gone with it
      const sure = left >= 0 || new Set(same.map((it) => echoWords(it.text))).size === 1;
      q.lines.set(key, sure ? 1 : 0);
      if (left >= 0) q.left.splice(left, 1);
      else if (sure) takeEcho(q.items, same[0]);
    }
    q.left = q.left.filter((x) => !ov || (x.ov ??= ov) === ov || Date.now() - x.t < ECHO_CLOCK_SKEW_MS); // kept till a newer list is read
  }
  // The list beside the open chat came anew: a line in it may be an echo's.
  function echoListed() {
    if (echoSeen === current && paneEchoes.has(current)) $("#thread")._chatView?.draw(null);
  }
  // The open pane's stream says its status: what an echo still here waits for reads by it.
  function setEchoStatus(status) {
    if (status === echoStatus) return;
    echoStatus = status;
    if (echoResting()) retireQueue(current);
    if (paneEchoes.has(current) || paneQueues.has(current)) drawPaneEcho();
  }
  // Its stream says what the waiting messages take now (live's send_now, withdraw).
  function setEchoCan(lv) {
    const now = !!lv?.send_now, back = !!lv?.withdraw;
    if (now === echoCan.now && back === echoCan.back) return;
    echoCan = { now, back };
    if (paneEchoes.has(current) || paneQueues.has(current)) drawPaneEcho();
  }
  // A stop or send-now may give messages back after another session has taken the pane.
  // Return them to the draft and echoes that were there at the time of the command.
  function returnUnsentTo(id) {
    const scope = paneSid(id) || "p:" + id, q = paneEchoes.get(id), binding = find(id)?.binding;
    return (r) => {
      const unsent = r?.unsent || [], kept = r?.requeued || []; // kept: they wait in its queue now (12j)
      if (q && binding === find(id)?.binding && scope === (paneSid(id) || "p:" + id)) {
        for (const t of [...unsent, ...kept]) dropPaneEcho(id, q.items.find((it) => it.text === t));
      }
      if (!unsent.length) return;
      paneComposer.putBack(scope, unsent.join("\n\n"));
      toast([tx("detail.unsentBack", "还没被取走的消息已放回输入框"), r.warning].filter(Boolean).join("\n"), "attn");
    };
  }
  // Has the open pane's waiting messages taken now (all of them: neither agent takes one alone).
  async function sendQueuedNow() {
    const id = current, c = paneCmd(find(id));
    if (!c || echoBusy.has(id)) return;
    echoBusy.add(id);
    drawPaneEcho();
    try {
      const restore = returnUnsentTo(id);
      restore(await sessionCommand(c, "send-now"));
    } catch (err) {
      toast(err.message, "attn");
    } finally {
      echoBusy.delete(id);
      drawPaneEcho();
    }
  }
  // Takes queued entry e back into the composer. The agent gives its whole queue back and the Hub sends the others
  // again, in this page's own words where it has them (an image's path); one it could not goes to the composer too.
  async function withdrawQueued(e) {
    const id = current, v = find(id), c = paneCmd(v), scope = paneSid(id) || "p:" + id, q = paneEchoes.get(id);
    if (!c || echoBusy.has(id)) return;
    const own = new Map((q?.items || []).filter((it) => it.key).map((it) => [it.key, it.text]));
    const listed = (paneQueues.get(id) || []).filter((x) => !x.old), others = listed.filter((x) => queueKey(x) !== queueKey(e)), words = {};
    for (const x of others) if (own.has(queueKey(x))) words[x.at] = own.get(queueKey(x));
    const mine = own.get(queueKey(e)), text = mine ?? e.text.replace(/\n?附件：\s*$/, "");
    const putBack = (t) => { if (t) paneComposer.putBack(scope, t); };
    // Those sent again: listed soon, or nobody saw them land.
    const awaitResent = () => { for (const it of q?.items || []) if (!it.key || q.resend?.has(it.key)) it.late = true; };
    echoBusy.add(id);
    if (q) q.resend = new Set(others.map(queueKey));
    drawPaneEcho();
    try {
      const r = await sessionCommand(c, "withdraw", { at: e.at, text: e.text, words });
      const unsent = r?.unsent || [], unsure = r?.unsure || [], says = [];
      for (const x of listed) x.moved = true; // till the stream lists the queue as it now is
      for (const x of unsent) dropPaneEcho(id, (q?.items || []).find((it) => it.text === x.text));
      awaitResent();
      putBack([...(r?.taken ? [] : [text]), ...unsent.map((x) => x.text)].join("\n\n"));
      if (r?.taken) says.push(tx("detail.withdrawTaken", "这条消息刚被取走，没能撤回"));
      else if (e.image && mine == null) says.push(tx("detail.withdrawImage", "已撤回；原来的图片需要重新添加"));
      if (unsure.length) says.push(tx("detail.withdrawUnsure", "另一条待送达的消息没法确定是否重新发出，请到终端核对：{text}", { text: unsure[0].text }));
      if (unsent.length) says.push(tx("detail.withdrawUnsent", "其余待送达的消息没能重新发出，已放回输入框"));
      if (r?.warning) says.push(r.warning);
      if (says.length) toast(says.join("\n"), "attn");
    } catch (err) {
      // No word of what became of it (the network, a gateway): its text is kept, to be checked first.
      const unknown = !err?.code && !(err?.status < 500);
      if (unknown) { awaitResent(); putBack(text); } else if (q) q.resend = null;
      toast(unknown ? tx("detail.withdrawUnknown", "没法确定是否已撤回；文字已放回输入框，请先核对它是否还在等待送达，再决定是否发送") : err.message, "attn");
    } finally {
      echoBusy.delete(id);
      drawPaneEcho();
    }
  }
  // What the open pane shows as not taken yet: its agent's queue (this page's own by its echo), then the echoes not in it.
  function paneEchoItems() {
    if (view !== "pane" || !current) return [];
    const items = paneEchoes.get(current)?.items || [], queued = (paneQueues.get(current) || []).filter((e) => !e.old);
    return [...queued.map((e) => ({ text: items.find((it) => it.key === queueKey(e))?.text ?? (e.text.replace(/\n?附件：\s*$/, "") || tx("quote.imageBracket", "[图片]")), entry: e, st: "queued" })),
      ...items.filter((it) => !it.key).map((it) => ({ text: it.text, item: it, st: !it.late && !(echoCan.now && !queued.length) ? "sending" : echoResting() ? "unconfirmed" : "waiting" }))];
  }
  // last: the last of those waiting, where sending them all now is offered (sendNowKeys): by Claude Code's own key, which
  // ends the turn only where it must, or by the Esc that always ends Codex's. What Claude Code's queue lists, or Codex's
  // screen (it lists none), goes in once the step ends.
  function echoStateHTML({ st }, last, many) {
    const busy = echoBusy.has(current) || (paneQueues.get(current) || []).some((e) => e.moved);
    const act = (name, label) => `<button type="button" data-echo-${name}${busy ? " disabled" : ""}>${esc(label)}</button>`;
    const cutIn = find(current)?.kind === "codex";
    const now = last && echoCan.now ? act("now", cutIn ? (many ? tx("detail.echoCutInAll", "打断并全部发送") : tx("detail.echoCutIn", "打断并发送"))
      : many ? tx("detail.echoAllNow", "全部立即发送") : tx("detail.echoNow", "立即发送")) : "";
    if (st === "queued" || (st === "waiting" && cutIn && echoCan.now)) return esc(tx("detail.echoQueued", "当前步骤结束后送达")) + now + (st === "queued" && echoCan.back ? act("back", tx("detail.echoBack", "撤回")) : "");
    if (st === "waiting") return esc(tx("detail.echoWaiting", "已送出，等待接收")) + now;
    if (st === "sending") return esc(tx("detail.sending", "发送中"));
    const tip = esc(canViewTerminal(find(current)) ? tx("detail.echoUnseen", "还没在会话记录里看到这条消息，请先检查终端，再决定是否重发")
      : tx("detail.sendUnknown", "没法确定这条消息是否已经送到；请先在会话里核对，再决定是否重发"));
    return `<span title="${tip}">${esc(tx("detail.echoUnconfirmed", "未确认送达"))}</span>`
      + act("draft", tx("detail.echoDraft", "放回输入框")) + `<button type="button" data-echo-close>${esc(tx("detail.echoClose", "移除"))}</button>`;
  }
  // The open pane's echoes, drawn like its user messages (renderTurnBlock), each with how far it got. A thread at its
  // bottom stays there (one not drawn yet, or to be put back where it was read, is left to its own draw).
  function drawPaneEcho() {
    const box = $("#pane-echo"), th = $("#thread");
    if (!box) return;
    if (!box._echoBound) bindPaneEcho(box, th);
    if (view === "pane" && current) pruneEchoes(current);
    const items = paneEchoItems(), waiting = items.filter((it) => it.st === "queued" || it.st === "waiting");
    const was = !!th.childElementCount && !th._restore && nearBottom(th);
    box._pane = current;
    box.hidden = !items.length;
    box.innerHTML = items.map((it, i) => echoBubbleHTML(it.text, box, -1 - i)
      + `<div class="pane-echo-st">${echoStateHTML(it, it === waiting.at(-1), waiting.length > 1)}</div>`).join("");
    if (items.length) syncExpandedPrompts(box);
    box._items = items;
    box._h = box.offsetHeight;
    stick(th, was);
    syncRunLine();
  }
  function echoBubbleHTML(text, box, idx) {
    const parts = parseUserParts(text), media = renderUserAttachments(parts);
    const bubble = renderWorkerUserBubble(parts, box, idx, false, "");
    return media && !parts.hasBubbleContent ? `<div class="msg user is-media-only">${media}</div>`
      : media ? `<div class="mine-group">${media}${bubble}</div>` : bubble;
  }
  // An image loading in the echo grows it: the thread keeps to its bottom if it was there before (within nearBottom's
  // 80px once the growth is taken off).
  function bindPaneEcho(box, th) {
    box._echoBound = true;
    box.addEventListener("click", (e) => {
      const btn = e.target.closest?.("[data-echo-close], [data-echo-draft], [data-echo-now], [data-echo-back]");
      if (!btn || box._pane !== current) return;
      const it = box._items[[...box.querySelectorAll(".pane-echo-st")].indexOf(btn.parentElement)];
      if (btn.hasAttribute("data-echo-now")) sendQueuedNow();
      else if (btn.hasAttribute("data-echo-back")) it?.entry && withdrawQueued(it.entry);
      else if (it?.item) {
        if (btn.hasAttribute("data-echo-draft")) { // its files as chips: in the text they would run into what the draft has
          const { body, paths, suffix } = splitUserAttachmentBlock(it.item.text), key = paneSid(current) || "p:" + current;
          if (paths.every((p) => /^(?:~?\/|[A-Za-z]:\\)/.test(p))) paneComposer.putBack(key, body + suffix, paths.map(sentFile));
          else paneComposer.putBack(key, it.item.text); // words of the user's own under that heading
        }
        dropPaneEcho(box._pane, it.item);
      }
    });
    box.addEventListener("load", () => {
      const grew = box.offsetHeight - (box._h || 0), sc = scroller(th);
      box._h = box.offsetHeight;
      stick(th, grew > 0 && sc.scrollHeight - sc.scrollTop - sc.clientHeight - grew < 80);
    }, { capture: true, passive: true });
  }
  function openChat(id) {
    const th = $("#thread");
    leaveChatFeed(th);
    clearCtxUsage();
    if (lastLive?.status === "blocked" && find(id)?.status !== "blocked") clearDetailLive(); // a dialog answered while I was away
    if (streamRetryTimer) { clearTimeout(streamRetryTimer); streamRetryTimer = 0; }
    if (stream) { try { stream.close(); } catch {} stream = null; }
    const cacheKey = "p:" + id;
    const chat = { pane: id }; // this pane's view on its chat's feed (11-chat-feed), shared with a Worker drawer showing it
    const alive = () => id === current && curMode() === "chat" && th._chatView === chat;
    echoSeen = ""; // msgs shown till this stream draws (cache) are no echo baseline
    echoStatus = find(id)?.status || "";
    echoCan = { now: false, back: false };
    th._queued = [];
    if (paneQueues.get(id)?.bind !== find(id)?.binding) paneQueues.delete(id); // another run's
    drawPaneEcho();
    let receivedPatch = false;
    let got = false; // a patch since this connection, or the transcript it reads, began
    // Remember the run before reading. The list can change even between a patch and its first paint.
    let reading = paneRun(id);
    chat.hasCurrentRun = () => got && reading === paneRun(id);
    chat.run = null; // only messages drawn from this read can answer (wrapCurrent)
    th._tasks = null; // a new feed supplies its own proposals, even when the pane is reused without a reset
    const stampRun = () => {
      if (!got || chat.run != null) return;
      chat.run = reading;
      chat.recheck();
    };
    const redraw = () => {
      if (!alive()) return;
      if (!receivedPatch && !th._msgs && !th._opening && th._renderedCacheKey === cacheKey) primeThread(th, cacheKey); // still the kept messages
      else drawThread(threadMsgs(th), th, undefined, { cacheKey });
      stampRun();
    };
    clearStartupFallback(th);
    const pages = { url: paneURL(id, "earlier") + "?", work: paneURL(id, "work") + "?" };
    const before = c => pages.url + "before=" + c;
    const bindPages = () => resetEarlier(th, before, cacheKey, { ...pages, run: reading });
    // Paging and the overview start over now, the messages with a new connection's first patch.
    pages.reread = () => {
      openPages(true);
      chat.run = null;
      got = false;
      if (chat.feed && !chat.feed.dead) openChatFeedES(chat.feed);
    };
    const openPages = (fresh) => {
      // Returning directly from home can keep this pane's DOM. A different
      // run or a rejected log must start with fresh cursors and overview.
      if (fresh) {
        th._earlierIdentity = "";
        clearThreadEarlierCache(cacheKey);
        clearSessCard(sessCardOf(th));
      }
      bindPages();
      openSessCard(sessCardOf(th), paneURL(id, "overview"));
    };
    openPages(th._earlierIdentity === cacheKey && (th._earlierTerminal || th._pages?.run !== reading));
    openChatPlace(th, "p:" + id);
    th._redraw = redraw;
    if (!th._msgs && !th._opening && !(th._renderedCacheKey === cacheKey && th._sig)) primeThread(th, cacheKey);
    else restorePlan(th);
    const suggest = paneSuggester(paneInputEl(), id, alive);
    let drawnOlder = null;
    const showPane = (msgs) => {
      keepThread(cacheKey, msgs, got ? reading : "", th._serverPlan === undefined ? undefined : th._msgs?.length);
      keepThreadPlan(cacheKey, th._serverPlan || null);
      if (th._older?.length) keepThreadEarlier(cacheKey, msgs, th._olderEarlier, th._pages?.log);
      if (th._reading && th._grp?.list === th._reading.messages) syncReadingTail(th);
      else drawThread(msgs, th, undefined, { cacheKey });
      if (th._older && th._older !== drawnOlder) loadOpenWork(th);
      drawnOlder = th._older;
      if (!th._chunking) th._renderedCacheKey = cacheKey;
      stampRun();
      syncPaneEcho(id, msgs, th._queued || []);
      suggest.turn(msgs);
    };
    let metaAgent = false;
    let metaStatus = "";
    chat.draw = (msgs) => { if (alive()) showPane(msgs !== null ? msgs : threadMsgs(th)); };
    // A new connection (the feed's own reconnect too) may carry no usage, so drop the old one.
    chat.open = () => { if (alive()) clearCtxUsage(); };
    chat.reset = () => {
      if (!alive()) return;
      clearCtxUsage();
      const pop = $("#d-context");
      if (pop?._ask) {
        pop._ask = null;
        if (isPopoverShown(pop)) pop.hidePopover();
      }
      reading = paneRun(id);
      chat.run = null;
      got = false;
      keepThread(cacheKey, threadCache.get(cacheKey)); // of a run no longer known
      echoSeen = ""; // another transcript: its offsets start over
      th._queued = []; // and its queue
      th._tasks = null; // and what it proposed
      paneQueues.delete(id);
      drawPaneEcho();
      suggest.turn([]); // and the old one's turn, with any answer on its way, is past
      // another transcript: paging starts over
      th._earlierIdentity = "";
      bindPages();
      if (!receivedPatch) clearSessCard(sessCardOf(th)); // even an overview that arrived before the first patch
      if (th._opening && !th._msgs?.length) {
        th._msgs = null;
        th._base = undefined;
        return; // keep the actual first bubble in place, outside the transcript cache
      }
      if (!receivedPatch && ((th._renderedCacheKey === cacheKey && !!(th._blocks || th._sig)) || (th._tailCacheKey === cacheKey && !!th._chunking))) {
        th._msgs = null;
        th._base = undefined;
        if (th._grp) drawThread(th._grp.list, th, undefined, { cacheKey }); // the kept messages stay till the first patch, their list and proposals go
        return;
      }
      if (receivedPatch) clearThreadEarlierCache(cacheKey);
      const place = th._restore, expanded = th._expandedPromptKeys;
      resetChat({ preserveBriefPref: true, preserveTlState: true, cacheKey });
      if (!receivedPatch) { th._restore = place; th._expandedPromptKeys = expanded; }
    };
    chat.meta = (meta) => {
      if (!alive()) return;
      suggest(meta);
      const v = find(id);
      const w = findWorkerForPane(id, v);
      metaAgent = !!(meta && meta.kind && meta.status !== "shell");
      metaStatus = meta?.status || "";
      if (metaStatus) setEchoStatus(metaStatus); // before the first patch: the sidebar's may be behind
      if (meta && meta.structured === true) {
        syncStartupStatus(th, meta.status || "", { structured: true });
        return;
      }
      if (meta && meta.status && !th._msgs?.length) {
        syncStartupStatus(th, meta.status);
      }
      if (meta && meta.structured === false && !th._msgs?.length && (isKnownAgentPane(id, v, w) || metaAgent || isMetaPending(v))) {
        scheduleStartupFallback(th, {
          task: w?.task || "",
          paneId: id,
          scope: "detail",
          isAlive: alive,
          liveAgent: (v && v.is_agent) ? v : { status: w?.status || (meta?.status && meta.status !== "shell" ? meta.status : "starting"), created_at: w?.created_at },
          supW: w,
          status: metaStatus,
        });
        renderStartupPlaceholder(th, w?.task || "");
      }
    };
    chat.checkLaunch = () => {
      if (alive() && chat.hasCurrentRun()) ncReadFirst(id, find(id), th._msgs);
    };
    // The feed applied a patch (or an older computer's whole list) to th.
    chat.applied = () => {
      receivedPatch = got = true;
      if (ncPending.size) chat.checkLaunch();
      // A redraw of the local turn (including after reconnect) isn't an acknowledgement.
      if (th._opening && th._msgs?.some((m) => m.kind === "user")) {
        clearTimeout(th._opening.timer);
        ncTurns.delete(id);
        th._opening = null;
        ncNotice(null);
        scheduleLiveUpdates(LIVE_HEAD);
      }
      if (th._msgs?.length) clearStartupFallback(th);
      chat.recheck();
      // /new may reuse the pane. Rebind its reading position only once the
      // messages are from the run now listed, never from the prior cache.
      if (got && chat.run == null) {
        const key = sidOf(find(id));
        if (key && key !== th._placeKey) {
          openChatPlace(th, key, !!th._restore?.land);
          th._fresh = true;
        }
      }
    };
    // The pane is listed under another run than these messages were drawn under: the list was behind them, or they are
    // the run's it left. Only a new connection tells, reading what the pane runs as it opens.
    chat.recheck = () => {
      if (th._opening && !ncOpening(id, find(id))) resetChat({ cacheKey });
      if (!got) return;
      if (reading === paneRun(id)) {
        if (chat.run != null) suggest.recheck?.();
        return;
      }
      suggest.turn([]);
      reading = paneRun(id);
      pages.reread();
    };
    chat.log = (d) => {
      if (!alive()) return;
      drawFallback(d.text, {
        isAlive: alive,
        paneId: id,
        metaAgent,
        status: metaStatus,
        alert: d.alert,
        bootOnly: d.boot_only,
        ready: d.ready,
        detail: d.detail,
      });
    };
    chat.live = (lv) => {
      if (!alive()) return;
      if (lv && lv.status) {
        metaStatus = lv.status;
        setEchoStatus(lv.status);
        setEchoCan(lv);
        if (!th._msgs?.length) syncStartupStatus(th, lv.status, lv);
      }
      drawLive(lv);
      landOnReply(th);
    };
    chat.usage = (u) => {
      if (alive()) drawCtxUsage(u, id);
      if (alive() && isPopoverShown($("#d-context"))) loadCtxParts();
    };
    chat.tasks = (list) => {
      if (!alive()) return;
      th._tasks = { run: reading, list: Array.isArray(list) ? list : [] };
      if (!chat.pending) redrawTasks(); // else with the draw on its way
    };
    chat.gone = () => {
      if (!alive()) return;
      flushThreadStreamPacer(th);
      clearStartupFallback(th);
      const needRedraw = !!(th._msgs?.length && typeof th._redraw === "function" && (th._lastLiveWorking || !th._isEnded));
      clearDetailLive();
      if (needRedraw) th._redraw();
      $("#gone").hidden = false;
      if (th._pages) th._pages.reread = null; // no feed to read it on, till it is opened again
      closeStream();
    };
    joinChatFeed(th, paneURL(id, "chat"), chat, find(id)?.binding);
  }
  // Threads on a .viewer.chatbg scroll the viewer around them.
  const scroller = (el) => el.closest(".viewer.chatbg") || el;
  const nearBottom = (el) => { const s = scroller(el); return !el._reading && s.scrollHeight - s.scrollTop - s.clientHeight < 80; };

  const THREAD_PIN_DELAYS = [120, 240, 360, 600, 1000];
  const activeThreadScrollPins = new Set();

  function bindThreadScrollPinAbort(sc) {
    if (!sc || sc._pinAbortBound || typeof sc.addEventListener !== "function") return;
    sc._pinAbortBound = true;
    const abortByGesture = (ev) => {
      letChatEndGo();
      if (chatGlide && scroller(chatGlide.el) === sc) {
        endChatGlide();
        if (ev.type.startsWith("touch") || ev.pointerType === "touch") {
          glideTouched = true;
          glideTouchedAt = performance.now();
        }
      }
      // A second flick can reach the top during the previous prepend's scroll guard.
      const target = earlierScrollTargets.get(sc);
      if (target && isChatPage(target.el)) target.userUntil = programmaticScrollUntil;
      const el = sc._activePinEl;
      if (el && el._scrollPin) {
        cancelThreadScrollPin(el, { userAction: true });
      }
      const streamEl = sc._activeStreamEl || el;
      if (streamEl && streamEl._streamFollowBottom) {
        stopStreamBottomFollow(streamEl, { userAction: true });
      }
      if (el && typeof el._onUserScrollAbort === "function") {
        el._onUserScrollAbort(ev);
      } else if (typeof sc._onUserScrollAbort === "function") {
        sc._onUserScrollAbort(ev);
      }
    };
    sc.addEventListener("wheel", abortByGesture, { passive: true });
    sc.addEventListener("touchstart", abortByGesture, { passive: true });
    sc.addEventListener("touchmove", abortByGesture, { passive: true });
    sc.addEventListener("pointerdown", abortByGesture, { passive: true });
    sc.addEventListener("keydown", (ev) => {
      const k = ev?.key;
      if (k === "ArrowUp" || k === "ArrowDown" || k === "PageUp" || k === "PageDown" || k === "Home" || k === "End" || k === " ") {
        abortByGesture(ev);
      }
    }, { passive: true });
    sc.addEventListener("scroll", () => {
      const streamEl = sc._activeStreamEl;
      if (streamEl && streamEl._streamFollowBottom && !streamEl._streamScrollApplying) {
        const st0 = sc.scrollTop;
        const sh0 = sc.scrollHeight;
        const ch0 = sc.clientHeight;
        const dist0 = sh0 - st0 - ch0;
        if (streamEl._streamHasWrittenST && st0 < streamEl._streamLastWrittenST - 4 && dist0 > 8) {
          stopStreamBottomFollow(streamEl, { userAction: true });
        } else if (streamEl._streamHasWrittenST && st0 > streamEl._streamLastWrittenST + 4) {
          streamEl._streamLastWrittenST = Math.min(st0, Math.max(0, sh0 - ch0));
        }
      }
      const el = sc._activePinEl;
      const pin = el?._scrollPin;
      if (!pin || pin.sc !== sc || pin.applying) return;
      const st = sc.scrollTop;
      const sh = sc.scrollHeight;
      const ch = sc.clientHeight;
      if (pin.mode === "bottom") {
        const distBottom = sh - st - ch;
        if (pin.hasWritten && st < pin.lastWrittenST - 4 && distBottom > 8) {
          cancelThreadScrollPin(el, { userAction: true });
          if (el.id === "wd-thread") el._trackedAtBottom = false;
          return;
        }
        if (pin.hasWritten && st > pin.lastWrittenST + 4) {
          pin.lastWrittenST = Math.min(st, Math.max(0, sh - ch));
        }
        return;
      }
      if (pin.mode === "anchor" && st !== pin.lastWrittenST) reconcileThreadScrollPin(el, true);
    }, { passive: true });
    sc.addEventListener("load", () => {
      const el = sc._activePinEl;
      if (el && el._scrollPin) reconcileThreadScrollPin(el);
    }, { capture: true, passive: true });
  }

  function setDetailsOpenProgrammatic(det, wantOpen) {
    if (!det) return false;
    const next = !!wantOpen;
    if (!!det.open === next) return false;
    if (det._progToggleTimer) {
      clearTimeout(det._progToggleTimer);
      det._progToggleTimer = 0;
    }
    det._programmaticToggle = true;
    det.open = next;
    if (det._programmaticToggle && typeof setTimeout === "function") {
      det._progToggleTimer = setTimeout(() => {
        det._progToggleTimer = 0;
        det._programmaticToggle = false;
      }, 0);
    }
    return true;
  }
  function consumeProgrammaticToggle(det) {
    if (!det || !det._programmaticToggle) return false;
    det._programmaticToggle = false;
    if (det._progToggleTimer) {
      clearTimeout(det._progToggleTimer);
      det._progToggleTimer = 0;
    }
    return true;
  }

  function cancelFoldRevealScroll(sc) {
    if (!sc || typeof sc._foldRevealCancel !== "function") return;
    const fn = sc._foldRevealCancel;
    sc._foldRevealCancel = null;
    try { fn(); } catch {}
  }

  function estimateFoldExpandedBottom(foldEl, foldRect) {
    if (!foldEl || !foldRect) return 0;
    let extra = 0;
    let shell = null;
    try {
      shell = foldEl.querySelector?.(":scope > .tl-rail-shell, :scope > .wd-task-fold-shell, :scope > .tl-det-shell") || null;
    } catch {}
    if (!shell && foldEl.children) {
      for (const ch of foldEl.children) {
        const cl = ch?.classList;
        if (cl && (cl.contains("tl-rail-shell") || cl.contains("wd-task-fold-shell") || cl.contains("tl-det-shell"))) {
          shell = ch;
          break;
        }
      }
    }
    if (shell && typeof shell.getBoundingClientRect === "function") {
      const shellH = shell.getBoundingClientRect().height || 0;
      const inner = shell.querySelector?.(".tl-rail-inner, .wd-task-fold-body, .tl-detail") || shell.firstElementChild;
      let targetH = 0;
      if (inner) {
        let mt = 0, mb = 0;
        if (typeof getComputedStyle === "function") {
          try {
            const cs = getComputedStyle(inner);
            mt = parseFloat(cs.marginTop) || 0;
            mb = parseFloat(cs.marginBottom) || 0;
          } catch {}
        }
        targetH = Math.max(inner.scrollHeight || 0, inner.offsetHeight || 0) + mt + mb;
      }
      const clip = shell.firstElementChild;
      if (clip) targetH = Math.max(targetH, clip.scrollHeight || 0);
      extra = Math.max(0, targetH - shellH);
    }
    return foldRect.bottom + extra;
  }

  function scrollExpandedFoldIntoView(threadEl, foldEl, headEl = null) {
    if (!threadEl || !foldEl) return false;
    const sc = scroller(threadEl);
    if (!sc || typeof foldEl.getBoundingClientRect !== "function" || typeof sc.getBoundingClientRect !== "function") return false;
    cancelFoldRevealScroll(sc);
    const schedFrame = typeof requestAnimationFrame === "function"
      ? requestAnimationFrame
      : (cb) => setTimeout(() => cb(typeof performance !== "undefined" ? performance.now() : Date.now()), 0);
    const cancelFrame = typeof cancelAnimationFrame === "function" ? cancelAnimationFrame : clearTimeout;

    let cancelled = false;
    let rafId = 0;
    const onUserInterrupt = () => cancel();
    const onKeyInterrupt = (ev) => {
      const k = ev?.key || "";
      if (k === "ArrowUp" || k === "ArrowDown" || k === "PageUp" || k === "PageDown" || k === "Home" || k === "End" || k === " ") {
        cancel();
      }
    };
    const cleanup = () => {
      if (rafId) { cancelFrame(rafId); rafId = 0; }
      sc.removeEventListener?.("wheel", onUserInterrupt);
      sc.removeEventListener?.("touchstart", onUserInterrupt);
      sc.removeEventListener?.("touchmove", onUserInterrupt);
      sc.removeEventListener?.("pointerdown", onUserInterrupt);
      if (typeof window !== "undefined") window.removeEventListener?.("keydown", onKeyInterrupt);
      if (sc._foldRevealCancel === cancel) {
        sc._foldRevealCancel = null;
        sc._foldRevealDriving = false;
      }
    };
    const cancel = () => {
      if (cancelled) return;
      cancelled = true;
      cleanup();
    };
    sc._foldRevealCancel = cancel;
    sc.addEventListener?.("wheel", onUserInterrupt, { passive: true });
    sc.addEventListener?.("touchstart", onUserInterrupt, { passive: true });
    sc.addEventListener?.("touchmove", onUserInterrupt, { passive: true });
    sc.addEventListener?.("pointerdown", onUserInterrupt, { passive: true });
    if (typeof window !== "undefined") window.addEventListener?.("keydown", onKeyInterrupt, { passive: true });

    const measureAndDrive = () => {
      rafId = 0;
      if (cancelled || foldEl.isConnected === false || sc.isConnected === false) { cleanup(); return; }
      const scRect = sc.getBoundingClientRect();
      if (!scRect || scRect.height <= 0) { cleanup(); return; }
      const foldRect = foldEl.getBoundingClientRect();
      const headRect = (headEl && typeof headEl.getBoundingClientRect === "function")
        ? headEl.getBoundingClientRect()
        : foldRect;
      const targetBottom = estimateFoldExpandedBottom(foldEl, foldRect);
      const padBottom = 16;
      const padTop = 16;
      if (targetBottom <= scRect.bottom - 6) { cleanup(); return; }
      const needDelta = (targetBottom - scRect.bottom) + padBottom;
      const headRelTop = headRect.top - scRect.top;
    const maxDelta = Math.max(0, headRelTop - padTop);
      const delta = Math.min(needDelta, maxDelta);
      if (delta <= 2) { cleanup(); return; }

      if (sc._foldRevealCancel === cancel) sc._foldRevealCancel = null;
      cancelThreadScrollPin(threadEl);
      sc._foldRevealCancel = cancel;
      sc._foldRevealDriving = true;
      const startST = sc.scrollTop;
      const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (reduced) {
        const maxNow = Math.max(0, (sc.scrollHeight || 0) - (sc.clientHeight || 0));
        const nextST = Math.min(startST + delta, maxNow > 0 ? maxNow : startST + delta);
        markProgrammaticScroll(80);
        sc.scrollTop = nextST;
        if (threadEl.id === "wd-thread") threadEl._trackedAtBottom = nearBottom(threadEl);
        if (threadEl.id === "super-thread") syncCalicoResizeBaseline();
        cleanup();
        return;
      }

      const durMs = 260;
      const t0 = typeof performance !== "undefined" ? performance.now() : Date.now();
      let lastWrittenST = startST;
      const step = (now) => {
        rafId = 0;
        if (cancelled || foldEl.isConnected === false || sc.isConnected === false) { cleanup(); return; }
        if (Math.abs(sc.scrollTop - lastWrittenST) > 4) { cancel(); return; }
        const curNow = typeof now === "number" ? now : (typeof performance !== "undefined" ? performance.now() : Date.now());
        const p = Math.min(1, Math.max(0, (curNow - t0) / durMs));
        const eased = 1 - Math.pow(1 - p, 3);
        const maxNow = Math.max(0, (sc.scrollHeight || 0) - (sc.clientHeight || 0));
        const desired = startST + delta * eased;
        const clamped = maxNow > 0 ? Math.min(desired, maxNow) : desired;
        markProgrammaticScroll(60);
        sc.scrollTop = clamped;
        lastWrittenST = sc.scrollTop;
        if (p < 1) {
          rafId = schedFrame(step);
        } else {
          if (threadEl.id === "wd-thread") threadEl._trackedAtBottom = nearBottom(threadEl);
          if (threadEl.id === "super-thread") syncCalicoResizeBaseline();
          cleanup();
        }
      };
      rafId = schedFrame(step);
    };

    rafId = schedFrame(measureAndDrive);
    return true;
  }

  function cancelThreadScrollPin(el) {
    if (!el) return;
    if (chatGlide?.el === el) endChatGlide(); // whoever moves the chat next starts from where it is seen
    releaseThreadScrollPin(el);
  }
  function releaseThreadScrollPin(el) {
    cancelFoldRevealScroll(scroller(el));
    el._scrollPinGen = (el._scrollPinGen || 0) + 1;
    const pin = el._scrollPin;
    el._scrollPin = null;
    activeThreadScrollPins.delete(el);
    if (!pin) return;
    if (pin.raf1 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(pin.raf1);
    if (pin.raf2 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(pin.raf2);
    if (pin.timer) clearTimeout(pin.timer);
    pin.raf1 = 0;
    pin.raf2 = 0;
    pin.timer = 0;
    if (pin.sc && pin.sc._activePinEl === el) pin.sc._activePinEl = null;
  }

  function reconcileThreadScrollPin(el, fromScroll = false) {
    const pin = el?._scrollPin;
    if (!pin) return false;
    const sc = pin.sc;
    if (!sc || el.isConnected === false || sc.isConnected === false) {
      cancelThreadScrollPin(el);
      return false;
    }
    if (pin.mode === "bottom") {
      if (el.id === "wd-thread" && (el._trackedAtBottom === false || el._restore)) {
        cancelThreadScrollPin(el);
        return false;
      }
      const sh = sc.scrollHeight;
      const ch = sc.clientHeight;
      const st = sc.scrollTop;
      if (ch <= 0 || sh <= ch) return false;
      const distBottom = sh - st - ch;
      if (pin.hasWritten && st < pin.lastWrittenST - 4 && distBottom > 8) {
        cancelThreadScrollPin(el);
        if (el.id === "wd-thread") el._trackedAtBottom = false;
        return false;
      }
      if (distBottom > 1) {
        pin.applying = true;
        markProgrammaticScroll(120);
        try {
          sc.scrollTop = sh;
        } finally {
          pin.applying = false;
        }
      }
      pin.lastWrittenST = Math.min(sc.scrollTop, Math.max(0, sc.scrollHeight - sc.clientHeight));
      pin.hasWritten = true;
      if (el.id === "wd-thread") el._trackedAtBottom = true;
      return true;
    }
    if (pin.mode === "anchor") {
      const sh = sc.scrollHeight;
      const ch = sc.clientHeight;
      const st = sc.scrollTop;
      if (ch <= 0) return false;
      const resolved = resolvePrependAnchor(el, sc, pin.anchors, pin);
      // A shorter page can force scrollTop back to its new maximum, and WebKit
      // can reset it to zero once a page joins a chat resting at its top.
      // The reader's own wheel, touch and keys already cancel the pin.
      const clamped = st < pin.lastWrittenST && (st === 0 || Math.abs(sh - ch - st) <= 1);
      const moved = !clamped && Math.abs(st - pin.lastWrittenST) > 4;
      const delta = resolved && typeof resolved.node.getBoundingClientRect === "function" && typeof sc.getBoundingClientRect === "function"
        ? resolved.node.getBoundingClientRect().top - sc.getBoundingClientRect().top - resolved.anchor.relTop - glideOffset(el) : null;
      // Let small inertial scrolls accumulate past the gesture threshold.
      // Layout checks still correct drift on the next frame and on load.
      if (fromScroll && !clamped && !moved && (delta == null || Math.abs(delta) > 0.5)) return false;
      if (moved && (delta == null || Math.abs(delta) > 4)) {
        cancelThreadScrollPin(el);
        return false;
      }
      if (delta != null) {
        if (!moved && Math.abs(delta) > 0.5) {
          const prevOA = sc.style ? sc.style.overflowAnchor : "";
          if (sc.style) sc.style.overflowAnchor = "none";
          pin.applying = true;
          markProgrammaticScroll(120);
          try {
            sc.scrollTop = Math.max(0, st + delta);
          } finally {
            pin.applying = false;
            if (sc.style) sc.style.overflowAnchor = prevOA;
          }
        }
        pin.lastWrittenST = sc.scrollTop;
        pin.baseSH = sc.scrollHeight;
        pin.baseST = pin.lastWrittenST;
        pin.onAdjust?.(pin.lastWrittenST);
        return true;
      }
      if (pin.allowSHFallback && getThreadTurnNodes(el).length === pin.commitTurnCount) {
        const shDelta = sh - pin.baseSH;
        if (Math.abs(shDelta) > 0.5) {
          const prevOA = sc.style ? sc.style.overflowAnchor : "";
          if (sc.style) sc.style.overflowAnchor = "none";
          pin.applying = true;
          markProgrammaticScroll(120);
          try {
            sc.scrollTop = Math.max(0, pin.baseST + shDelta);
          } finally {
            pin.applying = false;
            if (sc.style) sc.style.overflowAnchor = prevOA;
          }
          pin.lastWrittenST = sc.scrollTop;
          pin.baseSH = sc.scrollHeight;
          pin.baseST = sc.scrollTop;
          return true;
        }
      }
    }
    return false;
  }

  function armThreadScrollPin(el, mode, opts = null) {
    if (!el) return;
    const sc = scroller(el);
    if (!sc) return;
    if (sc._stickRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(sc._stickRAF);
      sc._stickRAF = 0;
    }
    cancelThreadScrollPin(el);
    bindThreadScrollPinAbort(sc);
    const gen = (el._scrollPinGen || 0) + 1;
    el._scrollPinGen = gen;
    const delays = opts?.delays || THREAD_PIN_DELAYS;
    const pin = {
      mode,
      gen,
      el,
      sc,
      raf1: 0,
      raf2: 0,
      timer: 0,
      applying: false,
      hasWritten: mode === "anchor" ? true : !!opts?.hasWritten,
      lastWrittenST: typeof opts?.lastWrittenST === "number" ? opts.lastWrittenST : (sc.scrollTop || 0),
      anchors: opts?.anchors || null,
      onAdjust: opts?.onAdjust,
      baseSH: typeof opts?.baseSH === "number" ? opts.baseSH : 0,
      baseST: typeof opts?.baseST === "number" ? opts.baseST : 0,
      allowSHFallback: !!opts?.allowSHFallback,
      commitTurnCount: typeof opts?.commitTurnCount === "number" ? opts.commitTurnCount : 0,
      mutatedNodes: opts?.mutatedNodes || null,
      mutatedTurnIds: opts?.mutatedTurnIds || null,
    };
    el._scrollPin = pin;
    sc._activePinEl = el;
    activeThreadScrollPins.add(el);

    if (mode === "bottom" && !opts?.deferImmediate && !opts?.skipInitialWrite) {
      reconcileThreadScrollPin(el);
    }

    const stillActive = () => el._scrollPin === pin && el._scrollPinGen === gen;
    if (typeof requestAnimationFrame === "function") {
      pin.raf1 = requestAnimationFrame(() => {
        pin.raf1 = 0;
        if (!stillActive()) return;
        reconcileThreadScrollPin(el);
        if (!stillActive()) return;
        pin.raf2 = requestAnimationFrame(() => {
          pin.raf2 = 0;
          if (!stillActive()) return;
          reconcileThreadScrollPin(el);
        });
      });
    }
    let idx = 0;
    let prevAt = 0;
    const scheduleNext = () => {
      if (!stillActive()) return;
      if (idx >= delays.length) {
        releaseThreadScrollPin(el);
        return;
      }
      const nextAt = delays[idx++];
      const wait = Math.max(0, nextAt - prevAt);
      prevAt = nextAt;
      pin.timer = setTimeout(() => {
        pin.timer = 0;
        if (!stillActive()) return;
        reconcileThreadScrollPin(el);
        if (!stillActive()) return;
        if (idx >= delays.length) {
          releaseThreadScrollPin(el);
        } else {
          scheduleNext();
        }
      }, wait);
    };
    scheduleNext();
  }

  function armThreadBottomPin(el, opts = null) {
    armThreadScrollPin(el, "bottom", opts);
  }
  function armThreadAnchorPin(el, opts = null) {
    armThreadScrollPin(el, "anchor", opts);
  }
  function reconcileActiveThreadScrollPins() {
    if (!activeThreadScrollPins.size) return;
    for (const el of [...activeThreadScrollPins]) reconcileThreadScrollPin(el);
  }
  function reconcileThreadScrollPinFor(root) {
    if (!activeThreadScrollPins.size || !root) return;
    if (root._scrollPin) {
      reconcileThreadScrollPin(root);
      return;
    }
    const th = typeof root.closest === "function" ? root.closest(".thread") : null;
    if (th && th._scrollPin) {
      reconcileThreadScrollPin(th);
      return;
    }
    for (const el of [...activeThreadScrollPins]) {
      if (el === root || (typeof root.contains === "function" && root.contains(el)) || (typeof el.contains === "function" && el.contains(root))) {
        reconcileThreadScrollPin(el);
      }
    }
  }
  function scheduleAutoLoadEarlier(el) {
    if (!el || el._autoLoadEarlierTimer || !el._earlierURL || el._loadingEarlier || el._earlierFailed) return;
    if (!el._reading && (el._hasInitialTaskAtTop || earlierCursor(el) <= 0)) return;
    const gen = el._earlierGen || 0;
    el._autoLoadEarlierTimer = setTimeout(() => {
      el._autoLoadEarlierTimer = 0;
      if ((el._earlierGen || 0) !== gen) return;
      // Measure once the row and scroll anchor are in place. A chat left
      // in the meantime has no viewport to fill.
      const s = scroller(el);
      if (!s?.clientHeight) return;
      if (el._loadingEarlier || el._earlierFailed) return;
      if (s.scrollHeight > s.clientHeight + 100) {
        // On a phone pages join while the chat rests, so have plenty ready before the next flick.
        // Not before an unread reply is landed on (landOnReply): a page joining would call that off.
        if (isCoarsePrimary() && isChatPage(el)) {
          if (el._restore) return;
          const quiet = { auto: true, ahead: true, quiet: true };
          if (el._reading && s.scrollHeight - s.scrollTop - s.clientHeight < CHAT_BELOW * s.clientHeight) loadEarlier(el, { ...quiet, later: true });
          else if (!el._hasInitialTaskAtTop && s.scrollTop < CHAT_AHEAD * s.clientHeight && earlierCursor(el) > 0) loadEarlier(el, quiet);
          return;
        }
        // A fast reversal can hit the opposite edge while the other page
        // is in flight. There may be no further scroll event at that edge.
        if (!el._reading) return;
        if (s.scrollTop <= 1 && earlierCursor(el) > 0) loadEarlier(el, { auto: true });
        else if (s.scrollHeight - s.scrollTop - s.clientHeight <= 1) loadEarlier(el, { later: true, auto: true });
        return;
      }
      if (el._reading) loadEarlier(el, { later: true, auto: true });
      else if (!el._hasInitialTaskAtTop && earlierCursor(el) > 0) loadEarlier(el, { auto: true });
    });
  }

  const stick = (el, was, opts = null) => {
    if (!was || el._reading) return;
    const s = scroller(el);
    if (!s) return;
    if (s._stickRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(s._stickRAF);
      s._stickRAF = 0;
    }
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const gap = s.scrollHeight - s.scrollTop - s.clientHeight;
    const isStreaming = !!(opts?.streaming || el._streamPacer?.active);
    if (!reduced && (isStreaming || (opts?.smooth && gap > 2 && gap <= 360))) {
      startStreamBottomFollow(el);
      return;
    }
    stopStreamBottomFollow(el);
    armThreadBottomPin(el);
  };

  function samePatchMsg(a, b) {
    if (!a || !b) return false;
    if (a.kind !== b.kind) return false;
    // A turn can contain many identical status messages.
    if (a.line && b.line && a.line !== b.line) return false;
    if (a.turn_id && b.turn_id && a.turn_id !== b.turn_id) return false;
    if (a.step_id && b.step_id && a.step_id !== b.step_id) return false;
    if (a.started_at && b.started_at && a.started_at !== b.started_at) return false;
    if ((a.name || "") !== (b.name || "")) return false;
    const at = String(a.text || "");
    const bt = String(b.text || "");
    const nt = Math.min(at.length, bt.length, 64);
    if (nt > 0 && at.slice(0, nt) !== bt.slice(0, nt)) return false;
    const ai = String(a.input || "");
    const bi = String(b.input || "");
    const ni = Math.min(ai.length, bi.length, 64);
    if (ni > 0 && ai.slice(0, ni) !== bi.slice(0, ni)) return false;
    return true;
  }
  function findCachedPrefixOverlap(cachedMsgs, incoming) {
    if (!Array.isArray(cachedMsgs) || !cachedMsgs.length || !Array.isArray(incoming) || !incoming.length) return -1;
    for (let i = 0; i < cachedMsgs.length; i++) {
      const overlapLen = Math.min(cachedMsgs.length - i, incoming.length);
      const headCheck = Math.min(overlapLen, 6);
      let ok = true;
      for (let k = 0; k < headCheck; k++) {
        if (!samePatchMsg(cachedMsgs[i + k], incoming[k])) {
          ok = false;
          break;
        }
      }
      if (ok && overlapLen > headCheck) {
        const mid = Math.floor(overlapLen / 2);
        if (!samePatchMsg(cachedMsgs[i + mid], incoming[mid])) ok = false;
      }
      if (ok) return i;
    }
    return -1;
  }

  // Prefix hash state for workerMsgsRawSig (12a), owned here where applyPatch seeds and cuts it.
  const _rawSigPrefix = new WeakMap();

  function applyPatch(el, p) {
    if (p && typeof p.pos === "number" && typeof p.append_text === "string" && p.append_text.length > 0) {
      const curList = el._msgs, curBase = el._base;
      if (Array.isArray(curList) && typeof curBase === "number" && p.base === curBase) {
        const idx = p.pos - curBase;
        if (idx >= 0 && idx < curList.length && curList[idx]) {
          const v = heldView(el);
          const prev = curList[idx];
          const next = { ...prev, text: (prev.text || "") + p.append_text };
          extendDeltaTextHash(prev, next, p.append_text);
          curList[idx] = next;
          if (v) {
            const at = v.all.length - curList.length + idx;
            v.all[at] = next;
            viewWritten(el, v, at);
          }
          if (p.plan !== undefined) el._serverPlan = p.plan || null;
          if (p.earlier !== undefined) el._liveEarlier = p.earlier || 0;
          return threadMsgs(el);
        }
      }
    }
    const incoming = Array.isArray(p?.msgs) ? p.msgs : [];
    let list = el._msgs, base = el._base, v = heldView(el);
    if (!list || p.from === p.base || p.from < base || p.from > base + list.length) {
      v = null; // a fresh view, joined anew
      let preservedOlder = false;
      if (list && list.length > 0 && el._older && p.from === p.base && typeof base === "number" && p.base >= base) {
        const shift = p.base - base;
        if (shift < list.length && incoming.length > 0 && samePatchMsg(list[shift], incoming[0])) {
          for (let i = 0; i < shift; i++) el._older.push(list[i]);
          preservedOlder = true;
          const sc = scroller(el);
          if (sc && !nearBottom(el) && sc.clientHeight > 0) {
            el._pendingReconnectAnchor = {
              anchors: capturePrependAnchors(el, sc),
              prevST: sc.scrollTop,
              prevSH: sc.scrollHeight,
            };
          }
        }
      }
      if (!preservedOlder && !el._reading && p.from === p.base && incoming.length > 0 && el._earlierIdentity) {
        const ec = getThreadEarlierCache(el._earlierIdentity);
        if (ec && ec.msgs.length) {
          const overlapIdx = findCachedPrefixOverlap(ec.msgs, incoming);
          if (overlapIdx > 0) {
            el._older = ec.msgs.slice(0, overlapIdx);
            el._olderEarlier = ec.earlier;
            if (el._pages && ec.log) el._pages.log = ec.log;
            preservedOlder = true;
            const sc = scroller(el);
            if (sc && !nearBottom(el) && sc.clientHeight > 0) {
              el._pendingReconnectAnchor = {
                anchors: capturePrependAnchors(el, sc),
                prevST: sc.scrollTop,
                prevSH: sc.scrollHeight,
              };
            }
          } else if (overlapIdx < 0) {
            clearThreadEarlierCache(el._earlierIdentity);
          }
        }
      }
      list = []; base = p.from;
      if (!preservedOlder) {
        el._older = null; // a fresh view: what was loaded before may not join it
        el._olderEarlier = 0;
        el._serverPlan = undefined; // no snapshot supplied yet; null means the Hub explicitly cleared it
      }
    }
    const keep = p.from - base;
    if (v && keep >= 0) { // the joined list goes on in place from the same place
      v.all.length -= list.length - keep;
      viewWritten(el, v, v.all.length);
      for (const m of incoming) v.all.push(m);
    } else v = null; // no place known (a list drawn whole, no base): joined anew
    list = list.slice(0, keep).concat(incoming);
    if (p.base > base) {
      const dropped = list.slice(0, p.base - base);
      if (el._older) for (const m of dropped) el._older.push(m); // the joined list stays as it is
      else {
        v = null; // its head gone, every place shifts
        // A daemon plan lives outside the log. Dropped tools cannot supersede it.
        if (p.plan === undefined && el._serverPlan?.name !== "turn/plan/updated") {
          for (let i = dropped.length - 1; i >= 0; i--) {
            const dm = dropped[i];
            if (dm?.kind === "tool" && !dm.error && (dm.plan_steps?.length || (tlIsPlanToolName(dm.name) && (dm.detail || dm.input)))) {
              el._serverPlan = dm;
              break;
            }
          }
        }
      }
      list = list.slice(p.base - base); base = p.base;
    }
    if (p.plan !== undefined) {
      el._serverPlan = p.plan || null;
    }
    if (p.queued || p.from === p.base) el._queued = p.queued || [];
    const slid = el._base !== base;
    el._msgs = list; el._base = base; el._liveEarlier = p.earlier || 0;
    if (v) v.live = list;
    else el._view = null;
    if (slid && el._pages?.log && el._older) {
      if (isCoarsePrimary()) trimChatAtRest(el);
      else if (!el._loadingEarlier) trimChatTail(el);
    }
    return threadMsgs(el);
  }
  // A thread's messages: the older ones loaded on request, then the live view, as one list (el._view) kept while
  // neither is replaced. applyPatch keeps it in step in place, so a patch neither copies nor joins the history; what is
  // reckoned from it (drawThread's grouping, a worker's sign) stands up to where applyPatch writes it (viewWritten).
  function threadMsgs(el) {
    let v = heldView(el);
    if (!v) {
      el._view = v = { older: el._older || null, live: el._msgs || null, all: (el._older || []).concat(el._msgs || []) };
      _rawSigPrefix.set(v.all, { h1: [], h2: [] });
    }
    return v.all;
  }
  // applyPatch writes the joined list from at on: what was reckoned from it there on goes, each reckoned again when next
  // read, so patches may come many to a draw or a sign.
  function viewWritten(el, v, at) {
    const g = el._grp, st = _rawSigPrefix.get(v.all);
    if (g?.list === v.all && g.n > at) g.n = at;
    if (st && st.h1.length > at) st.h1.length = st.h2.length = at;
  }
  function heldView(el) {
    const v = el._view, older = el._older || null, live = el._msgs || null;
    return v && v.older === older && v.live === live && v.all.length === (older?.length || 0) + (live?.length || 0) ? v : null;
  }
  const earlierCursor = (el) => (el._reading ? el._reading.earlier : el._older ? el._olderEarlier : el._liveEarlier) || 0;
  const isChatPage = (el) => el.id === "thread" || el.id === "x-thread";
  const WD_EARLIER_AUTO_DELAY_MS = 200;
  const WD_EARLIER_MANUAL_DELAY_MS = 190;
  const WD_EARLIER_MIN_VISIBLE_MS = 420;
  const WD_EARLIER_LEAVE_MS = 300;
  const WD_EARLIER_ENTER_MS = 440;
  const WD_EARLIER_STAGGER_STEP_MS = 40;
  const WD_EARLIER_STAGGER_MAX_MS = 160;
  const WD_EARLIER_ANIM_CAP = 8;
  function clearEarlierLoadTimers(el) {
    if (!el) return;
    clearTimeout(el._earlierLeaveTimer); el._earlierLeaveTimer = 0;
    clearTimeout(el._earlierLoadingDelayTimer); el._earlierLoadingDelayTimer = 0;
    clearTimeout(el._autoLoadEarlierTimer); el._autoLoadEarlierTimer = 0;
    if (el._earlierDwellCancel) { const fn = el._earlierDwellCancel; el._earlierDwellCancel = null; fn(); }
    el._earlierLoadingVisual = false;
    el._earlierLoadingShownAt = 0;
  }
  function earlierRowHTML(state = "loading", opts = null) {
    const cls = state === "idle"
      ? " is-idle"
      : state === "leaving"
        ? " is-leaving"
        : (" is-loading" + (opts?.ready ? " is-ready" : ""));
    const aria = state === "loading" ? ' aria-busy="true"' : ' aria-hidden="true"';
    return `<div class="earlier-row${cls}" role="status" aria-live="polite"${aria}><span class="earlier-dot" aria-hidden="true"><span class="earlier-dot-core"></span></span><span class="earlier-label">${esc(tx("common.loading", "加载中…"))}</span></div>`;
  }
  function findEarlierRow(el) {
    const first = el?.firstElementChild;
    if (first && first.classList?.contains?.("earlier-row")) return first;
    return el?.querySelector?.(":scope > .earlier-row") || null;
  }
  function getThreadTurnNodes(el) {
    const kids = el?.children;
    if (!kids || !kids.length) return [];
    const out = [];
    for (let i = 0; i < kids.length; i++) {
      if (!kids[i].classList?.contains?.("earlier-row")) out.push(kids[i]);
    }
    return out;
  }
  function parseHtmlNodes(html) {
    if (!html || typeof document?.createElement !== "function") return null;
    const tpl = document.createElement("template");
    tpl.innerHTML = html;
    if (!tpl.content || !tpl.content.children) return null;
    const list = Array.from(tpl.content.children);
    return list.length ? list : null;
  }
  function desiredEarlierRowState(el) {
    if (!el || el._earlierTerminal) return "none";
    if (el._loadingEarlier && !el._seek && !el._loadingLater) {
      if (el._earlierLoadingDelayTimer && !el._earlierLoadingVisual) {
        return (!el._hasInitialTaskAtTop && el._earlierURL && earlierCursor(el) > 0) ? "idle" : "none";
      }
      return "loading";
    }
    if (el._earlierLeaving) return "leaving";
    if (el._keepEmptyEarlierSlot) {
      const s = scroller(el);
      if (!s || s.scrollTop <= 80) return "leaving";
      el._keepEmptyEarlierSlot = false;
    }
    if (el._hasInitialTaskAtTop) return "none";
    if (el._earlierURL && earlierCursor(el) > 0) return "idle";
    return "none";
  }
  function applyEarlierRowState(row, state, opts = null) {
    if (!row) return;
    const isLoading = state === "loading";
    row.classList?.toggle?.("is-loading", isLoading);
    row.classList?.toggle?.("is-ready", isLoading && !!opts?.ready);
    row.classList?.toggle?.("is-idle", state === "idle");
    row.classList?.toggle?.("is-leaving", state === "leaving");
    if (isLoading) {
      row.setAttribute?.("aria-busy", "true");
      row.removeAttribute?.("aria-hidden");
    } else {
      row.removeAttribute?.("aria-busy");
      row.setAttribute?.("aria-hidden", "true");
    }
    const lbl = row.querySelector?.(".earlier-label");
    const text = tx("common.loading", "加载中…");
    if (lbl && lbl.textContent !== text) lbl.textContent = text;
  }
  function syncEarlierRow(el, state = desiredEarlierRowState(el), opts = null) {
    if (!el) return null;
    const rowOpts = opts || (state === "loading" && el._earlierLoadingVisual ? { ready: true } : null);
    const existing = findEarlierRow(el);
    if (state === "none") {
      if (existing) existing.remove?.();
      return null;
    }
    if (existing) {
      if (existing !== el.firstElementChild && typeof el.insertBefore === "function") {
        el.insertBefore(existing, el.firstElementChild);
      }
      applyEarlierRowState(existing, state, rowOpts);
      return existing;
    }
    const nodes = parseHtmlNodes(earlierRowHTML(state, rowOpts));
    if (nodes && nodes[0] && typeof el.insertBefore === "function") {
      el.insertBefore(nodes[0], el.firstElementChild || null);
      return nodes[0];
    }
    if (typeof el.insertAdjacentHTML === "function") {
      el.insertAdjacentHTML("afterbegin", earlierRowHTML(state, rowOpts));
      return findEarlierRow(el);
    }
    return null;
  }
  function syncEarlierRowPreservingScroll(el, state = desiredEarlierRowState(el), opts = null) {
    if (!el) return null;
    const existing = findEarlierRow(el);
    const willInsert = !existing && state !== "none";
    const willRemove = !!existing && state === "none";
    if (opts?.skipSyncScroll || (!willInsert && !willRemove)) {
      return syncEarlierRow(el, state, opts);
    }
    const scEl = scroller(el);
    if (!scEl) return syncEarlierRow(el, state, opts);
    const prevSH = scEl.scrollHeight;
    const prevST = scEl.scrollTop;
    const prevOA = scEl.style ? scEl.style.overflowAnchor : "";
    if (scEl.style) scEl.style.overflowAnchor = "none";
    const row = syncEarlierRow(el, state, opts);
    const dh = scEl.scrollHeight - prevSH;
    if (Math.abs(dh) > 0.5 && (prevST > 0 || (willInsert && dh > 0 && scEl.scrollHeight > scEl.clientHeight))) {
      markProgrammaticScroll(80);
      scEl.scrollTop = Math.max(0, prevST + dh);
    }
    if (scEl.style) scEl.style.overflowAnchor = prevOA;
    return row;
  }
  function findNodeByAnchorKey(el, key, groups = null) {
    if (!el || !key) return null;
    const turns = getThreadTurnNodes(el);
    for (let i = 0; i < turns.length; i++) {
      if (groups && !groups.some(g => g.id === turns[i].dataset.turnId)) continue;
      const kids = turns[i]?.children;
      if (!kids || !kids.length) continue;
      for (let j = 0; j < kids.length; j++) {
        if (kids[j]?.dataset?.anchorKey === key) return kids[j];
      }
    }
    return null;
  }
  function findNodeByTurnId(el, turnId) {
    if (!el || !turnId) return null;
    const turns = getThreadTurnNodes(el);
    for (let i = 0; i < turns.length; i++) {
      if (turns[i]?.dataset?.turnId === turnId) return turns[i];
    }
    return null;
  }
  function findNodeByStepAnchor(el, stepId, groupId) {
    if (!el || (!stepId && !groupId) || typeof el.querySelector !== "function") return null;
    const escAttr = (v) => String(v).replace(/["\\]/g, "\\$&");
    const sel = stepId
      ? `.tl-capsule.is-expanded .tl-step[data-step-id="${escAttr(stepId)}"]`
      : `.tl-capsule.is-expanded .tl-step[data-group-id="${escAttr(groupId)}"]`;
    try {
      return el.querySelector(sel) || null;
    } catch {
      return null;
    }
  }
  function capturePrependAnchors(el, scEl) {
    const out = [];
    if (!el || !scEl) return out;
    const turnNodes = getThreadTurnNodes(el);
    if (!turnNodes.length) return out;
    const hasRect = typeof scEl.getBoundingClientRect === "function";
    const scTop = hasRect ? scEl.getBoundingClientRect().top : 0;
    const primaryOut = [];
    const expCapOut = [];
    const turnOut = [];
    for (let i = 0; i < turnNodes.length; i++) {
      const node = turnNodes[i];
      if (typeof node.getBoundingClientRect !== "function") continue;
      const r = node.getBoundingClientRect();
      if (turnOut.length === 0 && r.bottom <= scTop + 0.5 && i < turnNodes.length - 1) continue;
      const turnId = node.dataset?.turnId || "";
      turnOut.push({ node, turnId, anchorKey: "", isTurn: true, top: r.top, relTop: r.top - scTop });
      if (primaryOut.length < 6 && node.children && node.children.length) {
        const kids = node.children;
        for (let j = 0; j < kids.length; j++) {
          const ch = kids[j];
          const ak = ch?.dataset?.anchorKey || "";
          if (!ak || typeof ch.getBoundingClientRect !== "function") continue;
          const cr = ch.getBoundingClientRect();
          if (primaryOut.length === 0 && expCapOut.length === 0 && cr.bottom <= scTop + 0.5 && j < kids.length - 1) continue;
          const isExpCap = !!(ch.classList?.contains?.("tl-capsule") && ch.classList?.contains?.("is-expanded"));
          if (isExpCap) {
            const railKids = ch.querySelector?.(".tl-rail-inner")?.children;
            if (railKids && railKids.length) {
              let capturedSteps = 0;
              for (let si = 0; si < railKids.length && capturedSteps < 4 && primaryOut.length < 6; si++) {
                const stEl = railKids[si];
                const stepId = stEl?.dataset?.stepId || "";
                const groupId = stEl?.dataset?.groupId || "";
                if ((!stepId && !groupId) || typeof stEl.getBoundingClientRect !== "function") continue;
                const sr = stEl.getBoundingClientRect();
                if (capturedSteps === 0 && sr.bottom <= scTop + 0.5 && si < railKids.length - 1) continue;
                primaryOut.push({ node: stEl, turnId, anchorKey: "", stepId, groupId, isStep: true, isTurn: false, isExpCap: false, top: sr.top, relTop: sr.top - scTop });
                capturedSteps++;
              }
            }
            if (expCapOut.length < 3) {
              expCapOut.push({ node: ch, turnId, anchorKey: ak, isStep: false, isTurn: false, isExpCap: true, top: cr.top, relTop: cr.top - scTop });
            }
          } else {
            primaryOut.push({ node: ch, turnId, anchorKey: ak, isStep: false, isTurn: false, isExpCap: false, top: cr.top, relTop: cr.top - scTop });
          }
          if (primaryOut.length >= 6) break;
        }
      }
      if (turnOut.length >= 4) break;
    }
    for (const a of primaryOut) out.push(a);
    for (const a of expCapOut) out.push(a);
    for (const a of turnOut) out.push(a);
    if (!out.length && typeof turnNodes[0].getBoundingClientRect === "function") {
      const r0 = turnNodes[0].getBoundingClientRect();
      out.push({ node: turnNodes[0], turnId: turnNodes[0].dataset?.turnId || "", anchorKey: "", isTurn: true, top: r0.top, relTop: r0.top - scTop });
    }
    return out;
  }
  function resolvePrependAnchor(el, scEl, anchors, opts = null) {
    if (!el || !scEl || !anchors || !anchors.length) return null;
    const mutNodes = opts?.mutatedNodes || el._mutatedPrependNodes || null;
    const mutTurnIds = opts?.mutatedTurnIds || el._mutatedPrependTurnIds || null;
    const isStepVisible = (n) => {
      if (!n || !n.isConnected) return false;
      const cap = n.closest?.(".tl-capsule");
      return !cap || !!cap.classList?.contains?.("is-expanded");
    };
    for (const a of anchors) {
      if (a.isTurn) continue;
      if (a.isStep) {
        if (a.node && isStepVisible(a.node)) {
          const sidOk = !a.stepId || a.node.dataset?.stepId === a.stepId;
          const gidOk = !a.groupId || a.node.dataset?.groupId === a.groupId;
          if (sidOk && gidOk) return { node: a.node, anchor: a };
        }
        continue;
      }
      if (a.node && a.node.isConnected && (!mutNodes || !mutNodes.has(a.node))) {
        if (!a.anchorKey || a.node.dataset?.anchorKey === a.anchorKey) {
          return { node: a.node, anchor: a };
        }
      }
    }
    for (const a of anchors) {
      if (a.isTurn) continue;
      if (a.isStep && (a.stepId || a.groupId)) {
        const found = findNodeByStepAnchor(el, a.stepId, a.groupId);
        if (found && isStepVisible(found)) { a.node = found; return { node: found, anchor: a }; }
        continue;
      }
      if (a.anchorKey) {
        const found = findNodeByAnchorKey(el, a.anchorKey);
        if (found && found.isConnected && (!mutNodes || !mutNodes.has(found))) {
          a.node = found;
          return { node: found, anchor: a };
        }
      }
    }
    for (const a of anchors) {
      if (!a.isTurn) continue;
      if (mutNodes && a.node && mutNodes.has(a.node)) continue;
      if (mutTurnIds && a.turnId && mutTurnIds.has(a.turnId)) continue;
      if (a.node && a.node.isConnected) return { node: a.node, anchor: a };
    }
    for (const a of anchors) {
      if (!a.isTurn || !a.turnId) continue;
      if (mutTurnIds && mutTurnIds.has(a.turnId)) continue;
      const found = findNodeByTurnId(el, a.turnId);
      if (found && found.isConnected && (!mutNodes || !mutNodes.has(found))) {
        a.node = found;
        return { node: found, anchor: a };
      }
    }
    return null;
  }
  const earlierScrollTargets = new WeakMap();
  function unregisterEarlierScroller(el) {
    if (!el || !el._earlierScrollers) return;
    for (const sc of el._earlierScrollers) {
      if (sc && earlierScrollTargets.get(sc)?.el === el) {
        earlierScrollTargets.delete(sc);
      }
    }
    el._earlierScrollers = null;
  }
  function registerEarlierScroller(el) {
    if (!el) return;
    unregisterEarlierScroller(el);
    const targets = [];
    const addTarget = (node) => {
      if (!node || typeof node !== "object" || targets.includes(node)) return;
      targets.push(node);
      earlierScrollTargets.set(node, { el, top: Infinity });
    };
    addTarget(el);
    if (typeof el.closest === "function") addTarget(scroller(el));
    const parent = el.parentElement;
    if (parent && parent !== document.body && parent !== document.documentElement) {
      addTarget(parent);
    }
    el._earlierScrollers = targets;
  }
  function resetEarlier(el, url, identityKey = null, pages = null) {
    if (!el) return;
    const sameIdentity = !!(identityKey && el._earlierIdentity && el._earlierIdentity === identityKey && url);
    el._earlierURL = url;
    el._earlierFailed = false;
    el._loadMore = url && ((opts) => {
      if (el._earlierTerminal || !earlierCursor(el)) return;
      el._earlierFailed = false;
      loadEarlier(el, opts);
    });
    if (url) registerEarlierScroller(el);
    else unregisterEarlierScroller(el);
    if (sameIdentity) {
      if (pages && el._pages) el._pages.reread = pages.reread; // the view before this one has left its feed
      return;
    }
    el._earlierGen = (el._earlierGen || 0) + 1;
    el._earlierAhead?.abort();
    el._earlierAhead = null;
    el._seek = null; el._loadingLater = false;
    el._earlierIdentity = identityKey || "";
    el._reading = null;
    el._pages = pages && { ...pages };
    if (pages) {
      el._workSteps = new Map();
      el._workURL = (w) => pages.work + "from=" + w.from + "&to=" + w.to + "&block=" + encodeURIComponent(w.block);
    }
    el._older = null; el._olderEarlier = 0; el._liveEarlier = 0;
    el._loadingEarlier = false; el._earlierTerminal = false; el._earlierLeaving = false;
    el._earlierLoadingVisual = false; el._hasInitialTaskAtTop = false;
    el._keepEmptyEarlierSlot = false; el._animateEarlierPrepend = false; el._deferEarlierRowSync = false;
    el._pendingReconnectAnchor = null;
    el._mutatedPrependNodes = null;
    el._mutatedPrependTurnIds = null;
    clearEarlierLoadTimers(el);
    cancelThreadScrollPin(el);
  }

  // A jump (opts.from) can cancel a read ahead. Other reads share one page in flight.
  function loadEarlier(el, opts) {
    if (!el._loadingEarlier) el._earlierLoad = el._pages && useChatPages(el, opts)
      ? loadChatPage(el, opts) : loadEarlierPage(el, opts);
    return el._earlierLoad;
  }
  async function loadEarlierPage(el, opts) {
    // not before the live view's first messages
    if (!el || el._loadingEarlier || el._earlierTerminal || !el._earlierURL || !el._msgs) return;
    let cursor = earlierCursor(el);
    if (!cursor) return;
    const gen = el._earlierGen || 0;
    const ahead = opts?.ahead ? new AbortController() : null;
    const isAuto = !!opts?.auto || !!ahead;
    const nowMs = () => (typeof performance !== "undefined" && typeof performance.now === "function" ? performance.now() : Date.now());
    const loadStartMs = nowMs();
    el._loadingEarlier = true;
    el._earlierAhead = ahead;
    el._earlierLeaving = false;
    el._keepEmptyEarlierSlot = false;
    clearEarlierLoadTimers(el);

    if (isAuto) {
      el._earlierLoadingDelayTimer = setTimeout(() => {
        el._earlierLoadingDelayTimer = 0;
        if ((el._earlierGen || 0) !== gen || !el._loadingEarlier) return;
        el._earlierLoadingVisual = true;
        el._earlierLoadingShownAt = nowMs();
        syncEarlierRowPreservingScroll(el, "loading", { ready: true });
      }, WD_EARLIER_AUTO_DELAY_MS);
    } else {
      const scStart = scroller(el);
      const hadRowBefore = !!findEarlierRow(el);
      const startSH = scStart ? scStart.scrollHeight : 0;
      const startST = scStart ? scStart.scrollTop : 0;
      const startOA = scStart?.style ? scStart.style.overflowAnchor : "";
      if (!hadRowBefore && scStart?.style) scStart.style.overflowAnchor = "none";
      const rowNode = syncEarlierRow(el, "loading");
      if (!hadRowBefore && scStart) {
        const dh = scStart.scrollHeight - startSH;
        if (dh > 0.5) {
          markProgrammaticScroll(80);
          scStart.scrollTop = startST + dh;
        }
        if (scStart.style) scStart.style.overflowAnchor = startOA;
      }
      if (!rowNode && !el.childElementCount) {
        el._redraw?.();
      }
    }

    let incoming = null;
    let nextCursor = 0;
    let failed = false;
    let go = null;
    try {
      for (let attempt = 0; ; attempt++) {
        const r = await api(el._earlierURL(cursor) + (opts?.from != null ? "&from=" + opts.from : ""), { signal: ahead?.signal });
        if (isChatPage(el) && opts?.from == null) go = await pageTurn(el, false, ahead?.signal);
        if ((el._earlierGen || 0) !== gen) return;
        if (ahead?.signal.aborted) throw ahead.signal.reason;
        // A live update can move the start of the first page while we read it.
        // The reader may already be at the top, with no scroll event left to fire.
        // Retry once here. A jump has its own retry in jumpToSessTurn.
        const current = earlierCursor(el);
        if (!attempt && current && current !== cursor && opts?.from == null && isChatPage(el) && el.offsetParent !== null) {
          cursor = current;
          continue;
        }
        incoming = Array.isArray(r?.messages) ? r.messages : [];
        nextCursor = r?.earlier || 0;
        break;
      }
    } catch (err) {
      if ((el._earlierGen || 0) !== gen) return;
      if (ahead?.signal.aborted) {
        clearEarlierLoadTimers(el);
        el._loadingEarlier = false;
        syncEarlierRow(el);
        return;
      }
      failed = true;
      el._earlierFailed = opts?.quiet ? "quiet" : true; // scrolling up tries again; nothing loops on its own
      if (isChatPage(el)) { // no failure ends its paging (loadChatPage)
        if (!opts?.quiet && el.offsetParent !== null) toastPageFailed(el, err, opts, "earlier-load:" + (el._earlierIdentity || ""));
      } else if (err?.status === 404 || err?.code === "pane_agent_gone") {
        el._earlierTerminal = true;
        el._liveEarlier = 0;
        el._olderEarlier = 0;
        el._keepEmptyEarlierSlot = false;
      } else if (!opts?.quiet && el.offsetParent !== null) { // not for a chat left
        toast(err.message, "attn", { key: "earlier-load:" + (el._earlierIdentity || el._earlierURL || "") });
      }
    } finally {
      if (el._earlierAhead === ahead) el._earlierAhead = null;
    }
    if ((el._earlierGen || 0) !== gen) return;
    clearTimeout(el._earlierLoadingDelayTimer);
    el._earlierLoadingDelayTimer = 0;
    const shownAt = isAuto
      ? (el._earlierLoadingShownAt || 0)
      : ((nowMs() - loadStartMs) >= WD_EARLIER_MANUAL_DELAY_MS ? (loadStartMs + WD_EARLIER_MANUAL_DELAY_MS) : 0);
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!isChatPage(el) && !reduced && !failed && shownAt > 0) {
      const remainMs = Math.ceil(WD_EARLIER_MIN_VISIBLE_MS - Math.max(0, nowMs() - shownAt));
      if (remainMs > 0) {
        const dwellAborted = await new Promise((res) => {
          let settled = false;
          const finish = (aborted) => {
            if (settled) return;
            settled = true;
            clearTimeout(el._earlierDwellTimer);
            el._earlierDwellTimer = 0;
            if (el._earlierDwellCancel === cancelDwell) el._earlierDwellCancel = null;
            res(aborted);
          };
          const cancelDwell = () => finish(true);
          el._earlierDwellCancel = cancelDwell;
          el._earlierDwellTimer = setTimeout(() => finish(false), remainMs);
        });
        if (dwellAborted || (el._earlierGen || 0) !== gen) {
          if ((el._earlierGen || 0) === gen) el._loadingEarlier = false;
          return;
        }
      }
    }
    if (!isChatPage(el) && !failed) {
      await pageTurn(el); // a chat page has waited above, before checking its cursor
      if ((el._earlierGen || 0) !== gen || !el._loadingEarlier) return; // or the drawer was reset
    }
    let addedCount = 0;
    if (!failed && el._earlierURL && earlierCursor(el) === cursor) {
      addedCount = incoming ? incoming.length : 0;
      if (addedCount) {
        const older = incoming.concat(el._older || []);
        // Only prepends shift the buttons already drawn. A live patch appends
        // to this array, and a fresh view (including a cached one) starts at zero.
        if (isChatPage(el)) older.prepended = (el._older?.prepended || 0) + addedCount;
        el._older = older;
      } else if (!el._older) {
        el._older = [];
      }
      el._olderEarlier = nextCursor;
      if (el._earlierIdentity && (addedCount > 0 || el._older.length > 0)) {
        const merged = threadMsgs(el), was = threadCache.get(el._earlierIdentity);
        const curCursor = earlierCursor(el);
        keepThread(el._earlierIdentity, merged, was?.run, was?.live);
        keepThreadEarlier(el._earlierIdentity, merged, curCursor);
        if (typeof keepWdEarlier === "function") {
          keepWdEarlier(el._earlierIdentity, merged.length <= 240 ? curCursor : 0);
        }
      }
    }
    const showedLoading = !isAuto || !!el._earlierLoadingVisual;
    el._earlierLoadingVisual = false;
    el._earlierLoadingShownAt = 0;
    el._loadingEarlier = false;

    const s = scroller(el);
    if (addedCount === 0) {
      if (!showedLoading && !findEarlierRow(el)) return;
      el._earlierLeaving = true;
      const hasMoreAfter = !el._earlierTerminal && !!(el._earlierURL && earlierCursor(el) > 0);
      if (!hasMoreAfter && !el._earlierTerminal) el._keepEmptyEarlierSlot = true;
      syncEarlierRow(el, "leaving");
      el._earlierLeaveTimer = setTimeout(() => {
        el._earlierLeaveTimer = 0;
        if ((el._earlierGen || 0) !== gen || el._loadingEarlier) return;
        el._earlierLeaving = false;
        if (hasMoreAfter) {
          syncEarlierRow(el, "idle");
        } else if (el._earlierTerminal || (s && s.scrollTop > 80)) {
          el._keepEmptyEarlierSlot = false;
          syncEarlierRowPreservingScroll(el, "none");
        }
      }, WD_EARLIER_LEAVE_MS);
      return;
    }

    redrawAroundAnchor(el, true, go);
  }

  // go: what pageTurn found. A phone's scroll is stopped for the redraw and played on after it.
  function redrawAroundAnchor(el, prepend = true, go = null) {
    if (!go) return redrawInPlace(el, prepend);
    const s = scroller(el), was = s.style.overflowY;
    s.style.overflowY = "hidden";
    void s.scrollTop; // makes it so
    try {
      redrawInPlace(el, prepend, go);
      void s.offsetHeight;
    } finally {
      s.style.overflowY = was;
    }
    if (go.v > 0.05) startChatGlide(el, go);
  }
  function redrawInPlace(el, prepend, go = null) {
    const s = scroller(el), gen = el._earlierGen || 0;
    if (s?._stickRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(s._stickRAF);
      s._stickRAF = 0;
    }
    cancelThreadScrollPin(el);
    el._restore = null;
    const prevST = s ? s.scrollTop : 0;
    const prevSH = s ? s.scrollHeight : 0;
    const landed = !!go && isChatPage(el) && chatLanded(el);
    const atEnd = !!go && !landed && !el._reading && prevSH - prevST - s.clientHeight <= 1;
    const jumped = go && sessCardOf(el)?.jumped;
    const jump = jumped && Math.abs(jumped.st - prevST) < 2 ? jumped : null;
    const prevTurnCount = getThreadTurnNodes(el).length;
    const prevRow = findEarlierRow(el);
    let prevRowFootprint = 0;
    if (prevRow) {
      prevRowFootprint = (prevRow.offsetHeight || 28) + 6;
      const nextSib = prevRow.nextElementSibling;
      if (nextSib && typeof prevRow.getBoundingClientRect === "function" && typeof nextSib.getBoundingClientRect === "function") {
        const span = nextSib.getBoundingClientRect().top - prevRow.getBoundingClientRect().top;
        if (span > 0) prevRowFootprint = span;
      }
    }
    const anchors = capturePrependAnchors(el, s);
    const prevOA = s?.style ? s.style.overflowAnchor : "";
    if (s?.style) s.style.overflowAnchor = "none";

    const mutatedNodes = new Set();
    const mutatedTurnIds = new Set();
    el._mutatedPrependNodes = mutatedNodes;
    el._mutatedPrependTurnIds = mutatedTurnIds;
    el._animateEarlierPrepend = prepend;
    el._skipAutoStick = true;
    el._deferEarlierRowSync = true;
    try {
      el._redraw?.();
    } finally {
      el._animateEarlierPrepend = false;
      el._skipAutoStick = false;
      el._deferEarlierRowSync = false;
      el._mutatedPrependNodes = null;
      el._mutatedPrependTurnIds = null;
    }

    // Fold long messages before the place is kept. promptSizes would a frame later, in full view.
    if (go) for (const [body, r] of Array.from(el.querySelectorAll(".wd-prompt-body"), (n) => [n, n.getBoundingClientRect()])) foldPrompt(body, r);
    const nextRowState = desiredEarlierRowState(el);
    let deferRowCheckToRead = false;
    if (nextRowState === "none") {
      const existingRow = findEarlierRow(el);
      if (existingRow) {
        const addedTurns = getThreadTurnNodes(el).length - prevTurnCount;
        if (addedTurns >= 1) {
          syncEarlierRow(el, "none");
        } else {
          deferRowCheckToRead = true;
        }
      }
    } else {
      syncEarlierRow(el, nextRowState);
    }

    if (s) {
      markProgrammaticScroll(120);
      const pinMutOpts = (mutatedNodes.size || mutatedTurnIds.size) ? { mutatedNodes, mutatedTurnIds } : null;
      const resolved = resolvePrependAnchor(el, s, anchors, pinMutOpts);
      let compensatedByAnchor = false;
      let compensated = false;
      let measuredDelta = 0;
      if (resolved && typeof resolved.node.getBoundingClientRect === "function") {
        const scTopNow = typeof s.getBoundingClientRect === "function" ? s.getBoundingClientRect().top : 0;
        const nextRelTop = resolved.node.getBoundingClientRect().top - scTopNow;
        measuredDelta = nextRelTop - resolved.anchor.relTop;
        if (deferRowCheckToRead) {
          if (prevST + measuredDelta < prevRowFootprint) {
            el._earlierLeaving = true;
            el._keepEmptyEarlierSlot = true;
            syncEarlierRow(el, "leaving");
            el._earlierLeaveTimer = setTimeout(() => {
              el._earlierLeaveTimer = 0;
              if ((el._earlierGen || 0) !== gen || el._loadingEarlier) return;
              el._earlierLeaving = false;
            }, WD_EARLIER_LEAVE_MS);
          } else {
            syncEarlierRow(el, "none");
            measuredDelta = (resolved.node.getBoundingClientRect().top - scTopNow) - resolved.anchor.relTop;
          }
        }
        compensatedByAnchor = true;
        if (Math.abs(measuredDelta) > 0.5) {
          // Measured from where it is now: a shorter chat may have been clamped to its new end.
          s.scrollTop = Math.max(0, s.scrollTop + measuredDelta);
          compensated = true;
        }
      }
      if (!compensated && !compensatedByAnchor) {
        const nextSH = s.scrollHeight;
        let shDelta = nextSH - prevSH;
        if (deferRowCheckToRead) {
          if (prevST + shDelta < prevRowFootprint) {
            el._earlierLeaving = true;
            el._keepEmptyEarlierSlot = true;
            syncEarlierRow(el, "leaving");
            el._earlierLeaveTimer = setTimeout(() => {
              el._earlierLeaveTimer = 0;
              if ((el._earlierGen || 0) !== gen || el._loadingEarlier) return;
              el._earlierLeaving = false;
            }, WD_EARLIER_LEAVE_MS);
          } else {
            shDelta -= prevRowFootprint;
            syncEarlierRow(el, "none");
          }
        }
        if (Math.abs(shDelta) > 0.5) {
          s.scrollTop = Math.max(0, prevST + shDelta);
        }
      }
      if (s.style) s.style.overflowAnchor = prevOA;
      const moved = (st) => {
        if (landed) el._landedAt = st;
        if (jump) jump.st = st;
      };
      moved(s.scrollTop);
      // A wheel event can lift the programmatic guard before the browser
      // delivers this scroll. Measure its direction from the corrected top.
      const target = earlierScrollTargets.get(s);
      if (target?.el === el && el._pages) target.top = s.scrollTop;
      if (atEnd) { // stays there, and goes on following from there
        go.v = 0;
        stopStreamBottomFollow(el);
        return armThreadBottomPin(el);
      }
      armThreadAnchorPin(el, {
        onAdjust: moved,
        anchors,
        lastWrittenST: s.scrollTop,
        baseSH: s.scrollHeight,
        baseST: s.scrollTop,
        allowSHFallback: !compensatedByAnchor,
        commitTurnCount: getThreadTurnNodes(el).length,
        mutatedNodes: pinMutOpts?.mutatedNodes || null,
        mutatedTurnIds: pinMutOpts?.mutatedTurnIds || null,
      });
    }
  }
  // While a finger or its momentum scrolls the chat, iOS puts back the scrollTop it had before a
  // write (so does its own scroll anchoring). A page joined then leaves the reader at its start,
  // near enough to read the next, up to the top. So on a phone pages are read well ahead and join
  // while the chat rests. Should a flick reach the top first, the page joins there and then: the
  // scroll is stopped for it, which iOS does respect, and played on from there as an animation.
  const CHAT_AHEAD = 20, CHAT_BELOW = 5; // screens kept ready around what is read
  const TOUCH_STILL_MS = 150;
  let touchHeld = false, touchLiftedAt = -Infinity;
  const touchLifted = (ev) => {
    touchHeld = !!ev.touches?.length;
    touchLiftedAt = performance.now();
    if (glideTouched) glideTouchedAt = touchLiftedAt;
    glideTouched = false;
  };
  // Waits for what moves the reader's place to have its turn, and tells how: null, at once as ever.
  // { v, t }: with the scroll stopped, going on at v px/ms as of t. { leave }: not now, the
  // reader is about to run out of chat below instead.
  async function pageTurn(el, rest = false, signal = null) {
    if (!isCoarsePrimary()) return null;
    const s = scroller(el), tops = [];
    let still = 0, last = performance.now(), seen = el._scrolls, was = s.scrollTop;
    while (still < TOUCH_STILL_MS && !signal?.aborted) {
      await new Promise((done) => requestAnimationFrame(done));
      const now = performance.now(), gliding = chatGlide?.el === el, landing = el._restore?.land && Date.now() < el._restore.by;
      // A busy page can go long without a frame while the chat scrolls on: a stall counts as two at most.
      // Any scroll counts, as a touch that began in an HTML card's frame is not heard here.
      still = touchHeld || gliding || landing || seen !== el._scrolls ? 0 : still + Math.min(now - last, 34);
      last = now;
      seen = el._scrolls;
      if (rest || landing || !isChatPage(el)) continue;
      const h = s.clientHeight, top = s.scrollTop, down = top > was;
      was = top;
      if (down && el._reading && s.scrollHeight - h - top < h) return { leave: true };
      if (touchHeld || gliding) { tops.length = 0; continue; }
      if (top <= 0) return { v: 0, t: now };
      tops.push({ t: now, top });
      while (now - tops[0].t > 60) tops.shift();
      const ms = now - tops[0].t, v = ms > 40 ? (tops[0].top - top) / ms : 0;
      // Only after a touch heard to be let go: a drag on an HTML card looks the same otherwise.
      if (top < h && glideBy(v, Infinity) > top && now - touchLiftedAt < 4000) return { v, t: now };
    }
    return { v: 0, t: last };
  }

  // How far a scroll let go at v px/ms gets in ms, slowing as it does on iOS.
  const GLIDE_KEEP = 0.998;
  const glideBy = (v, ms) => v * (1 - GLIDE_KEEP ** ms) / -Math.log(GLIDE_KEEP);
  let chatGlide = null, glideTouched = false, glideTouchedAt = -Infinity;
  // The system plays it: writing scrollTop frame by frame feels rough on an iPhone.
  function startChatGlide(el, { v, t }) {
    // Till it is too slow to see, or at the top.
    const s = scroller(el), most = s.scrollTop, all = glideBy(v, Infinity);
    const ms = Math.log(Math.max(0.02 / v, 1 - most / all)) / Math.log(GLIDE_KEEP);
    const frames = Array.from({ length: 61 }, (_, i) => ({ transform: `translate3d(0, ${Math.min(most, glideBy(v, ms * i / 60))}px, 0)` }));
    const plays = Array.from(s.children, (n) => n.animate(frames, { duration: ms, fill: "both" }));
    for (const p of plays) p.currentTime = performance.now() - t; // the scroll went on while the page was drawn
    chatGlide = { el, plays };
    el.classList.add("is-chat-gliding");
    plays[0].onfinish = endChatGlide;
  }
  function glideOffset(el) {
    return chatGlide?.el === el ? new DOMMatrixReadOnly(getComputedStyle(el).transform).m42 : 0;
  }
  function endChatGlide() {
    const { el, plays } = chatGlide, s = scroller(el), by = glideOffset(el);
    chatGlide = null;
    for (const p of plays) p.cancel();
    el.classList.remove("is-chat-gliding");
    markProgrammaticScroll(120);
    s.scrollTop -= by;
    const target = earlierScrollTargets.get(s);
    if (target?.el === el) target.top = s.scrollTop;
    armThreadAnchorPin(el, { anchors: capturePrependAnchors(el, s) }); // what loads late above moves it no further
    scheduleAutoLoadEarlier(el);
  }
  document.addEventListener("scroll", (ev) => {
    const s = ev.target;
    const target = earlierScrollTargets.get(s);
    if (!target) return;
    const { el, top, time } = target;
    const at = target.top = s.scrollTop;
    const now = target.time = performance.now();
    el._scrolls = (el._scrolls || 0) + 1;
    if (!el._loadMore || el._loadingEarlier) return;
    if (now < programmaticScrollUntil && target.userUntil !== programmaticScrollUntil) return;
    const h = s.clientHeight, range = s.scrollHeight - h;
    if (range <= 100) return;
    const later = el._reading && (at > top || at >= range - 1);
    const gap = later ? range - at : at;
    if (gap >= 40) {
      if (!isChatPage(el) || (!later && at >= top) || el._earlierFailed === true) return;
      // Normally allow 550 ms, at most four screens. If the last request
      // took over 400 ms, extend both up to 2x for this chat. A pause or
      // slow reading still needs only one screen.
      const dt = now - time;
      const ahead = dt > 0 && dt < 100 ? Math.abs(top - at) * 550 / dt : 0;
      const scale = Math.min(2, Math.max(1, (el._pages?.pageMs || 0) / 400));
      const most = !later && isCoarsePrimary() ? CHAT_AHEAD * h : Math.max(h, scale * Math.min(4 * h, ahead));
      if (gap > most) return;
    }
    if (gap > range * 0.8) return;
    if (later) loadEarlier(el, { later: true });
    else el._loadMore(gap >= 40 ? { ahead: true } : undefined);
  }, { capture: true, passive: true });
  document.addEventListener("touchstart", (ev) => {
    touchHeld = true;
    // On the node itself: the document never hears the end of a touch whose node a redraw removed.
    ev.target.addEventListener("touchend", touchLifted, { passive: true });
    ev.target.addEventListener("touchcancel", touchLifted, { passive: true });
  }, { capture: true, passive: true });
  // As with the system's own momentum, the touch that stops it presses nothing, nor opens an image.
  document.addEventListener("click", (ev) => {
    if (performance.now() - glideTouchedAt > 150) return;
    ev.preventDefault();
    ev.stopImmediatePropagation();
  }, true);

  const threadCache = new Map();
  const threadPlanCache = new Map();
  const threadEarlierCache = new Map();
  const THREAD_EARLIER_CACHE_MAX_MSGS = 600;
  function getThreadEarlierCache(key) {
    return (key && threadEarlierCache.get(key)) || null;
  }
  function keepThreadEarlier(key, msgs, earlier, log) {
    if (!key || !Array.isArray(msgs) || !msgs.length) return;
    threadEarlierCache.delete(key);
    if (msgs.length > THREAD_EARLIER_CACHE_MAX_MSGS) return;
    threadEarlierCache.set(key, { msgs: msgs.slice(), earlier: Number(earlier) || 0, log });
    while (threadEarlierCache.size > 12) threadEarlierCache.delete(threadEarlierCache.keys().next().value);
  }
  function clearThreadEarlierCache(key) {
    if (key) threadEarlierCache.delete(key);
  }
  function keepThreadPlan(key, plan) {
    if (!key) return;
    threadPlanCache.delete(key);
    if (plan) {
      threadPlanCache.set(key, plan);
      while (threadPlanCache.size > 24) threadPlanCache.delete(threadPlanCache.keys().next().value);
    }
  }
  const SKELETON = `<div class="thread-skel" aria-label="Loading">${["user", "a", "a short", "tools", "user short", "a", "a short"].map((c) => `<div class="sk ${c}"></div>`).join("")}</div>`;
  function primeThread(el, key) {
    el._replySession = null;
    el._sig = ""; el._dataSigAll = ""; el._blocks = null; el._turnIds = null; el._turnDataSigs = null; el._turnRunFlags = null; el._turnContentKeys = null; el._renderedCacheKey = ""; el._fresh = true;
    const ec = getThreadEarlierCache(key);
    const got = (ec?.msgs?.length ? ec.msgs : null) || (key && threadCache.get(key));
    if (got) {
      if (ec?.msgs?.length) el._liveEarlier = ec.earlier;
      el._serverPlan = threadPlanCache.get(key) || null;
      drawThread(got, el, undefined, { cacheKey: key, noBirthPace: true });
      if (!el._chunking) el._renderedCacheKey = key;
      el._fresh = !el._restore;
    } else el.innerHTML = SKELETON;
  }
  // run: the one a pane's messages are of (paneRun), "" where not known; pages kept from another go. live: how many of
  // the last are its live view's, which alone tell its plan (planCards).
  function keepThread(key, msgs, run = "", live = msgs?.length) {
    if (!key || !msgs || !msgs.length) return;
    if ((threadCache.get(key)?.run || "") !== run) clearThreadEarlierCache(key);
    threadCache.delete(key);
    threadCache.set(key, Object.assign(msgs.slice(-240), { run, live }));
    while (threadCache.size > 20) threadCache.delete(threadCache.keys().next().value);
  }

  document.addEventListener("click", async (ev) => {
    const b = ev.target.closest("[data-act=ask-reveal]"), e = b && shownExt();
    if (!actsOf(e).reveal) return;
    b.disabled = true;
    try { await sessionCommand(extCmd(e), "reveal"); toast(tx("ext.revealedClaude", "已在电脑上的 Claude 桌面版打开这个会话")); }
    catch (err) { toast(err.message, "attn"); }
    finally { b.disabled = false; }
  });
  // An end-of-turn button answers by sending its label from this view's composer.
  document.addEventListener("click", (ev) => {
    const startupTermBtn = ev.target.closest?.('[data-act="startup-term"]');
    if (startupTermBtn) {
      const scope = startupTermBtn.dataset?.scope || (startupTermBtn.closest?.("#worker-drawer") ? "wd" : "detail");
      if (scope === "wd") {
        if (!drawerShell().hasLiveWorkerPane() || isWdShell()) return;
        drawerShell().switchWorkerMode("screen");
      } else if (current && !isShell() && canViewTerminal(find(current))) {
        if (prefs.devMode()) {
          setMode("screen");
        } else {
          detailPeekMode = "screen";
          applyMode();
          closeStream();
          resetChat();
          resetScreen();
          openStream();
        }
      }
      return;
    }
    const foldHead = ev.target.closest?.(".wd-task-fold-head");
    if (foldHead) {
      const msg = foldHead.closest?.(".msg.user.is-task-fold");
      const threadEl = foldHead.closest?.(".thread");
      if (!msg) return;
      if (threadEl) cancelBriefAutoCollapse(threadEl);
      const expanded = msg.classList.toggle("is-expanded");
      if (expanded) {
        msg.classList.remove("is-startup-open");
      } else {
        clearStartupCapAfterCollapse(threadEl, msg);
      }
      foldHead.setAttribute("aria-expanded", expanded ? "true" : "false");
      const key = msg.dataset?.promptKey;
      if (threadEl) {
        if (msg.dataset?.initialTask === "1") {
          threadEl._taskBriefManualState = expanded ? "expanded" : "collapsed";
          threadEl._startupBriefAutoExpanded = false;
        }
        if (key) {
          if (!threadEl._expandedPromptKeys) threadEl._expandedPromptKeys = new Set();
          if (expanded) threadEl._expandedPromptKeys.add(key);
          else threadEl._expandedPromptKeys.delete(key);
        }
        if (expanded) scrollExpandedFoldIntoView(threadEl, msg, foldHead);
      }
      return;
    }
    const btn = ev.target.closest?.(".wd-prompt-toggle");
    if (btn) {
      const msg = btn.closest?.(".msg.user.is-collapsible");
      const threadEl = btn.closest?.(".thread");
      if (!msg) return;
      const expanded = msg.classList.toggle("is-expanded");
      btn.setAttribute("aria-expanded", expanded ? "true" : "false");
      clearTimeout(msg._ptAnimTimer);
      msg._ptAnimTimer = 0;
      if (expanded) {
        const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
        if (!reduced) {
          msg.classList.add("is-just-expanded");
          msg._ptAnimTimer = setTimeout(() => {
            msg._ptAnimTimer = 0;
            msg.classList.remove("is-just-expanded");
          }, 200);
        }
      } else {
        msg.classList.remove("is-just-expanded");
      }
      const key = msg.dataset?.promptKey;
      if (threadEl && key) {
        if (!threadEl._expandedPromptKeys) threadEl._expandedPromptKeys = new Set();
        if (expanded) threadEl._expandedPromptKeys.add(key);
        else threadEl._expandedPromptKeys.delete(key);
      }
      if (expanded && threadEl) scrollExpandedFoldIntoView(threadEl, msg, msg);
      return;
    }
    const wrapBtn = ev.target.closest?.("[data-act=wrap-close], [data-act=wrap-app]");
    if (wrapBtn) {
      const closes = wrapBtn.dataset.act === "wrap-close";
      if (closes || wrapCurrent(wrapBtn)) onWrapAct(wrapBtn);
      if (closes) renderSide(); // its row waits on no answer now
      return;
    }
    const b = ev.target.closest("[data-act=ask-reply]");
    // One drawn before its run ended (history, an ended worker) answers nothing: its redraw shows it read only.
    if (!b || resolveThreadLiveContext(b.closest(".thread")).isEnded || !wrapCurrent(b)) return;
    // One answer: the box takes no more till it is drawn again, its message in, or that was not sent (dropPaneEcho).
    const btns = [...(b.closest(".ask-card")?.querySelectorAll?.("button") || [])], hold = (on) => { for (const x of btns) x.disabled = on; };
    hold(true);
    if (b.closest("#worker-drawer") && wdPaneId) {
      sendMessageToPane(wdPaneId, b.dataset.text || "", undefined, find(wdPaneId), wdRun()).catch((err) => { hold(false); toast(err.message, "attn"); });
      return;
    }
    // Through the view's composer (its editor, if it has one), leaving what is being written there as it is.
    const form = b.closest("section.view")?.querySelector("form.composer:not([hidden])");
    if (!form?._sendText) { hold(false); toast(tx("ext.cantSendHere", "这里没法发消息，去电脑上回答"), "attn"); return; }
    form._sendText(b.dataset.text);
  });
  // Pane id's run as listed now, null while it is not: its binding, or its session where a Hub lists none.
  function paneRun(id) {
    const v = find(id);
    return v ? id + "|" + (v.binding || v.session || "") : null;
  }
  // Whether card button b is of the conversation its view is on. The open pane's chat may still show another's:
  // kept messages before the stream's first patch, or a session the pane is listed off already (/new). Those answer
  // nothing and say so. A Worker drawer's and an outside session's stand as they are.
  function wrapCurrent(b) {
    const th = b.closest(".thread"), chat = th?._chatView;
    if (th?.id !== "thread") return true;
    if (chat?.run != null && chat.run === paneRun(current)) return true;
    toast(chat?.run != null ? tx("wrap.commitGone", "会话已经变了，这条消息没有发送") : tx("ext.waitingStream", "暂时读不到会话记录，正在等待实时连接…"), "attn");
    chat?.recheck?.();
    return false;
  }
