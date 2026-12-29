  // The same queue as Calico, plus a Codex pane's first open call. A terminal
  // dialog takes precedence just as it does above the pane's composer.
  function globalPendingItems() {
    const blocked = todoAskPanes();
    const items = activeTodo().map((p) => {
      const a = p.ask, pane = p.pane_id, v = pane && find(pane);
      const kind = pendingKindOf(p);
      const call = a?.call && { ...a.call, note: askQueueNote(a.call.note) };
      const entry = kind === "opt" && findChatEntryById(p.id);
      const history = entry && allKnownEntries(), re = entry?.re;
      const approval = kind === "ask" ? call || a?.choices?.some((c) => c.act)
        : entry && hasExternalApprovalContext(entry, history);
      const type = approval ? "approve" : kind === "check" ? "check" : "answer";
      // Only "你" identifies the user's own entry. Another quote outside
      // loaded history may carry an approval, even if this entry does not.
      const unresolved = re?.entry && re.who !== "你" && !history.some((e) => e.id === re.entry);
      return { p, v, pane, kind, type, call, needsConfirm: !!(approval || unresolved) };
    });
    for (const v of state.agents || []) {
      const pane = v.pane_id;
      if (!pane || !v.questions?.length || blocked.has(pane) || pane === current && liveDialogShown()) continue;
      const g = paneQuestionGroup(v, true);
      items.push({ v, pane, g, kind: "questions", type: "answer" });
    }
    return items;
  }

  // Include the displayed options and the run as well as the showing. Replacing
  // a request never expands its successor under a finger or reuses an old form.
  function globalPendingKey({ p, v, pane, g, kind, type, call, needsConfirm }) {
    const a = p?.ask;
    return JSON.stringify([kind, type, needsConfirm, pane, v?.hub, v?.machine, v?.binding, v?.sid, v?.session, p?.id,
      a ? [a.key || a.id, askShowing(a), a.question, a.choices, a.freeform, a.in_session, a.sign_in, call] :
      g ? [g.key, g.group.map((q) => [q.index, q.title, q.options, q.details, q.secret])] : [p?.summary, p?.options]]);
  }

  function canAnswerGlobal({ p, v, g, kind }) {
    if (v?.stale) return false;
    const currentInteraction = (it) => !it?.state && (!it?.sid || it.sid === v.sid) && (!it?.binding || it.binding === v.binding);
    if (kind === "questions") return !!(g?.call && (g.it || v.binding) && g.group.every((q) =>
      currentInteraction(q.interaction) && (q.interaction?.id || "") === g.it));
    if (kind === "ask") {
      const a = p.ask;
      return !!(actsOf(v).approve && (a?.key || a?.id) && currentInteraction(a.interaction)
        && !a.sign_in && !a.in_session && (a.call || a.question || a.choices?.length));
    }
    const e = findChatEntryById(p.id);
    return !!(e && e.role === "calico" && !e.switch_options?.length && !busyReplyOpts.has(p.id)
      && (kind === "check" || p.options?.length && JSON.stringify(p.options) === JSON.stringify(e.options)));
  }

  // The first option leads just as in the chat. Split only a trailing note
  // for display; the pick still carries the complete, untouched label.
  function globalPendingChoice(opt, index, needsConfirm, can) {
    const label = index ? opt : opt.replace(/\s*[（(]\s*(?:推荐|recommended)\s*[）)]$/i, "") || opt;
    const parts = label.match(/^(.+?)(?:\s*（([^()（）]+)）|\s+\(([^()（）]+)\))$/);
    const copy = parts ? `<b>${esc(parts[1])}</b><small>${esc(parts[2] || parts[3])}</small>` : `<b>${esc(label)}</b>`;
    const badge = index ? "" : `<span class="gp-rec">${esc(tx("common.recommended", "推荐"))}</span>`;
    return `<button type="button" class="gp-choice${needsConfirm ? "" : " reply-opt"}" data-opt="${esc(opt)}"${needsConfirm ? ' aria-pressed="false"' : ""}${can ? "" : " disabled"}><span>${copy}</span>${badge}</button>`;
  }

  function globalPendingContent(item) {
    const { p, v, pane, kind, needsConfirm } = item, can = canAnswerGlobal(item);
    const confirm = needsConfirm && can ? `<button type="button" class="gp-confirm${kind === "opt" ? " reply-opt" : ""}" disabled>${esc(tx("gp.send", "确认提交"))}</button>` : "";
    const fallback = `<small>${esc(tx("gp.inSession", "请前往原会话处理"))}</small>`;
    if (kind === "questions") {
      return can ? '<div class="q-card"></div>' : `<div>${esc(v.questions[0].title)}</div>${fallback}`;
    }
    if (kind === "ask") {
      const a = p.ask;
      if (!a) return fallback;
      const { q, blocks } = readDialog(a.question, item.call);
      const text = `<div>${esc(q)}</div><div class="ctx">${askBodyHTML(blocks)}</div>`;
      if (!can) return text + fallback;
      const sending = (askSending.get(`${pane}|${askShowing(a) || a.id || ""}`) || 0) > Date.now();
      const options = askOptsHTML(a, { off: sending }) + confirm;
      if (a.freeform !== true) return text + options;
      const ph = a.call ? tx("calico.askRefusePlaceholder", "不同意？写下理由，它会按你说的继续…") : tx("calico.askAnswerPlaceholder", "输入你的回答…");
      const dis = sending ? " disabled" : "";
      return text + options + `<div class="gp-write"><input class="q-other" autocomplete="off" placeholder="${esc(ph)}" aria-label="${esc(ph)}"${dis}><button type="button" class="pq-opt" data-gp-send${dis}>${esc(tx("calico.askSend", "发送"))}</button></div>`;
    }
    // The Hub supplies a short plain summary. The report can be many pages
    // long, so keep it below the choices and convert it only on expansion.
    const entry = findChatEntryById(p.id);
    const text = entry?.text?.trimEnd() || "";
    const line = text.slice(text.lastIndexOf("\n") + 1);
    const last = kind === "opt" && line.length <= 160 && stripThreadMarkdownLine(line);
    const summary = (p.summary || "").split(/\n|```|~~~/, 1)[0].trim();
    // Only framed rows and table dividers are markup. Keep pipes in
    // alternatives and shell commands intact.
    const table = /^\|.+\|$|^\|?\s*:?-+:?(?:\s*\|\s*:?-+:?)+\s*\|?$/.test(summary);
    const title = (kind === "opt" && (p.topic || entry?.topic)?.trim()) || (last && /[?？]$/.test(last) && last)
      || (!table && stripThreadMarkdownLine(summary)) || p.topic?.trim()
        || (kind === "check" ? tx("gp.waitCheck", "有一项等你确认") : tx("gp.waitAnswer", "有个问题等你回复"));
    const prompt = `<div class="gp-prompt">${esc(title)}</div>`;
    const more = text && (text !== title || text.length > 60)
      ? `<details class="gp-context"><summary>${esc(tx("gp.context", "查看上下文"))}</summary><div></div></details>` : "";
    if (kind === "check") return prompt + more + (can
      ? `<button type="button" class="pq-opt" data-gp-check>${esc(tx("calico.markHandled", "标为已处理"))}</button>` : fallback);
    const options = (p.options || []).map((o, i) => globalPendingChoice(o, i, needsConfirm, can)).join("");
    const hint = can && !needsConfirm ? `<small class="gp-hint">${esc(tx("gp.hint", "点击选项即发送答复"))}</small>` : "";
    return prompt + hint + `<div class="gp-choices reply-opts" data-entry="${esc(p.id)}">${options}${more}${can ? confirm : fallback}</div>`;
  }

  function globalPendingRow(item, key, expanded) {
    const { type, p, pane, v } = item;
    const who = v ? title(v) : pane ? p.name || pane : identityDisplayName();
    const where = v ? machineName(v.machine) : pane !== who && pane;
    const label = type === "approve" ? tx("gp.approve", "审批") : type === "answer" ? tx("gp.answer", "问答") : tx("gp.check", "确认");
    const topic = p?.topic || v?.topic;
    const subject = [who, topic !== who && (!expanded || item.kind !== "opt") && topic, where].filter(Boolean).join(" · ");
    const meta = [label, p?.at && formatCalendarTimeCompact(p.at)].filter(Boolean).join(" · ");
    const arrow = expanded ? "" : '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>';
    const details = expanded ? `<div class="pq-row-body is-full">${globalPendingContent(item)}</div>` : "";
    const html = `<section class="gp-row"><button type="button" class="gp-toggle" aria-expanded="${expanded}">
      <span class="gp-icon">${v ? glyph(v) : pane ? "?" : calicoGlyphHTML()}</span>
      <strong>${esc(subject)}</strong><small>${esc(meta)}</small>${arrow}
    </button>${details}</section>`;
    return { key, sig: html, html };
  }

  let globalPendingOpen = null;
  const globalAskDrafts = new Map();
  // A move above the row, or a change in the height of the bottom-anchored
  // sheet, could put another choice under the user's finger. Keep the draft
  // but require a fresh expansion before any such row can take an answer.
  function globalPendingExpansion(open, prev, keys) {
    if (open === null) return keys[0] || "";
    const index = keys.indexOf(open);
    if (index < 0 || prev?.length !== keys.length) return "";
    for (let i = 0; i <= index; i++) if (keys[i] !== prev[i].key) return "";
    return open;
  }
  function resetGlobalPending() {
    const dlg = $("#global-pending");
    if (dlg?.open) dlg.close?.();
    globalAskDrafts.clear();
    resetPaneQuestions();
  }
  function syncGlobalPending() {
    const btn = $("#gp-button"), dlg = $("#global-pending");
    if (!btn || !dlg || SIDE_PAGE || typeof SPLIT_PAGE !== "undefined" && SPLIT_PAGE) return;
    const items = globalPendingItems(), n = items.length;
    const approvals = items.filter((i) => i.type === "approve").length;
    const checks = items.filter((i) => i.type === "check").length, questions = n - approvals - checks;
    const name = tx("gp.title", "待处理");
    const summary = !n ? tx("gp.nap", "都处理好啦") : n > 1 ? tx("gp.wait", "{n} 件事等你处理", { n })
      : approvals ? tx("gp.waitApprove", "有一项等你审批") : checks ? tx("gp.waitCheck", "有一项等你确认")
      : tx("gp.waitAnswer", "有个问题等你回复");
    const counts = [approvals && tx("gp.approvals", "{n} 项审批", { n: approvals }), questions && tx("gp.questions", "{n} 个问题", { n: questions }),
      checks && tx("gp.checks", "{n} 项确认", { n: checks })].filter(Boolean).join(" · ");
    btn.hidden = false;
    btn.classList.toggle("has-items", n > 0);
    setText($("#gp-summary"), summary);
    const rail = $("#gp-rail");
    rail.hidden = false;
    rail.classList.toggle("has-items", n > 0);
    rail.title = btn.title = [name, counts || summary].join(" · ");
    rail.setAttribute("aria-label", rail.title);
    setText($("#gp-badge"), n ? String(n) : "");
    if (!dlg.open && !globalAskDrafts.size) return;
    const keys = items.map(globalPendingKey);
    for (const key of globalAskDrafts.keys()) if (!keys.includes(key)) globalAskDrafts.delete(key);
    if (!dlg.open) return;
    setText($("#gp-total"), n ? String(n) : "");
    $("#gp-empty").hidden = !!n;
    const list = $("#gp-list");
    globalPendingOpen = globalPendingExpansion(globalPendingOpen, list._kItems, keys);
    patchKeyedList(list, items.map((item, i) => globalPendingRow(item, keys[i], keys[i] === globalPendingOpen)));
    const index = keys.indexOf(globalPendingOpen);
    $("#gp-source").hidden = index < 0;
    if (index < 0) return;
    const row = list.children[index], item = items[index];
    const box = row.querySelector(".q-card");
    if (box) renderPaneQuestions(item.v, box);
    const input = row.querySelector(".gp-write input");
    if (input && !input.value) input.value = globalAskDrafts.get(globalPendingOpen) || "";
  }

  function openGlobalSource({ p, pane, v }) {
    if (narrow()) document.body.classList.add("show-main");
    if (!pane) return jumpToEntry(p.id);
    const hash = "#/p/" + encodeURIComponent(pane);
    if (typeof splitFocusSession === "function" && splitFocusSession(hash)) return;
    if (v && isCalicoOwned(v) && v.name !== ROUTER) return openWorkerFromAnywhere({ worker: v.name, paneId: pane });
    if (v?.name === ROUTER && !routerDialogInChat(pane)) return openDetailScreenPeek(pane);
    if (location.hash !== hash) location.hash = hash;
  }

  // Approval picks live only on this rendering of this request. Replacing a
  // row or closing the sheet clears the choice along with the buttons.
  function globalPendingPick(row, button, item) {
    if (!item.needsConfirm || button.matches("[data-gp-send]")) return button;
    const selected = row.querySelector('[aria-pressed="true"]');
    if (button.matches(".gp-confirm")) return selected;
    selected?.setAttribute("aria-pressed", "false");
    button.setAttribute("aria-pressed", "true");
    row.querySelector(".gp-confirm").disabled = false;
    return null;
  }

  function bindGlobalPending() {
    const dlg = $("#global-pending");
    if (!dlg) return;
    // Opening or resizing the sheet can move a one-click answer directly
    // under the finger making the second tap of a double tap.
    let opener;
    const rememberTap = (e) => { opener = e.detail && { x: e.clientX, y: e.clientY, at: e.timeStamp }; };
    const open = (e) => {
      rememberTap(e);
      globalPendingOpen = null;
      setText($("#gp-status"), "");
      dlg.showModal();
      syncGlobalPending();
      $("#gp-body").scrollTop = 0;
    };
    $("#gp-button").addEventListener("click", open);
    $("#gp-rail").addEventListener("click", open);
    $("#gp-source").addEventListener("click", () => {
      const item = globalPendingItems().find((i) => globalPendingKey(i) === globalPendingOpen);
      if (!item) return syncGlobalPending();
      dlg.close();
      openGlobalSource(item);
    });
    $("#gp-close").addEventListener("click", () => dlg.close());
    dlg.addEventListener("keydown", (e) => e.stopPropagation());
    dlg.addEventListener("click", (e) => { if (e.target === dlg) dlg.close(); });
    const list = $("#gp-list");
    dlg.addEventListener("close", () => { if (!dlg.open) patchKeyedList(list, []); });
    list.addEventListener("toggle", (e) => {
      const details = e.target;
      if (!details.open || !details.matches(".gp-context") || !list.contains(details)) return;
      const item = globalPendingItems().find((i) => globalPendingKey(i) === details.closest(".gp-row")._sideKey);
      if (item) details.lastElementChild.textContent = markdownToChatPlainText(findChatEntryById(item.p.id)?.text || item.p.summary);
    }, true);
    list.addEventListener("input", (e) => {
      const el = e.target, box = el.closest(".q-card");
      if (!box) { globalAskDrafts.set(globalPendingOpen, el.value); return; }
      const g = globalPendingItems().find((item) => globalPendingKey(item) === globalPendingOpen)?.g;
      if (g && g.key === box._key) writePaneQuestion(g, +el.dataset.q, el.value, box);
    });
    list.addEventListener("click", async (e) => {
      const row = e.target.closest(".gp-row"), b = e.target.closest("button");
      if (!row || b?.disabled || !dlg.open) return;
      if (e.target.closest('.gp-context summary, .gp-toggle, [data-ask-full], [data-q-opt="-1"]')) rememberTap(e);
      else if (opener && e.detail && e.timeStamp - opener.at < 300 && Math.hypot(e.clientX - opener.x, e.clientY - opener.y) <= 16) return;
      if (!b) return;
      const key = row._sideKey;
      const item = globalPendingItems().find((i) => globalPendingKey(i) === key);
      const status = $("#gp-status");
      setText(status, "");
      if (!item) { syncGlobalPending(); setText(status, askAnswerError({ code: "ask_changed" })); return; }
      if (b.matches(".gp-toggle")) {
        globalPendingOpen = globalPendingOpen === key ? "" : key;
        syncGlobalPending();
        $("#gp-body").scrollTop = 0;
        return;
      }
      if (globalPendingOpen !== key) return;
      if (b.matches("[data-ask-full]")) { row.querySelector(".pq-row-body").classList.toggle("is-full"); return; }
      if (!canAnswerGlobal(item)) { syncGlobalPending(); return; }
      const pick = globalPendingPick(row, b, item);
      if (!pick) return;
      const { g, p, pane, kind } = item;
      if (g) {
        const box = b.closest(".q-card");
        if (box?._key !== g.key) return;
        if (b.matches("[data-q-opt]")) pickPaneQuestion(g, +b.dataset.q, +b.dataset.qOpt, box);
        if (b.matches("[data-q-submit], [data-q-instant]")) submitPaneQuestions(g);
      } else if (kind === "ask") {
        const text = b.matches("[data-gp-send]") ? row.querySelector(".gp-write input").value.trim() : "";
        const r = await answerPendingAsk(pane, pick.dataset.choice ?? null, pick.dataset.k || "", p.ask.key || p.ask.id, askShowing(p.ask), text);
        if (r?.ok) globalAskDrafts.delete(key);
        if (r?.error) setText(status, r.error);
      } else if (b.matches("[data-gp-check]")) {
        await dismissPending(p.id);
      } else if (b.matches(".reply-opt")) {
        if (!p.options.includes(pick.dataset.opt)) return;
        b.dataset.opt = pick.dataset.opt;
        try { await handleQuickOptionClick(e, { fromQueue: true }); }
        catch (err) { setText(status, err.message); }
        syncGlobalPending();
      }
    });
  }
  bindGlobalPending();
