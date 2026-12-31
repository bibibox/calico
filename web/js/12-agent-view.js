  // ───────────────────────────── one agent: header
  // Messages drawn before pane v's actions said fork (drawThread's _forkWait: its session and Herdr.born may come
  // in late) draw again once they do, so they fork; never under a session other than the one they were drawn with.
  function redrawWhenForkable(th, v) {
    const fw = th?._msgs?.length ? th._forkWait : null;
    if (fw != null && actsOf(v).fork && v.session && (!fw || fw === v.session)) th._redraw?.();
  }
  function agentInputPlaceholder(kind) {
    return tx("detail.inputKindPh", "给 {kind} 发消息…", { kind: KIND_LABEL[kind] || kind });
  }
  function renderHead() {
    const v = find(current);
    $("#detail").classList.toggle("unbound", !!v?.unbound);
    renderPaneQuestions(v);
    if (!v) {
      syncRemindBell($("#d-remind"), null);
      syncSessionHead("d", null, "", "", false);
      $("#d-stop").hidden = $("#d-status").hidden = $("#d-bg").hidden = true;
      feedRun($("#composer"), $("#d-stop"), "");
      if (view === "pane" && current) {
        clearDetailLive();
        const th = $("#thread");
        if (th?._msgs?.length && typeof th._redraw === "function" && (th._lastLiveWorking || !th._isEnded)) {
          th._redraw();
        }
      }
      if (typeof syncSidePanel === "function") syncSidePanel();
      syncSendQueue();
      return;
    }
    markSeen(v);
    const curW = findWorkerForPane(current, v);
    const isKnown = isKnownAgentPane(current, v, curW);
    const dispKind = v.kind || curW?.kind || "";
    const wLabel = agentLabelOf(v) || (isKnown ? workerLabelOf(curW) : "");
    const hasAlias = !!(isKnown && v.name && v.name !== ROUTER && wLabel && wLabel !== v.name);
    $("#d-name").textContent = v.name === ROUTER ? tx("detail.calicoTerm", "Calico 的终端") : isKnown ? (wLabel || title(v)) : v.workspace_label || base(tilde(v.cwd));
    $("#d-name").title = isKnown && v.name && v.name !== ROUTER
      ? (hasAlias ? `${wLabel} (${v.name})` : tx("detail.workerNamePrefix", "名字：{name}", { name: v.name }))
      : "";
    const wid = $("#d-worker-id");
    if (wid) {
      wid.hidden = !v.name || v.name === $("#d-name").textContent;
      wid.textContent = v.name || "";
      wid.title = hasAlias ? tx("detail.rawNameTitle", "底层名称：{name}", { name: v.name }) : "";
    }
    const dKindEl = $("#d-kind");
    if (dKindEl) {
      if (isKnown && dispKind) {
        const kb = renderEngineModelBadge({ kind: dispKind, allowCatalogDefault: false, className: "eng-meta-sm" });
        dKindEl.classList.add("is-eng-badge");
        dKindEl.innerHTML = kb.html;
        dKindEl.title = kb.tip || engineDisplayName(dispKind);
        dKindEl.hidden = !$("#d-model").hidden;
      } else {
        dKindEl.classList.remove("is-eng-badge");
        dKindEl.textContent = "";
        dKindEl.title = "";
        dKindEl.hidden = true;
      }
    }
    const role = curW && !curW.ended ? tx("side.byCalico", "Calico 派出") : "";
    $("#d-worker").hidden = !role;
    $("#d-worker").textContent = role;
    const st = $("#d-status");
    const opening = ncOpening(current, v);
    const status = (isKnown && !v.is_agent) ? resolveEffectiveWorkerStatus(curW, v) : effectiveAgentStatus(v);
    const stVal = opening && !opening.late && !opening.error && ["starting", "idle", "done"].includes(status) ? "working" : status;
    const stErr = (stVal === "error" || stVal === "retrying") ? effectiveAgentLastError(v, curW) : "";
    const stRetries = (stVal === "error" || stVal === "retrying") ? effectiveAgentRetryCount(v, curW) : 0;
    // Claude Code compacting an idle conversation shows here alone: the lists keep the rest it is in.
    const stop = stopKind(stVal, v, curW);
    const stText = v.compacting ? STATUS_LABEL.compacting : stVal === "blocked" ? blockedWorkerLabel(v, undefined, curW)
      : stopKindLabel(stop) || formatWorkerRetryStatusLabel(stVal, stRetries, true);
    const stCls = v.compacting ? "compacting" : stVal + (stop ? ` is-${stop}` : "");
    sessionStatus(st, stCls, stText, stErr);
    syncSessionHead("d", v, isKnown ? dispKind : "", stCls, true);
    const followUp = stCls === "working" && !isCalicoOwned(v) && v.is_agent;
    const stopBtn = $("#d-stop");
    stopBtn.hidden = !followUp || !actsOf(v).interrupt;
    if (stopBtn.hidden && stopBtn.classList.contains("is-armed")) disarmInterrupt("detail");
    feedRun($("#composer"), stopBtn, curMode() === "chat" ? current : "", stVal === "idle" || stVal === "done");
    $("#d-bg").hidden = !v.background; // beside the status, which it leaves alone
    if (view === "pane" && (curW?.ended || stVal === "gone" || stVal === "stopped" || stVal === "failed" || (!v.is_agent && !isKnown))) {
      clearDetailLive();
      const th = $("#thread");
      if (th?._msgs?.length && typeof th._redraw === "function" && (th._lastLiveWorking || !th._isEnded)) {
        th._redraw();
      }
    }
    if (view === "pane") redrawWhenForkable($("#thread"), v);
    $("#d-machine").textContent = machineName(v.machine);
    $("#d-cwd").textContent = v.cwd || "";
    const dPerm = $("#d-perm");
    if (dPerm) {
      dPerm.hidden = !v.perm;
      dPerm.textContent = v.perm ? launchPermLabel(v.perm, normModelKind(v.kind)) : "";
      dPerm.title = v.perm && !actsOf(v).permissions ? tx("nc.permLaunchTitle", "启动时选的权限：{mode}（只对这次启动有效，之后在 agent 里改过不会更新）", { mode: launchPermLabel(v.perm, normModelKind(v.kind)) }) : "";
    }
    // A forked session links back to where it came from: its live pane, history entry, or read-only log (sessionCiteRoute).
    const dFork = $("#d-fork"), ff = v.forked_from;
    const ffTarget = ff ? sessionCiteTarget({ kind: ff.kind, session: ff.session, cwd: ff.cwd }) : "";
    if (dFork) {
      dFork.hidden = !ffTarget;
      dFork.href = "#" + ffTarget;
      dFork.textContent = ffTarget ? tx("fork.from", "分叉自 {name}", { name: ff.title || tx("fork.source", "原会话") }) : "";
      dFork.title = ffTarget ? tx("fork.openSource", "打开原会话") : "";
    }
    syncRemindBell($("#d-remind"), paneRemindSrc(v));
    const archive = $("#d-archive"); // for the same sessions, this Hub's (11a's archiveSession)
    if (archive) archive.hidden = v.hub || !paneRemindSrc(v);
    renderWorkerModel(v);
    syncRunPicks(v);
    if (typeof syncSidePanel === "function") syncSidePanel();
    if (view === "pane") {
      // A run without a terminal reopens at the same URL. Its old chat may already have said "gone".
      const shown = $("#viewer").dataset.mode, rebound = detailBinding && detailBinding !== v.binding;
      detailBinding = v.backend ? v.binding : "";
      if (rebound || (shown && shown !== curMode())) {
        $("#gone").hidden = true;
        closeStream(); resetChat(); resetScreen(); openStream();
      } else if (detailTerminal !== canViewTerminal(v)) applyMode();
    }
    if (view === "pane" && curMode() === "chat") {
      $("#thread")._chatView?.recheck?.(); // /new may be listed after its final patch
      syncStartupTask($("#thread"), curW?.task);
      redrawOnLiveChange($("#thread")); // the pane's status may be the last word on a turn the live stream already ended
    }
    const ph = v.name === ROUTER ? tx("detail.inputRouterPh", "直接在 Calico 的终端里输入…")
      : followUp ? (queuesSends(v) && curMode() === "chat" ? tx("queue.ph", "排队一条消息…") : tx("detail.followUpPh", "追加一条消息…")) : isKnown ? agentInputPlaceholder(dispKind) : tx("detail.inputShellPh", "输入命令…");
    const inp = paneInputEl();
    // Its conversation as listed now: another (/new, a reused pane) parks this one's draft and shows its own.
    paneComposer?.syncScope();
    inp.syncMode?.(); // agent panes edit in CodeMirror, shells in the textarea
    if (inp._sugg) inp._sugg.ph = ph; // a shown next-line suggestion keeps the placeholder
    else inp.placeholder = ph;
    drawCtxUsage($("#ctx-ring")?._ctx, current);
    syncQuotaContext();
    syncSendQueue();
  }
  // A pane whose actions say remind (a personal session, not a worker's or Calico's own) can be reminded about by its session.
  function paneRemindSrc(v) {
    return actsOf(v).remind ? { src: v, title: title(v) } : null;
  }
  $("#d-remind")?.addEventListener("click", (e) => openRemindMenu(e.currentTarget, paneRemindSrc(find(current))));

  // ───────────────────────────── one agent: questions it asked while working on
  // A Codex session's open questions (v.questions, told by its log or its daemon) wait in the composer, right above
  // its input box, until they are answered here, in its terminal, or dropped. Picks are kept by each question's own
  // index; the composer sends them together on submit. In the global queue an ordinary single choice can reply directly.
  // A terminal dialog the chat shows comes first: the card steps aside until it is gone.
  const qPicks = new Map(); // group key → { [question index]: { opt: option index, or -1 for a written one, text } }
  const qSends = new Map(); // group key → { st: "sending" | "sent" | "error", msg, until }
  function resetPaneQuestions() {
    qPicks.clear();
    qSends.clear();
    const box = $("#q-card");
    if (box) { box.hidden = true; box.innerHTML = ""; box._sig = ""; box._key = ""; }
  }
  // An answer written and not sent, to a call its pane still asks.
  function hasQuestionDraft() {
    return [...qPicks].some(([k, picks]) => qSends.get(k)?.st !== "sent" && Object.values(picks).some((p) => p.opt < 0 && p.text)
      && find(k.slice(0, k.indexOf("|")))?.questions?.some((q) => k.split("|")[1] === String(q.call)));
  }
  const Q_HOLD_MS = 2 * 60 * 1000; // the Hub's own hold on a sent answer (codexReplyHold)
  // Only on a pane whose actions say its questions are answered here.
  // Keyed by its showing, so a reused pane's next call (a call id alike too) starts clean; one from a node
  // without showings by the pane's run (binding).
  function paneQuestionGroup(v, anywhere = false) {
    const qs = v && (anywhere || view === "pane" && v.pane_id === current) && actsOf(v).answer && Array.isArray(v.questions) ? v.questions : [];
    if (!qs.length) return null;
    const call = qs[0].call, it = qs[0].interaction?.id || ""; // its showing: an answer lands on that one only, once
    const key = v.pane_id + "|" + call + "|" + (it ? "i:" + it : "b:" + (v.binding || ""));
    return { key, pane: v.pane_id, call, it, group: qs.filter((q) => q.call === call), more: new Set(qs.map((q) => q.call)).size - 1 };
  }
  // The call's open questions with their answers so far ("" while one has none).
  function paneQuestionAnswers(g) {
    const picks = qPicks.get(g.key) || {};
    return g.group.map((q) => {
      const p = picks[q.index];
      return { index: q.index, answer: String(p && p.opt >= 0 ? q.options?.[p.opt] ?? "" : p?.text ?? "").trim() };
    });
  }
  function paneQuestionsReady(g) {
    return paneQuestionAnswers(g).every((a) => a.answer);
  }
  function renderPaneQuestions(v, queueBox = null) {
    const box = queueBox || $("#q-card");
    if (!box) return;
    const g = paneQuestionGroup(v, !!queueBox);
    if (queueBox || view === "pane" && v?.pane_id) { // its answered calls are done with
      for (const m of [qPicks, qSends]) for (const k of m.keys()) if (k.startsWith(v.pane_id + "|") && k !== g?.key) m.delete(k);
    }
    if (!g || !queueBox && liveDialogShown()) { // a dialog over the same showing keeps its picks for when the card is back
      if (!box.hidden) { box.hidden = true; box.innerHTML = ""; box._sig = ""; box._key = ""; }
      return;
    }
    if (qSends.get(g.key)?.until <= Date.now()) qSends.delete(g.key);
    const s = qSends.get(g.key) || null, picks = qPicks.get(g.key) || {};
    const busy = s?.st === "sending" || s?.st === "sent";
    // Only what is drawn: a redraw for what is typed, or for a showing's own state or version, would take the caret away.
    const sig = JSON.stringify([curLang(), g.key, g.more, g.group.map((q) => [q.index, q.title, q.options, q.details, q.secret]), Object.entries(picks).map(([i, p]) => [i, p.opt]), s]);
    if (box._sig === sig && !box.hidden) return;
    if (box.animate && box._key !== g.key && !s) highlightRequest(box, g.key);
    box._sig = sig;
    box._key = g.key; // the showing the card is drawn for: its clicks and typing answer only that one
    const dis = busy ? " disabled" : "";
    const first = g.group[0];
    const quick = queueBox && g.group.length === 1 && !first.secret && Array.isArray(first.options) && first.options.length;
    const items = g.group.map((q) => {
      const opts = Array.isArray(q.options) ? q.options : [];
      const p = picks[q.index], other = !opts.length || p?.opt === -1;
      const btns = opts.map((o, j) => `<button type="button" class="pq-opt" data-q="${q.index}" data-q-opt="${j}" aria-pressed="${p?.opt === j}"${quick ? " data-q-instant" : ""}${dis}><span>${esc(o)}${q.details?.[j] ? `<span class="d">${esc(q.details[j])}</span>` : ""}</span></button>`).join("")
        + (opts.length ? `<button type="button" class="pq-opt is-ghost" data-q="${q.index}" data-q-opt="-1" aria-pressed="${other}"${dis}>${esc(tx("detail.qOther", "其他…"))}</button>` : "");
      const input = other ? `<input type="${q.secret ? "password" : "text"}" class="q-other" data-q="${q.index}" placeholder="${esc(tx("detail.qOtherPh", "写下你的回答"))}"${dis}>` : "";
      return `<div class="q-item"><div class="q-title">${esc(q.title)}</div>${btns ? `<div class="pq-opts">${btns}</div>` : ""}${input}</div>`;
    }).join("");
    const n = g.group.length > 1 ? `<span class="q-n">${esc(tx("detail.qCount", "{n} 个问题", { n: g.group.length }))}</span>` : "";
    const more = g.more ? `<span class="q-n">${esc(tx("detail.qMore", "之后还有 {n} 组", { n: g.more }))}</span>` : "";
    const msg = s?.st === "sending" ? tx("detail.qSending", "发送中…") : s?.msg || "";
    const submit = quick && picks[first.index]?.opt !== -1 ? ""
      : `<button type="button" class="pq-opt is-primary" data-q-submit${busy || !paneQuestionsReady(g) ? " disabled" : ""}>${esc(tx("detail.qSubmit", "提交回答"))}</button>`;
    box.innerHTML = `<div class="q-head"><span class="q-who">${esc(tx("detail.qTitle", "Codex 在问你"))}</span>${n}${more}</div>${items}`
      + `<div class="q-foot"><span class="q-status${s?.st === "error" ? " is-err" : ""}" role="status">${esc(msg)}</span>${submit}</div>`;
    box.querySelectorAll(".q-other").forEach((el) => { el.value = picks[+el.dataset.q]?.text || ""; });
    box.hidden = false;
  }
  // Says why it did not get there, if so; its card shows the same.
  async function submitPaneQuestions(g) {
    const v = find(g.pane), peer = v?.hub && rowHub(v);
    if (paneQuestionGroup(v, true)?.key !== g.key || peer === false) return;
    const s = qSends.get(g.key);
    if (s?.st === "sending" || s?.st === "sent" || !paneQuestionsReady(g)) return;
    const answers = paneQuestionAnswers(g);
    const redraw = () => {
      if (g.pane === current) renderPaneQuestions(find(current));
      if (typeof syncGlobalPending === "function") syncGlobalPending();
    };
    qSends.set(g.key, { st: "sending", until: Date.now() + Q_HOLD_MS });
    redraw();
    let failed = "";
    try {
      const pane = peer ? bareId(g.pane, v.hub) : g.pane;
      const r = await api(paneURL(pane, "questions"), { local: true, peer, timeout: 20000, body: { call: g.call, ...(g.it && { interaction: g.it }), answers } });
      // Recorded: gone with the next state. Typed but not recorded yet: held like the Hub holds it.
      qSends.set(g.key, { st: "sent", msg: r?.ok ? tx("detail.qSent", "已送达") : r?.error || "", until: Date.now() + Q_HOLD_MS });
    } catch (err) {
      qSends.set(g.key, { st: "error", msg: failed = err.message });
    }
    redraw();
    return failed;
  }
  // Question index takes option j, or -1 to write one in; picking again changes it, and nothing is sent.
  function pickPaneQuestion(g, index, j, queueBox = null) {
    const picks = qPicks.get(g.key) || {};
    picks[index] = { opt: j, text: picks[index]?.text || "" };
    qPicks.set(g.key, picks);
    if (qSends.get(g.key)?.st === "error") qSends.delete(g.key);
    if (g.pane === current) renderPaneQuestions(find(current));
    if (queueBox) renderPaneQuestions(find(g.pane), queueBox);
    if (j < 0) (queueBox || $("#q-card"))?.querySelector(`.q-other[data-q="${index}"]`)?.focus();
  }
  // A written answer for question index; the submit button follows without a redraw.
  function writePaneQuestion(g, index, text, queueBox = null) {
    const picks = qPicks.get(g.key) || {};
    picks[index] = { opt: -1, text };
    qPicks.set(g.key, picks);
    const btn = (queueBox || $("#q-card"))?.querySelector("[data-q-submit]"), s = qSends.get(g.key);
    const disabled = s?.st === "sending" || s?.st === "sent" || !paneQuestionsReady(g);
    if (btn) btn.disabled = disabled;
    const main = queueBox && g.pane === current && $("#q-card");
    if (main?._key === g.key) {
      const input = main.querySelector(`[data-q="${index}"].q-other`);
      const submit = main.querySelector("[data-q-submit]");
      if (input) input.value = text;
      if (submit) submit.disabled = disabled;
    }
  }
  // The pane's group, while the card is drawn for that showing; one drawn for another (its state came first) is
  // drawn again and answers nothing.
  function shownPaneQuestionGroup() {
    const g = paneQuestionGroup(find(current));
    if (g && g.key === $("#q-card")?._key) return g;
    renderPaneQuestions(find(current));
    return null;
  }
  {
    const box = $("#q-card");
    box?.addEventListener("click", (e) => {
      const g = shownPaneQuestionGroup();
      const opt = e.target.closest("[data-q-opt]");
      if (opt && g) pickPaneQuestion(g, +opt.dataset.q, +opt.dataset.qOpt);
      else if (g && e.target.closest("[data-q-submit]")) submitPaneQuestions(g);
    });
    box?.addEventListener("input", (e) => {
      const el = e.target.closest(".q-other"), g = el && shownPaneQuestionGroup();
      if (g) writePaneQuestion(g, +el.dataset.q, el.value);
    });
    // Enter in a written answer sends neither it nor the composer's message.
    box?.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.isComposing && e.target.closest(".q-other")) e.preventDefault();
    });
  }

  function clearDetailModel(resetKey = false) {
    const el = $("#d-model");
    if (!el) return;
    if (resetKey) el._key = "";
    el.hidden = true;
    el.textContent = "";
    el.title = "";
    const dKindEl = $("#d-kind");
    if (dKindEl && dKindEl.innerHTML) dKindEl.hidden = false;
  }
  function applyDetailModelDisplay(el, disp, kind = "", info = null) {
    const badge = renderEngineModelBadge({
      kind,
      model: disp.rawModel || disp.model || "",
      effort: disp.effort || "",
      info: info || undefined,
      allowCatalogDefault: false,
    });
    if (badge.html) {
      el.innerHTML = badge.html;
    } else {
      el.textContent = disp.modelStr;
    }
    el.title = tx("detail.launchModelTitle", "启动时用的模型：{model}{effort}（之后在 agent 里换过的话这里不会变）", {
      model: [engineDisplayName(kind), disp.rawModel || disp.model || tx("calico.agentOwnSettingShort", "agent 自己的设置")].filter(Boolean).join(" · "),
      effort: disp.effort ? tx("calico.effortComma", "，思考强度 {effort}", { effort: disp.effort }) : "",
    });
    el.hidden = false;
    const dKindEl = $("#d-kind");
    if (dKindEl && kind) dKindEl.hidden = true;
  }
  async function renderWorkerModel(v) {
    const el = $("#d-model");
    if (!el) return;
    const w = liveWorkerOf(v);
    const run = resolveWorkerRunTuple(v, w, null);
    const kind = normModelKind(w?.kind || v.kind);
    const machine = v.run ? v.machine : (w?.machine ?? v.machine);
    const key = run ? [v.pane_id, kind, machine, ...run].join("|") : "";
    if (el._key === key) return;
    el._key = key;
    if (!key) { clearDetailModel(); return; }
    const isPeer = !!hubOf(v.pane_id);
    const catalog = modelCatalogKind(kind, run[0]);
    const cachedInfo = isPeer ? {} : modelInfoResolved[catalog + "@" + (machine || "")];
    if (cachedInfo) {
      applyDetailModelDisplay(el, formatRunModelDisplay(run, kind, cachedInfo), kind, cachedInfo);
      syncQuotaContext();
      return;
    }
    if (run[0] || run[1]) {
      applyDetailModelDisplay(el, formatRunModelDisplay(run, kind, {}), kind, {});
    } else {
      clearDetailModel();
    }
    const info = await modelsFor(catalog, machine || "", { passive: true }).catch(() => ({}));
    if (el._key !== key) return;
    applyDetailModelDisplay(el, formatRunModelDisplay(run, kind, info), kind, info);
    syncQuotaContext();
  }

  // ───────────────────────────── one agent: its model, thinking effort and permission mode
  // Where the pane's actions say so (changeModel on the hub): "live" from its next turn on, any time; "reopen" once it
  // rests, on a new run of the same conversation, asked first; Claude Code's permission mode alone needs no new run
  // (cyclePerm). The agent's own default is a choice only while it runs it, as is a permission mode that is none of those
  // on offer.
  const RUN_REST = ["idle", "done", "error"];
  var runSwitch = ""; // the pane being reopened (11a leaves its page be)
  function syncRunPicks(v, force = false) {
    if (v?.launch) {
      const { info, model, effort, perm, perms } = v.launch;
      fillRunPicks("d", { kind: normModelKind(v.kind), info, model, effort, perm, perms, off: true, force, id: current });
      return;
    }
    const how = view === "pane" ? actsOf(v).model || "" : "", kind = normModelKind(v?.kind);
    const [model, effort] = resolveWorkerRunTuple(v, null, null) || ["", ""];
    const catalog = modelCatalogKind(kind, model), info = how && modelInfoResolved[catalog + "@"];
    if (how && !info) modelsFor(catalog, "", { passive: true }).then((i) => { if (hasModelCatalog(i) && current === v.pane_id) syncRunPicks(find(current)); }, () => {});
    const off = runSwitch === current || (how === "reopen" && !RUN_REST.includes(effectiveAgentStatus(v)));
    const perms = (how && actsOf(v).permissions) || [], perm = v?.perm || "";
    fillRunPicks("d", { kind, info, model, effort, perm, perms, off, force, id: how && current });
  }
  // The same three controls for a running session and a draft that will reopen one.
  // A loaded Codex thread only accepts concrete values, just like a running pane.
  function fillRunPicks(prefix, { kind, info, model, effort, perm, perms, off = false, force = false, id }) {
    const [mSel, eSel, pSel] = runSelectors(prefix);
    if (!mSel || !eSel || !pSel) return;
    const resume = prefix === "x";
    const key = id ? [id, kind, model, effort, perm, perms, off, copyLang(), info?.models?.length].join("|") : "";
    if (!force && mSel._key === key) return;
    mSel._key = key;
    for (const sel of [mSel, eSel, pSel]) if (pickOpen === sel) closePick();
    const { effs, html } = info ? launchEffortOptions(info, kind, model) : { effs: [], html: "" };
    const canReset = resume && kind !== "codex";
    const own = (h, val, name, reset) => (val && !h.includes(`value="${esc(val)}"`) ? `<option value="${esc(val)}">${esc(name)}</option>` : "") + (val && !reset ? h.replace(/<option value="".*?<\/option>/s, "") : h);
    const models = info ? launchModelOptions(info) : "";
    // An empty model would reopen on Claude Code's default gateway, losing the session's Magpie.
    mSel.innerHTML = own(models, model, modelNameOf(model, { kind, info }), canReset && modelCatalogKind(kind, model) === kind);
    eSel.innerHTML = own(html, effort, effort, canReset);
    const keep = resume && kind === "codex" ? tx("ext.resumePerm", "不指定权限") : tx("nc.permDefault", "默认权限");
    const mode = perm || kind === "codex" ? launchPermLabel(perm || "custom", kind) : keep;
    const fallback = resume ? (perms.includes("custom") ? "" : `<option value="">${esc(keep)}</option>`)
      : perms.includes(perm) ? "" : `<option value="${esc(perm)}">${esc(mode)}</option>`;
    pSel.innerHTML = fallback + launchPermOptions(perms, kind);
    mSel.value = model;
    eSel.value = effort;
    pSel.value = perm;
    mSel.hidden = !info;
    eSel.hidden = !info || !effs.length;
    pSel.hidden = !perms.length;
    mSel.disabled = eSel.disabled = pSel.disabled = off;
    mSel.title = off ? tx("detail.runWait", "这一轮结束后可以换") : tx("detail.runModel", "换模型");
    eSel.title = off ? mSel.title : tx("effort.title", "思考强度");
    pSel.title = off ? mSel.title : tx("detail.runPermTitle", "权限模式");
    for (const sel of [mSel, eSel, pSel]) syncPick(sel);
  }
  // The Claude Code v in pane src goes to another permission mode as it runs; false when that takes a new run, to be asked
  // for on its page.
  async function cyclePerm(v, src, perm) {
    runSwitch = src;
    syncRunPicks(v, true);
    try {
      await api("/api/session/model", { body: { target: paneCmd(v).target, input: { permission: perm, live: true } }, local: true });
      const now = find(src);
      if (now) now.perm = perm; // until the Hub's next word
      toast(tx("detail.runPermSwitched", "已换成「{name}」", { name: launchPermLabel(perm, normModelKind(v?.kind)) }));
    } catch (err) {
      if (err.code === "perm_restart" && view === "pane" && current === src) return false;
      toast(err.message, "attn");
    } finally {
      if (runSwitch === src) runSwitch = "";
      syncRunPicks(find(current), true);
    }
    return true;
  }
  function effortAfterModelChange(info, kind, model, effort, live) {
    const effs = effortsFor(info, kind, model);
    if (!effort || effs.includes(effort)) return effort;
    return live ? (effs.includes(info.default_effort) ? info.default_effort : effs[0] || "") : "";
  }
  async function switchRun(model, effort, perm) {
    const src = current, v = find(src), how = actsOf(v).model, kind = normModelKind(v?.kind);
    const was = resolveWorkerRunTuple(v, null, null) || ["", ""];
    const info = modelInfoResolved[modelCatalogKind(kind, was[0]) + "@"] || {};
    if (model !== was[0]) effort = effortAfterModelChange(info, kind, model, effort, how === "live");
    perm ??= v.perm || "";
    const offered = actsOf(v).permissions || [], moved = perm !== (v.perm || ""), kept = offered.includes(perm) || perm === "read-only" ? perm : ""; // read-only: a Codex's, not offered but still taken
    // All of it, whichever was picked: the terminal may have moved on from what this page shows.
    const run = [modelNameOf(model || info.default, { kind, info }) || tx("common.defaultModel", "默认模型"),
      effort || tx("effort.defaultShort", "默认强度")].join(" · "), name = moved ? launchPermLabel(perm, kind) : run;
    const risky = moved && riskyPermission(perm);
    if (how === "reopen" && kind === "claude" && moved && !risky && model === was[0] && effort === was[1]
      && await cyclePerm(v, src, perm)) return;
    const c = paneCmd(v);
    if ((how === "reopen" || risky) && !await askUser({ icon: risky ? "shield" : "swap", danger: risky, title: tx("detail.runConfirm", "换成「{name}」？", { name }),
      warn: risky ? tx("detail.runPermRisky", "之后它改文件、执行命令都不再问你，风险高。") : "", text: [
      how === "reopen" ? tx("detail.runRestart", "这个会话会重启几秒，对话保留。") : tx("detail.runLive", "下一轮生效。"),
      how === "reopen" && moved ? tx("detail.runKeep", "模型保持「{name}」。", { name: run }) : "",
      model !== was[0] ? tx("detail.runReread", "换模型后的第一轮要重新读整段对话，会慢一些，也更费额度。") : "",
      how === "reopen" && v.background ? tx("detail.runBackground", "它还有后台任务在运行，重启会中断它们。") : "",
      moved || !offered.length ? "" : kept ? tx("detail.runPerm", "权限保持「{mode}」。", { mode: launchPermLabel(kept, kind) })
        : tx("detail.runPermOwn", "权限回到启动时的设置；之后在终端里改过的不保留。"),
    ].filter(Boolean), ok: risky ? tx("detail.runOkRisky", "仍要切换") : tx("detail.runOk", "切换并重启") })) { syncRunPicks(find(current), true); return; }
    let failed = false;
    if (how === "reopen") runSwitch = src;
    syncRunPicks(v, true);
    try {
      if (how === "live") { // what changes alone: the rest stays as the session has it now
        await api("/api/session/model", { body: { target: c.target, input: { model: model === was[0] ? "" : model, effort: effort === was[1] ? "" : effort, permission: moved ? perm : "" } }, local: true });
        const now = find(src);
        if (now && now.binding === v.binding) {
          if (model !== was[0] || effort !== was[1]) now.run = [model, effort];
          if (moved) now.perm = perm;
        }
        toast(tx("detail.runSwitched", "已换成 {name}，下一轮生效", { name }));
        return;
      }
      const r = await launchEarly({ model, effort, permission: kept }, "/api/session/model", { stub: { kind: v.kind, cwd: v.cwd || "" }, echo: !!actsOf(v).echo, target: c.target, local: true,
        onLast: (last, pane) => (failed = !!last?.error) && launchAside(last, current === src ? src : pane) });
      if (!r.starting) { // a plain answer: the launch is over
        if (r.warning) toast(r.warning, "attn");
        noteLaunch(r);
      }
      if (!failed && view === "pane" && current === src) location.hash = "#/p/" + encodeURIComponent(r.pane_id);
    } catch (err) {
      await loadHistory({ force: true }).catch(() => {}); // closed already: it waits there
      launchAside({ history_id: getHistIndex().bySid.get(sidOf(v))?.id, error: err.message }, src);
    } finally {
      if (runSwitch === src) runSwitch = "";
      syncRunPicks(find(current), true);
    }
  }
  function riskyPermission(perm) { return ["bypassPermissions", "full-access", "bypass"].includes(perm); }
  function runSelectors(prefix) {
    return ["model", "effort", "perm"].map((key) => $("#" + prefix + "-run-" + key));
  }
  function bindRunPicks(prefix, change) {
    // A mode shown by the picker may be inferred or stale. Only its own change can request that mode.
    const [model, effort, perm] = runSelectors(prefix);
    for (const sel of [model, effort, perm]) sel?.addEventListener("change", () => change(model.value, effort.value, sel === perm ? perm.value : undefined));
  }
  bindRunPicks("d", switchRun);

  // On a history page, only the draft changes. Its first send takes the picks.
  function syncResumePicks(h, force = false) {
    const settings = actsOf(h).resume_settings, kind = normModelKind(h?.kind);
    const catalog = modelCatalogKind(kind, h?.model), info = settings?.model && modelInfoResolved[catalog + "@"];
    if (settings?.model && !info) modelsFor(catalog, "", { passive: true }).then((i) => {
      if (hasModelCatalog(i) && currentHistory()?.id === h.id) syncResumePicks(currentHistory());
    });
    const picked = resumePicks(h);
    fillRunPicks("x", { id: settings && h.id, kind, info, force, model: picked?.model ?? h?.model ?? "",
      effort: picked?.effort ?? h?.effort ?? "", perm: picked?.permission ?? h?.perm ?? "", perms: settings?.permissions || [] });
  }
  async function changeResumePicks(model, effort, permission) {
    const h = currentHistory();
    if (!actsOf(h).resume_settings) return;
    const kind = normModelKind(h.kind), was = resumePicks(h);
    permission ??= was?.permission;
    if (model !== (was?.model ?? h.model ?? "")) {
      const info = modelInfoResolved[modelCatalogKind(kind, h.model) + "@"] || {};
      effort = effortAfterModelChange(info, kind, model, effort, kind === "codex");
    }
    if (permission !== was?.permission && riskyPermission(permission)) {
      const ok = await askUser({ icon: "shield", danger: true,
        title: tx("detail.runConfirm", "换成「{name}」？", { name: launchPermLabel(permission, kind) }),
        warn: tx("detail.runPermRisky", "之后它改文件、执行命令都不再问你，风险高。"),
        text: [tx("ext.resumeOnSend", "发送时自动恢复原会话")], ok: tx("detail.runOkRisky", "仍要切换") });
      const now = currentHistory();
      if (now?.id !== h.id || now.ended !== h.ended) return;
      if (!ok) return syncResumePicks(now, true);
    }
    sessionDrafts.resume.set(h.id, { ended: h.ended, input: { model, effort, permission } });
    syncResumePicks(h);
  }
  bindRunPicks("x", changeResumePicks);

  // ───────────────────────────── one agent: streams
  const TERM_SCROLLBACK = 600;
  const TERM_MIN_ROWS = 12;
  const TERM_MAX_ROWS = 80;
  const openingMode = () => (SIDE_PAGE ? "chat" : store.get("defaultView", "chat"));
  let mode = openingMode(); // developer mode: the open pane's view; each opens in the one set in settings, a side chat in its chat
  let stream = null; // the terminal's (screen, log); the chat is #thread's view on its feed (11-chat-feed)
  let term = null;
  let size = { cols: 0, rows: 0 };
  let prevScreenLines = null;
  let pendingScreen = null;
  let screenFresh = true;
  let screenSeq = 0;
  let screenWriting = false;
  let screenQueuedFrame = null;
  let screenScrollRAF = 0;
  let screenBufLines = 0;
  let screenSelecting = false;
  let screenCursorOffBottom = false;
  let _tlStateSigSeq = 0;
  const SYNTH_STEP_ID_RE = /^(.*):s\d+:[^:]*:[0-9a-f]+$/;

  const isKnownAgentPane = (paneId, v = find(paneId), w = findWorkerForPane(paneId, v)) =>
    !!((v && v.is_agent) || isActiveWorker(w));
  const isMetaPending = (v) => !v && !state.ok && !(state.agents?.length || state.shells?.length);
  const isShell = () => { const v = find(current); return !!v && !isKnownAgentPane(current, v); };
  // The open pane shows its terminal, never a chat: a shell, or an agent's pane its actions give its terminal and no
  // reading (its conversation reads nowhere here). It stays an agent's for all else: its name, composer and sends
  // (only as its actions say). One whose actions say nothing, or a live worker's still listed as a shell (starting),
  // keeps the view it had; a launch's stand-in reads.
  const termView = () => {
    const v = find(current), a = actsOf(v);
    return isShell() || (!!v?.is_agent && !!a.terminal && !a.read);
  };
  let shellMode = null; // a shell's own pick; never overwrites the agent default
  let detailPeekMode = "";
  let detailBinding = "", detailTerminal = false;
  var pendingDetailPeekPane = "";
  // Leaving a pane: a look at its terminal or log was for that visit.
  function resetPaneMode() {
    mode = openingMode();
    shellMode = null;
    detailPeekMode = "";
    detailBinding = "";
  }
  function openDetailScreenPeek(paneId) {
    if (!paneId) return;
    pendingDetailPeekPane = paneId;
    const hash = "#/p/" + encodeURIComponent(paneId);
    if (view === "pane" && current === paneId) {
      pendingDetailPeekPane = "";
      if (curMode() !== "screen") {
        detailPeekMode = "screen";
        applyMode();
        closeStream();
        resetChat();
        resetScreen();
        openStream();
      }
      return;
    }
    if (location.hash === hash) route();
    else location.hash = hash;
  }
  function syncDetailEntryPeek(paneId) {
    const requested = !!paneId && pendingDetailPeekPane === paneId;
    pendingDetailPeekPane = "";
    if (termView()) return;
    const v = find(paneId);
    if (requested || (!prefs.devMode() && v?.name === ROUTER && isAgentAskVisible(v) && !routerDialogInChat(paneId))) detailPeekMode = "screen";
  }
  function curMode() {
    if (termView()) return prefs.devMode() ? (shellMode || (mode === "chat" ? "screen" : mode)) : "screen";
    if (current && !canViewTerminal(find(current))) return "chat";
    if (detailPeekMode === "screen") return "screen";
    return prefs.devMode() ? mode : "chat";
  }
  function applyMode() {
    const m = curMode(), noChat = termView();
    detailTerminal = canViewTerminal(find(current));
    const showDevTabs = detailTerminal && (prefs.devMode() || (!noChat && detailPeekMode === "screen"));
    $("#viewer").dataset.mode = m;
    paneComposer?.syncBtn();
    $("#detail").classList.toggle("chat-mode", m === "chat");
    $("#detail").classList.toggle("shell", isShell());
    if (m === "chat") hideJump();
    const modeSeg = $("#mode-seg");
    if (modeSeg) modeSeg.hidden = !showDevTabs;
    for (const el of $$('#keys, #kbd-toggle, #more-keys, #more-menu [data-act="copy"]')) el.hidden = !detailTerminal;
    const close = $("#d-close");
    if (close) {
      close.dataset.i18n = detailTerminal ? "detail.closeWs" : "detail.closeWsOk";
      close.textContent = tx(close.dataset.i18n, detailTerminal ? "关闭会话（结束后台进程）" : "关闭会话");
    }
    $$("#mode-seg button").forEach((b) => {
      const on = b.dataset.mode === m;
      b.classList.toggle("on", on);
      b.setAttribute("aria-pressed", on ? "true" : "false");
      if (b.dataset.mode === "chat") b.hidden = noChat;
      if (b.dataset.mode === "log") b.hidden = !prefs.devMode();
    });
    syncSendQueue();
  }
  function setMode(m) {
    if (view === "pane" && termView()) shellMode = m;
    else if (prefs.devMode()) { mode = m; detailPeekMode = ""; }
    else { detailPeekMode = m === "screen" ? "screen" : ""; }
    applyMode();
    if (view === "pane" && current) { closeStream(); resetChat(); resetScreen(); openStream(); }
  }
  $$("#mode-seg button").forEach((b) => b.addEventListener("click", () => setMode(b.dataset.mode)));

  const screenNearBottom = () => {
    const buf = term?.buffer?.active;
    if (buf) return (buf.baseY - buf.viewportY) <= 2;
    const el = $("#screen");
    return el.scrollHeight - el.scrollTop - el.clientHeight < 40;
  };
  function desiredTermRows(el, paneRows, skipCachedCellH = false) {
    const fallback = Math.max(TERM_MIN_ROWS, Math.min(TERM_MAX_ROWS, paneRows || size.rows || 40));
    if (!el || !el.clientHeight) return fallback;
    const cs = typeof getComputedStyle === "function" ? getComputedStyle(el) : null;
    const padY = cs ? ((parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0)) : 0;
    const avail = el.clientHeight - padY;
    if (avail <= 0) return fallback;
    const cellH = skipCachedCellH ? 0 : (term?._core?._renderService?.dimensions?.css?.cell?.height || 0);
    const estH = cellH > 4 ? cellH : Math.max(10, Math.ceil((term?.options?.fontSize || 13) * (term?.options?.lineHeight || 1.15) * 1.18));
    return Math.max(TERM_MIN_ROWS, Math.min(TERM_MAX_ROWS, Math.floor(avail / estH)));
  }
  function handleScreenScrollChange() {
    if (curMode() !== "screen") return;
    if (screenNearBottom()) {
      hideJump();
      if (pendingScreen) { const p = pendingScreen; pendingScreen = null; drawScreen(p); }
    } else {
      $("#jump").hidden = false;
    }
  }
  function hideJump() {
    const j = $("#jump");
    if (j.hidden) return;
    const hadFocus = document.activeElement === j;
    j.hidden = true;
    if (hadFocus) (curMode() === "screen" ? $("#screen") : $("#log"))?.focus({ preventScroll: true });
  }
  let preXtermScreenFrame = null;
  let preXtermWdFrame = null;
  let xtermPromise = null;
  let katexPromise = null;
  function ensureLazyStylesheet(href, key) {
    if (typeof document === "undefined" || !document.head || typeof document.head.appendChild !== "function") return;
    if (document.querySelector?.(`link[data-lazy-css="${key}"]`)) return;
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.href = href;
    if (link.dataset) link.dataset.lazyCss = key;
    document.head.appendChild(link);
  }
  function ensureXterm() {
    if (typeof window !== "undefined" && typeof window.Terminal === "function") return Promise.resolve(window.Terminal);
    if (typeof document === "undefined" || !document.head || typeof document.head.appendChild !== "function") return Promise.resolve(null);
    if (xtermPromise) return xtermPromise;
    ensureLazyStylesheet(assetUrl("vendor/xterm.css"), "xterm");
    xtermPromise = new Promise((resolve, reject) => {
      const existing = document.querySelector?.('script[data-lazy-js="xterm"]');
      if (existing) {
        if (typeof window.Terminal === "function") { resolve(window.Terminal); return; }
        existing.addEventListener("load", () => resolve(window.Terminal || null), { once: true });
        existing.addEventListener("error", (e) => { xtermPromise = null; reject(e); }, { once: true });
        return;
      }
      const s = document.createElement("script");
      s.src = assetUrl("vendor/xterm.js");
      s.async = true;
      if (s.dataset) s.dataset.lazyJs = "xterm";
      s.onload = () => {
        if (typeof window.Terminal === "function") resolve(window.Terminal);
        else { xtermPromise = null; reject(new Error("xterm failed to load")); }
      };
      s.onerror = (e) => { xtermPromise = null; reject(e); };
      document.head.appendChild(s);
    });
    return xtermPromise;
  }
  function ensureKaTeX() {
    const getK = () => (typeof katex !== "undefined" ? katex : (typeof globalThis !== "undefined" ? globalThis.katex : null));
    const cur = getK();
    if (cur && typeof cur.renderToString === "function") return Promise.resolve(cur);
    if (typeof document === "undefined" || !document.head || typeof document.head.appendChild !== "function") return Promise.resolve(null);
    if (katexPromise) return katexPromise;
    ensureLazyStylesheet(assetUrl("vendor/katex/katex.min.css"), "katex");
    katexPromise = new Promise((resolve, reject) => {
      const existing = document.querySelector?.('script[data-lazy-js="katex"]');
      if (existing) {
        const loaded = getK();
        if (loaded && typeof loaded.renderToString === "function") { resolve(loaded); return; }
        existing.addEventListener("load", () => resolve(getK()), { once: true });
        existing.addEventListener("error", (e) => { katexPromise = null; reject(e); }, { once: true });
        return;
      }
      const s = document.createElement("script");
      s.src = assetUrl("vendor/katex/katex.min.js");
      s.async = true;
      if (s.dataset) s.dataset.lazyJs = "katex";
      s.onload = () => {
        const loaded = getK();
        if (loaded && typeof loaded.renderToString === "function") resolve(loaded);
        else { katexPromise = null; reject(new Error("KaTeX failed to load")); }
      };
      s.onerror = (e) => { katexPromise = null; reject(e); };
      document.head.appendChild(s);
    });
    return katexPromise;
  }

  function resetScreen() {
    closeTermLinkMenu?.();
    screenSeq++;
    screenWriting = false;
    screenQueuedFrame = null;
    preXtermScreenFrame = null;
    if (screenScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(screenScrollRAF);
      screenScrollRAF = 0;
    }
    prevScreenLines = null;
    pendingScreen = null;
    screenFresh = true;
    screenBufLines = 0;
    screenSelecting = false;
    screenCursorOffBottom = false;
    size = { cols: 0, rows: 0 };
    hideJump();
    if (term) {
      termFrameWraps.delete(term);
      term.reset();
      const el = $("#screen");
      if (el) { el.scrollTop = 0; el.scrollLeft = 0; }
    }
  }

  const TERM_LINK_RE = /https?:\/\/[^\s<>"'`\x00-\x1f\x7f\u3000-\u303f\uff00-\uffef\u4e00-\u9fff]+/gi;
  const termFrameWraps = new WeakMap();
  const termColumnSelections = new WeakSet();
  function updateTermFrameWraps(t, wraps, offset) {
    termFrameWraps.set(t, { rows: wraps, bufferRows: new Set(wraps?.map((row) => row + offset)) });
  }
  function termCursorBlink() {
    return !(typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches);
  }
  function stripTermAnsi(s) {
    return String(s || "").replace(/\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])/g, "");
  }
  function termCharWidth(cp) {
    if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0)) return 0;
    if (
      (cp >= 0x0300 && cp <= 0x036f) ||
      (cp >= 0x200b && cp <= 0x200f) ||
      (cp >= 0xfe00 && cp <= 0xfe0f) ||
      (cp >= 0xe0100 && cp <= 0xe01ef)
    ) return 0;
    if (
      cp >= 0x1100 && (
        cp <= 0x115f || cp === 0x2329 || cp === 0x232a ||
        (cp >= 0x2e80 && cp <= 0xa4cf && cp !== 0x303f) ||
        (cp >= 0xac00 && cp <= 0xd7a3) ||
        (cp >= 0xf900 && cp <= 0xfaff) ||
        (cp >= 0xfe10 && cp <= 0xfe19) ||
        (cp >= 0xfe30 && cp <= 0xfe6f) ||
        (cp >= 0xff00 && cp <= 0xff60) ||
        (cp >= 0xffe0 && cp <= 0xffe6) ||
        (cp >= 0x1f300 && cp <= 0x1faff) ||
        (cp >= 0x20000 && cp <= 0x3fffd)
      )
    ) return 2;
    return 1;
  }
  function termDisplayWidth(line) {
    const plain = stripTermAnsi(line);
    let w = 0;
    for (const ch of plain) w += termCharWidth(ch.codePointAt(0));
    return w;
  }
  function screenCursorEndCol(line, cols) {
    const maxCol = Math.max(1, cols || 120);
    return Math.min(maxCol, Math.max(1, termDisplayWidth(line) + 1));
  }
  function resolveScreenCursor(lines, visRows, cols, cursor, alreadyAtLastLineEnd) {
    const N = lines.length;
    const vpStart = Math.max(0, N - visRows);
    const lastVpRow = Math.max(1, N - vpStart);
    const maxCol = Math.max(1, cols || 120);
    if (cursor && typeof cursor === "object") {
      if (cursor.visible === false) return { seq: "", offBottom: false };
      if (Number.isFinite(cursor.row) && Number.isFinite(cursor.col)) {
        const r = Math.max(1, Math.min(visRows, Math.trunc(cursor.row)));
        const c = Math.max(1, Math.min(maxCol, Math.trunc(cursor.col)));
        return { seq: `\x1b[${r};${c}H\x1b[?25h`, offBottom: r !== lastVpRow };
      }
    }
    if (alreadyAtLastLineEnd) return { seq: "\x1b[?25h", offBottom: false };
    const endCol = screenCursorEndCol(lines[N - 1] || "", maxCol);
    return { seq: `\x1b[${lastVpRow};${endCol}H\x1b[?25h`, offBottom: false };
  }
  function isTermCopyShortcut(e) {
    if (!e || e.altKey) return false;
    const k = typeof e.key === "string" ? e.key.toLowerCase() : "";
    if (k !== "c") return false;
    if (e.metaKey && !e.ctrlKey && !e.shiftKey) return true;
    if (e.ctrlKey && !e.metaKey) return true;
    return false;
  }
  function termSelectionText(t, selection) {
    const { start, end } = t.getSelectionPosition?.() || {};
    const wraps = termFrameWraps.get(t)?.bufferRows;
    if (!start || start.y === end.y || !wraps?.size || termColumnSelections.has(t)) return selection;
    const buf = t.buffer.active;
    let original = "", joined = "";
    for (let row = start.y; row <= end.y; row++) {
      const line = buf.getLine(row);
      if (!line) return selection;
      if (row > start.y && !line.isWrapped) {
        original += "\n";
        if (!wraps.has(row)) joined += "\n";
      }
      const text = line.translateToString(true, row === start.y ? start.x : 0, row === end.y ? end.x : undefined);
      original += text;
      joined += text;
    }
    // xterm also supports rectangular selection. Adjust only a normal
    // selection whose text matches these buffer ranges.
    return original.replace(/\u00a0/g, " ") === selection ? joined.replace(/\u00a0/g, " ") : selection;
  }
  function copyTermText(text) {
    if (!text) return false;
    Promise.resolve(copyText(text)).then((ok) => {
      if (ok) toast(tx("common.copied", "已复制"), "ok");
    });
    return true;
  }
  function copyTermSelection(t) {
    return copyTermText(termSelectionText(t, (t.getSelection?.() || "").replace(/\r\n/g, "\n")));
  }
  function trimTermUrlTail(raw) {
    let url = raw;
    while (url.length > 0) {
      const last = url[url.length - 1];
      if (/[.,;:!?'"`>»]/.test(last)) {
        url = url.slice(0, -1);
        continue;
      }
      if (last === ")" || last === "]" || last === "}") {
        const open = last === ")" ? "(" : last === "]" ? "[" : "{";
        let opens = 0, closes = 0;
        for (let i = 0; i < url.length; i++) {
          if (url[i] === open) opens++;
          else if (url[i] === last) closes++;
        }
        if (closes > opens) {
          url = url.slice(0, -1);
          continue;
        }
      }
      break;
    }
    return url;
  }
  function readTermBufferLine(line, withCols = true) {
    if (!line) return { text: "", startCol: null, endCol: null };
    if (typeof line.getCell === "function" && typeof line.length === "number") {
      let text = "";
      let contentEnd = 0;
      const startCol = withCols ? [] : null;
      const endCol = withCols ? [] : null;
      for (let col = 0; col < line.length; col++) {
        const cell = line.getCell(col);
        if (!cell) break;
        const w = typeof cell.getWidth === "function" ? cell.getWidth() : 1;
        if (w === 0) continue;
        const chars = typeof cell.getChars === "function" ? cell.getChars() : "";
        const ch = chars || " ";
        if (withCols) {
          for (let i = 0; i < ch.length; i++) {
            startCol.push(col);
            endCol.push(col + Math.max(1, w) - 1);
          }
        }
        text += ch;
        if (chars) contentEnd = text.length;
      }
      return { text: text.slice(0, contentEnd), startCol, endCol };
    }
    const text = typeof line.translateToString === "function" ? line.translateToString(true) : String(line || "");
    return { text, startCol: null, endCol: null };
  }
  function extractTermLinks(t, bufferLineNumber) {
    const buf = t?.buffer?.active;
    const row = bufferLineNumber - 1;
    if (!buf || typeof buf.getLine !== "function" || !buf.getLine(row)) return undefined;
    const wraps = termFrameWraps.get(t)?.bufferRows;
    const isWrapped = (r) => !!(wraps?.has(r) || buf.getLine(r)?.isWrapped);
    let first = row;
    while (first > 0 && isWrapped(first) && buf.getLine(first - 1)) first--;
    let text = "", offset = 0, visible;
    for (let r = first; ; r++) {
      const line = buf.getLine(r);
      if (!line) break;
      const part = readTermBufferLine(line, r === row);
      if (r === row) {
        offset = text.length;
        visible = part;
      }
      text += part.text;
      if (!isWrapped(r + 1)) break;
    }
    if (!visible || !text || !/https?:\/\//i.test(text)) return undefined;
    const links = [];
    TERM_LINK_RE.lastIndex = 0;
    let m;
    while ((m = TERM_LINK_RE.exec(text)) !== null) {
      const trimmed = trimTermUrlTail(m[0]);
      const parsedUrl = trimmed ? parseSafeExternalUrl(trimmed) : null;
      if (!parsedUrl || isNonUrlLocalHost(parsedUrl.hostname)) continue;
      const startIdx = Math.max(0, m.index - offset);
      const endIdx = Math.min(visible.text.length, m.index + trimmed.length - offset);
      if (endIdx <= startIdx) continue;
      const sx = visible.startCol ? visible.startCol[startIdx] + 1 : termDisplayWidth(visible.text.slice(0, startIdx)) + 1;
      const ex = visible.endCol ? visible.endCol[endIdx - 1] + 1 : termDisplayWidth(visible.text.slice(0, endIdx));
      if (sx < 1 || ex < sx) continue;
      links.push({
        range: { start: { x: sx, y: bufferLineNumber }, end: { x: ex, y: bufferLineNumber } },
        text: trimmed,
        wrapped: endIdx - startIdx < trimmed.length,
        decorations: { pointerCursor: true, underline: true },
        activate(ev, url) {
          if (ev && typeof ev.button === "number" && ev.button !== 0) return;
          if (t.hasSelection?.()) return;
          openSafeExternalUrl(url);
        },
      });
    }
    return links.length ? links : undefined;
  }
  function wrappedTermLinkAt(t, clientX, clientY) {
    const screen = t.element?.querySelector(".xterm-screen");
    if (!screen || t.hasSelection?.() || !t.cols || !t.rows) return;
    const rect = screen.getBoundingClientRect();
    if (!rect || rect.width <= 0 || rect.height <= 0) return;
    const x = Math.floor((clientX - rect.left) * t.cols / rect.width) + 1;
    const y = Math.floor((clientY - rect.top) * t.rows / rect.height);
    if (x < 1 || x > t.cols || y < 0 || y >= t.rows) return;
    const links = extractTermLinks(t, t.buffer.active.viewportY + y + 1);
    return links?.find(({ range, wrapped }) => wrapped && x >= range.start.x && x <= range.end.x);
  }
  let closeTermLinkMenu;
  function showWrappedTermLinkMenu(link, x, y) {
    const menu = document.createElement("div");
    closeTermLinkMenu?.();
    menu.className = "menu term-link-menu";
    const copy = document.createElement("button");
    copy.type = "button";
    copy.textContent = tx("common.copyLink", "复制链接");
    const dismiss = new AbortController();
    const close = () => {
      dismiss.abort();
      menu.remove();
      closeTermLinkMenu = null;
    };
    closeTermLinkMenu = close;
    copy.addEventListener("click", () => {
      copyTermText(link.text);
      close();
    });
    document.addEventListener("pointerdown", (e) => { if (!menu.contains(e.target)) close(); },
      { capture: true, signal: dismiss.signal });
    document.addEventListener("keydown", (e) => { if (e.key === "Escape") close(); }, { signal: dismiss.signal });
    document.addEventListener("wheel", close, { capture: true, passive: true, signal: dismiss.signal });
    document.addEventListener("scroll", close, { capture: true, passive: true, signal: dismiss.signal });
    addEventListener("resize", close, { passive: true, signal: dismiss.signal });
    addEventListener("blur", close, { passive: true, signal: dismiss.signal });
    menu.appendChild(copy);
    document.body.appendChild(menu);
    menu.style.left = Math.max(0, Math.min(x, innerWidth - (menu.offsetWidth || 0))) + "px";
    menu.style.top = Math.max(0, Math.min(y, innerHeight - (menu.offsetHeight || 0))) + "px";
  }
  function bindWrappedTermLinkMenu(t, el) {
    let hold;
    const cancelHold = () => { clearTimeout(hold?.timer); hold = null; };
    el.addEventListener("contextmenu", (e) => {
      const link = wrappedTermLinkAt(t, e.clientX, e.clientY);
      if (link) {
        e.preventDefault();
        e.stopPropagation();
        showWrappedTermLinkMenu(link, e.clientX, e.clientY);
      }
    }, true);
    el.addEventListener("touchstart", (e) => {
      cancelHold();
      if (e.touches.length !== 1) return;
      const { clientX: x, clientY: y } = e.touches[0];
      const link = wrappedTermLinkAt(t, x, y);
      if (!link) return;
      hold = { x, y, opened: false, timer: setTimeout(() => {
        if (wrappedTermLinkAt(t, x, y)?.text !== link.text) return;
        hold.opened = true;
        showWrappedTermLinkMenu(link, x, y);
      }, 500) };
    }, { passive: true });
    el.addEventListener("touchmove", (e) => {
      const touch = e.touches[0];
      if (hold && !hold.opened && (!touch || Math.hypot(touch.clientX - hold.x, touch.clientY - hold.y) > 10)) cancelHold();
    }, { capture: true, passive: true });
    el.addEventListener("touchend", (e) => {
      if (hold?.opened) e.preventDefault();
      cancelHold();
    }, { passive: false });
    el.addEventListener("touchcancel", cancelHold, { passive: true });
  }
  function bindTermUX(t, el, { setSelecting, isSelecting, onClearSelection }) {
    t.attachCustomKeyEventHandler?.((e) => {
      const isCopy = isTermCopyShortcut(e);
      const isCtrlShiftC = !!(e && e.ctrlKey && e.shiftKey && !e.metaKey && !e.altKey && typeof e.key === "string" && e.key.toLowerCase() === "c");
      if (isCopy && t.hasSelection?.()) {
        if (e.type === "keydown") {
          if (copyTermSelection(t)) {
            e.preventDefault?.();
            e.stopPropagation?.();
          }
        }
        return false;
      }
      if (isCtrlShiftC) return false;
      return true;
    });
    t.registerLinkProvider?.({
      provideLinks(bufferLineNumber, cb) {
        cb(extractTermLinks(t, bufferLineNumber));
      },
    });
    if (el) bindWrappedTermLinkMenu(t, el);
    el?.addEventListener?.("copy", (e) => {
      if (!e.clipboardData || !t.hasSelection?.()) return;
      const native = (t.getSelection?.() || "").replace(/\r\n/g, "\n");
      const text = termSelectionText(t, native);
      if (text === native) return;
      e.clipboardData.setData("text/plain", text);
      e.preventDefault();
      e.stopPropagation();
    }, true);
    const startSel = (e) => {
      if (e && typeof e.button === "number" && e.button !== 0) return;
      if (e?.altKey) termColumnSelections.add(t);
      else termColumnSelections.delete(t);
      setSelecting(true);
    };
    const endSel = () => {
      if (!isSelecting()) return;
      setSelecting(false);
      const flush = () => {
        if (!isSelecting() && !t.hasSelection?.()) onClearSelection();
      };
      if (typeof queueMicrotask === "function") queueMicrotask(flush);
      else flush();
    };
    el?.addEventListener?.("mousedown", startSel, { passive: true });
    addEventListener("mouseup", endSel, { passive: true });
    addEventListener("blur", endSel, { passive: true });
    t.onSelectionChange?.(() => {
      if (!isSelecting() && !t.hasSelection?.()) {
        termColumnSelections.delete(t);
        onClearSelection();
      }
    });
    matchMedia("(prefers-reduced-motion: reduce)")?.addEventListener?.("change", () => {
      t.options.cursorBlink = termCursorBlink();
    });
  }
  document.addEventListener("keydown", (e) => {
    if (e.defaultPrevented || !isTermCopyShortcut(e)) return;
    const ae = document.activeElement;
    if (ae && (ae === term?.textarea || ae === wdTerm?.textarea)) return;
    if (ae && (ae.tagName === "INPUT" || ae.tagName === "TEXTAREA" || ae.tagName === "SELECT" || ae.isContentEditable)) return;
    const domSel = typeof window !== "undefined" ? window.getSelection?.() : null;
    if (domSel && domSel.toString() && !domSel.anchorNode?.parentElement?.closest?.(".xterm")) return;
    const activeTerm = (activeWorkerKey && curWdMode() === "screen" && wdTerm?.hasSelection?.())
      ? wdTerm
      : (view === "pane" && curMode() === "screen" && term?.hasSelection?.())
        ? term
        : null;
    if (!activeTerm) return;
    if (copyTermSelection(activeTerm)) e.preventDefault();
  });

  function bindTermScrollUX(t, el) {
    t.attachCustomWheelEventHandler((e) => {
      if (e.shiftKey && e.deltaY && !e.deltaX && el && el.scrollWidth > el.clientWidth + 2) {
        el.scrollLeft += e.deltaY;
        syncScreenOverflowX(el);
        return false;
      }
      if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) return false;
      return !!t?.buffer?.active?.baseY;
    });
    if (!el) return;
    let sx = 0, sy = 0, axis = "";
    el.addEventListener("touchstart", (e) => {
      if (e.touches.length !== 1) return;
      sx = e.touches[0].pageX; sy = e.touches[0].pageY; axis = "";
    }, { capture: true, passive: true });
    el.addEventListener("touchmove", (e) => {
      if (e.touches.length !== 1) return;
      if (!axis) {
        const dx = Math.abs(e.touches[0].pageX - sx), dy = Math.abs(e.touches[0].pageY - sy);
        if (dx > 6 || dy > 6) axis = dx > dy ? "x" : "y";
      }
      if (axis === "x" || !t?.buffer?.active?.baseY) e.stopPropagation();
    }, { capture: true, passive: true });
  }
  function ensureTerm() {
    if (term || !window.Terminal) return;
    const css = getComputedStyle(document.documentElement);
    const el = $("#screen");
    term = new Terminal({
      cols: 120, rows: desiredTermRows(el, 40), fontFamily: css.getPropertyValue("--mono"), fontSize: 13, lineHeight: 1.15,
      cursorBlink: termCursorBlink(), scrollback: TERM_SCROLLBACK, allowTransparency: false, minimumContrastRatio: 4.5, theme: termTheme(),
      linkHandler: {
        activate(ev, url) {
          if (ev && typeof ev.button === "number" && ev.button !== 0) return;
          if (term?.hasSelection?.()) return;
          if (parseSafeExternalUrl(url)) openSafeExternalUrl(url);
        },
      },
    });
    bindTermScrollUX(term, el);
    term.open(el);
    term.onData(typeIntoPane);
    term.onScroll(handleScreenScrollChange);
    el.querySelector(".xterm-viewport")?.addEventListener("scroll", handleScreenScrollChange, { passive: true });
    bindTermUX(term, el, {
      setSelecting: (v) => { screenSelecting = v; },
      isSelecting: () => screenSelecting,
      onClearSelection: () => {
        if (pendingScreen && curMode() === "screen") {
          const p = pendingScreen;
          pendingScreen = null;
          drawScreen(p);
        }
      },
    });
    el.addEventListener("click", () => { if (!term.hasSelection()) term.focus(); });
    term.textarea?.setAttribute("enterkeyhint", "enter");
    term.textarea?.addEventListener("focus", () => $("#viewer").classList.add("typing"));
    term.textarea?.addEventListener("blur", () => $("#viewer").classList.remove("typing"));
    darkMQ?.addEventListener?.("change", () => { term.options.theme = termTheme(); });
    addEventListener("calico:theme", () => { term.options.theme = termTheme(); });
    if (typeof ResizeObserver === "function") {
      let fitRAF = 0;
      const ro = new ResizeObserver(() => {
        if (view !== "pane" || curMode() !== "screen" || !size.cols) return;
        if (fitRAF) return;
        const run = () => { fitRAF = 0; if (view === "pane" && curMode() === "screen") fitTerm(); };
        if (typeof requestAnimationFrame === "function") fitRAF = requestAnimationFrame(run);
        else run();
      });
      try { ro.observe(el); } catch {}
    }
  }
  function isLightColorValue(raw) {
    const s = String(raw || "").trim(), m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(s) || /^rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)/i.exec(s);
    if (!m) { const th = document.documentElement?.getAttribute?.("data-theme"); return th ? th !== "dark" : !darkMQ?.matches; }
    const h = m[2] === undefined ? (m[1].length === 3 ? m[1].replace(/./g, "$&$&") : m[1]) : "";
    const [r, g, b] = h ? [0, 2, 4].map((i) => parseInt(h.slice(i, i + 2), 16)) : [+m[1], +m[2], +m[3]];
    return r * 299 + g * 587 + b * 114 > 155000;
  }
  function syncScreenOverflowX(el) {
    if (!el?.classList) return;
    const maxX = Math.max(0, (el.scrollWidth || 0) - (el.clientWidth || 0)), over = maxX > 2;
    el.classList.toggle("is-overflow", over);
    el.classList.toggle("more-start", over && (el.scrollLeft || 0) > 2);
    el.classList.toggle("more-end", over && (el.scrollLeft || 0) < maxX - 2);
  }
  function termTheme() {
    const cs = getComputedStyle(document.documentElement);
    const bg0 = cs.getPropertyValue("--term-bg").trim(), light = isLightColorValue(bg0);
    const bg = bg0 || (light ? "#fbfbfa" : "#131316"), fg = cs.getPropertyValue("--term-fg").trim() || (light ? "#1b1b1b" : "#e6e6e3");
    const base = "black red green yellow blue magenta cyan white".split(" ");
    const vals = (light
      ? "#1b1b1b #b91c1c #156a36 #855200 #1d4ed8 #7e22ce #0e6b7f #4b5563 #52525b #c81e1e #157347 #945a00 #2563eb #86198f #0369a1 #27272a"
      : "#27272a #f87171 #4ade80 #e5c07b #60a5fa #c084fc #38bdf8 #d4d4d8 #8e8e93 #fca5a5 #86efac #f3d289 #93c5fd #d8b4fe #7dd3fc #f4f4f5").split(" ");
    const out = { background: bg, foreground: fg, cursor: fg, cursorAccent: bg, selectionBackground: "rgba(127,127,127,.26)" };
    for (let i = 0; i < 8; i++) {
      out[base[i]] = vals[i];
      out["bright" + base[i][0].toUpperCase() + base[i].slice(1)] = vals[i + 8];
    }
    return out;
  }
  const narrowScreen = matchMedia("(max-width: 760px)");
  narrowScreen.addEventListener?.("change", () => {
    if (view !== "calico") return;
    const sc = viewScroller("calico");
    const nearBot = isCalicoNearBottom(sc);
    if (narrowScreen.matches && openInlineDecisionId && !activeThreadRoot) {
      const id = openInlineDecisionId;
      const wasInlineFocused = isInlineInputEl(document.activeElement) && document.activeElement.dataset.inlineInput === id;
      const target = chatEntries().find((x) => x.id === id);
      const keepSnap = !nearBot ? (captureEntryAnchor(sc, id) || captureCalicoPos(sc)) : null;
      if (keepSnap) keepSnap.atBottom = false;
      const cmtQuote = getInlineCommentQuote(id);
      const isCommentBox = !!$("#super-thread")?.querySelector?.(`form.reply-inline.is-comment[data-inline-box="${CSS.escape(id)}"]`);
      openInlineDecisionId = null;
      lastInlineFocusMeta = null;
      clearInlineCommentQuote(id);
      clearCalicoInlineFocusHold();
      syncCalicoInlineFocus({ forceClear: true });
      if (target) {
        setReply(target, {
          mode: (isCommentBox || cmtQuote) ? "quote" : "supplement",
          ...(cmtQuote ? { excerptText: cmtQuote } : {}),
          focus: false,
        });
        const inp = superInputEl();
        if (inp && !inp.value.trim()) {
          inp.value = getInlineDraft(id);
          grow(inp);
        }
      }
      renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
      if (wasInlineFocused) {
        const inp = superInputEl();
        if (inp) {
          inp.focus?.({ preventScroll: true });
          const end = String(inp.value || "").length;
          inp.setSelectionRange?.(end, end);
        }
      }
    } else if (!narrowScreen.matches && replyTo?.mode === "supplement" && replyTo.entry) {
      const id = replyTo.entry;
      const inp = superInputEl();
      const wasComposerFocused = inputHasFocus(inp);
      if (inp) {
        setInlineDraft(id, inp.value);
        inp.value = "";
        grow(inp);
      }
      const keepSnap = !nearBot ? (captureEntryAnchor(sc, id) || captureCalicoPos(sc)) : null;
      if (keepSnap) keepSnap.atBottom = false;
      setReply(null);
      openInlineDecisionId = id;
      renderSuper(keepSnap ? { restore: keepSnap, once: true } : undefined);
      if (wasComposerFocused) {
        focusInlineDecisionInput(id);
      }
    }
  });
  function fitTerm() {
    if (!term || !size.cols) return;
    const el = $("#screen"), was = screenNearBottom();
    if (!el || !el.clientWidth) return;
    const pad = parseFloat(getComputedStyle(el).paddingLeft) * 2;
    const fitW = Math.floor(((el.clientWidth - pad) / size.cols / 0.602) * 2) / 2;
    const overview = store.get("term-overview", false);
    const fs = narrowScreen.matches && !overview ? Math.min(14, Math.max(fitW, 11)) : Math.max(4.5, Math.min(14, fitW));
    const fsChanged = term.options.fontSize !== fs;
    if (fsChanged) term.options.fontSize = fs;
    const wantRows = desiredTermRows(el, size.rows, fsChanged);
    const rowsChanged = term.rows !== wantRows;
    if (rowsChanged && !screenWriting && !screenSelecting && !term.hasSelection?.() && prevScreenLines) {
      const replay = { text: prevScreenLines.join("\n"), cols: size.cols, rows: size.rows, soft_wraps: termFrameWraps.get(term)?.rows };
      prevScreenLines = null;
      drawScreen(replay, was ? { atBottom: true } : { atBottom: false, termLine: term.buffer?.active?.viewportY || 0 });
    } else if (fsChanged && was) {
      term.scrollToBottom?.();
      hideJump();
    }
    $("#term-fit").textContent = overview ? tx("detail.termFitZoom", "放大") : tx("detail.termFitOverview", "全览");
    $("#term-fit").hidden = !narrowScreen.matches || fitW >= 11;
    syncScreenOverflowX(el);
  }
  let fitTermResizeRAF = 0;
  addEventListener("resize", () => {
    if (view !== "pane" || curMode() !== "screen" || !term || !size.cols) return;
    if (fitTermResizeRAF) return;
    if (typeof requestAnimationFrame === "function") {
      fitTermResizeRAF = requestAnimationFrame(() => {
        fitTermResizeRAF = 0;
        if (view === "pane" && curMode() === "screen") fitTerm();
      });
    } else {
      fitTerm();
    }
  }, { passive: true });
  $("#term-fit").addEventListener("click", () => { store.set("term-overview", !store.get("term-overview", false)); fitTerm(); });
  $("#term-kbd").addEventListener("click", () => term?.focus());

  function attachPaneStreamRecovery(es, id, modeName) {
    es.onopen = () => {
      if (stream === es) streamRetryAttempt = 0;
    };
    es.onerror = async () => {
      if (stream !== es || es.readyState !== esClosedState()) return;
      try { await api("/api/session"); } catch {}
      if (stream !== es || isLoginVisible() || view !== "pane" || current !== id || curMode() !== modeName) return;
      if (streamRetryTimer) return;
      const delay = Math.min(15000, 1500 * Math.pow(2, Math.min(streamRetryAttempt, 3)));
      streamRetryAttempt++;
      streamRetryTimer = setTimeout(() => {
        streamRetryTimer = 0;
        if (stream === es && !isLoginVisible() && !document.hidden && view === "pane" && current === id && curMode() === modeName) {
          try { es.close(); } catch {}
          stream = null;
          openStream();
        }
      }, delay);
    };
  }
  function openStream(restore = null) {
    const id = current;
    applyMode();
    if (find(id)?.unbound) return;
    const m = curMode();
    if (m === "chat") return openChat(id);
    paneLands = "";
    leaveChatFeed($("#thread"));
    if (streamRetryTimer) { clearTimeout(streamRetryTimer); streamRetryTimer = 0; }
    if (stream) { try { stream.close(); } catch {} stream = null; }
    if (m === "screen") {
      ensureTerm();
      if (!term && !window.Terminal) {
        ensureXterm().then(() => {
          if (id === current && view === "pane" && curMode() === "screen") {
            ensureTerm();
            if (preXtermScreenFrame) {
              const pf = preXtermScreenFrame;
              preXtermScreenFrame = null;
              drawScreen(pf.f, pf.restore);
            }
          }
        }).catch(() => {});
      }
    }
    let pendingRestore = restore && !restore.atBottom ? restore : null;
    const es = openES(paneURL(id, "stream") + "?mode=" + m);
    stream = es;
    attachPaneStreamRecovery(es, id, m);
    es.addEventListener("frame", (e) => {
      if (id !== current || stream !== es) return;
      const f = JSON.parse(e.data);
      if (m === "screen") drawScreen(f, pendingRestore);
      else drawLog(f.text, pendingRestore);
      pendingRestore = null;
    });
    es.addEventListener("gone", () => { if (stream !== es) return; clearDetailLive(); $("#gone").hidden = false; closeStream(); });
  }
  function closeStream() {
    syncPlan(null);
    forgetLive();
    leaveChatFeed($("#thread"));
    clearPaneSuggestion(paneInputEl());
    clearCtxUsage();
    clearStartupFallback($("#thread"));
    if (streamRetryTimer) { clearTimeout(streamRetryTimer); streamRetryTimer = 0; }
    streamRetryAttempt = 0;
    paneOpenSeq++;
    screenSeq++;
    screenWriting = false;
    screenQueuedFrame = null;
    if (screenScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(screenScrollRAF);
      screenScrollRAF = 0;
    }
    stream?.close();
    stream = null;
    term?.blur();
  }

  function computeScreenDelta(prevLines, lines, visRows, cols = 120, cursor = null, prevCursorOffBottom = false, prevBufLines = screenBufLines) {
    const N = lines.length;
    if (!prevLines || !prevLines.length) {
      const cur = resolveScreenCursor(lines, visRows, cols, cursor, true);
      return {
        kind: "full",
        out: "\x1b[?25l\x1b[?7l\x1b[0m" + lines.join("\r\n\x1b[0m") + cur.seq,
        bufLines: Math.min(visRows + TERM_SCROLLBACK, N),
        cursorOffBottom: cur.offBottom,
      };
    }
    const M = prevLines.length;
    // 1. Exact equality fast path.
    if (M === N) {
      let firstDiff = -1;
      for (let i = 0; i < N; i++) {
        if (prevLines[i] !== lines[i]) { firstDiff = i; break; }
      }
      if (firstDiff === -1) {
        if (cursor && typeof cursor === "object") {
          const cur = resolveScreenCursor(lines, visRows, cols, cursor, false);
          if (cur.seq) {
            return { kind: "patch", out: "\x1b[?25l\x1b[?7l" + cur.seq, bufLines: prevBufLines, cursorOffBottom: cur.offBottom };
          }
        }
        return { kind: "noop", out: "", bufLines: prevBufLines, cursorOffBottom: prevCursorOffBottom };
      }
      const vpStart = Math.max(0, N - visRows);
      if (firstDiff >= vpStart) {
        let patches = "";
        let lastRowPatched = false;
        for (let i = firstDiff; i < N; i++) {
          if (prevLines[i] !== lines[i]) {
            const vpRow = (i - vpStart) + 1;
            patches += `\x1b[${vpRow};1H\x1b[0m\x1b[2K${lines[i]}`;
            if (i === N - 1) lastRowPatched = true;
          }
        }
        const cur = resolveScreenCursor(lines, visRows, cols, cursor, lastRowPatched);
        return {
          kind: "patch",
          out: `\x1b[?25l\x1b[?7l${patches}${cur.seq}`,
          bufLines: prevBufLines,
          cursorOffBottom: cur.offBottom,
        };
      }
    }
    // 2. Pure growth / tail append (same prefix up to M - 1).
    if (N >= M) {
      let prefixOk = true;
      for (let i = 0; i < M - 1; i++) {
        if (prevLines[i] !== lines[i]) { prefixOk = false; break; }
      }
      if (prefixOk) {
        let body = "";
        if (prevCursorOffBottom) {
          body += `\x1b[${Math.min(M, visRows)};1H`;
        }
        if (prevLines[M - 1] !== lines[M - 1]) {
          body += `\r\x1b[0m\x1b[2K${lines[M - 1]}`;
        }
        if (N > M) {
          body += "\r\n\x1b[0m" + lines.slice(M).join("\r\n\x1b[0m");
        }
        if (!body) {
          return { kind: "noop", out: "", bufLines: prevBufLines, cursorOffBottom: prevCursorOffBottom };
        }
        const cur = resolveScreenCursor(lines, visRows, cols, cursor, true);
        return {
          kind: "append",
          out: "\x1b[?25l\x1b[?7l" + body + cur.seq,
          bufLines: Math.min(visRows + TERM_SCROLLBACK, prevBufLines + (N - M)),
          cursorOffBottom: cur.offBottom,
        };
      }
    }
    // 3. Sliding rolling-window overlap (e.g. 500-line tail advanced by `shift` lines).
    const minOverlap = Math.min(4, Math.max(1, Math.floor(M / 2)));
    if (M >= 4 && N >= minOverlap) {
      const h0 = lines[0], h1 = lines[1];
      const maxShift = M - minOverlap;
      for (let shift = 1; shift <= maxShift; shift++) {
        if (prevLines[shift] !== h0 || prevLines[shift + 1] !== h1) continue;
        const overlap = M - shift;
        if (overlap > N) continue;
        let match = true;
        for (let i = 2; i < overlap - 1; i++) {
          if (prevLines[shift + i] !== lines[i]) { match = false; break; }
        }
        if (!match) continue;
        const lastSame = prevLines[M - 1] === lines[overlap - 1];
        let body = "";
        if (prevCursorOffBottom) body += `\x1b[${Math.min(M, visRows)};1H`;
        if (!lastSame) body += `\r\x1b[0m\x1b[2K${lines[overlap - 1]}`;
        if (N > overlap) body += "\r\n\x1b[0m" + lines.slice(overlap).join("\r\n\x1b[0m");
        if (!body) return { kind: "noop", out: "", bufLines: prevBufLines, cursorOffBottom: prevCursorOffBottom };
        const cur = resolveScreenCursor(lines, visRows, cols, cursor, true);
        return {
          kind: "append",
          out: "\x1b[?25l\x1b[?7l" + body + cur.seq,
          bufLines: Math.min(visRows + TERM_SCROLLBACK, prevBufLines + (N - overlap)),
          cursorOffBottom: cur.offBottom,
        };
      }
    }
    // 4. Fallback: full reset + write into scrollback buffer (still renders only `visRows` DOM rows).
    const cur = resolveScreenCursor(lines, visRows, cols, cursor, true);
    return {
      kind: "full",
      out: "\x1b[?25l\x1b[?7l\x1b[0m" + lines.join("\r\n\x1b[0m") + cur.seq,
      bufLines: Math.min(visRows + TERM_SCROLLBACK, N),
      cursorOffBottom: cur.offBottom,
    };
  }

  function drawScreen(f, restore = null) {
    if (!term) {
      if (typeof window !== "undefined" && !window.Terminal) {
        preXtermScreenFrame = { f, restore };
        ensureXterm().then(() => {
          if (view === "pane" && curMode() === "screen") {
            ensureTerm();
            if (term && preXtermScreenFrame) {
              const pf = preXtermScreenFrame;
              preXtermScreenFrame = null;
              drawScreen(pf.f, pf.restore);
            }
          }
        }).catch(() => {});
      }
      return;
    }
    if (!screenFresh && (screenSelecting || term.hasSelection?.())) {
      pendingScreen = f;
      return;
    }
    // Coalesce bursty frames while xterm is still flushing an in-flight write.
    if (screenWriting && !restore) {
      screenQueuedFrame = f;
      return;
    }
    const el = $("#screen");
    const stick = restore ? !!restore.atBottom : (screenFresh || screenNearBottom());
    const raw = (f.text || "").replace(/\r\n/g, "\n").replace(/\r/g, "");
    const lines = raw ? raw.split("\n") : [""];
    if (!stick && prevScreenLines) {
      const check = Math.min(6, prevScreenLines.length);
      const sameHead = lines.length >= prevScreenLines.length &&
        prevScreenLines.slice(0, check).every((l, i) => lines[i] === l);
      if (!sameHead) {
        pendingScreen = f;
        $("#jump").hidden = false;
        return;
      }
    }
    pendingScreen = null;
    const savedLine = restore && !restore.atBottom && typeof restore.termLine === "number"
      ? restore.termLine
      : (term.buffer?.active?.viewportY ?? 0);
    const cols = f.cols || size.cols || 120;
    const paneRows = f.rows || size.rows || 40;
    const dimChanged = cols !== size.cols || paneRows !== size.rows;
    if (dimChanged) size = { cols, rows: paneRows };
    const prevFs = term.options.fontSize;
    if (dimChanged) fitTerm();
    const visRows = desiredTermRows(el, paneRows, term.options.fontSize !== prevFs);
    const needResize = cols !== term.cols || visRows !== term.rows;
    const delta = (!prevScreenLines || needResize)
      ? computeScreenDelta(null, lines, visRows, cols, f.cursor, false, screenBufLines)
      : computeScreenDelta(prevScreenLines, lines, visRows, cols, f.cursor, screenCursorOffBottom, screenBufLines);

    if (delta.kind === "full") {
      if (prevScreenLines || needResize) term.reset();
      if (needResize) term.resize(cols, visRows);
    }

    prevScreenLines = lines;
    screenFresh = false;
    screenBufLines = delta.bufLines;
    screenCursorOffBottom = !!delta.cursorOffBottom;

    const applyScroll = () => {
      updateTermFrameWraps(term, f.soft_wraps, delta.bufLines - lines.length);
      const buf = term?.buffer?.active;
      if (stick) {
        if (buf && buf.viewportY !== buf.baseY) term.scrollToBottom?.();
        hideJump();
      } else {
        if (buf && buf.viewportY !== savedLine) term.scrollToLine?.(savedLine);
        if (screenNearBottom()) hideJump(); else $("#jump").hidden = false;
      }
    };

    if (delta.kind === "noop" || !delta.out) {
      applyScroll();
      return;
    }

    const seq = screenSeq;
    screenWriting = true;
    termFrameWraps.delete(term);
    term.write(delta.out, () => {
      if (seq !== screenSeq) return;
      screenWriting = false;
      applyScroll();
      syncScreenOverflowX(el);
      if (screenQueuedFrame) {
        const nextF = screenQueuedFrame;
        screenQueuedFrame = null;
        if (typeof requestAnimationFrame === "function") {
          if (screenScrollRAF && typeof cancelAnimationFrame === "function") cancelAnimationFrame(screenScrollRAF);
          screenScrollRAF = requestAnimationFrame(() => {
            screenScrollRAF = 0;
            if (seq === screenSeq && curMode() === "screen") drawScreen(nextF);
          });
        } else {
          drawScreen(nextF);
        }
      }
    });
  }
  function cleanLog(text) {
    return text.split("\n").map((l) => l.replace(/\s+$/, ""))
      .map((l) => (/^\s*[─━═\-]{16,}\s*$/.test(l) ? "────────────────" : l))
      .join("\n").replace(/\n{3,}/g, "\n\n").trim() + "\n";
  }
  function drawLog(text, restore = null) {
    const el = $("#log");
    const atBottom = restore ? !!restore.atBottom : (el.scrollHeight - el.scrollTop - el.clientHeight < 40);
    el.textContent = cleanLog(text);
    if (restore && !restore.atBottom) {
      restoreSimpleScroll(el, restore);
      if (el.scrollHeight - el.scrollTop - el.clientHeight < 40) hideJump(); else $("#jump").hidden = false;
      return;
    }
    if (atBottom) { el.scrollTop = el.scrollHeight; hideJump(); } else $("#jump").hidden = false;
  }
  $("#screen").addEventListener("scroll", () => {
    syncScreenOverflowX($("#screen"));
    if (curMode() !== "screen" || term?.buffer?.active) return;
    handleScreenScrollChange();
  }, { passive: true });
  $("#log").addEventListener("scroll", () => {
    if (curMode() !== "log") return;
    const el = $("#log");
    if (el.scrollHeight - el.scrollTop - el.clientHeight < 40) hideJump(); else $("#jump").hidden = false;
  }, { passive: true });
  $("#jump").addEventListener("click", () => {
    if (curMode() === "screen") {
      if (term?.scrollToBottom) term.scrollToBottom();
      else { const el = $("#screen"); el.scrollTop = el.scrollHeight; }
      hideJump();
      if (pendingScreen) { const p = pendingScreen; pendingScreen = null; drawScreen(p); }
    } else {
      const el = $("#log");
      el.scrollTop = el.scrollHeight;
      hideJump();
    }
  });

