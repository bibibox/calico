  // ───────────────────────────── a personal chat's progress and turn cards
  // The run line ends the conversation while a turn goes; the current plan tops the composer's box. Inside each turn: what still runs behind the reply, the tasks it proposes
  // for sessions of their own (session_tasks.go), and its end-of-turn box (renderTurnAsk).
  const TURN_PLAN_TOOL = "mcp__ccd_turn__update_plan";
  const TURN_TASK_TOOL = "mcp__ccd_session__start_session";
  const taskBusy = new Set(); // cards with an answer on its way
  const taskWay = new Map(); // how a card is to start, once picked: fresh, fork, or edit (as a draft on the new-session page)

  // A showing can be mounted again on returning to its pane. Keep its id, never the card or its text.
  const seenRequests = new Set();
  function highlightRequest(card, key) {
    if (!key) {
      const { askInteraction, askId, task, anchorKey } = card.dataset;
      const pane = card.parentElement?._askPane || current;
      key = [paneRun(pane) || pane, askInteraction || askId || task || anchorKey || hashField(card.querySelector(".ask-q")?.textContent)].join("|");
    }
    if (!document.hidden) card.getAnimations().find((a) => a.id === "request-edge")?.cancel();
    if (seenRequests.has(key) || card.querySelector(".dot.is-router, .dot.is-quota")) return;
    seenRequests.add(key);
    if (seenRequests.size > 200) seenRequests.delete(seenRequests.values().next().value);
    if (document.hidden || prefersReducedMotion()) return;
    card.animate([
      { outline: "3px solid transparent" },
      { outline: "3px solid color-mix(in srgb, var(--attn) 14%, transparent)", borderColor: "var(--attn)", offset: .28 },
      { outline: "3px solid transparent" },
    ], { id: "request-edge", duration: 620, easing: "ease-out" });
  }

  // The list as the turn under way last left it, all done once wrapped up; stale: from before the message I sent into
  // that turn. held: the Hub's latest, for a turn longer than the messages here.
  function turnPlan(msgs, held) {
    // The daemon reports only the current turn. Its id is unrelated to the log's user-line offsets.
    if (held?.name === "turn/plan/updated") {
      const todos = parseWorkerTodoMsg(held);
      return todos && { todos, stale: false, daemonTurn: held.turn_id };
    }
    // Claude Code logs my interrupting it as a message of mine: the list it cut short is still that turn's.
    const cut = (m) => m?.kind === "user" && /^\[Request interrupted by user/.test(m.text || "");
    const last = msgs.at(-1);
    let stale = false;
    const read = (m, todos) => {
      const claude = m.name === TURN_PLAN_TOOL;
      // Only Claude's list can stand across a steer or its interruption marker.
      const anotherTurn = last?.turn_id && m.turn_id && m.turn_id !== last.turn_id;
      if (stale ? !claude : anotherTurn && !(claude && cut(last))) return null;
      return { todos, intro: claude ? m.text : "", stale };
    };
    for (let i = msgs.length - 1; i >= 0; i--) {
      const m = msgs[i];
      if (m?.kind === "user" && !cut(m)) {
        let was = i - 1;
        while (msgs[was]?.kind === "compaction") was--;
        // ponytail: whether a message the page starts at was one into a turn goes untold: its list leaves with what is before it
        if (was < 0 || msgs[was].phase === "final" || msgs[was].err_kind || cut(msgs[was])) return null; // it opened a turn of its own
        stale = true;
      }
      const todos = m?.kind === "tool" && parseWorkerTodoMsg(m);
      if (todos) return read(m, todos);
    }
    const first = msgs[0]?.turn_id;
    const todos = held?.turn_id && (!first || held.turn_id === first) && parseWorkerTodoMsg(held);
    return todos ? read(held, todos) : null;
  }
  const countRunning = (key, one, many, n) => (!n ? "" : n === 1 ? tx(key + "One", one) : tx(key, many, { n }));
  const agentsRunning = (n) => countRunning("run.agent", "1 个子 agent 运行中", "{n} 个子 agent 运行中", n);
  // ── the current plan, on top in the composer's box: a paw a step in a row, walked, pressing down or ahead, and the number
  // where the last one stands. Folded, the step in hand is beside them; unfolded, its steps are below, under what the agent said of them.
  const planBox = $("#d-plan"), planBar = $("#d-plan-bar"), planSteps = $("#d-plan-steps");
  const PLAN_PAWS = 12, PLAN_NEAR = 6; // a row's most, and a narrow one's: a longer plan shows those around the step in hand
  const PLAN_PAW = '<ellipse cx="4.5" cy="10" rx="1.7" ry="2.3" transform="rotate(-20 4.5 10)"/><ellipse cx="9.1" cy="5.7" rx="1.8" ry="2.5"/><ellipse cx="15" cy="5.7" rx="1.8" ry="2.5"/><ellipse cx="19.5" cy="10" rx="1.7" ry="2.3" transform="rotate(20 19.5 10)"/><path d="M6.4 15.4c1.4-1.5 2.6-4.2 5.6-4.2s4.1 2.7 5.6 4.2c2.1 2.6.7 5.6-2.2 5.1-2.4-.5-4.4-.5-6.8 0-2.9.5-4.3-2.5-2.2-5.1Z"/>';
  const planPaw = (status, far) => `<svg class="plan-paw is-${status}${far ? " is-far" : ""}" viewBox="0 0 24 24" aria-hidden="true">${PLAN_PAW}</svg>`;
  // How the plan stands: "" (over, or cut short: nothing to show), stale, ask (waits for me), fail, done or run.
  function planState({ todos, stale }, live) {
    if (stale) return "stale";
    // Its stream may say working while a question waits, as the header has it; not once that is answered.
    const v = find(current);
    if (live.isBlocked || (v?.status === "blocked" && (v.questions?.length || isAgentPendingAskVisible(v)))) return "ask";
    if (live.isFailed) return "fail";
    if (!liveTurnOpen(live)) return "";
    return todos.items.every((it) => it.status === "done" || it.status === "skipped") ? "done" : "run";
  }
  function planSays(state) {
    const v = find(current);
    return state === "ask" ? blockedWorkerLabel(v) : state === "fail" ? stopKindLabel(stopKind("error", v)) || tx("calico.st.failed", "出错了") : "";
  }
  const PLAN_CHECK = '<svg viewBox="0 0 12 12" aria-hidden="true"><path d="M2.4 6.4 5 8.9 9.6 3.4"/></svg>';
  function planCardHTML(todos, intro, state) {
    const says = {
      done: tx("md.stepDone", "已完成"), active: tx("md.stepActive", "进行中"), pending: tx("md.stepTodo", "待办"),
      failed: tx("md.stepError", "阻塞或失败"), skipped: tx("worker.todoSkipped", "已跳过"),
    };
    const word = planSays(state);
    const time = ({ start, end, status }) => {
      if (status === "active" && word) return `<time class="plan-say">${esc(word)}</time>`;
      if (!(start > 0)) return "";
      if (end > start) return `<time>${formatCompactDuration(end - start)}</time>`;
      return state === "run" && status === "active" ? `<time data-at="${start}"></time>` : "";
    };
    return (intro ? `<p class="plan-intro">${esc(intro)}</p>` : "") + `<ol class="turn-plan">` + todos.items.map((it) =>
      `<li class="is-${it.status}"><i role="img" aria-label="${esc(says[it.status])}">${it.status === "done" ? PLAN_CHECK : ""}</i><span>${esc(it.title)}</span>${time(it)}</li>`).join("") + `</ol>`;
  }
  // Between two steps the next one is in hand, as the title has it (parseWorkerTodoMsg): paws, number and title agree.
  function planInHand(todos) {
    let at = todos.items.findIndex((it) => it.status === "active");
    if (at < 0) at = todos.items.findIndex((it) => it.status === "pending" || it.status === "failed");
    return { ...todos, at, items: todos.items.map((it, i) => (i === at && it.status === "pending" ? { ...it, status: "active" } : it)) };
  }
  const planStep = ({ at, items }) => at < 0 ? items.length : at + 1;
  const firstPaw = (todos, row) => Math.max(0, Math.min(planStep(todos) - row / 2, todos.items.length - row));
  function planBarHTML({ todos, planState: state }) {
    const { items, activeTitle } = todos, n = items.length, word = planSays(state), step = planStep(todos);
    const from = firstPaw(todos, PLAN_PAWS), near = firstPaw(todos, PLAN_NEAR);
    const paws = items.slice(from, from + PLAN_PAWS).map((it, i) => planPaw(it.status, from + i < near || from + i >= near + PLAN_NEAR));
    return `<span class="plan-trail${n > PLAN_NEAR ? " is-many" : ""}">${paws.join("")}</span><span class="plan-n">${step}/${n}</span>`
      + (state === "stale" ? `<span class="plan-old">${esc(tx("run.planBefore", "之前的计划"))}</span>` : "")
      + (word ? `<span class="plan-say">${esc(word)}</span>` : "") + `<span class="plan-what">${esc(state === "done" ? tx("run.planDone", "都走完了") : activeTitle)}</span>`
      + `<svg class="plan-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3.5 10.5 8 6 12.5"/></svg>`;
  }
  // It takes its height from the chat above: one read at its end stays at its end.
  let planPin = 0, planWas = null;
  const holdChatEnd = (delay = 0) => {
    const th = $("#thread"), place = th._restore; // where one drawn again is about to go
    planPin = nearBottom(th) && (!place || place.atBottom) ? performance.now() + delay + 400 : 0;
  };
  function letChatEndGo() { planPin = 0; } // I scroll
  if (planBox && typeof ResizeObserver === "function") new ResizeObserver(() => { if (performance.now() < planPin && !chatLanded($("#thread"))) stick($("#thread"), true); }).observe(planBox);
  function tickPlan() {
    clearInterval(planBox._clock);
    const timers = [...planSteps.querySelectorAll("time[data-at]")];
    if (!timers.length) return;
    const tick = () => {
      const now = Date.now();
      for (const t of timers) setText(t, now > +t.dataset.at ? formatCompactDuration(now - t.dataset.at, { short: true }) : "");
    };
    tick();
    planBox._clock = setInterval(tick, 1000);
  }
  // The step in hand, where the top of the list does not reach it: by the height it unfolds to, none yet as I open it.
  function showPlanStep() {
    const li = planSteps.querySelector("li.is-active"), full = parseFloat(getComputedStyle(planSteps).maxHeight);
    if (li) planSteps.scrollTop = li.offsetTop + li.offsetHeight > full ? li.offsetTop - full / 2 : 0;
  }
  // It comes up folded: on a computer until I unfold it there, which holds for the next ones; on a phone, or a page as low
  // as one on its side, but in the turn I unfolded it in. From then on only my click changes it.
  const planSmall = () => narrow() || matchMedia("(max-height: 500px)").matches;
  let planTurn = "", planPeek = ""; // the turn it shows; the one I unfolded it in, there
  const closedPlans = new Set(); // completed and put away, including after a switch or a later approval
  const planOpens = () => (planSmall() ? planTurn === planPeek : !store.get("planFolded", true));
  const planExpanded = () => planBar.getAttribute("aria-expanded") === "true";
  planBar?.addEventListener("click", () => {
    const done = planWas?.at < 0;
    if (!planSlide?.out || done) endPlanSlide();
    const open = !planExpanded();
    if (done && open) closedPlans.delete(planWas.key);
    if (planSmall()) planPeek = open ? planTurn : "";
    else store.set("planFolded", !open);
    holdChatEnd();
    planBar.setAttribute("aria-expanded", String(open));
    showPlanStep();
    if (done && !open) slidePlan(true);
  });
  // It slides up as it comes and down as it goes, its last step done for a moment first; only in a chat I am reading
  // (drawn: by a draw of its messages, after one of the same run). In one I come to or leave, it is there or not at once.
  const PLAN_DONE_MS = 500;
  let planRead = "", planDoneAt = 0, planTimer = 0, planSlide = null;
  function slidePlan(out) {
    if (out && planWas?.at < 0) { // leaving mid-slide cancels its finish
      closedPlans.add(planWas.key);
      if (closedPlans.size > 24) closedPlans.delete(closedPlans.values().next().value);
    }
    const end = () => {
      if (!out) return endPlanSlide();
      const read = planRead;
      syncPlan(null);
      planRead = read;
    };
    if (!planBox.animate || matchMedia("(prefers-reduced-motion: reduce)").matches) return end();
    const frames = [{ height: "0px", opacity: 0 }, { height: planBox.offsetHeight + "px", opacity: 1 }];
    const delay = out && planDoneAt ? Math.max(0, planDoneAt + PLAN_DONE_MS - performance.now()) : 0;
    if (out) holdChatEnd(delay);
    planSlide = planBox.animate(out ? frames.reverse() : frames, { duration: out ? 220 : 280, delay, easing: "cubic-bezier(.22, 1, .36, 1)", fill: "both" });
    planSlide.out = out;
    planSlide.onfinish = end;
  }
  function endPlanSlide() {
    clearTimeout(planTimer);
    if (planSlide) planSlide.onfinish = null;
    planSlide?.cancel();
    planSlide = null;
  }
  function syncPlan(cards, drawn = false) {
    if (!planBox) return;
    if (cards?.todos && closedPlans.has(cards.todos.key)) {
      if (cards.todos.at < 0) cards = null;
      else closedPlans.delete(cards.todos.key); // more work in the same turn
    }
    const state = cards?.planState || "", bar = state && planBarHTML(cards), list = state && cards.plan;
    const read = drawn && $("#thread")._chatView?.hasCurrentRun?.() ? paneRun(current) : "", slides = !!read && read === planRead;
    const sameTurn = slides && planTurn === cards?.planTurn, before = planBox.dataset.state;
    planRead = read;
    if (state) planTurn = cards.planTurn;
    if (!state && slides && before) {
      if (sameTurn && planWas?.at < 0 && planExpanded()) return;
      if (!planSlide?.out) { endPlanSlide(); slidePlan(true); }
      return;
    }
    if (!state || planSlide?.out) endPlanSlide();
    if (before === state && planBar._html === bar && planSteps._html === list) return;
    holdChatEnd();
    const comes = state && !before;
    if (state !== "done" || !sameTurn) { clearTimeout(planTimer); planDoneAt = 0; }
    if (comes) planBar.setAttribute("aria-expanded", String(planOpens()));
    planBox.dataset.state = state;
    setHTML(planBar, bar);
    setHTML(planSteps, list);
    planBox.hidden = !state;
    if (comes && slides) slidePlan(false);
    const was = planWas;
    planWas = state ? cards.todos : null;
    tickPlan();
    if (!planWas) return;
    if (sameTurn && before === "run" && (state === "run" || state === "done") && !document.hidden) walkPlan(was, planWas);
    showPlanStep();
  }
  // Only steps walked here: no stamp for a restored list, a failed step or an interrupted turn.
  function walkPlan(was, todos) {
    const { items, at } = todos;
    if (was.items.length !== items.length || items.some((it) => it.status === "failed")) return;
    const walked = (it, i) => it.status === "done" && was.items[i].status !== "done" && was.items[i].title === it.title;
    if (!items.some(walked)) return;
    const paws = planBar.querySelectorAll(".plan-paw"), from = firstPaw(todos, PLAN_PAWS);
    if (at < 0) {
      endPlanSlide();
      planDoneAt = performance.now();
      planBar.querySelector(".plan-trail").classList.add("is-finished");
      paws.forEach((p, i) => p.style.setProperty("--beat", Math.min(52, 250 / paws.length) * i + "ms"));
      if (!planExpanded()) planTimer = setTimeout(() => slidePlan(true), PLAN_DONE_MS);
    } else {
      paws.forEach((p, i) => { if (walked(items[from + i], from + i)) p.classList.add("is-new"); });
    }
    if (at < 0 || planStep(was) !== planStep(todos)) planBar.querySelector(".plan-n").classList.add("is-new");
  }
  // Whether el shows the run its pane is on now: by its stream; until that speaks, by the run its messages were kept from.
  // Another run's plan, or that of a run without a name, is never shown.
  const keptRunIsCurrent = () => { const v = find(current); return !!(v?.binding || v?.session) && threadCache.get("p:" + current)?.run === paneRun(current); };
  function showsPaneRun(el) {
    return (!!el._msgs && el._chatView?.hasCurrentRun?.() !== false) || keptRunIsCurrent();
  }
  // The plan of a personal chat back on screen, by its kept messages and how its pane is listed, till its stream speaks.
  function restorePlan(th) {
    const v = find(current), drawn = th._renderedCacheKey === "p:" + current && th._grp;
    const own = drawn && v && !isShell() && !isCalicoOwned(v) && keptRunIsCurrent();
    syncPlan(own ? planCards(th, drawn.turns, drawn.list, paneLiveCtx()) : null);
  }
  // ── the run line, after the last message: how long this turn has run, less what it waited for me, its tokens and what
  // it is at. Up from the moment I send till the turn ends or an approval card takes its place; its time is counted only
  // from when the agent takes my message, which reads the same after a switch away, a reload, or elsewhere.
  const runBox = $("#d-run");
  const RUN_HANDOFF_MS = 3000; // the transcript has my message before the pane says it works
  const RUN_CLOCK_MS = 2000; // a turn younger than this shows its dots alone
  // ponytail: a tool's input can come all at once when written, so a long one (about 10 KB) reads as silence till then; of
  // 7485 answers 4 began so and took longer than this. A sign of its own from Claude Code would do better.
  const RUN_QUIET_MS = 30000;
  // The open pane's turn. since: when it began, 0 not told; ran: its agent's clock as last read, Infinity where it has
  // not said; read: when that was read, 0 where the time since says nothing (a wait for me);
  // held: till when a message taken off its echo keeps the line up; asked: since when it waits for me, 0 while it does not;
  // past: when the turn before my send began, which its messages still say till mine is among them;
  // owed: what the model has yet to begin answering and the tokens by then, "" while it owes nothing; quiet: since when.
  const RUN_IDLE = { since: 0, ran: Infinity, read: 0, held: 0, asked: 0, past: 0, quiet: 0, owed: "" };
  const run = { pane: "", timer: 0, ...RUN_IDLE };
  const runSends = new Set(); // sends under way that show no echo (only Codex's and Claude Code's do): { pane, at }
  // The agent's own clock, as its status line has it ("1h 2m 3s"); null where it shows none.
  function liveClockMs(meta) {
    for (const part of meta.split("·")) {
      const m = /^(?:(\d+)h)? ?(?:(\d+)m)? ?(?:(\d+)s)?$/.exec(part.trim());
      if (m?.[0]) return ((m[1] || 0) * 3600 + (m[2] || 0) * 60 + +(m[3] || 0)) * 1000;
    }
    return null;
  }
  // When I sent what is still on its way: a new session's first message, an echo, or a send that shows none.
  function runSentAt(th) {
    const o = th._opening;
    return (o && !o.late && !o.error && Number(o.msg.started_at)) || paneEchoItems().find((it) => it.st === "sending")?.item.at
      || [...runSends].find((s) => s.pane === current)?.at || 0;
  }
  // One of those from the open pane, and a moment more for the pane to work.
  function runWhileSending(send) {
    const mine = { pane: current, at: Date.now() };
    const end = () => { runSends.delete(mine); syncRunLine(); };
    runSends.add(mine);
    syncRunLine();
    return send().then((r) => { setTimeout(end, RUN_HANDOFF_MS); return r; }, (err) => { if (run.pane === mine.pane) runUnsent(); end(); throw err; });
  }
  // A message that did not go in holds no line for its turn.
  function runUnsent() { run.held = 0; }
  // From my message; woken again after its reply, from what it did first then. 0 if neither is among the messages here.
  // ponytail: a message sent into the turn reads as its start, and a wait for me counts, where no clock says otherwise
  // (agy, ACP; after a reload)
  function turnBegan(msgs) {
    let at = 0;
    for (let i = msgs.length - 1; i >= 0; i--) {
      const m = msgs[i];
      if (m.phase === "final") return at;
      at = Number(m.started_at) || at;
      if (m.kind === "user") return at;
    }
    return 0;
  }
  // That it thinks only on its word (its status line's, its daemon's, a thought still coming in): waiting for the model,
  // or for a command, is not thinking. Else the status line's own words, but where the end of the chat already says it (a
  // step in hand, the reply being written); Claude Code's are random.
  function runPhase(ctx, tail, msgs, turn) {
    if (ctx.isRetrying) return STATUS_LABEL.retrying;
    if (/^compacting/i.test(tail)) return tx("run.compacting", "正在压缩上下文");
    if (!ctx.isWorking) return "";
    const last = msgs.at(-1), seg = turn?.segments.at(-1);
    if (ctx.live?.thinking || (last?.kind === "thought" && last.status === "running")) return tx("tl.phaseThinking", "正在思考");
    if (find(current)?.kind === "claude" || seg?.kind === "reply" || (seg?.kind === "steps" && seg.steps.some((s) => s.msg.status === "running"))) return "";
    return /^thinking\W*$/i.test(tail) ? tx("tl.phaseThinking", "正在思考") : /^working\W*$/i.test(tail) ? "" : tail;
  }
  // Whether Claude Code has waited long for the model to begin its answer. Its status line has no word for that (wordless:
  // nor for anything else now, only its random one): its tokens stand still, where an answer being written moves them.
  // at is when that line was read, so a stream of ours that stalls is not taken for the model's silence. Work after a final
  // reply is a turn no message of mine began: a background task's notice, a slash command.
  function runUnanswered(wordless, msgs, turn, tokens, at) {
    const last = msgs.at(-1);
    const owes = wordless && find(current)?.kind === "claude" && !!last && last.kind !== "thought" && (last.kind !== "assistant" || last.phase === "final")
      && !turn?.rawItems.some(({ msg: m }) => m.status === "running" && !m.subagent?.background);
    const owed = owes ? [last.step_id || last.turn_id, tokens].join(" ") : "";
    if (!owed || owed !== run.owed) Object.assign(run, { owed, quiet: at });
    return owes && at - run.quiet >= RUN_QUIET_MS;
  }
  function runClock(ms) {
    const s = Math.max(0, Math.floor(ms / 1000)), m = Math.floor(s / 60), h = Math.floor(m / 60);
    return (h ? `${h}h ` : "") + (m ? `${m % 60}m ` : "") + `${s % 60}s`;
  }
  function syncRunLine() {
    if (!runBox) return;
    clearTimeout(run.timer);
    const th = $("#thread"), now = Date.now(), pane = view === "pane" && curMode() === "chat" && current || "";
    if (run.pane !== pane) Object.assign(run, RUN_IDLE, { pane });
    const ctx = pane ? paneLiveCtx() : endedLiveCtx(), sent = pane ? runSentAt(th) : 0, msgs = pane ? threadMsgs(th) : [];
    const kept = !!pane && !th._msgs && !th._startup && threadCache.has("p:" + pane); // last time's messages, until the stream's
    const going = ctx.isWorking || ctx.isRetrying, asks = ctx.isBlocked || (!!pane && liveDialogShown());
    // The pane's stream says it works, not its row alone, which may be behind: the sends without an echo before that are in.
    if (ctx.live) for (const s of runSends) if (s.pane === pane && s.at < (ctx.live.at || now)) runSends.delete(s);
    if (going) run.held = 0;
    else if (sent && !asks) {
      if (!run.held) Object.assign(run, { since: 0, ran: Infinity, read: 0, past: turnBegan(msgs) }); // a turn of its own, whatever ran before it
      run.held = now + RUN_HANDOFF_MS;
    }
    const on = !th._reading && !asks && !!(sent || (going && (msgs.length || kept)) || (now < run.held && msgs.at(-1)?.kind === "user"));
    if (on && kept && !sent) { // its place alone: those tell no time of the turn under way
      Object.assign(run, RUN_IDLE);
      setText($("#d-run-text"), "");
    } else if (on) {
      const { live } = ctx, { tail, meta } = splitLiveTailMeta(live?.tail, live?.meta), ran = liveClockMs(meta);
      if (run.asked && run.since) run.since += now - run.asked; // what it waited for me is not its time, as its own clock has it
      run.asked = 0;
      if (ran !== null) {
        // Its clock, once it shows one. A later start is taken from its first reading or another turn's (started over, or
        // behind the time gone by since last read: a phone asleep meanwhile), unless less than RUN_CLOCK_MS later: it tells
        // whole seconds, read off a screen. Read as of the event, which may be the last one for a while.
        const read = live.at || now, began = read - ran, due = run.read ? Math.max(0, read - run.read - 5000) : 0;
        if ((ran < run.ran + due && began > run.since + RUN_CLOCK_MS) || began < run.since) run.since = began;
        Object.assign(run, { ran, read });
      }
      const at = live ? turnBegan(msgs) : 0;
      if (at !== run.past) run.since ||= at;
      const tokens = meta.split("·").find((p) => /\d.*tokens?\s*$/.test(p))?.replace(/[↑↓]/, "").trim();
      const young = run.since && now - run.since < RUN_CLOCK_MS;
      const turn = th._tlTurns?.at(-1), said = runPhase(ctx, tail, msgs, turn);
      // Its random word is one line; two are the screen's last, with no status line (a "!" command of mine runs).
      const wordless = !said && /(…|\.{3})$/.test(tail) && !live?.tail.includes("\n") && !/\brunning \w+ hooks?\b/i.test(tail + meta);
      const unanswered = runUnanswered(wordless, msgs, turn, tokens, live?.at || now);
      const phase = said || (unanswered ? tx("run.unanswered", "模型还没有响应") : "")
        || (sent && !run.since && th._opening ? tx("run.starting", "正在启动") : "");
      setText($("#d-run-text"), young ? "" : [run.since && runClock(now - run.since), tokens, phase].filter(Boolean).join(" · "));
      run.timer = setTimeout(syncRunLine, 1000 - (run.since ? Math.max(0, now - run.since) % 1000 : 0));
    } else if (asks) {
      // The same turn, its clock stopped, maybe well before this page saw it (a phone asleep): the agent's own, where it has
      // one, is taken as it goes on.
      Object.assign(run, { ran: Infinity, read: 0, asked: run.asked || now, owed: "" });
    } else Object.assign(run, RUN_IDLE);
    if (runBox.hidden !== on) return;
    const was = !!th.childElementCount && !th._restore && nearBottom(th) && !chatLanded(th);
    runBox.hidden = !on;
    stick(th, was);
  }
  // What still runs behind this chat, as the card beside it lists it; nothing once its terminal tells of none.
  function runningBehind(el) {
    const ov = find(current)?.background ? sessCardOf(el)?.ov : null, live = (list) => (list || []).filter((x) => x.status === "running").length;
    return { cmds: live(ov?.commands), agents: live(ov?.subagents) };
  }
  // All the turns' cards show that no message tells: once it is not what they were drawn with, they are drawn again (liveRedrawDue).
  function cardsSig(el) {
    const v = find(current);
    return JSON.stringify([runningBehind(el), currentTasks(el).map(taskSig), v?.status === "blocked" ? planSays("ask") : v?.error_kind]);
  }
  // The turn proposal t came from: its call's result names it. That call not in yet, or folded away in an older page:
  // the turn under way when it was made. None: it is from before these messages.
  function taskTurn(turns, t) {
    const made = new Date(t.at).getTime() || 0;
    const named = (turn) => (turnMemo(turn).tasks ||= turn.rawItems.map(({ msg: m }) =>
      (m.name === TURN_TASK_TOOL && !m.error && /\btask_id: (task_\w+)/.exec(m.output || "")?.[1]) || "")).includes(t.id);
    const startedBy = (turn) => { const at = Number((turn.user || turn.rawItems[0])?.msg.started_at) || 0; return at > 0 && at <= made; };
    return turns.find(named) || turns.findLast(startedBy);
  }
  // Whether the turn's list still stands: till its final reply, for good if it was cut short of one; past it only while
  // sub-agents it left running will wake it. A background command alone keeps no list up: the header says one runs.
  // ponytail: a sub-agent launched too early in a long turn to be among the messages here goes unseen
  function planStands(turn, agents) {
    return !!agents || turn.rawItems.findLast(({ msg: m }) => m.kind !== "compaction")?.msg.phase !== "final";
  }
  const agentsOf = (turn) => turn.rawItems.filter(({ msg: m }) => m.subagent?.background && m.status === "running").length;
  // The plan that stands after turns, as syncPlan takes it; empty for none.
  function planCards(el, turns, msgs, live) {
    const tail = turns[turns.length - 1];
    if (!tail || live.isEnded || !showsPaneRun(el)) return {};
    // A paged-back tool may predate a wrap_up or rejection. Only fall back to older pages on feeds without a snapshot.
    const kept = el._msgs ? null : threadCache.get("p:" + current);
    const own = el._serverPlan === undefined ? msgs : el._msgs || kept.slice(Math.max(0, kept.length - kept.live));
    const plan = turnPlan(own, el._serverPlan);
    const run = paneRun(current), turn = run + " " + tail.id;
    if (!plan) return { planTurn: turn };
    const going = liveTurnOpen(live), todo = plan.todos.done < plan.todos.total;
    const stands = planStands(tail, agentsOf(tail)) && (plan.stale ? going && todo : going || todo);
    // The last update can arrive with the closing reply. Keep a list I am reading only on an actual completed snapshot.
    if (!stands && (todo || plan.stale || live.isFailed || live.isBlocked || turn !== planTurn || !planWas || !planExpanded())) return { planTurn: turn };
    const todos = plan.todos = planInHand(plan.todos), state = stands ? planState(plan, live) : "done";
    // A steer advances the log's turn, but not the daemon's plan.
    todos.key = plan.daemonTurn ? run + " daemon:" + plan.daemonTurn : turn;
    return { todos, planState: state, planTurn: turn, plan: planCardHTML(todos, plan.intro, state) };
  }
  // What a personal chat's turns show beside their messages: running and plan, in the last; tasks, by turn, key telling
  // which and where; asks: one of the last turn's waits for me, its box till then only if the work does (blocked). One
  // that waits from before these messages is in the last, never out of sight. The last turn is marked with all of it: its
  // reply streams on as it is only while this stands (12a).
  function turnCards(el, turns, msgs, live) {
    const cards = { running: "", plan: "", tasks: new Map(), key: "", asks: false }, tail = turns[turns.length - 1];
    el._cardsSig = cardsSig(el);
    if (!tail || live.isEnded) return cards;
    Object.assign(cards, planCards(el, turns, msgs, live));
    if (!liveTurnOpen(live)) {
      // The plan is off the composer by then. Its agents remain reachable on the reply's background row.
      // The overview counts all turns and can lag the current turn's own list.
      const run = runningBehind(el);
      const says = [countRunning("run.cmd", "1 个后台命令运行中", "{n} 个后台命令运行中", run.cmds),
        agentsRunning(Math.max(run.agents, cards.plan ? agentsOf(tail) : 0))];
      if (says.some(Boolean)) cards.running = `<button type="button" class="turn-running d-bg" data-seg-key="running" data-running>${esc(says.filter(Boolean).join(" · "))}</button>`;
    }
    for (const t of currentTasks(el)) {
      const own = taskTurn(turns, t), waits = t.state === "open" || t.state === "starting", turn = own || tail;
      if (!own && !waits) continue;
      cards.tasks.set(turn, (cards.tasks.get(turn) || "") + taskCardHTML(t));
      cards.key += `${turn.id}:${t.id}:${taskSig(t)}|`;
      if (own === tail && waits) cards.asks = true;
    }
    tail.cardSig = hashField(cards.running + cards.key);
    return cards;
  }
  // The same pane can start another session before the stream or the list of panes catches up.
  function currentTasks(el) {
    const tasks = el?._tasks;
    return tasks?.run && tasks.run === paneRun(current) ? tasks.list : [];
  }
  // The open chat drawn again with its proposals as they are now, once it has messages of its own.
  function redrawTasks() {
    const th = $("#thread");
    if (th?._msgs?.length) th._redraw?.();
  }

  const taskStartLabel = (way) => (way === "edit" ? tx("task.toEdit", "去编辑") : tx("task.start", "开启新会话"));
  // What became of a task that waits no more: the way to its session and how that stands, or what else I said; null
  // while it waits.
  function taskNow(t) {
    const said = { started: ["task.isStarted", "已开启"], unsent: ["task.isUnsent", "已打开，说明未自动发出"], here: ["task.isHere", "转到这里处理"], dismissed: ["task.isDismissed", "已忽略"] }[t.state];
    if (!said) return null;
    const of = { hub: find(current)?.hub, sid: t.sid }, k = sidOf(of), v = t.state === "started" && k && (state.agents || []).find((a) => sidOf(a) === k);
    const st = v ? effectiveAgentStatus(v) : "";
    return { href: k ? sidRoute(of) : "", st, says: STATUS_LABEL[st] || tx(...said) };
  }
  // All a card shows: the same, it stands as it is through a redraw (patchTurnInPlace).
  function taskSig(t) {
    return tlHash32(JSON.stringify([t, taskNow(t), taskBusy.has(t.id), taskWay.get(t.id), curLang()]));
  }
  function taskCardHTML(t) {
    const attrs = ` data-seg-key="task:${esc(t.id)}" data-task="${esc(t.id)}" data-sig="${esc(taskSig(t))}"`, now = taskNow(t);
    if (now) {
      const name = now.href ? `<a href="${esc(now.href)}">${esc(t.title)}</a>` : `<span>${esc(t.title)}</span>`;
      return `<section class="task-row"${attrs}>${name}<small>${now.st ? `<span class="dot ${esc(now.st)}" aria-hidden="true"></span>` : ""}${esc(now.says)}</small></section>`;
    }
    const going = t.state === "starting" || taskBusy.has(t.id), off = going ? " disabled" : "";
    const way = taskWay.get(t.id) || t.context || "fresh", dismiss = esc(tx("task.dismiss", "忽略这个建议"));
    const ways = [["fresh", tx("task.fresh", "全新上下文")], ["fork", tx("task.fork", "带上当前对话")], ["edit", tx("task.edit", "先编辑再开启")]];
    const brief = [t.prompt, t.background].filter(Boolean).join("\n\n");
    return `<section class="task-card"${attrs}>`
      + `<div class="task-head"><span class="task-tag"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="17" height="17" rx="5"/><path d="M8 11.5h7m-3.5-3.5v7"/></svg>${esc(tx("task.tag", "建议的新任务"))}</span><b title="${esc(t.title)}">${esc(t.title)}</b>`
      + `<button type="button" class="wrap-close" data-task-act="dismiss" title="${dismiss}" aria-label="${dismiss}"${off}>×</button></div>`
      + (brief ? `<details class="task-brief"><summary><svg viewBox="0 0 16 16" aria-hidden="true"><path d="m6 3 5 5-5 5"/></svg>${esc(tx("task.brief", "任务说明"))}</summary><pre>${esc(brief)}</pre></details>` : "")
      + `<div class="task-acts"><button type="button" class="btn small primary" data-task-act="start"${off}>${esc(going ? tx("task.starting", "正在处理…") : taskStartLabel(way))}</button>`
      + `<select class="task-way" aria-label="${esc(tx("task.way", "新会话的开启方式"))}"${off}>`
      + ways.map(([k, label]) => `<option value="${k}"${k === way ? " selected" : ""}>${esc(label)}</option>`).join("") + `</select>`
      + `<button type="button" class="btn small" data-task-act="here"${off}>${esc(tx("task.here", "在此处理"))}</button></div></section>`;
  }

  // My answer to card id: the Hub takes the first one only. A start answers once the session runs; I stay here. The card
  // says what became of it, as the Hub will; one gone to a draft, or answered elsewhere, leaves.
  async function answerTask(id, act) {
    const th = $("#thread"), pane = current, v = asSent(find(pane)), t = currentTasks(th).find((x) => x.id === id);
    if (!t || !v || taskBusy.has(id)) return;
    const run = th._tasks.run;
    const way = taskWay.get(id) || t.context || "fresh", edit = act === "start" && way === "edit";
    const settle = (now) => {
      taskWay.delete(id);
      if (th._tasks?.run === run) th._tasks = { run, list: th._tasks.list.flatMap((x) => (x.id !== id ? x : now ? { ...x, ...now } : [])) };
    };
    taskBusy.add(id);
    redrawTasks();
    try {
      const r = await api(paneURL(pane, "tasks/" + encodeURIComponent(id)), { body: { action: edit ? "edit" : act, context: act === "start" && !edit ? way : "" } });
      settle(edit ? null : act === "start" ? { state: r.sent === false ? "unsent" : "started", sid: r.sid } : { state: act === "here" ? "here" : "dismissed" });
      if (edit) editTask(v, t);
      else if (act === "here") {
        await sendToRun(pane, v, tx("task.hereMsg", "在这里处理这个任务：{title}", { title: t.title }) + "\n\n" + (t.prompt || ""));
      } else if (act === "start") {
        const key = noteLaunch(r, v.hub), unsent = r.sent === false;
        if (unsent && r.draft) paneComposer?.putBack(key, r.draft); // its session is up, the brief not in: there to send
        loadSessions();
        if (r.warning) toast(r.warning, "attn");
        toast(unsent ? tx("task.unsent", "新会话已打开，任务还没发出，说明在它的输入框里：{title}", { title: t.title })
          : tx("task.started", "已在新会话里开始：{title}", { title: t.title }), unsent ? "attn" : "",
          { key: "task:" + id, action: { label: tx("projects.launchOpen", "打开会话"), run: () => { location.hash = "#/p/" + encodeURIComponent(r.pane_id); } } });
      }
    } catch (err) {
      if (err.code === "task_gone") settle(null);
      toast(err.message, "attn");
    } finally {
      taskBusy.delete(id);
      redrawTasks();
    }
  }
  // Words of mine to the run pane was on when I clicked (v, asSent's copy of its row): through the composer while that
  // run is open here, the draft there left as it is; else to it alone, which the Hub refuses once the pane is on another.
  // What did not go in waits in its own conversation's draft, never in the one open now.
  async function sendToRun(pane, v, text) {
    const here = () => view === "pane" && current === pane && onSameRun(pane, v);
    const form = here() ? $("#composer") : null;
    if (form?._sendText) { form._sendText(text); return; }
    try {
      // A linked Hub is told the pane alone (peerCommand): it could not refuse.
      if (v.hub && !onSameRun(pane, v)) throw new Error(tx("wrap.commitGone", "会话已经变了，这条消息没有发送"));
      await sendMessageToPane(pane, text, here, v, undefined, newOpId());
    } catch (err) {
      const key = sidOf(v);
      if (key && (!err.delivery || err.delivery === "rejected")) paneComposer?.putBack(key, text);
      throw err;
    }
  }
  // The brief as a draft on the new-session page, in this session's folder unless a draft there has its own.
  function editTask(v, t) {
    ncStart(null, { machine: v.machine || "", kind: "claude", carry: [t.title, t.prompt, t.background].filter(Boolean).join("\n\n") });
    const d = ncDraft();
    if (d && !d.busy && v.cwd && !ncComposer?.hasDraft(nc.key)) Object.assign(d, { cwd: v.cwd, picked: true });
  }
  $("#thread")?.addEventListener("click", (e) => {
    const b = e.target?.closest?.("[data-task-act]"), id = b?.closest("[data-task]")?.dataset.task;
    if (id && wrapCurrent(b)) void answerTask(id, b.dataset.taskAct);
  });
  $("#thread")?.addEventListener("change", (e) => {
    const card = e.target?.closest?.("[data-task]"), id = card?.dataset.task;
    if (!id || !e.target.matches?.(".task-way")) return;
    taskWay.set(id, e.target.value);
    // In place: drawn anew, the picker would lose the focus and an open brief fold.
    setText(card.querySelector('[data-task-act="start"]'), taskStartLabel(e.target.value));
    const t = currentTasks($("#thread")).find((x) => x.id === id);
    if (t) card.dataset.sig = taskSig(t);
  });

  // The box's first answer, on ⌘ or Ctrl+Enter from the chat or its empty composer, which else takes it for a new line.
  const wrapKeyHint = () => (/Mac|iPhone|iPad/.test(navigator.platform || "") ? "⌘↵" : "Ctrl ↵");
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || !(e.metaKey || e.ctrlKey) || e.shiftKey || e.altKey || e.repeat || e.isComposing || view !== "pane") return;
    const b = $("#thread .ask-card .btn[data-key]"), form = $("#composer");
    if (!b || b.disabled || !b.getClientRects().length || paneInputEl().value || form._files?.length || form._notes?.().length) return;
    if (document.querySelector("dialog[open]") || drawerShell().isWorkerOpen()) return;
    // The focus falls to the page when a redraw takes what had it (a card just answered): with no drawer open, the chat's.
    const at = e.target === document.body && !drawerShell().isAnyRightOpen() ? $("#thread") : e.target;
    if (!$("#detail").contains(at) || (!form.contains(at) && at.closest("a, button, input, textarea, select, [contenteditable]"))) return;
    e.preventDefault();
    e.stopPropagation();
    b.click();
  }, true);

  // The end-of-turn boxes I closed, in this browser: each stays closed. One the work waits on has no close button.
  const wrapKey = (m) => tlHash32([m.turn_id || "", m.started_at || 0, m.text || ""].join("|"));
  function wrapClosed(m) {
    const closed = store.get("closedWraps", []);
    return !m.blocked && Array.isArray(closed) && closed.includes(wrapKey(m));
  }
  // An app action does what Calico's own button does, its confirmation and all: the box only leads there.
  function onWrapAct(b) {
    const th = b.closest(".thread");
    if (!th) return;
    if (b.dataset.act === "wrap-close") {
      const id = b.closest(".turn")?.dataset.turnId, m = th._tlTurns?.find((t) => t.id === id)?.wrap?.msg;
      if (!m) return;
      const closed = store.get("closedWraps", []);
      store.set("closedWraps", [...(Array.isArray(closed) ? closed : []), wrapKey(m)].slice(-100));
      if (th._redraw) th._redraw();
      else b.closest(".ask-card")?.remove();
      return;
    }
    const v = view === "pane" && th.id === "thread" ? find(current) : null;
    if (!v || resolveThreadLiveContext(th).isEnded) return;
    if (b.dataset.app === "archive") void closeLiveSession({ pane: v, archive: true });
    else if (b.dataset.app === "new_session") projLaunchOpen();
    else if (b.dataset.app === "commit") void askCommit(b, th, asSent(v));
  }
  // Whether pane is still on the run v, asSent's copy of its row, was taken on: a list may rewrite the row in place.
  function onSameRun(pane, v) {
    const now = find(pane);
    return !!now && now.sid === v.sid && now.binding === v.binding;
  }
  // The box of turn id while it still waits for me: not closed, no message of mine after it.
  function openWrap(th, id) {
    const w = th._tlTurns?.find((t) => t.id === id)?.wrap;
    return w && !wrapClosed(w.msg) && !threadMsgs(th).slice(w.index + 1).some((m) => m?.kind === "user") ? w.msg : null;
  }
  // A commit is asked of the agent in a message of mine: always these words, none of the log's, shown in full first. It
  // goes only to the run and box it was asked for.
  async function askCommit(b, th, v) {
    const pane = current, id = b.closest(".turn")?.dataset.turnId, m = openWrap(th, id);
    if (!m) return;
    const text = tx("wrap.commitMsg", "仅提交本次任务的改动，不要推送。");
    if (!await askUser({ icon: "edit", title: tx("wrap.commitConfirm", "把这条消息发给「{name}」？", { name: title(v) }), text: [text], ok: tx("calico.askSend", "发送") })) return;
    const now = openWrap(th, id), same = view === "pane" && current === pane && onSameRun(pane, v)
      && !resolveThreadLiveContext(th).isEnded && !!now && wrapKey(now) === wrapKey(m);
    const form = same ? $("#composer") : null;
    if (!form?._sendText || form.hidden) { toast(tx("wrap.commitGone", "会话已经变了，这条消息没有发送"), "attn"); return; }
    for (const x of b.closest(".ask-card")?.querySelectorAll?.("button") || []) x.disabled = true;
    form._sendText(text); // the draft there stays as it is
  }
