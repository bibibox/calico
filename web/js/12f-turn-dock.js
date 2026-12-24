  // ───────────────────────────── a personal Claude Code chat's own word on its work
  // Drawn in its chat with the turns (renderTurnBlock): under what the agent last said in the turn under way, its task
  // list (its update_plan calls, as the Hub reads them); under the turn each came from, the tasks the session proposes
  // for sessions of their own. Those come from the Hub (session_tasks.go), the chat saying only where they go, and are
  // answered there, each once. Under the closing reply: the end-of-turn box (renderTurnAsk); its close button and app
  // actions act here.
  const TURN_PLAN_TOOL = "mcp__ccd_turn__update_plan";
  const TURN_TASK_TOOL = "mcp__ccd_session__start_session";
  const taskBusy = new Set(); // cards with an answer on its way
  const taskWay = new Map(); // how a card is to start, once picked: fresh, fork, or edit (as a draft on the new-session page)

  // The list as the turn under way last left it, none once it is wrapped up; held: the Hub's latest, for a turn longer
  // than the messages here.
  function turnPlan(msgs, held) {
    const read = (m) => {
      const todos = m?.name === TURN_PLAN_TOOL ? parseWorkerTodoMsg(m) : null;
      return todos && { todos, intro: m.text || "" };
    };
    // Claude Code logs my interrupting it as a message of mine: the list it cut short is still that turn's.
    const mine = (m) => m?.kind === "user" && !/^\[Request interrupted by user/.test(m.text || "");
    let i = msgs.length - 1;
    for (; i >= 0 && !mine(msgs[i]); i--) {
      if (msgs[i]?.kind === "ask" && (msgs[i].name === "wrap_up" || msgs[i].name === "recap")) return null;
      const plan = read(msgs[i]);
      if (plan) return plan;
    }
    const id = msgs[0]?.turn_id;
    return i < 0 && held?.turn_id && (!id || held.turn_id === id) ? read(held) : null;
  }
  function planCardHTML({ todos, intro }, going) {
    const says = { done: tx("md.stepDone", "已完成"), active: tx("md.stepActive", "进行中") }, todo = tx("md.stepTodo", "待办");
    return `<section class="turn-plan${going ? " is-going" : ""}" data-seg-key="plan">${intro ? `<p>${esc(intro)}</p>` : ""}<ol>`
      + todos.items.map((it) => `<li class="is-${esc(it.status)}"><span class="tp-ico" role="img" aria-label="${esc(says[it.status] || todo)}">`
        + (it.status === "done" ? `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="m2.8 8.2 3.3 3.3L13 4.4"/></svg>` : "")
        + `</span><span>${esc(it.title)}</span></li>`).join("") + `</ol></section>`;
  }
  // The turn proposal t came from: its call's result names it. That call not in yet, or folded away in an older page:
  // the turn under way when it was made. One from before these messages: the last, never out of sight.
  function taskTurn(turns, t) {
    const made = new Date(t.at).getTime() || 0;
    const named = (turn) => (turnMemo(turn).tasks ||= turn.rawItems.map(({ msg: m }) =>
      (m.name === TURN_TASK_TOOL && !m.error && /\btask_id: (task_\w+)/.exec(m.output || "")?.[1]) || "")).includes(t.id);
    const startedBy = (turn) => { const at = Number((turn.user || turn.rawItems[0])?.msg.started_at) || 0; return at > 0 && at <= made; };
    return turns.find(named) || turns.findLast(startedBy) || turns[turns.length - 1];
  }
  // Whether the turn's list still stands: till its final reply, for good if it was cut short of one; past it only while
  // sub-agents it left running will wake it. A background command alone keeps no list up: the header says one runs.
  // ponytail: a sub-agent launched too early in a long turn to be among the messages here goes unseen
  function planStands(turn) {
    const last = turn.rawItems.findLast(({ msg: m }) => m.kind !== "compaction")?.msg;
    return last?.phase !== "final" || turn.rawItems.some(({ msg: m }) => m.subagent?.background && m.status === "running");
  }
  // What a personal chat's turns show beside their messages: plan, in the last; tasks, by turn, key telling which and
  // where. The last turn is marked with all of it: its reply streams on as it is only while this stands (12a).
  function turnCards(el, turns, msgs, live) {
    const cards = { plan: "", tasks: new Map(), key: "" }, tail = turns[turns.length - 1];
    if (!tail || live.isEnded) return cards;
    const going = liveTurnOpen(live), plan = el._msgs ? turnPlan(msgs, el._serverPlan) : null; // not kept messages', maybe another run's
    if (plan && planStands(tail) && (going || plan.todos.done < plan.todos.total)) cards.plan = planCardHTML(plan, going && !live.isBlocked);
    for (const t of currentTasks(el)) {
      const turn = taskTurn(turns, t);
      cards.tasks.set(turn, (cards.tasks.get(turn) || "") + taskCardHTML(t));
      cards.key += `${turn.id}:${t.id}:${taskSig(t)}|`;
    }
    tail.cardSig = hashField(cards.plan + cards.key);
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
  // All a card shows: the same, it stands as it is through a redraw (patchTurnInPlace).
  function taskSig(t) {
    return tlHash32(JSON.stringify([t, taskBusy.has(t.id), taskWay.get(t.id), curLang()]));
  }
  function taskCardHTML(t) {
    const going = t.state === "starting" || taskBusy.has(t.id), off = going ? " disabled" : "";
    const way = taskWay.get(t.id) || t.context || "fresh", dismiss = esc(tx("task.dismiss", "忽略这个建议"));
    const ways = [["fresh", tx("task.fresh", "全新上下文")], ["fork", tx("task.fork", "带上当前对话")], ["edit", tx("task.edit", "先编辑再开启")]];
    const brief = [t.prompt, t.background].filter(Boolean).join("\n\n");
    return `<section class="task-card" data-seg-key="task:${esc(t.id)}" data-task="${esc(t.id)}" data-sig="${esc(taskSig(t))}">`
      + `<div class="task-head"><span class="task-tag"><svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="3" width="17" height="17" rx="5"/><path d="M8 11.5h7m-3.5-3.5v7"/></svg>${esc(tx("task.tag", "建议的新任务"))}</span><b title="${esc(t.title)}">${esc(t.title)}</b>`
      + `<button type="button" class="wrap-close" data-task-act="dismiss" title="${dismiss}" aria-label="${dismiss}"${off}>×</button></div>`
      + (brief ? `<details class="task-brief"><summary><svg viewBox="0 0 16 16" aria-hidden="true"><path d="m6 3 5 5-5 5"/></svg>${esc(tx("task.brief", "任务说明"))}</summary><pre>${esc(brief)}</pre></details>` : "")
      + `<div class="task-acts"><button type="button" class="btn small primary" data-task-act="start"${off}>${esc(going ? tx("task.starting", "正在处理…") : taskStartLabel(way))}</button>`
      + `<select class="task-way" aria-label="${esc(tx("task.way", "新会话的开启方式"))}"${off}>`
      + ways.map(([k, label]) => `<option value="${k}"${k === way ? " selected" : ""}>${esc(label)}</option>`).join("") + `</select>`
      + `<button type="button" class="btn small" data-task-act="here"${off}>${esc(tx("task.here", "在此处理"))}</button></div></section>`;
  }

  // My answer to card id: the Hub takes the first one only. A start answers once the session runs; I stay here.
  async function answerTask(id, act) {
    const th = $("#thread"), pane = current, v = asSent(find(pane)), t = currentTasks(th).find((x) => x.id === id);
    if (!t || !v || taskBusy.has(id)) return;
    const run = th._tasks.run;
    const way = taskWay.get(id) || t.context || "fresh", edit = act === "start" && way === "edit";
    const leave = () => {
      taskWay.delete(id);
      if (th._tasks?.run === run) th._tasks = { run, list: th._tasks.list.filter((x) => x.id !== id) };
    };
    taskBusy.add(id);
    redrawTasks();
    try {
      const r = await api(paneURL(pane, "tasks/" + encodeURIComponent(id)), { body: { action: edit ? "edit" : act, context: act === "start" && !edit ? way : "" } });
      leave();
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
      if (err.code === "task_gone") leave();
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
    ncStart(v.machine || "", "claude", null, [t.title, t.prompt, t.background].filter(Boolean).join("\n\n"));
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

  // The end-of-turn boxes I closed, in this browser: each stays closed.
  const wrapKey = (m) => tlHash32([m.turn_id || "", m.started_at || 0, m.text || ""].join("|"));
  function wrapClosed(m) {
    const closed = store.get("closedWraps", []);
    return Array.isArray(closed) && closed.includes(wrapKey(m));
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
    if (b.dataset.app === "archive") void closeLiveSession({ pane: v });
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
