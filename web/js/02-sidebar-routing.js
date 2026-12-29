  // ───────────────────────────── sidebar
  function formatSidebarTodo(todo) {
    if (!todo || typeof todo !== "object") return null;
    const total = Number(todo.total) || 0;
    if (total <= 0) return null;
    const done = Math.max(0, Math.min(total, Number(todo.done) || 0));
    const rawStep = Number(todo.step);
    const step = Number.isFinite(rawStep) && rawStep > 0 ? Math.min(total, rawStep) : done;
    const ratio = step > 0
      ? tx("worker.todoStepRatio", "第{step}/{total}步", { step, total })
      : tx("worker.todoSteps", "{done}/{total} 步", { done, total });
    const cur = String(todo.current || "").trim() || (done >= total ? tx("worker.todoAllDone", "全部步骤已完成") : "");
    const text = cur ? `${ratio} · ${cur}` : ratio;
    const html = cur ? `<span class="sub-todo-ratio">${esc(ratio)}</span> · ${esc(cur)}` : `<span class="sub-todo-ratio">${esc(ratio)}</span>`;
    return { text, html };
  }
  // How the last turn of a personal Claude Code session here, at rest since, left things (the Hub's wrap,
  // session_wrap.go): its recap's first sentence; asks while its box says the work waits on me.
  function wrapLine(v, herd) {
    const w = !v.hub && (herd === "unread" || herd === "read-done") ? v.wrap : null;
    if (!w?.recap) return null;
    return { text: /^[\s\S]*?(?:[。！？\n]|[.!?](?=\s|$)|$)/.exec(w.recap)[0].trim(), full: w.recap, asks: !!w.blocked };
  }
  function itemSpec(v, workerThreadMap = null, allEntries = null, opts = null) {
    const isRealAgent = v.is_agent && v.name !== ROUTER;
    const supW = isRealAgent ? findWorkerForAgent(v) : null;
    const effKind = isRealAgent
      ? ((supW?.kind && !KIND_LABEL[supW.kind] && supW.kind !== v.kind) ? supW.kind : (v.kind || supW?.kind || ""))
      : (v.kind || "");
    const where = (state.machines || []).length > 1 ? machineName(v.machine) + " · " : "";
    const engBadge = isRealAgent
      ? renderEngineModelBadge({
        kind: effKind,
        run: resolveWorkerRunTuple(v, supW, null),
        machine: v.machine ?? supW?.machine ?? "",
        omitIcon: true,
        className: "eng-meta-sm",
      })
      : { html: "", text: "", tip: "", engineName: "" };
    // An agent's second line falls back to its model and effort, else its engine; machine and path only in the hover.
    const locTail = `${where}${tilde(v.cwd)}`;
    const sub = v.name === ROUTER ? tx("side.routerBlockedSub", "Calico 停在一个对话框上")
      : v.is_agent ? engBadge.text || engBadge.engineName || "" : where + tilde(v.cwd);
    const label = v.is_agent ? title(v) : v.workspace_label || base(tilde(v.cwd));
    const workerLbl = isRealAgent ? agentLabelOf(v) : "";
    const hasAlias = !!(workerLbl && v.name && workerLbl !== v.name);
    const entries = isRealAgent ? (allEntries || chatEntries()) : null;
    const linked = isRealAgent ? ((workerThreadMap || computeWorkerThreadMap(null, entries)).get(v.name) || null) : null;
    const effStatus = effectiveAgentStatus(v);
    const isTerminalErr = effStatus === "error";
    const isAutoRetrying = effStatus === "retrying";
    const lastErr = isTerminalErr ? effectiveAgentLastError(v, supW) : "";
    const retryCount = isTerminalErr ? effectiveAgentRetryCount(v, supW) : 0;
    const hasStBadge = isTerminalErr;
    const stop = stopKind(effStatus, v, supW);
    const stBadgeText = hasStBadge ? (stopKindLabel(stop) || STATUS_LABEL[effStatus] || effStatus) : "";
    const sum = isRealAgent ? agentTaskSummary(v, supW, linked, entries) : null;
    const sumText = sum && sum.short && !isRedundantWithLabel(sum.short, label) ? sum.short : "";
    const sumFull = sumText ? (sum.full || sumText) : "";
    const nameTip = hasAlias ? `${label} (${v.name})` : label;
    const nmTitle = sumFull ? `${nameTip} — ${sumFull}` : nameTip;
    const todoInfo = (isRealAgent && (effStatus === "working" || isAutoRetrying)) ? formatSidebarTodo(v.todo) : null;
    const tipMeta = isRealAgent ? [engBadge.tip, locTail].filter(Boolean).join(" · ") : sub;
    const herd = herdStateOf(v);
    const wrap = v.wrap ? wrapLine(v, herd) : null;
    // 下班喵: when it went, to the minute. 上班喵: an idle one's last send only ("38 分钟前"), never its creation, and
    // none while the Hub counts it down to 下班喵 (11a's dutyOf), whose clock takes its dot's place; work, a question
    // or news shows in its dot and line, never as its age or its round's time.
    const inRecent = !!(opts && opts.inRecent);
    const duty = dutyOf(v);
    const endMs = inRecent ? (toValidTs(supW?.ended_at) || toValidTs(v.updated) || liveCreatedMs(v)) : 0;
    const sentMs = !inRecent && !duty && herd === "read-done" ? toValidTs(v.sent_at) : 0;
    const timeText = endMs ? formatHHMM24(endMs) : sentMs ? ago(sentMs) : "";
    const timeTip = endMs ? fullTime(endMs) : sentMs ? tx("side.sentAgoTip", "上次发送 · {time}", { time: fullTime(sentMs) }) : "";
    const timeIso = endMs || sentMs ? new Date(endMs || sentMs).toISOString() : "";
    const baseCardTitle = tipMeta && tipMeta !== sumFull ? `${nmTitle} · ${tipMeta}` : nmTitle;
    const baseCardWithState = lastErr ? `${baseCardTitle} · ${stBadgeText}: ${lastErr}` : todoInfo ? `${baseCardTitle} · ${todoInfo.text}` : baseCardTitle;
    const cardTitle = timeTip ? `${baseCardWithState} · ${timeTip}` : baseCardWithState;
    const stopCls = stop ? ` is-${stop}` : "";
    const herdCls = herd ? ` is-${herd}${stopCls}` : "";
    let dotCls = isAutoRetrying ? "dot working" : `dot ${effStatus || ""}${stopCls}`;
    let statusTitle = isTerminalErr && lastErr
      ? `${stBadgeText}：${lastErr}`
      : (STATUS_LABEL[isAutoRetrying ? "working" : effStatus] || effStatus);
    let subHtml = null; // when set, the .sub line renders this rich inner HTML
    let subCls = sumText ? "sub item-sum" : "sub";
    let subText = sumText || sub;
    let subTitle = sumFull || (isRealAgent && !sumText ? tipMeta : "");
    if (isTerminalErr) {
      const errCue = stop ? tx("side.errQuotaSub", "可换个模型继续，或等额度重置") : retryCount > 0
        ? (retryCount === 1
          ? tx("side.errExhaustedSubOne", "已重试 1 次仍失败，点开查看")
          : tx("side.errExhaustedSub", "已重试 {n} 次仍失败，点开查看", { n: retryCount }))
        : tx("side.errInterruptedSub", "已中断，点开查看");
      subCls = "sub";
      subText = errCue;
      subHtml = `<span class="sub-danger">${esc(errCue)}</span>`;
      subTitle = lastErr || errCue;
    } else if (herd === "blocked") {
      statusTitle = blockedWorkerLabel(v, tx("side.herdBlockedCue", "等你确认"), supW);
      // The question its dialog asks, as the Hub queues it, else what it works on.
      const ask = todoAsks().asks.find((p) => p.pane_id === v.pane_id)?.ask;
      const question = cleanLabel(ask?.call ? readDialog("", ask.call).q : ask?.question || ask?.title || "");
      const rest = question || (sumText || sub).replace(/^等待确认[：:]\s*/, "");
      subHtml = `<span class="${stop === "quota" ? "sub-danger" : stop === "router" ? "sub-muted" : "sub-attn"}">${esc(statusTitle)}</span> · ${esc(rest)}`;
      subCls = "sub item-sum";
      if (question) subTitle = question;
    } else if (herd === "unread") {
      dotCls = "dot unread-done";
      statusTitle = tx("side.herdDoneUnreadTip", "刚完工未读");
      const cue = esc(tx("side.herdDoneUnreadCue", "刚完工"));
      subHtml = `<span class="sub-done-cue">${cue}</span> · ${esc(wrap?.text || sumText || sub)}`;
      subCls = "sub item-sum";
    } else if (herd === "read-done") {
      dotCls = "dot read-done";
      statusTitle = tx("side.herdReadDoneTip", "已完成 · 已读");
    } else if (todoInfo) {
      subHtml = todoInfo.html;
      subCls = "sub item-sum is-todo";
      subTitle = todoInfo.text;
    } else if (isRealAgent && !sumText && engBadge.html) {
      subHtml = engBadge.html;
    }
    if (wrap) { // this line alone says it: the dot, the status and what counts as waiting stay as they are
      if (wrap.asks) subHtml = `<span class="sub-attn">${esc(tx("wrap.blocked", "等你回答后才能继续"))}</span> · ${esc(wrap.text)}`;
      else if (herd === "read-done") subHtml = esc(wrap.text);
      subCls = "sub item-sum";
      subTitle = wrap.full;
    }
    const line2Html = subHtml != null
      ? `<div class="${subCls}"${subTitle ? ` title="${esc(subTitle)}"` : ""}>${subHtml}</div>`
      : subTitle
        ? `<div class="${subCls}" title="${esc(subTitle)}">${esc(subText)}</div>`
        : `<div class="${subCls}">${esc(subText)}</div>`;
    // Opens as the live worker it runs on evidence (findWorkerForAgent), never one it only shares a handle with.
    const isCalicoWorker = !!(supW && !supW.ended);
    // The Hub's background flag: tasks still run behind a finished reply. A quiet mark only; status and read state stay as they are.
    const background = isRealAgent && !!v.background;
    const itemCls = `item${sumText || isTerminalErr || todoInfo ? " has-sum" : ""}${timeText ? " has-time" : ""}${background ? " has-bg" : ""}${herdCls}`;
    const href = `#/p/${encodeURIComponent(v.pane_id)}`;
    const workerAttr = isCalicoWorker ? ` data-side-worker="${esc(supW.name)}"` : "";
    const paneAttr = v.pane_id ? ` data-pane-id="${esc(v.pane_id)}"` : "";
    const timeHtml = timeText ? `<time class="item-time"${sentMs ? " data-sent" : ""} datetime="${esc(timeIso)}" title="${esc(timeTip)}">${esc(timeText)}</time>` : "";
    const remindMode = isRealAgent ? sessRemindMode(v) : "";
    const bellHtml = remindMode ? remindBellHTML(v) : "";
    const bgHtml = background ? `<span class="item-bg" role="img" title="${esc(tx("side.bgRunTip", "仍有后台任务在运行"))}" aria-label="${esc(tx("side.bgRun", "后台运行"))}"></span>` : "";
    const nameInner = `<span class="nm" title="${esc(nmTitle)}">${esc(label)}</span>${bgHtml}${bellHtml}`
      + (hasStBadge ? `<span class="item-st-badge is-${esc(effStatus)}">${esc(stBadgeText)}</span>` : "") + timeHtml;
    const glyphHtml = isRealAgent ? engineGlyph(effKind) : glyph(v);
    const glyphTitle = isRealAgent ? (engBadge.engineName || "") : "";
    const card = `<a class="${itemCls}" href="${href}"${workerAttr}${paneAttr} title="${esc(cardTitle)}">
      <span class="glyph"${glyphTitle ? ` title="${esc(glyphTitle)}"` : ""}>${glyphHtml}</span>
      <span class="body"><div class="name">${nameInner}</div>${line2Html}</span>
      <span class="${dotCls}" title="${esc(statusTitle)}" aria-hidden="true"></span></a>`;
    // The Hub's countdown to 下班喵 on its own settled personal session takes the dot's place on the title line.
    // Whether this tab holds it follows the route (syncSideClock), so the signature leaves it out.
    const html = duty ? `<li class="duty-row">${card}${dutyButtonHTML(duty, label)}</li>` : `<li>${card}</li>`;
    return {
      key: "p:" + (v.pane_id || v.name || ""),
      sig: sentSig(duty ? `<li class="duty-row">${card}\x1f${v.away}\x1f${v.off_at}` : html),
      html,
      patch: {
        duty: !!duty,
        itemCls, href, cardTitle,
        sideWorker: isCalicoWorker ? supW.name : "",
        paneId: v.pane_id || "",
        isCalicoWorker, hasStBadge, stBadgeText, label, nmTitle, sub, sumText, sumFull,
        timeText, timeTip, timeIso, remindMode, background,
        subCls, subText, subTitle,
        status: effStatus || "", statusTitle,
        dotCls, subHtml, glyphHtml, glyphTitle,
        linked: null, thTip: "", thAria: "",
        canClose: false, closeWorkerName: "", closeWsId: "", closeTip: "", closeAria: "",
      },
    };
  }
  function itemHTML(v, workerThreadMap = null, allEntries = null) {
    return itemSpec(v, workerThreadMap, allEntries).html;
  }
  // A row's signature without its send time's words ("38 分钟前"): they age on 11a's clock (syncSideClock),
  // so a row, and a countdown's focus, never rebuilds for them.
  function sentSig(html) {
    return html.replace(/(<time class="item-time" data-sent[^>]*>)[^<]*/, "$1");
  }
  // Custom alias first, then hostname; identity/routing always use m.id/m.name.
  const machineDisplay = (m) => (String(m?.alias || "").trim()) || (m?.name || "") || "";
  // Federated machines carry "hub · name" in m.name; local machines prefer alias.
  const machineName = (id) => {
    const m = (state.machines || []).find((x) => x.id === (id || ""));
    if (!m) return id || tx("common.localMachine", "本机");
    return m.hub ? (m.name || id) : (machineDisplay(m) || m.name || id);
  };
  // Calico's own panes, never a personal session: the router and, on this Hub, a worker's (the Hub groups it, or it
  // runs one on evidence, liveWorkerOf), or an unmarked pane under the handle of a live worker on its machine
  // (workerHandleHere), which the Hub keeps out of personal lists too (personalRows) and which still opens as no
  // worker's. Never what the Hub marks personal (duty) or a linked Hub's pane, whatever handle it shares.
  const isCalicoOwned = (v) => v.name === ROUTER || (!v.hub && !v.duty && (!!v.worker_group || workerHandleHere(v) || !!liveWorkerOf(v)));
  // A personal session this Hub started that it has moved to 下班喵; linked Hubs keep their own grouping.
  const isOffDuty = (v) => !!v && !v.hub && v.duty === "off";

  function formatAutoNavSub(s) {
    const intSum = s?.integrations_summary || {};
    const plugSum = s?.plugins_summary || null;
    const intErr = Math.max(0, Number(intSum.error) || 0) + Math.max(0, Number(plugSum?.error) || 0);
    const queuedCount = Math.max(0, Number(s?.queued) || 0);
    const okCount = Math.max(0, Number(intSum.connected) || 0) + Math.max(0, Number(plugSum?.running) || 0);
    const timersCount = typeof s?.timers_count === "number"
      ? Math.max(0, s.timers_count)
      : (s?.follow?.next ? 1 : 0);
    if (intErr > 0) {
      const text = tx("side.autoErrOnly", "{err} 接入异常", { err: intErr });
      const title = queuedCount > 0
        ? tx("side.autoErrQueuedTip", "{err} 个外部接入异常 · {n} 条消息排队中，点开检查", { err: intErr, n: queuedCount })
        : tx("side.autoErrTip", "{err} 个外部接入异常，点开检查接入状态", { err: intErr });
      return { text, err: true, title };
    }
    const tipParts = [];
    if (okCount > 0) tipParts.push(tx("side.autoTipConnected", "已连通 {n} 项", { n: okCount }));
    if (timersCount > 0) tipParts.push(tx("side.autoTipTimers", "{n} 个定时", { n: timersCount }));
    const summaryTip = tipParts.join(" · ");
    if (queuedCount > 0) {
      const title = summaryTip
        ? tx("side.autoQueuedTipSub", "自动化 · {n} 条消息排队中 · {sub}", { n: queuedCount, sub: summaryTip })
        : tx("side.autoQueuedTip", "自动化 · {n} 条消息排队中", { n: queuedCount });
      return { text: tx("side.autoQueued", "排队 {n}", { n: queuedCount }), err: false, queued: true, title };
    }
    const idleDetail = summaryTip || tx("side.autoTipIdle", "管理记忆、定时与接入");
    return { text: "", err: false, title: tx("side.autoTip", "自动化 · {text}", { text: idleDetail }) };
  }

  const RECENT_PLAN_A_N = 3;
  // "" for shells/router; else error|blocked|running|unread|read-done.
  // Auto-retrying workers stay calm ("running") in the sidebar until retries
  // exhaust and escalate into terminal "error".
  function herdStateOf(v) {
    if (!v || !v.is_agent || v.name === ROUTER) return "";
    const st = effectiveAgentStatus(v);
    if (st === "error") return "error";
    if (st === "blocked") return "blocked";
    if (st === "done") return "unread";
    if (st === "idle" || st === "gone") return "read-done";
    return "running";
  }

  let sideRenderedOnce = false;
  let _lastAppBadgeCount = -1;
  // The tab title and the installed app's badge count what Calico's main chat holds for you: its unread rows (past the
  // read cursor, not read out of order: the Hub's reading) and its to-do queue, a row in both once. The file reader
  // keeps its own title.
  function syncDocTitleAndBadge() {
    const todo = activeTodo(), unread = computeUnreadInfo().ids;
    let needYou = todo.length;
    if (unread.length) {
      const queued = new Set(todo.map((p) => p.id));
      for (const id of unread) if (!queued.has(id) && !isTopicEntryRead(id)) needYou++;
    }
    const baseDocTitle = tx("app.title", "Calico");
    const wantDocTitle = needYou > 0 ? `(${needYou}) ${baseDocTitle}` : baseDocTitle;
    if (view !== "file" && document.title !== wantDocTitle) document.title = wantDocTitle;
    if (needYou !== _lastAppBadgeCount) {
      _lastAppBadgeCount = needYou;
      try {
        if (needYou > 0 && typeof navigator.setAppBadge === "function") {
          Promise.resolve(navigator.setAppBadge(needYou)).catch(() => {});
        } else if (needYou === 0 && typeof navigator.clearAppBadge === "function") {
          Promise.resolve(navigator.clearAppBadge()).catch(() => {});
        }
      } catch {}
    }
  }
  function syncNavPendingBadge(allEntries = null) {
    if (typeof syncGlobalPending === "function") syncGlobalPending();
    const totalPending = unifiedPendingCount();
    const bCount = todoAskPanes().size;
    syncDocTitleAndBadge();
    if (typeof syncNotebookPendingIndicators === "function") syncNotebookPendingIndicators(totalPending, bCount);
    const unreadCount = totalPending === 0 && view !== "calico" ? computeUnreadInfo(allEntries || chatEntries()).count : 0;
    const np = $("#nav-pending");
    if (!np) return;
    if (totalPending > 0) {
      np.hidden = false;
      np.classList.add("attn");
      np.classList.remove("unread");
      setText(np, totalPending > 99 ? "99+" : String(totalPending));
      const lbl = tx("side.pendingCount", "{n} 条待拍板", { n: totalPending });
      if (np.title !== lbl) { np.title = lbl; np.setAttribute("aria-label", lbl); }
    } else if (unreadCount > 0) {
      np.hidden = false;
      np.classList.remove("attn");
      np.classList.add("unread");
      setText(np, unreadCount > 99 ? "99+" : String(unreadCount));
      const lbl = tx("side.unreadCount", "{n} 条未读", { n: unreadCount });
      if (np.title !== lbl) { np.title = lbl; np.setAttribute("aria-label", lbl); }
    } else {
      np.hidden = true;
      np.classList.add("attn");
      np.classList.remove("unread");
      setText(np, "");
      if (np.title !== "") { np.title = ""; np.removeAttribute("aria-label"); }
    }
    const railCalicoDot = $("#rail-calico-dot");
    if (railCalicoDot) railCalicoDot.hidden = !(totalPending > 0 || unreadCount > 0);
  }
  function syncNavAct(el, on) {
    if (!el) return;
    el.classList.toggle("active", on);
    if (on) el.setAttribute("aria-current", "page");
    else el.removeAttribute("aria-current");
  }
  // Toggle active classes + unread badge in place without rebuilding list DOM.
  function syncSideActive(opts = {}) {
    syncNavAct($("#nav-calico"), view === "calico");
    syncNavAct($("#nav-auto"), view === "auto");
    // A project page with its row in the shown project tree (07f) is highlighted there instead.
    syncNavAct($("#nav-projects"), view === "projects" && !(typeof projSideHere === "function" && projSideHere()));
    syncNavAct($("#nav-devices"), view === "devices");
    syncNavAct($("#nav-prefs"), view === "prefs");
    syncNavAct($("#rail-calico"), view === "calico");
    syncNavAct($("#rail-auto"), view === "auto");
    syncNavAct($("#rail-projects"), view === "projects");
    syncNavAct($("#rail-devices"), view === "devices");
    syncNavAct($("#rail-prefs"), view === "prefs");
    const wantHref = view === "pane" && current
      ? "#/p/" + encodeURIComponent(current)
      : view === "ext" && extCur
        ? (extCur.startsWith("h:") ? "#/h/" + encodeURIComponent(extCur.slice(2)) : "#/x/" + encodeURIComponent(extCur))
        : "";
    const wantWorker = activeWorkerKey && view !== "pane" && view !== "ext" ? activeWorkerKey : "";
    let foundTarget = !wantHref;
    const sideEl = $(".side");
    if (sideEl && typeof sideEl.querySelectorAll === "function") {
      sideEl.querySelectorAll("a.item.active, a.worker-link.active").forEach((a) => {
        const matchHref = !!(wantHref && a.getAttribute("href") === wantHref);
        const matchWorker = !!(wantWorker && (a.dataset.sideWorker === wantWorker || a.dataset.paneId === wantWorker || a.dataset.openWorker === wantWorker));
        if (!matchHref && !matchWorker) a.classList.remove("active");
        else if (matchHref) foundTarget = true;
      });
      // Every row of it: while searching, a match in the results stands in for its hidden 上班喵 row.
      if (wantHref) {
        sideEl.querySelectorAll(`:is(a.item, a.worker-link)[href="${CSS.escape(wantHref)}"]`).forEach((a) => {
          a.classList.add("active");
          foundTarget = true;
        });
      }
      if (wantWorker) {
        const escW = CSS.escape(wantWorker);
        sideEl.querySelectorAll(`a.item[data-side-worker="${escW}"], a.item[data-pane-id="${escW}"], a.worker-link[data-open-worker="${escW}"]`).forEach((a) => {
          a.classList.add("active");
        });
      }
      sideEl.querySelectorAll(".sr-agent").forEach((b) => {
        const match = !!(
          (wantWorker && (b.dataset.railWorker === wantWorker || b.dataset.railPane === wantWorker)) ||
          (wantHref && b.getAttribute("href") === wantHref)
        );
        b.classList.toggle("active", match);
      });
      const wantThread = view === "calico" && activeThreadRoot ? activeThreadRoot : "";
      sideEl.querySelectorAll(".item-th-btn.active").forEach((b) => {
        if (!wantThread || b.dataset.agentThread !== wantThread) {
          b.classList.remove("active");
          b.setAttribute("aria-expanded", "false");
        }
      });
      if (wantThread) {
        sideEl.querySelectorAll(`.item-th-btn[data-agent-thread="${CSS.escape(wantThread)}"]`).forEach((b) => {
          b.classList.add("active");
          b.setAttribute("aria-expanded", "true");
        });
      }
    }
    // The project tree's row follows the session this tab shows (07f), then a countdown's face does (11a).
    if (typeof projSideFollow === "function") projSideFollow();
    syncSideTopic();
    syncSideClock();
    if (!opts.skipBadge) syncNavPendingBadge(opts.allEntries || null);
    syncAnimPowerState();
    if (typeof syncSplitRow === "function") syncSplitRow();
    return foundTarget;
  }
  // ───────────────────────────── quick hub switcher
  let _hubSwitchSig = "", _hubSwitchPopTrigger = null, _hubSwitchPendingClose = null, _hubSwitchInFlight = null, _hubSwitchGen = 0;
  let _hubSwitchPopWired = false, _hubSwitchTriggersWired = false;

  function parseSafeHubUrl(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    let u;
    try { u = new URL(s); } catch { return ""; }
    if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.hostname || u.username || u.password) return "";
    const p = (u.pathname || "").replace(/\/+$/, "");
    return u.origin + (p && p !== "/" ? p : "");
  }
  function isLoopbackHostname(host) {
    const h = String(host || "").trim().toLowerCase().replace(/^\[|\]$/g, "");
    return !h || h === "localhost" || h === "::1" || h === "0.0.0.0" || h.endsWith(".localhost") || /^127(?:\.\d{1,3}){3}$/.test(h);
  }
  // This page's own Hub, under its path when a proxy serves it under one.
  function currentHubBaseUrl() {
    return parseSafeHubUrl(location.origin + String(location.pathname || "").replace(/\/index\.html$/, ""));
  }
  // The Hub this tab was switched from, which this one may know nothing of: it says so itself (?from_hub=&from_name=,
  // withFromHub), and the switcher offers it for as long as the tab lives. Anyone can write such a link, so it only
  // ever adds a row that shows its address: a bare http(s) one, nothing goes there by itself, and no token comes along.
  const RETURN_HUB_KEY = "calico.returnHub";
  function withFromHub(url) {
    const from = currentHubBaseUrl(), u = new URL(url);
    if (!from || from === parseSafeHubUrl(url)) return url;
    u.searchParams.set("from_hub", from);
    u.searchParams.set("from_name", currentHubDisplayName());
    return u.href;
  }
  function takeReturnHub() {
    const q = new URLSearchParams(location.search), url = q.get("from_hub"), name = q.get("from_name");
    dropParams("from_hub", "from_name");
    if (url) try { sessionStorage.setItem(RETURN_HUB_KEY, JSON.stringify({ url, name })); } catch {}
  }
  function returnHub() {
    let d = null;
    try { d = JSON.parse(sessionStorage.getItem(RETURN_HUB_KEY)); } catch {}
    const url = parseSafeHubUrl(d?.url);
    if (!url || url.length > 512 || /[?#]/.test(d.url) || url === currentHubBaseUrl() || hubs.some((h) => parseSafeHubUrl(h.url) === url)) return null;
    const name = [...String(d.name || "").replace(/[\x00-\x1f\x7f\u200b-\u200f\u202a-\u202e\u2066-\u2069]/g, "").trim()].slice(0, 30).join("");
    return { key: "__return__", name: name || new URL(url).host, url, token: "", isReturn: true };
  }
  function switchableHubs() {
    const back = returnHub();
    return back ? [back, ...hubs] : hubs;
  }
  function localHubMachine() {
    const ms = Array.isArray(localState?.machines) ? localState.machines : [];
    return ms.find((m) => m && m.local) || ms[0] || null;
  }
  function currentHubDisplayName() {
    const m = localHubMachine();
    return String(m?.alias || "").trim() || String(m?.name || "").trim() || String(location?.hostname || "").trim() || tx("common.localMachine", "本机");
  }
  function currentHubOnline() { return !offlineBootPending && !$("#conn")?.classList?.contains?.("off"); }
  function formatHubPwaShortName(alias) {
    const a = String(alias || "").replace(/[\x00-\x1f\x7f]/g, "").trim();
    if (!a || a.toLowerCase() === "calico") return "Calico";
    const low = a.toLowerCase();
    const full = (low.startsWith("calico · ") || low.startsWith("calico·") || low.startsWith("calico - ")) ? a : `Calico · ${a}`;
    const cs = Array.from(full);
    return cs.length <= 16 ? full : cs.slice(0, 15).join("").replace(/[ ·-]+$/, "") + "…";
  }
  function syncHubPwaMetaTitle() {
    const meta = document.querySelector?.('meta[name="apple-mobile-web-app-title"]');
    if (!meta) return;
    const next = formatHubPwaShortName(localHubMachine()?.alias || "");
    if (meta.getAttribute?.("content") !== next) meta.setAttribute?.("content", next);
  }
  function hubSwitchExtSVG() { return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M9.5 3.5h3v3M7 9l5.5-5.5M12.5 9.2v2.3a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1h2.3"/></svg>`; }
  function isHubSwitchPopOpen(pop = $("#hub-switch-pop")) { return isPopoverOpen(pop); }
  function setHubPopOpen(pop, open) {
    if (!pop) return;
    const fn = open ? "showPopover" : "hidePopover";
    if (hasNativePopover && typeof pop[fn] === "function") {
      try { if (open !== isPopoverOpen(pop)) pop[fn](); return; } catch {}
    }
    pop.classList?.toggle(":popover-open", open);
  }
  function syncHubSwitchTriggerAria(open) {
    for (const btn of [$("#hub-switch-btn"), $("#rail-hub-btn")]) btn?.setAttribute("aria-expanded", open && btn === _hubSwitchPopTrigger ? "true" : "false");
  }
  function closeHubSwitchPop({ restoreFocus = false } = {}) {
    const prev = _hubSwitchPopTrigger;
    _hubSwitchPendingClose = null;
    setHubPopOpen($("#hub-switch-pop"), false);
    _hubSwitchPopTrigger = null;
    syncHubSwitchTriggerAria(false);
    if (restoreFocus && prev?.isConnected) { try { prev.focus({ preventScroll: true }); } catch { try { prev.focus(); } catch {} } }
  }
  function renderHubSwitchPopBody() {
    const pop = $("#hub-switch-pop");
    if (!pop) return;
    const curName = currentHubDisplayName(), curOn = currentHubOnline();
    const list = switchableHubs(), curUrl = currentHubBaseUrl() || String(location?.host || "");
    const extSvg = hubSwitchExtSVG(), chkSvg = `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3.5 8.5 6.5 11.5 12.5 4.8"/></svg>`;
    const curRow = `<li class="hsp-item is-cur"><button type="button" class="hsp-row" data-hub-current="1" aria-current="true"><span class="dot ${curOn ? "online" : "offline"}" aria-hidden="true"></span><span class="hsp-meta"><span class="hsp-name-line"><span class="hsp-name">${esc(curName)}</span></span>${curUrl ? `<span class="hsp-url">${esc(curUrl)}</span>` : ""}</span><span class="hsp-chk" aria-hidden="true">${chkSvg}</span></button></li>`;
    const otherRows = list.map((h) => {
      const on = !!remote.get(h.key)?.online, isRet = !!h.isReturn, safeUrl = parseSafeHubUrl(h.url);
      const dispName = String(h.name || "").trim() || safeUrl || String(h.url || "");
      if (!safeUrl) return `<li class="hsp-item is-off"><button type="button" class="hsp-row" disabled><span class="dot offline" aria-hidden="true"></span><span class="hsp-meta"><span class="hsp-name-line"><span class="hsp-name">${esc(dispName)}</span><span class="hsp-tag">${esc(tx("hub.invalidUrl", "链接无效"))}</span></span></span></button></li>`;
      const openTip = isRet ? tx("hub.returnAria", "返回 {name}", { name: dispName }) : tx("hub.openAria", "切换到 {name}", { name: dispName }), newTabTip = tx("hub.openNewTabAria", "新标签打开 {name}", { name: dispName });
      const tag = isRet ? tx("hub.returnTag", "原 Hub") : on ? "" : tx("dev.offline", "离线");
      return `<li class="hsp-item${isRet || on ? "" : " is-off"}"><a class="hsp-row" href="${esc(safeUrl)}" data-hub-switch="${esc(h.key)}" title="${esc(openTip)}" aria-label="${esc(openTip)}"><span class="dot ${isRet ? "unknown" : on ? "online" : "offline"}" aria-hidden="true"></span><span class="hsp-meta"><span class="hsp-name-line"><span class="hsp-name">${esc(dispName)}</span>${tag ? `<span class="hsp-tag">${esc(tag)}</span>` : ""}</span><span class="hsp-url">${esc(safeUrl)}</span></span></a><a class="hsp-ext" href="${esc(safeUrl)}" target="_blank" rel="noopener noreferrer" data-hub-switch="${esc(h.key)}" data-hub-newtab="1" title="${esc(newTabTip)}" aria-label="${esc(newTabTip)}">${extSvg}</a></li>`;
    }).join("");
    pop.innerHTML = `<div class="hsp-head"><span>${esc(tx("hub.switchTitle", "切换 Hub"))}</span><span class="hsp-count">${esc(tx("hub.count", "{n} 台", { n: 1 + list.length }))}</span></div><ul class="hsp-list" role="list">${curRow}${otherRows}</ul><div class="hsp-foot"><a class="hsp-manage" id="hsp-manage-link" href="#/devices"><span>${esc(tx("hub.manage", "管理 Hub"))}</span><span class="hsp-manage-chev" aria-hidden="true">›</span></a></div>`;
  }
  function positionHubSwitchPop(pop, trig) {
    if (!pop?.style) return;
    const s = pop.style;
    s.top = s.bottom = s.left = s.right = s.width = s.maxHeight = "";
    const vv = window.visualViewport;
    const vw = vv?.width > 0 ? vv.width : (innerWidth > 0 ? innerWidth : 1280);
    const vh = vv?.height > 0 ? vv.height : (innerHeight > 0 ? innerHeight : 800);
    const vtop = vv?.offsetTop > 0 ? vv.offsetTop : 0;
    const vbot = vtop + vh;
    const layH = innerHeight > 0 ? innerHeight : vbot;
    const r = trig?.getBoundingClientRect?.(), hasRect = !!(r && (r.width > 0 || r.height > 0));
    const clampH = (a) => `${Math.max(120, Math.min(380, Math.round(a)))}px`;
    if (narrow()) {
      s.left = "12px";
      s.width = `${Math.round(Math.max(200, vw - 24))}px`;
      const availAbove = hasRect ? (r.top - vtop) : 56;
      const above = hasRect && (vbot - r.bottom - 14 < 160) && availAbove >= vh * 0.55;
      const top = hasRect ? Math.max(Math.round(vtop + 10), Math.round(r.bottom + 6)) : Math.round(vtop + 56);
      if (above) { s.bottom = `${Math.max(12, Math.round(layH - r.top + 6))}px`; s.maxHeight = clampH(availAbove - 16); }
      else { s.top = `${top}px`; s.maxHeight = clampH(vbot - top - 12); }
      return;
    }
    const popW = Math.min(256, vw - 24);
    let left = 12, top = Math.round(vtop + 52);
    if (hasRect) {
      const isRail = trig?.id === "rail-hub-btn";
      const rail = isRail ? trig.closest?.(".side-rail, .side")?.getBoundingClientRect?.() : null;
      const anchorR = rail?.width > 0 && rail.right >= r.right ? rail.right : r.right;
      left = isRail && anchorR + 8 + popW <= vw - 12
        ? Math.round(anchorR + 8)
        : Math.max(10, Math.min(vw - popW - 10, Math.round(isRail ? r.left : r.right - popW)));
      top = Math.max(Math.round(vtop + 10), Math.min(Math.round(vbot - 148), Math.round(isRail ? r.top - 4 : r.bottom + 6)));
    }
    s.width = `${Math.round(popW)}px`; s.left = `${left}px`; s.top = `${top}px`; s.maxHeight = clampH(vbot - top - 12);
  }
  function navHub(win, url, replace = false) {
    const loc = (win || window).location;
    if (!loc) return;
    try {
      if (replace && typeof loc.replace === "function") loc.replace(url);
      else if (typeof loc.assign === "function") loc.assign(url);
      else loc.href = url;
    } catch { try { loc.href = url; } catch {} }
  }
  async function mintHubPairUrl(hub, safeUrl) {
    const tok = String(hub?.token || "").trim();
    if (!tok) return { url: safeUrl, paired: false, reason: "no-token" };
    if (location?.protocol === "https:" && safeUrl.startsWith("http://")) return { url: safeUrl, paired: false, reason: "mixed-content" };
    const t = timeoutSignal(3500);
    try {
      const res = await fetch(safeUrl + "/api/pair/new", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Authorization": "Bearer " + tok },
        credentials: "omit",
        body: JSON.stringify({ kind: "browser" }),
        signal: t.signal,
      });
      if (!res?.ok) return { url: safeUrl, paired: false, reason: "http-" + (res?.status || 0) };
      const code = String((await res.json().catch(() => null))?.code || "").trim();
      if (!/^[A-Za-z0-9_-]{4,64}$/.test(code)) return { url: safeUrl, paired: false, reason: "bad-code" };
      return { url: `${safeUrl}/?pair=${encodeURIComponent(code)}`, paired: true, code };
    } catch { return { url: safeUrl, paired: false, reason: "network" }; }
    finally { t.clear(); }
  }
  async function switchToHub(hub, { newTab = false, event = null, nativeLink = false } = {}) {
    const safeUrl = parseSafeHubUrl(hub?.url);
    if (!safeUrl) { event?.preventDefault?.(); toast(tx("hub.invalidUrl", "链接无效"), "attn"); return { ok: false, reason: "invalid-url", url: "" }; }
    const dispName = String(hub?.name || "").trim() || safeUrl, tok = String(hub?.token || "").trim();
    const isSelf = safeUrl === currentHubBaseUrl(), isReturn = !!hub?.isReturn;
    closeHubSwitchPop();
    try { drawerShell().closeSidebarOverlay(); } catch {}
    if (isSelf || !tok) {
      if (!isSelf && !isReturn) toast(tx("hub.noTokenFallback", "未保存自动免登凭据，已直接打开 {name}", { name: dispName }), "attn");
      const mode = isSelf ? (nativeLink && newTab ? "native-direct" : "direct") : isReturn ? "return" : (nativeLink && newTab ? "no-token-native" : "no-token-fallback");
      if (nativeLink && newTab) return { ok: true, mode, url: safeUrl };
      event?.preventDefault?.();
      if (newTab) { try { window.open(safeUrl, "_blank", "noopener,noreferrer"); } catch {} } else { _hubSwitchGen++; _hubSwitchInFlight = null; navHub(window, withFromHub(safeUrl)); }
      return { ok: true, mode, url: safeUrl };
    }
    event?.preventDefault?.();
    const key = String(hub?.key || safeUrl) + (newTab ? ":tab" : ":cur");
    if (_hubSwitchInFlight === key) return { ok: false, reason: "in-flight", url: safeUrl };
    _hubSwitchInFlight = key;
    // Synchronously reserve blank tab during user gesture to avoid Safari/WebKit popup blocking.
    let reservedWin = null;
    if (newTab) {
      try { reservedWin = window.open("about:blank", "_blank"); } catch {}
      if (reservedWin) try { reservedWin.opener = null; } catch {}
    }
    const gen = reservedWin ? 0 : ++_hubSwitchGen; // of the switches in this tab the last one counts
    try {
      const minted = await mintHubPairUrl(hub, safeUrl);
      if (gen && gen !== _hubSwitchGen) return { ok: false, reason: "left", url: minted.url }; // another picked since, or the page left
      if (!minted.paired) toast(tx("hub.pairFallback", "未能自动免登，已直接打开 {name}", { name: dispName }), "attn");
      if (newTab) {
        if (reservedWin && !reservedWin.closed) {
          try { reservedWin.opener = null; } catch {}
          navHub(reservedWin, minted.url, true);
          return { ok: true, mode: minted.paired ? "pair-newtab" : "fallback-newtab", url: minted.url };
        }
        if (!reservedWin) {
          toast(tx("hub.popupBlocked", "新标签页被拦截，正在当前页打开 {name}", { name: dispName }), "attn");
          navHub(window, withFromHub(minted.url));
          return { ok: true, mode: "popup-blocked-fallback", url: minted.url };
        }
        return { ok: false, reason: "tab-closed", url: minted.url };
      }
      navHub(window, withFromHub(minted.url));
      return { ok: true, mode: minted.paired ? "pair" : "fallback", url: minted.url };
    } finally { if (_hubSwitchInFlight === key && (!gen || gen === _hubSwitchGen)) _hubSwitchInFlight = null; }
  }
  function handleHubSwitchClick(ev, linkEl) {
    if (!linkEl) return null;
    if (ev && (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || (typeof ev.button === "number" && ev.button !== 0))) {
      closeHubSwitchPop();
      return null;
    }
    const hub = switchableHubs().find((h) => h && h.key === (linkEl.dataset?.hubSwitch || "")) || null;
    if (!hub) { ev?.preventDefault?.(); closeHubSwitchPop(); return null; }
    return switchToHub(hub, { newTab: linkEl.dataset?.hubNewtab === "1" || linkEl.getAttribute?.("target") === "_blank", event: ev, nativeLink: true });
  }
  function wireHubSwitchPop() {
    const pop = $("#hub-switch-pop");
    if (_hubSwitchPopWired || !pop) return;
    _hubSwitchPopWired = true;
    pop.addEventListener("toggle", (ev) => { const open = ev.newState === "open"; syncHubSwitchTriggerAria(open); if (!open) _hubSwitchPopTrigger = null; });
    pop.addEventListener("click", (ev) => {
      if (ev.target?.closest?.("#hsp-manage-link")) {
        closeHubSwitchPop();
        try { drawerShell().closeSidebarOverlay(); } catch {}
        if (location.hash === "#/devices") { ev.preventDefault?.(); if (view === "devices") openDevices(); else route(); if (narrow()) document.body?.classList?.add("show-main"); }
        return;
      }
      if (ev.target?.closest?.("[data-hub-current]")) { closeHubSwitchPop(); return; }
      const link = ev.target?.closest?.("a[data-hub-switch]");
      if (link) handleHubSwitchClick(ev, link);
    });
    pop.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); closeHubSwitchPop({ restoreFocus: true }); return; }
      if (ev.key === "Tab") { closeHubSwitchPop(); return; }
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp" || ev.key === "Home" || ev.key === "End") {
        const items = [...(pop.querySelectorAll?.(".hsp-row:not([disabled]), .hsp-ext, #hsp-manage-link") || [])];
        if (!items.length) return;
        const cur = items.indexOf(document.activeElement);
        const next = ev.key === "Home" ? 0 : ev.key === "End" ? items.length - 1 : cur < 0 ? 0 : (cur + (ev.key === "ArrowUp" ? -1 : 1) + items.length) % items.length;
        ev.preventDefault(); ev.stopPropagation();
        items[next]?.focus?.({ preventScroll: true });
      }
    });
    document.addEventListener("pointerup", (ev) => { if (_hubSwitchPendingClose && ev.target !== _hubSwitchPendingClose && !_hubSwitchPendingClose.contains?.(ev.target)) _hubSwitchPendingClose = null; });
    if (!hasNativePopover) {
      document.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && isHubSwitchPopOpen(pop)) closeHubSwitchPop({ restoreFocus: true }); });
      document.addEventListener("click", (ev) => {
        if (!isHubSwitchPopOpen(pop) || pop.contains?.(ev.target) || (_hubSwitchPopTrigger && (ev.target === _hubSwitchPopTrigger || _hubSwitchPopTrigger.contains?.(ev.target)))) return;
        closeHubSwitchPop();
      });
    }
    const repositionHubSwitch = () => {
      if (!isHubSwitchPopOpen(pop)) return;
      const trig = _hubSwitchPopTrigger, r = trig?.getBoundingClientRect?.();
      if (!trig?.isConnected || !r || !(r.width > 0 || r.height > 0)) closeHubSwitchPop(); else positionHubSwitchPop(pop, trig);
    };
    window.addEventListener("resize", repositionHubSwitch);
    window.visualViewport?.addEventListener("resize", repositionHubSwitch);
    window.visualViewport?.addEventListener("scroll", repositionHubSwitch);
  }
  function openHubSwitchPop(triggerEl, { fromPointer = false } = {}) {
    if (!switchableHubs().length) { closeHubSwitchPop(); return; }
    const pop = $("#hub-switch-pop");
    if (!pop || !triggerEl) return;
    wireHubSwitchPop();
    renderHubSwitchPopBody();
    _hubSwitchPopTrigger = triggerEl;
    positionHubSwitchPop(pop, triggerEl);
    setHubPopOpen(pop, true);
    syncHubSwitchTriggerAria(true);
    if (!fromPointer) pop.querySelector?.(".hsp-row:not([disabled])")?.focus?.({ preventScroll: true });
  }
  function wireHubSwitchTriggers() {
    const btns = [$("#hub-switch-btn"), $("#rail-hub-btn")].filter(Boolean);
    if (_hubSwitchTriggersWired || !btns.length) return;
    _hubSwitchTriggersWired = true;
    window.addEventListener("calico:lang", () => { renderHubSwitcher(); });
    // Left, the page may be put away and brought back as it was (bfcache): with no switch under way.
    window.addEventListener("pagehide", () => { _hubSwitchGen++; _hubSwitchInFlight = null; closeHubSwitchPop(); });
    for (const btn of btns) {
      btn.addEventListener("pointerdown", (ev) => {
        if (ev.isPrimary === false || (ev.pointerType === "mouse" && ev.button !== 0)) return;
        _hubSwitchPendingClose = isHubSwitchPopOpen() && _hubSwitchPopTrigger === btn ? btn : null;
      });
      btn.addEventListener("keydown", (ev) => { if (ev.key === "Enter" || ev.key === " ") _hubSwitchPendingClose = null; });
      btn.addEventListener("click", (ev) => {
        ev.stopPropagation();
        const wasPending = _hubSwitchPendingClose === btn;
        _hubSwitchPendingClose = null;
        if (wasPending || (isHubSwitchPopOpen() && _hubSwitchPopTrigger === btn)) closeHubSwitchPop();
        else openHubSwitchPop(btn, { fromPointer: ev.detail > 0 });
      });
    }
  }
  function renderHubSwitcher() {
    syncHubPwaMetaTitle();
    const btn = $("#hub-switch-btn"), railBtn = $("#rail-hub-btn");
    if (!btn && !railBtn) return;
    wireHubSwitchTriggers();
    const lang = window.CalicoI18n?.getLang?.() || document.documentElement?.dataset?.lang || "";
    const curName = currentHubDisplayName(), curOn = currentHubOnline(), list = switchableHubs();
    const sig = `${lang}|${curName}|${curOn ? 1 : 0}|${list.map((h) => `${h.key}\0${h.name}\0${h.url}\0${remote.get(h.key)?.online ? 1 : 0}`).join("\x1f")}`;
    if (sig === _hubSwitchSig) return;
    _hubSwitchSig = sig;
    if (!list.length) { if (btn) btn.hidden = true; if (railBtn) railBtn.hidden = true; closeHubSwitchPop(); return; }
    const tip = tx("hub.switchBtnTitle", "切换 Hub（当前：{name}）", { name: curName }), st = curOn ? "online" : "offline";
    for (const [el, dot, cls] of [[btn, $("#hub-switch-dot"), `dot ${st}`], [railBtn, $("#rail-hub-dot"), `sr-hub-dot ${st}`]]) {
      if (!el) continue;
      el.hidden = false;
      if (dot && dot.className !== cls) dot.className = cls;
      if (el.title !== tip) { el.title = tip; el.setAttribute("aria-label", tip); }
    }
    const lbl = $("#hub-switch-lbl");
    if (btn && lbl) setText(lbl, curName);
    if (isHubSwitchPopOpen()) renderHubSwitchPopBody();
  }

  function renderSide() {
    sideRenderedOnce = true;
    const allEntries = chatEntries();
    const wtMap = computeWorkerThreadMap(null, allEntries);
    // Plan A: blocked rows pin to top of #live-list inside renderSessions().

    const machines = (state.machines || [{ id: "", name: tx("common.localMachine", "本机"), local: true, online: state.ok }]);
    const multi = machines.length > 1;

    renderSessions(wtMap, allEntries);
    patchKeyedList($("#shells"), (state.shells || []).map((s) => itemSpec(s, wtMap, allEntries)), 1);
    setText($("#shell-count"), (state.shells || []).length || "");
    $("#shell-group").hidden = false;

    const hydratingLocalState = !state.ok && !state.error && !!$(".side-scroll")?.classList?.contains("is-side-hydrating");
    const online = hydratingLocalState ? 1 : machines.filter((m) => m.local ? state.ok : m.online).length;
    setConnDotState(online > 0);
    const devStatusLong = !online
      ? tx("side.herdrUnavailable", "herdr 不可用")
      : multi
        ? tx("side.machinesOnline", "{online}/{total} 台电脑在线", { online, total: machines.length })
        : (state.agents.length ? tx("side.localOnlineAgents", "本机在线 · {n} 个 agent", { n: state.agents.length }) : tx("side.localOnline", "本机在线"));
    const devLabel = !online
      ? tx("side.devOffline", "离线")
      : multi
        ? tx("side.devNOnline", "{n} 在线", { n: online })
        : tx("side.devLocalOnline", "本机在线");
    setText($("#herdr-dev-noun"), tx("side.devNoun", "设备"));
    setText($("#herdr-dev-cnt"), devLabel);
    const herdrStatusEl = $("#herdr-status");
    if (herdrStatusEl && !state.ok && state.error) herdrStatusEl.title = state.error;
    const devTip = !state.ok && state.error ? tx("side.devTip", "设备与连接 · {text}", { text: state.error }) : tx("side.devTip", "设备与连接 · {text}", { text: devStatusLong });
    for (const el of [$("#nav-devices"), $("#rail-devices")]) {
      if (el && el.title !== devTip) el.title = devTip;
    }

    const r = sup.router || {};
    const outage = routerAuthBlocked(r) || !(sup.paused || ["waiting", "dreaming", "blocked", "failed"].includes(r.status)) ? routerOutageHead(r) : null;
    const navStText = outage ? outage.human : r.turn_kind === "background" && (r.status === "working" || r.status === "waiting" || r.status === "starting")
      ? tx("calico.head.background", "后台处理中")
      : calicoStatus(r.status);
    syncNavCalicoLabel();
    setText($("#nav-calico-sub"), navStText);
    const intErr = Math.max(0, Number(sup.integrations_summary?.error) || 0) + Math.max(0, Number(sup.plugins_summary?.error) || 0);
    const autoSub = formatAutoNavSub(sup);
    const autoSubEl = $("#nav-auto-sub");
    const hasAutoSub = !!autoSub.text;
    if (autoSubEl) {
      setText(autoSubEl, autoSub.text);
      autoSubEl.hidden = !hasAutoSub;
      const subTitle = hasAutoSub ? autoSub.title : "";
      if (autoSubEl.title !== subTitle) autoSubEl.title = subTitle;
      autoSubEl.classList.toggle("is-err", !!autoSub.err);
      autoSubEl.classList.toggle("is-queued", !!autoSub.queued);
      autoSubEl.classList.remove("follow");
    }
    const autoRightEl = autoSubEl?.closest?.(".nav-auto-right") || $(".nav-auto-right");
    if (autoRightEl) autoRightEl.hidden = !hasAutoSub;
    const autoTip = autoSub.title || tx("side.autoTitle", "自动化 · 接入与定时");
    for (const el of [$("#nav-auto"), $("#rail-auto")]) {
      if (el && el.title !== autoTip) el.title = autoTip;
    }
    const dotCls = "dot " + (outage ? outage.dot : calicoDot(r.status));
    if ($("#nav-calico-dot").className !== dotCls) $("#nav-calico-dot").className = dotCls;
    syncNavPendingBadge(allEntries);
    // Keep #nav-int-err hidden: error count lives once in #nav-auto-sub to avoid duplicate digits (#t23443).
    const nie = $("#nav-int-err");
    if (nie) {
      nie.hidden = true;
      setText(nie, "");
      if (nie.title) nie.title = "";
    }
    const hasAutoDot = intErr > 0 || (sup.queued || 0) > 0;
    const navAutoDot = $("#nav-auto-dot");
    if (navAutoDot) navAutoDot.hidden = !hasAutoDot;
    const railAutoDot = $("#rail-auto-dot");
    if (railAutoDot) railAutoDot.hidden = !hasAutoDot;
    // Keep #nav-queue hidden: queued count replaces #nav-auto-sub in place (#t17505).
    const navQueue = $("#nav-queue");
    if (navQueue) {
      navQueue.hidden = true;
      setText(navQueue, "");
    }
    const navAutoPills = nie?.closest?.(".nav-auto-pills") || navQueue?.closest?.(".nav-auto-pills") || $(".nav-auto-pills");
    if (navAutoPills) navAutoPills.hidden = true;
    if (typeof renderSidePluginPages === "function") renderSidePluginPages();
    if (typeof renderHubSwitcher === "function") renderHubSwitcher();
    syncSideActive({ skipBadge: true });
  }

  let navCur = typeof history.state?.calicoIdx === "number" ? history.state.calicoIdx : 0;
  let booted = false;
  // Saved reading position per history entry (calicoIdx) and per logical route.
  const scrollByIdx = new Map();
  const scrollByRoute = new Map();
  const threadByIdx = new Map();
  let programmaticScrollUntil = 0;
  let programmaticScrollSeq = 0; // Main-chat intents. Scroll-event grace marks do not advance it.
  let calicoSmoothScroll = null;
  let calicoProgScrollExpect = null; // { top, atBottom } for delayed browser scroll events after scroller.scrollTop writes
  let calicoRestoreRAF = 0;
  let superScrollRAF = 0;
  let activeCalicoRestore = null;
  let calicoLayoutLock = null;
  let activeJump = null;
  let superJumpHiding = false;
  let calicoDeferredNewCount = 0;
  let calicoLastST = 0;
  function clearCalicoDeferredNew() { calicoDeferredNewCount = 0; }
  function noteCalicoDeferredNew(n = 1) {
    const add = Number(n) || 0;
    if (add > 0) calicoDeferredNewCount += add;
  }
  const INITIAL_ANCHOR_MS = 2500;
  let calicoInitialAnchor = null;
  let calicoStickBottom = true;
  let calicoForceBottomUntil = 0;
  let calicoRevealScrollActive = false;

  const setCalicoBottomStick = (on) => {
    calicoStickBottom = !!on;
  };
  const markProgrammaticScroll = (ms = 90) => {
    programmaticScrollUntil = Math.max(programmaticScrollUntil, performance.now() + ms);
  };
  const noteCalicoProgScrollPos = (sc, atBottom = false, knownTop = null) => {
    if (!sc) return;
    calicoProgScrollExpect = {
      top: typeof knownTop === "number" ? knownTop : (typeof sc.scrollTop === "number" ? sc.scrollTop : 0),
      atBottom: !!atBottom,
    };
    unparkNearViewportRows(sc);
  };
  const isMatchingCalicoProgScroll = (sc) => {
    if (!sc || !calicoProgScrollExpect) return false;
    const curTop = typeof sc.scrollTop === "number" ? sc.scrollTop : 0;
    return Math.abs(curTop - calicoProgScrollExpect.top) <= 4
      || (calicoProgScrollExpect.atBottom && isCalicoNearBottom(sc));
  };
  const consumeCalicoProgrammaticScroll = (sc) => {
    if (!sc) return false;
    const now = performance.now();
    const curTop = typeof sc.scrollTop === "number" ? sc.scrollTop : 0;
    const motion = calicoSmoothScroll;
    if (motion?.sc === sc && motion.seq === programmaticScrollSeq) {
      // A native smooth scroll emits intermediate positions along its trajectory.
      const maxTop = Math.max(0, sc.scrollHeight - sc.clientHeight);
      const end = Math.min(motion.top, maxTop);
      const prev = Math.min(motion.lastTop, maxTop);
      if (curTop >= Math.min(prev, end) - 1 && curTop <= Math.max(prev, end) + 1) {
        motion.lastTop = curTop;
        return true;
      }
      return false;
    }
    // WebKit can reset scrollTop to zero once after committing a prepend at the top edge.
    if (olderRecheckRAF && curTop === 0) return true;
    if (now < programmaticScrollUntil && curTop >= 0
      && (activeJump || superJumpHiding || skippedUnreadReturn?.returning || calicoRevealScrollActive
        || olderRecheckRAF || superScrollRAF || calicoRestoreRAF || calicoInitialAnchor)) {
      if (!calicoProgScrollExpect) return false;
      const maxTop = Math.max(0, sc.scrollHeight - sc.clientHeight);
      return Math.abs(curTop - Math.min(calicoProgScrollExpect.top, maxTop)) <= 1;
    }
    const priorTop = ScrollController.readingPosition?.scrollTop;
    if (curTop >= 0 && priorTop > curTop
      && Math.abs(curTop - Math.max(0, sc.scrollHeight - sc.clientHeight)) <= 0.5) {
      // A shorter transcript or taller viewport can clamp before observers run.
      return true;
    }
    if (now < programmaticScrollUntil) {
      if (calicoProgScrollExpect) {
        if (isMatchingCalicoProgScroll(sc)) {
          calicoProgScrollExpect = null;
          return true;
        }
        if (curTop >= 0 && (
          (calicoProgScrollExpect.atBottom && !isCalicoNearBottom(sc) && curTop < calicoProgScrollExpect.top - AT_BOTTOM_PX)
          || (!calicoProgScrollExpect.atBottom && Math.abs(curTop - calicoProgScrollExpect.top) > 16)
        )) {
          // User actively scrolled away from the programmatic scroll target.
          calicoProgScrollExpect = null;
          programmaticScrollUntil = 0;
          return false;
        }
      }
      return true;
    }
    if (calicoProgScrollExpect && isMatchingCalicoProgScroll(sc)) {
      calicoProgScrollExpect = null;
      return true;
    }
    calicoProgScrollExpect = null;
    return false;
  };

  // Main-chat scroll intents and the reading position shared by render and resize.
  function calicoScroll() { return ScrollController; }
  const ScrollController = {
    get stickBottom() { return calicoStickBottom; },
    set stickBottom(v) { calicoStickBottom = !!v; },
    readingPosition: null,
    get forceBottomUntil() { return calicoForceBottomUntil; },
    set forceBottomUntil(v) { calicoForceBottomUntil = v; },
    get initialAnchor() { return calicoInitialAnchor; },
    set initialAnchor(v) { calicoInitialAnchor = v; },
    get restore() { return activeCalicoRestore; },
    set restore(v) { activeCalicoRestore = v; },
    get layoutLock() { return calicoLayoutLock; },
    get activeJump() { return activeJump; },
    get revealActive() { return calicoRevealScrollActive; },
    set revealActive(v) { calicoRevealScrollActive = !!v; },
    get progSeq() { return programmaticScrollSeq; },
    get progUntil() { return programmaticScrollUntil; },
    get smoothScrolling() { return !!calicoSmoothScroll || superJumpHiding || calicoRevealScrollActive; },
    setBottomStick(on) { setCalicoBottomStick(on); },
    isForceBottomActive(now = performance.now()) { return now < calicoForceBottomUntil; },
    isStickyBottom(now = performance.now()) { return calicoStickBottom || now < calicoForceBottomUntil; },
    armBottomStick({ forceMs = 0, clearRestore = false, cancelReveal = false } = {}) {
      if (cancelReveal) this.cancelRevealScroll();
      setCalicoBottomStick(true);
      calicoForceBottomUntil = forceMs > 0 ? (performance.now() + forceMs) : 0;
      if (clearRestore) activeCalicoRestore = null;
    },
    releaseBottomStick({ clearRestore = false, cancelRAF = false } = {}) {
      if (cancelRAF) this.cancelSuperRAF();
      setCalicoBottomStick(false);
      calicoForceBottomUntil = 0;
      if (clearRestore) activeCalicoRestore = null;
    },
    clearForceBottom() { calicoForceBottomUntil = 0; },
    activeRestore(now = performance.now()) {
      return (activeCalicoRestore && now < activeCalicoRestore.until) ? activeCalicoRestore : null;
    },
    setRestore(snap, minHoldMs = 0) {
      activeCalicoRestore = snap && minHoldMs > 0
        ? { ...snap, until: Math.max(snap.until || 0, performance.now() + minHoldMs) }
        : snap;
    },
    clearRestore({ onlyUnread = false } = {}) {
      if (!onlyUnread || activeCalicoRestore?.unreadSep) activeCalicoRestore = null;
    },
    isUnreadInitialAnchor() {
      return calicoInitialAnchor?.mode === "unread" || calicoInitialAnchor?.mode === "unread-auto";
    },
    isBottomInitialAnchor(now = performance.now()) {
      return !!(calicoInitialAnchor
        && (calicoInitialAnchor.mode === "bottom" || (calicoInitialAnchor.mode === "unread-auto" && calicoInitialAnchor.atBottom))
        && now <= calicoInitialAnchor.until);
    },
    cancelInitialAnchor() { cancelInitialAnchor(); },
    cancelUnreadAnchor({ clearAllRestore = false } = {}) {
      if (clearAllRestore) {
        cancelInitialAnchor();
        activeCalicoRestore = null;
        return;
      }
      if (this.isUnreadInitialAnchor()) cancelInitialAnchor();
      if (activeCalicoRestore?.unreadSep) activeCalicoRestore = null;
    },
    cancelRevealScroll() {
      if (calicoRevealScrollActive) this.beginProgrammatic();
    },
    cancelSuperRAF() {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(superScrollRAF);
      superScrollRAF = 0;
    },
    cancelRestoreRAF() {
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(calicoRestoreRAF);
      calicoRestoreRAF = 0;
    },
    scheduleFrame(fn) {
      if (typeof requestAnimationFrame !== "function") return 0;
      const seq = this.progSeq;
      let ran = false;
      const id = requestAnimationFrame(() => {
        ran = true;
        if (seq === this.progSeq && view === "calico") fn();
      });
      return ran ? 0 : id;
    },
    scheduleSuperRAF(fn) {
      this.cancelSuperRAF();
      if (typeof requestAnimationFrame !== "function") return false;
      superScrollRAF = this.scheduleFrame(() => {
        superScrollRAF = 0;
        fn();
      });
      return true;
    },
    scheduleRestoreRAF(fn) {
      this.cancelRestoreRAF();
      if (typeof requestAnimationFrame !== "function") return false;
      calicoRestoreRAF = this.scheduleFrame(() => {
        calicoRestoreRAF = 0;
        fn();
      });
      return true;
    },
    recheckPrepend(sc, snap) {
      cancelOlderRecheckRAF();
      olderRecheckRAF = this.scheduleFrame(() => {
        olderRecheckRAF = 0;
        if (calicoTouchActive || activeJump || calicoStickBottom || sc.clientHeight <= 0) return;
        this.restoreGeometry(sc, snap);
        calicoLastST = sc.scrollTop;
        olderCommitTop = sc.scrollTop;
        updateSuperJump();
      });
    },
    cancelPendingRAFs() {
      this.cancelSuperRAF();
      this.cancelRestoreRAF();
    },
    consumeProgrammatic(sc) { return consumeCalicoProgrammaticScroll(sc); },
    beginProgrammatic({ keepStopPosition = false } = {}) {
      const seq = ++programmaticScrollSeq;
      calicoProgScrollExpect = null;
      this.stopSmoothScroll();
      this.cancelPendingRAFs();
      cancelOlderRecheckRAF();
      cancelActiveJump(false);
      this.revealActive = false;
      if (!keepStopPosition) calicoProgScrollExpect = null;
      programmaticScrollUntil = 0;
      return seq;
    },
    stopSmoothScroll() {
      const motion = calicoSmoothScroll;
      if (!motion) return;
      calicoSmoothScroll = null;
      motion.finish?.();
      // An instant scroll to the current position aborts the browser's smooth scroll.
      const top = motion.sc.scrollTop;
      this.writeTop(motion.sc, top, { behavior: "instant", markMs: 0, knownTop: top });
    },
    writeTop(sc, top, { seq = this.progSeq, markMs = 90, behavior, atBottom = false, knownTop = null } = {}) {
      if (seq !== null && seq !== this.progSeq) return;
      markProgrammaticScroll(markMs);
      const nativeScroll = behavior && typeof sc.scrollTo === "function";
      let result;
      if (nativeScroll) result = sc.scrollTo({ top, behavior });
      else sc.scrollTop = top;
      if (seq !== null && (behavior !== "smooth" || !nativeScroll)) {
        noteCalicoProgScrollPos(sc, atBottom, knownTop);
      }
      return result;
    },
    scrollSmooth(sc, top, { seq, markMs, isCanceled, keepProgrammatic }) {
      if (isCanceled()) return Promise.resolve();
      const motion = seq !== null && typeof sc.scrollTo === "function" ? { sc, seq, top, lastTop: sc.scrollTop } : null;
      const res = this.writeTop(sc, top, { seq, markMs, behavior: "smooth" });
      if (motion) {
        calicoSmoothScroll = motion;
        calicoProgScrollExpect = null;
      }
      if (Math.abs(sc.scrollTop - top) < 2 && !res?.then) {
        if (motion && calicoSmoothScroll === motion) {
          calicoSmoothScroll = null;
          noteCalicoProgScrollPos(sc);
        }
        return Promise.resolve();
      }
      return new Promise((resolve, reject) => {
        let tid = 0, settled = false;
        const done = (error) => {
          if (settled) return;
          settled = true;
          clearTimeout(tid);
          sc.removeEventListener?.("scrollend", onEnd);
          sc.removeEventListener?.("scroll", onScroll);
          if (motion && calicoSmoothScroll === motion) {
            calicoSmoothScroll = null;
            noteCalicoProgScrollPos(sc);
          }
          if (error) reject(error);
          else resolve();
        };
        const onEnd = () => done();
        const onScroll = () => {
          if (isCanceled()) { done(); return; }
          if (keepProgrammatic) markProgrammaticScroll(180);
          unparkNearViewportRows(sc);
          if (!res?.then) {
            clearTimeout(tid);
            tid = setTimeout(done, 110);
          }
        };
        if (motion) motion.finish = done;
        sc.addEventListener?.("scroll", onScroll, { passive: true });
        if (res?.then) res.then(onEnd, done);
        else {
          sc.addEventListener?.("scrollend", onEnd, { once: true });
          tid = setTimeout(done, 120);
        }
      });
    },
    snapToBottom(sc, markMs = 90, knownSH = -1, knownCH = -1) {
      const sh = knownSH >= 0 ? knownSH : sc.scrollHeight;
      const knownTop = knownSH >= 0 && knownCH >= 0 ? Math.max(0, sh - knownCH) : null;
      this.writeTop(sc, sh, { markMs, atBottom: true, knownTop });
    },
    captureReadingAnchor(sc) {
      const snap = this.readingPosition;
      // Media can resize before its load event or ResizeObserver has run.
      // Reuse the last applied offset while the reader is still at that position.
      if (snap?.anchorId && Math.abs(sc.scrollTop - snap.scrollTop) <= 0.5) return snap;
      return captureCalicoAnchor(sc);
    },
    isAtTrackedBottom(sc) {
      const snap = this.readingPosition;
      return this.stickBottom && snap?.atBottom && Math.abs(sc.scrollTop - snap.scrollTop) <= 0.5;
    },
    rememberReadingPosition(sc, snap = null) {
      if (!sc || view !== "calico" || calicoTouchActive) return;
      if (!snap && !anchorWin && this.stickBottom && isCalicoNearBottom(sc) && !isCalicoAutoScrollLocked()) {
        this.readingPosition = { atBottom: true, scrollTop: sc.scrollTop };
        return;
      }
      const anchor = snap?.anchorId && !snap.pinScreen && !snap.unreadSep ? snap : captureCalicoAnchor(sc);
      this.readingPosition = anchor
        ? { ...anchor, atBottom: false, pinScreen: false, useFromBottom: false, scrollTop: sc.scrollTop }
        : null;
    },
    restoreGeometry(sc, snap, preRead = null) {
      if (!sc || !snap) return;
      const ch = preRead ? preRead.clientHeight : sc.clientHeight;
      if (ch <= 0) return;
      if (snap.atBottom) {
        const sh = preRead ? preRead.scrollHeight : sc.scrollHeight;
        const st = preRead ? preRead.scrollTop : sc.scrollTop;
        const top = Math.max(0, sh - ch);
        if (Math.abs(st - top) > 0.5) this.snapToBottom(sc, 120, sh, ch);
        if (view === "calico") this.readingPosition = { atBottom: true, scrollTop: preRead ? top : sc.scrollTop };
        unparkNearViewportRows(sc);
      } else {
        const placed = applyCalicoAnchor(sc, snap);
        this.rememberReadingPosition(sc, placed ? snap : null);
        return placed;
      }
      return true;
    },
    canFollowContentBottom() {
      if (anchorWin || !this.isStickyBottom() || isMainOverlayBlocked()
        || flashEntry.until > Date.now()) return false;
      return !isCalicoAutoScrollLocked();
    },
    placeJumpTarget(sc, el, sourceId, targetId, seq, { markMs = 200, behavior, tolerance = 0 } = {}) {
      if (!el || seq !== this.progSeq) return 0;
      const top = measureJumpTargetTop(sc, el, sourceId, targetId);
      const drift = Math.abs(top - sc.scrollTop);
      if (drift > tolerance) this.writeTop(sc, top, { seq, markMs, behavior });
      return drift;
    },
    capturePrependAnchor(sc) {
      if (calicoLayoutLock) return { ...calicoLayoutLock.snap };
      return {
        scrollTop: sc.scrollTop,
        fromBottom: sc.scrollHeight - sc.scrollTop,
        ...captureCalicoAnchor(sc),
        atBottom: false,
        useFromBottom: true,
      };
    },
    cancelLayoutLock() { cancelCalicoLayoutLock(); },
    captureInPlaceSnap(sc, anchorId = "") {
      cancelCalicoLayoutLock();
      cancelInitialAnchor();
      activeCalicoRestore = null;
      unreadAnchorApplied = true;
      const snap = (anchorId ? captureEntryAnchor(sc, anchorId) : null) || captureCalicoPos(sc);
      if (snap) snap.atBottom = false;
      return snap;
    },
    prepareForJump({ flushParked = false } = {}) {
      cancelOlderTrimTimer();
      const seq = this.beginProgrammatic();
      if (skippedUnreadReturn?.returning) skippedUnreadReturn.returning = false;
      this.cancelAnchors();
      if (typeof cancelFoldRevealScroll === "function") cancelFoldRevealScroll(viewScroller("calico"));
      clearKbFlip();
      if (flushParked && typeof flushParkedSuperRows === "function") flushParkedSuperRows();
      this.releaseBottomStick();
      return seq;
    },
    cancelAnchors() {
      cancelCalicoLayoutLock();
      cancelInitialAnchor();
      activeCalicoRestore = null;
    },
    resetOnRouteLeave() {
      this.beginProgrammatic();
      this.cancelAnchors();
      this.readingPosition = null;
    },
    clearAutoOnUserGesture() {
      const hadScrollIntent = !!(activeJump || calicoSmoothScroll || calicoRevealScrollActive
        || superJumpHiding || skippedUnreadReturn?.returning);
      this.beginProgrammatic({ keepStopPosition: true });
      this.cancelAnchors();
      if (hadScrollIntent) this.releaseBottomStick();
      pendingUnreadAnchorOnVisible = false;
      pendingResumeAnchor = false;
    },
  };
  function routeKeyFor(v, id) {
    if (v === "calico") return "calico";
    if (v === "auto") return "auto:" + autoTab;
    if (v === "devices") return "devices";
    if (v === "prefs") return "prefs";
    if (v === "file") return "file:" + (id || "");
    if (v === "ext") return "ext:" + (id || "");
    if (v === "pane") return "pane:" + (id || "") + ":" + ($("#viewer")?.dataset.mode || curMode());
    return "";
  }
  function viewScroller(v = view) {
    if (v === "calico") return $("#super-thread")?.parentElement || null;
    if (v === "auto") return $("#auto-body");
    if (v === "devices") return $("#devices-body");
    if (v === "prefs") return $("#prefs-body");
    if (v === "file") return $("#rv-scroller");
    if (v === "ext") return $("#x-thread")?.parentElement || null;
    if (v === "pane") {
      const m = $("#viewer")?.dataset.mode || curMode();
      if (m === "screen") return $("#screen");
      if (m === "log") return $("#log");
      return scroller($("#thread"));
    }
    return null;
  }
  function extractCalicoAnchorEl(box, hit) {
    if (!hit || !box || (typeof box.contains === "function" && !box.contains(hit))) return null;
    const direct = hit.closest?.(".msg[data-id], .event[data-id]");
    if (direct && (!box.contains || box.contains(direct))) return direct;
    const row = hit.closest?.(".say, .mine");
    if (row && (!box.contains || box.contains(row))) {
      return row.querySelector?.(".msg[data-id]") || null;
    }
    return null;
  }
  function neighborCalicoAnchor(box, el, dir) {
    if (!box || !el) return null;
    let cur = el.closest?.(".say, .mine") || el;
    for (let steps = 0; steps < 6 && cur; steps++) {
      cur = dir < 0 ? cur.previousElementSibling : cur.nextElementSibling;
      if (!cur) return null;
      if (cur.matches?.(".msg[data-id], .event[data-id]")) return cur;
      if (cur.classList?.contains("say") || cur.classList?.contains("mine")) {
        const m = cur.querySelector?.(".msg[data-id]");
        if (m) return m;
      }
    }
    return null;
  }
  const CALICO_ANCHOR_SKIP_CLS = [
    "msg-acts", "pin-eyebrow", "pin-ind", "src-badge", "re", "inplace-receipts",
    "reply-opts", "decision-wrap", "reply-receipt", "thumbs",
    "file-gallery-wrap", "file-gallery", "md-gallery", "att-video-wrap",
    "artifact-chips", "uf-toggle",
  ];
  function isStableCalicoAnchorBlock(el) {
    if (!el || el.nodeType !== 1 || el.hidden) return false;
    const tag = el.tagName;
    if (tag === "SCRIPT" || tag === "STYLE") return false;
    const cl = el.classList;
    if (cl && typeof cl.contains === "function") {
      for (let i = 0; i < CALICO_ANCHOR_SKIP_CLS.length; i++) {
        if (cl.contains(CALICO_ANCHOR_SKIP_CLS[i])) return false;
      }
      if (cl.contains("rv-card") && cl.contains("is-pending")) return false;
    }
    return true;
  }
  function calicoAnchorContainerOf(msgEl) {
    if (!msgEl || !msgEl.classList?.contains?.("msg")) return null;
    if (msgEl.classList.contains("is-user-fold")) {
      return msgEl.querySelector?.(":scope > .uf-body") || msgEl.querySelector?.(".uf-body") || msgEl;
    }
    return msgEl;
  }
  function pickCalicoAnchorBlock(msgEl, sr, pr, efpHits) {
    const container = calicoAnchorContainerOf(msgEl);
    if (!container || !container.children?.length) return null;
    const inUfBody = container !== msgEl;
    const edge = sr.top + 4;
    const validRect = (r, outer) => !!(r && r.height > 0 && r.bottom > edge && r.top < sr.bottom - 4
      && r.top >= outer.top - 4 && r.bottom <= outer.bottom + 4);
    const buildBlock = (blk, path, r) => ({
      blockEl: blk,
      blockPath: path,
      blockTag: blk.tagName || "",
      blockOffset: r.top - sr.top,
      blockScreenTop: r.top,
      inUfBody,
    });
    const kids = container.children;
    if (Array.isArray(efpHits) && efpHits.length) {
      for (let hi = 0; hi < efpHits.length; hi++) {
        let cur = efpHits[hi];
        if (!cur || cur === container || (typeof container.contains === "function" && !container.contains(cur))) continue;
        let hitLi = null;
        while (cur && cur.parentElement && cur.parentElement !== container) {
          if (!hitLi && cur.tagName === "LI") hitLi = cur;
          cur = cur.parentElement;
        }
        if (!cur || cur.parentElement !== container || !isStableCalicoAnchorBlock(cur)) continue;
        if (typeof cur.getBoundingClientRect !== "function") continue;
        const cr = cur.getBoundingClientRect();
        if (!validRect(cr, pr)) continue;
        const ci = Array.prototype.indexOf.call(kids, cur);
        if (ci < 0) continue;
        if ((cur.tagName === "UL" || cur.tagName === "OL") && hitLi && hitLi.parentElement === cur
          && typeof hitLi.getBoundingClientRect === "function") {
          const lr = hitLi.getBoundingClientRect();
          if (validRect(lr, cr)) {
            const li = Array.prototype.indexOf.call(cur.children || [], hitLi);
            if (li >= 0) return buildBlock(hitLi, [ci, li], lr);
          }
        }
        return buildBlock(cur, [ci], cr);
      }
    }
    for (let ci = 0; ci < kids.length; ci++) {
      const ch = kids[ci];
      if (!isStableCalicoAnchorBlock(ch) || typeof ch.getBoundingClientRect !== "function") continue;
      const cr = ch.getBoundingClientRect();
      if (!validRect(cr, pr)) continue;
      if ((ch.tagName === "UL" || ch.tagName === "OL") && cr.top < edge && ch.children?.length) {
        const lis = ch.children;
        for (let li = 0; li < lis.length; li++) {
          const item = lis[li];
          if (item.tagName !== "LI" || typeof item.getBoundingClientRect !== "function") continue;
          const lr = item.getBoundingClientRect();
          if (validRect(lr, cr)) return buildBlock(item, [ci, li], lr);
        }
      }
      return buildBlock(ch, [ci], cr);
    }
    return null;
  }
  function resolveCalicoAnchorBlock(msgEl, snap) {
    if (!msgEl || !snap || typeof snap.blockOffset !== "number") return null;
    if (snap.blockEl && snap.blockEl.isConnected !== false && (!msgEl.contains || msgEl.contains(snap.blockEl))) {
      return snap.blockEl;
    }
    if (!Array.isArray(snap.blockPath) || !snap.blockPath.length) return null;
    const container = snap.inUfBody
      ? (msgEl.querySelector?.(":scope > .uf-body") || msgEl.querySelector?.(".uf-body") || msgEl)
      : msgEl;
    let cur = container;
    for (let i = 0; i < snap.blockPath.length; i++) {
      const idx = snap.blockPath[i];
      cur = cur?.children?.[idx] || null;
      if (!cur) return null;
    }
    if (snap.blockTag && cur.tagName && cur.tagName !== snap.blockTag) return null;
    return cur;
  }
  function captureCalicoAnchor(sc) {
    const box = $("#super-thread");
    if (!box || !sc || sc.clientHeight <= 0) return null;
    const sr = sc.getBoundingClientRect();
    const edge = sr.top + 4;
    let pick = null;
    let pr = null;
    let pickHits = null;
    let msgRectReads = 0;
    const readMsgRect = (el) => { msgRectReads++; return el.getBoundingClientRect(); };
    const cachedNeighbors = new Map();

    // Hit-test viewport top so off-screen content-visibility:auto rows skip layout.
    const hasEfp = typeof document.elementsFromPoint === "function" || typeof document.elementFromPoint === "function";
    if (hasEfp && sr.width > 0 && sr.height > 0 && typeof box.getBoundingClientRect === "function") {
      const br = box.getBoundingClientRect();
      const left = Math.max(sr.left + 8, br.left + 8);
      const right = Math.min(sr.right - 8, br.right - 8);
      const probeX = right > left ? (left + right) * 0.5 : sr.left + sr.width * 0.5;
      const vw = typeof innerWidth === "number" ? innerWidth : 0;
      const vh = typeof innerHeight === "number" ? innerHeight : 0;
      if ((!vw || (probeX >= 0 && probeX < vw)) && sr.bottom > 0) {
        const offsets = [8, 36, 72];
        for (let oi = 0; oi < offsets.length && !pick; oi++) {
          const probeY = sr.top + offsets[oi];
          if (probeY >= sr.bottom - 2 || probeY < 0 || (vh && probeY >= vh)) continue;
          const hits = typeof document.elementsFromPoint === "function"
            ? document.elementsFromPoint(probeX, probeY)
            : [document.elementFromPoint(probeX, probeY)];
          for (let hi = 0; hi < hits.length; hi++) {
            const cand = extractCalicoAnchorEl(box, hits[hi]);
            if (cand) { pick = cand; pickHits = hits; break; }
          }
        }
        if (pick) {
          pr = readMsgRect(pick);
          // If the probe stepped past a compact row sitting right at the top edge, walk back.
          for (let back = 0; back < 3 && pr.top > edge; back++) {
            const prev = neighborCalicoAnchor(box, pick, -1);
            if (!prev) break;
            const prevR = readMsgRect(prev);
            if (prev.dataset?.id) cachedNeighbors.set(prev.dataset.id, prevR);
            if (prevR.bottom > edge) { pick = prev; pr = prevR; pickHits = null; }
            else break;
          }
          // If the hit element ended above the edge, advance to the first row crossing `edge`.
          for (let fwd = 0; fwd < 3 && pr.bottom <= edge; fwd++) {
            const next = neighborCalicoAnchor(box, pick, 1);
            if (!next) break;
            pick = next;
            pr = readMsgRect(next);
            pickHits = null;
          }
          if (pr.bottom <= edge) {
            pick = null;
            pr = null;
          }
        }
      }
    }

    // Boundary fallback (e.g. non-browser test DOM or a tall non-message gap spanning the probe band).
    if (!pick) {
      const msgs = box.querySelectorAll(".msg[data-id], .event[data-id]");
      if (!msgs.length) return null;
      let lo = 0, hi = msgs.length - 1, pickIdx = msgs.length - 1;
      while (lo <= hi) {
        const mid = (lo + hi) >> 1;
        const mr = readMsgRect(msgs[mid]);
        if (mr.bottom > edge) {
          pickIdx = mid;
          hi = mid - 1;
        } else {
          lo = mid + 1;
        }
      }
      pick = msgs[pickIdx];
      pr = readMsgRect(pick);
    }

    let blockAnc = pick && pr ? pickCalicoAnchorBlock(pick, sr, pr, pickHits) : null;
    if (pick && pr && pr.top < sr.top - 4) {
      const sliverCutoff = sr.top + Math.min(72, Math.max(36, sr.height * 0.18));
      if (!blockAnc || pr.bottom <= sliverCutoff) {
        const next = neighborCalicoAnchor(box, pick, 1);
        if (next) {
          const nr = cachedNeighbors.get(next.dataset?.id) || readMsgRect(next);
          if (next.dataset?.id) cachedNeighbors.set(next.dataset.id, nr);
          if (nr.top >= sr.top - 4 && nr.top < sr.bottom - 24) {
            if (pick.dataset?.id) cachedNeighbors.set(pick.dataset.id, pr);
            pick = next;
            pr = nr;
            blockAnc = pickCalicoAnchorBlock(pick, sr, pr, null);
          }
        }
      }
    }

    const anchorId = pick?.dataset.id || "";
    if (!anchorId || !pr) return null;

    const fallbacks = [];
    const fallbackIds = [anchorId];
    const seenFb = new Set([anchorId]);
    const pushFbId = (el) => {
      const id = el?.dataset?.id || "";
      if (!id || seenFb.has(id)) return "";
      seenFb.add(id);
      fallbackIds.push(id);
      return id;
    };
    const next1 = neighborCalicoAnchor(box, pick, 1);
    const prev1 = neighborCalicoAnchor(box, pick, -1);
    const next2 = next1 ? neighborCalicoAnchor(box, next1, 1) : null;
    const prev2 = prev1 ? neighborCalicoAnchor(box, prev1, -1) : null;
    for (const nb of [next1, prev1]) {
      if (!nb) continue;
      const id = pushFbId(nb);
      if (!id) continue;
      let nr = cachedNeighbors.get(id) || null;
      if (!nr && msgRectReads < 3) nr = readMsgRect(nb);
      if (nr) fallbacks.push({ id, offset: nr.top - sr.top, screenTop: nr.top });
    }
    pushFbId(next2);
    pushFbId(prev2);

    return {
      anchorId,
      anchorOffset: pr.top - sr.top,
      screenTop: pr.top,
      ...(blockAnc || null),
      ...(fallbacks.length ? { fallbacks } : null),
      fallbackIds,
    };
  }
  function applyCalicoAnchor(sc, snap) {
    if (!sc || !snap) return false;
    const box = $("#super-thread");
    const applyDelta = (delta) => {
      if (Math.abs(delta) > 0.5) {
        const target = sc.scrollTop + delta;
        ScrollController.writeTop(sc, target, { markMs: 120 });
        return Math.abs(sc.scrollTop - target) <= 1;
      }
      return true;
    };
    if (snap.unreadSep && box) {
      const sep = $("#unread-sep", box);
      if (sep) {
        const sr = sc.getBoundingClientRect();
        const mr = sep.getBoundingClientRect();
        return applyDelta((mr.top - sr.top) - snap.anchorOffset);
      }
    }
    if (snap.inlineBoxId && box) {
      const iid = CSS.escape(snap.inlineBoxId);
      const inlineEl = box.querySelector?.(`form.reply-inline[data-inline-box="${iid}"]`);
      if (inlineEl && !inlineEl.hidden && typeof inlineEl.getBoundingClientRect === "function") {
        const sr = sc.getBoundingClientRect();
        const ir = inlineEl.getBoundingClientRect();
        if (ir && ir.height > 0) {
          const wantTop = (snap.pinScreen && typeof snap.inlineBoxScreenTop === "number")
            ? snap.inlineBoxScreenTop
            : (sr.top + snap.inlineBoxOffset);
          return applyDelta(ir.top - wantTop);
        }
      }
    }
    if (snap.anchorId && box) {
      const eid = CSS.escape(snap.anchorId);
      const el = box.querySelector(`.msg[data-id="${eid}"], .event[data-id="${eid}"]`);
      if (el) {
        const sr = sc.getBoundingClientRect();
        const blk = resolveCalicoAnchorBlock(el, snap);
        if (blk && typeof blk.getBoundingClientRect === "function") {
          const br = blk.getBoundingClientRect();
          if (br && br.height > 0) {
            const wantTop = (snap.pinScreen && typeof snap.blockScreenTop === "number")
              ? snap.blockScreenTop
              : (sr.top + snap.blockOffset);
            return applyDelta(br.top - wantTop);
          }
        }
        const mr = el.getBoundingClientRect();
        const wantTop = (snap.pinScreen && typeof snap.screenTop === "number")
          ? snap.screenTop
          : (sr.top + snap.anchorOffset);
        return applyDelta(mr.top - wantTop);
      }
    }
    if (box && Array.isArray(snap.fallbacks) && snap.fallbacks.length) {
      const sr = sc.getBoundingClientRect();
      for (let i = 0; i < snap.fallbacks.length; i++) {
        const fb = snap.fallbacks[i];
        if (!fb?.id) continue;
        const fid = CSS.escape(fb.id);
        const fbEl = box.querySelector(`.msg[data-id="${fid}"], .event[data-id="${fid}"]`);
        if (!fbEl) continue;
        const mr = fbEl.getBoundingClientRect();
        const wantTop = (snap.pinScreen && typeof fb.screenTop === "number")
          ? fb.screenTop
          : (sr.top + fb.offset);
        return applyDelta(mr.top - wantTop);
      }
    }
    const fallback = (snap.useFromBottom && typeof snap.fromBottom === "number")
      ? Math.max(0, sc.scrollHeight - snap.fromBottom)
      : snap.scrollTop;
    if (Math.abs(sc.scrollTop - fallback) > 0.5) {
      ScrollController.writeTop(sc, fallback, { markMs: 120 });
    }
    return false;
  }
  function isCalicoNearBottom(sc = viewScroller("calico")) {
    if (!sc || sc.clientHeight <= 0) return true;
    return (sc.scrollHeight - sc.scrollTop - sc.clientHeight) <= AT_BOTTOM_PX;
  }
  function findLastVisibleCalicoRow(box) {
    const kids = box?.children;
    if (!kids || !kids.length) return null;
    for (let i = kids.length - 1; i >= 0; i--) {
      const cur = kids[i];
      if (!cur || cur.hidden) continue;
      if (cur.classList?.contains?.("say")) return cur;
      if (cur.classList?.contains?.("mine")) return null;
    }
    return null;
  }
  function findOverflowProtectedScrollTop(sc, box, preReadingTail = null, newTailEl = null, opts = null) {
    if (!sc || !box || sc.clientHeight <= 0) return null;
    if (typeof sc.getBoundingClientRect !== "function") return null;
    const ch = sc.clientHeight;
    const sh = sc.scrollHeight;
    const curTop = sc.scrollTop;
    const maxTop = Math.max(0, sh - ch);
    if (maxTop <= curTop + 2) return null;
    const sr = sc.getBoundingClientRect();
    const topPad = 20;
    const checkCandidate = (el, isExistingReading) => {
      if (!el || el.isConnected === false || typeof el.getBoundingClientRect !== "function") return null;
      const er = el.getBoundingClientRect();
      if (!er || er.height <= 0) return null;
      const elTop = curTop + (er.top - sr.top);
      if (elTop < curTop - 4) return null;
      const rawWant = Math.round(elTop - topPad);
      const wantTop = isExistingReading
        ? Math.max(curTop, Math.min(maxTop, rawWant))
        : Math.max(0, Math.min(maxTop, rawWant));
      const spanToBottom = sh - elTop;
      const overflows = er.height > ch - topPad - 16
        || (maxTop - wantTop > 16 && spanToBottom > ch - topPad + 16);
      if (overflows && maxTop > wantTop + 16) {
        return { el, wantTop, stayPut: Math.abs(wantTop - curTop) < 2, isExistingReading };
      }
      return null;
    };
    if (preReadingTail?.el && preReadingTail.el.isConnected !== false) {
      const hit = checkCandidate(preReadingTail.el, true);
      if (hit) return hit;
    }
    if (newTailEl && newTailEl.isConnected !== false) {
      const hit = checkCandidate(newTailEl, false);
      if (hit) return hit;
    }
    if (opts?.checkLastCalico) {
      const lastCalico = findLastVisibleCalicoRow(box);
      if (lastCalico) {
        const hit = checkCandidate(lastCalico, true);
        if (hit) return hit;
      }
    }
    return null;
  }
  function captureEntryAnchor(sc, entryId, opts = null) {
    if (!sc || !entryId || sc.clientHeight <= 0) return null;
    const box = $("#super-thread");
    if (!box) return null;
    const eid = CSS.escape(entryId);
    const el = box.querySelector(`.msg[data-id="${eid}"], .event[data-id="${eid}"]`);
    if (!el) return null;
    const sr = sc.getBoundingClientRect();
    const mr = el.getBoundingClientRect();
    const inlineEl = opts?.inlineBoxEl
      || (openInlineDecisionId === entryId ? box.querySelector?.(`form.reply-inline[data-inline-box="${eid}"]`) : null);
    const ir = (inlineEl && !inlineEl.hidden && typeof inlineEl.getBoundingClientRect === "function")
      ? inlineEl.getBoundingClientRect()
      : null;
    const inlineVisible = !!(ir && ir.height > 0 && ir.bottom > sr.top && ir.top < sr.bottom);
    if (!inlineVisible && (mr.bottom <= sr.top || mr.top >= sr.bottom)) return null;
    return {
      atBottom: false,
      scrollTop: sc.scrollTop,
      anchorId: entryId,
      anchorOffset: mr.top - sr.top,
      ...(opts?.pinScreen ? { pinScreen: true, screenTop: mr.top } : null),
      ...(inlineVisible ? {
        inlineBoxId: entryId,
        inlineBoxOffset: ir.top - sr.top,
        ...(opts?.pinScreen ? { inlineBoxScreenTop: ir.top } : null),
      } : null),
    };
  }
  function captureCalicoPos(sc = viewScroller("calico"), opts = null) {
    if (!sc || sc.clientHeight <= 0) return null;
    const dist = sc.scrollHeight - sc.scrollTop - sc.clientHeight;
    const atBottom = !anchorWin && dist <= (opts?.exactBottom ? 2 : AT_BOTTOM_PX);
    const anc = !atBottom ? captureCalicoAnchor(sc) : null;
    return {
      atBottom,
      scrollTop: sc.scrollTop,
      fromBottom: sc.scrollHeight - sc.scrollTop,
      ...(anc || { anchorId: "", anchorOffset: 0 }),
      ...(opts?.pinScreen && typeof anc?.screenTop === "number" ? { pinScreen: true, screenTop: anc.screenTop } : null),
    };
  }
  function applyCalicoPos(sc, snap) {
    return ScrollController.restoreGeometry(sc, snap);
  }
  let syncCalicoResizeBaseline = () => {};
  let compensateCalicoAsyncAnchor = () => false;
  let reanchorCalicoOnViewportChange = () => {};
  let _inRenderSuper = false;
  let _calicoStreamAnchorDepth = 0;
  function preserveCalicoChromeAnchor(mutateFn) {
    if (_inRenderSuper) return mutateFn();
    const sc = view === "calico" ? viewScroller("calico") : null;
    if (!sc || sc.clientHeight <= 0 || isLayoutGliding() || isKbFlipActive() || vvTransitioning
      || calicoScrolling || calicoTouchActive || calicoInitialAnchor || activeJump || ScrollController.smoothScrolling) {
      return mutateFn();
    }
    const snap = calicoLayoutLock?.snap || ScrollController.activeRestore()
      || (ScrollController.canFollowContentBottom() && (isCalicoNearBottom(sc) || ScrollController.isAtTrackedBottom(sc))
        ? { atBottom: true, scrollTop: sc.scrollTop }
        : { ...ScrollController.captureReadingAnchor(sc), pinScreen: true, scrollTop: sc.scrollTop });
    const res = mutateFn();
    ScrollController.restoreGeometry(sc, snap);
    updateSuperJump(snap.atBottom ? { dist: 0 } : undefined);
    syncCalicoResizeBaseline();
    return res;
  }
  function withCalicoStreamScrollAnchor(targetEl, mutateFn, opts = {}) {
    if (_inRenderSuper || _calicoStreamAnchorDepth > 0 || opts.skipCalico) return mutateFn();
    const box = $("#super-thread");
    const inSuper = view === "calico" && box
      && (!targetEl || targetEl === box || box.contains?.(targetEl) || !!targetEl.closest?.("#super-thread"));
    const sc = inSuper ? box.parentElement : null;
    if (!sc || sc.clientHeight <= 0 || isLayoutGliding() || isKbFlipActive() || vvTransitioning
      || calicoTouchActive || calicoScrolling || ScrollController.smoothScrolling) {
      return mutateFn();
    }
    _calicoStreamAnchorDepth++;
    try {
      if (calicoInitialAnchor) {
        const r = mutateFn();
        applyInitialAnchor();
        return r;
      }
      if (activeJump) {
        const r = mutateFn();
        activeJump.scheduleRecheck?.();
        return r;
      }
      const restore = calicoLayoutLock?.snap || ScrollController.activeRestore();
      const lock = getCalicoScrollLock(box);
      const stick = !opts.skipStick && ScrollController.canFollowContentBottom()
        && (isCalicoNearBottom(sc) || ScrollController.isAtTrackedBottom(sc) || ScrollController.isForceBottomActive());
      const snap = restore || (stick ? { atBottom: true } : null)
        || (lock?.reason === "inline" && lock.entryId && captureEntryAnchor(sc, lock.entryId, { pinScreen: true, inlineBoxEl: lock.boxEl }))
        || ScrollController.captureReadingAnchor(sc);
      const r = mutateFn();
      if (snap) {
        if (snap.atBottom && !restore) {
          const overflow = findOverflowProtectedScrollTop(sc, box, null, null, { checkLastCalico: true });
          if (overflow) {
            ScrollController.releaseBottomStick({ cancelRAF: true });
            if (!overflow.stayPut) ScrollController.writeTop(sc, overflow.wantTop, { markMs: 120 });
            ScrollController.rememberReadingPosition(sc);
            updateSuperJump();
            return r;
          }
        }
        ScrollController.restoreGeometry(sc, snap);
        if (snap.atBottom) captureViewScroll("calico", null, navCur);
        updateSuperJump(snap.atBottom ? { dist: 0 } : undefined);
      }
      return r;
    } finally {
      _calicoStreamAnchorDepth--;
    }
  }
  function cancelCalicoLayoutLock() {
    const lock = calicoLayoutLock;
    if (!lock) return;
    calicoLayoutLock = null;
    if (lock.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(lock.raf);
    if (lock.timer) clearTimeout(lock.timer);
    if (lock.ro) try { lock.ro.disconnect(); } catch {}
    if (lock.app && lock.onEnd) lock.app.removeEventListener("transitionend", lock.onEnd);
  }
  function beginCalicoLayoutLock(snap, opts = {}) {
    if (!snap || view !== "calico") return;
    cancelCalicoLayoutLock();
    const sc = viewScroller("calico");
    if (!sc) return;
    const track = opts.trackTransition !== false;
    const dur = opts.duration || 460;
    const lock = { snap, raf: 0, timer: 0, ro: null, app: null, onEnd: null, until: performance.now() + dur };
    calicoLayoutLock = lock;
    if (!opts.skipInitialApply) {
      applyCalicoPos(sc, snap);
      updateSuperJump();
    }
    const finish = () => {
      if (calicoLayoutLock !== lock) return;
      cancelCalicoLayoutLock();
      if (view === "calico") {
        ScrollController.restoreGeometry(sc, snap);
        captureViewScroll("calico", null, navCur);
        updateSuperJump();
      }
    };
    if (!track) {
      if (typeof requestAnimationFrame === "function") {
        let sync = true;
        lock.raf = requestAnimationFrame(() => {
          lock.raf = 0;
          if (calicoLayoutLock !== lock) return;
          if (sync) { finish(); return; }
          if (_isGlideActive()) {
            if (view === "calico") applyCalicoPos(sc, snap);
            return;
          }
          finish();
        });
        sync = false;
      } else {
        finish();
      }
      return;
    }
    if (typeof ResizeObserver === "function") {
      lock.ro = new ResizeObserver(() => {
        if (calicoLayoutLock !== lock || view !== "calico") return;
        applyCalicoPos(sc, snap);
        updateSuperJump();
      });
      try { lock.ro.observe(sc); } catch {}
    }
    const appEl = $("#app");
    if (appEl) {
      lock.app = appEl;
      lock.onEnd = (ev) => {
        if (ev.target !== appEl || ev.propertyName !== "grid-template-columns") return;
        if (calicoLayoutLock !== lock) return;
        applyCalicoPos(sc, snap);
        updateSuperJump();
        if (typeof requestAnimationFrame === "function") {
          let sync = true;
          lock.raf = requestAnimationFrame(() => { if (sync) { finish(); return; } finish(); });
          sync = false;
        } else {
          finish();
        }
      };
      appEl.addEventListener("transitionend", lock.onEnd);
    }
    lock.timer = setTimeout(finish, dur + 40);
    if (typeof requestAnimationFrame === "function") {
      let frames = 0;
      const tick = () => {
        if (calicoLayoutLock !== lock || view !== "calico") return;
        applyCalicoPos(sc, snap);
        updateSuperJump();
        frames++;
        if (performance.now() >= lock.until || frames >= 45) {
          finish();
          return;
        }
        let sync = true;
        lock.raf = requestAnimationFrame(() => {
          if (sync) { finish(); return; }
          tick();
        });
        sync = false;
      };
      let sync = true;
      lock.raf = requestAnimationFrame(() => {
        if (sync) { finish(); return; }
        tick();
      });
      sync = false;
    }
  }
  function captureViewScroll(v = view, id = (v === "ext" ? extCur : current), idx = navCur) {
    if (!v) return null;
    if (v === "pane" && ($("#viewer")?.dataset.mode || curMode()) === "screen" && term?.buffer?.active) {
      const routeKey = routeKeyFor(v, id);
      const buf = term.buffer.active;
      const snap = {
        routeKey,
        atBottom: (buf.baseY - buf.viewportY) <= 2,
        scrollTop: buf.viewportY,
        termLine: buf.viewportY,
        anchorId: "",
        anchorOffset: 0,
      };
      if (typeof idx === "number") scrollByIdx.set(idx, snap);
      if (routeKey) scrollByRoute.set(routeKey, snap);
      return snap;
    }
    if (v === "calico" && activeThreadRoot) { // a topic is up: the main chat's place is where it was left
      const main = _topicFilterSavedMainPos && { ..._topicFilterSavedMainPos, routeKey: "calico", readCursorId: readCursorId || "" };
      if (main) scrollByRoute.set("calico", main);
      return main;
    }
    const sc = viewScroller(v);
    if (!sc || sc.clientHeight <= 0) return null;
    const dist = sc.scrollHeight - sc.scrollTop - sc.clientHeight;
    const atBottom = dist <= AT_BOTTOM_PX || (v === "calico" && todayOpen && pendingUnreadAnchorOnVisible); // at its end when Today covered it
    const routeKey = routeKeyFor(v, id);
    const snap = { routeKey, atBottom, scrollTop: sc.scrollTop, anchorId: "", anchorOffset: 0 };
    if (v === "calico") {
      snap.readCursorId = readCursorId || "";
      snap.wasUnreadAnchor = !!(calicoInitialAnchor?.mode === "unread" || calicoInitialAnchor?.mode === "unread-auto" || activeCalicoRestore?.unreadSep);
      if (!atBottom) {
        const anc = captureCalicoAnchor(sc);
        if (anc) {
          snap.anchorId = anc.anchorId;
          snap.anchorOffset = anc.anchorOffset;
          if (typeof anc.blockOffset === "number") {
            snap.blockPath = anc.blockPath;
            snap.blockTag = anc.blockTag;
            snap.blockOffset = anc.blockOffset;
            snap.blockScreenTop = anc.blockScreenTop;
            snap.inUfBody = !!anc.inUfBody;
          }
          if (anc.fallbacks) snap.fallbacks = anc.fallbacks;
          if (anc.fallbackIds) snap.fallbackIds = anc.fallbackIds;
        }
      }
    }
    if (typeof idx === "number") scrollByIdx.set(idx, snap);
    if (routeKey) scrollByRoute.set(routeKey, snap);
    return snap;
  }
  function restoreSimpleScroll(el, snap) {
    if (!el || !snap) return;
    const apply = () => {
      if (el.clientHeight <= 0) return;
      markProgrammaticScroll();
      el.scrollTop = snap.atBottom ? el.scrollHeight : snap.scrollTop;
    };
    apply();
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(apply);
  }
  let scrollEndTimer = 0;
  function scheduleScrollSettleCapture(delayMs) {
    clearTimeout(scrollEndTimer);
    scrollEndTimer = setTimeout(() => {
      scrollEndTimer = 0;
      if (!booted || !view || performance.now() < programmaticScrollUntil) return;
      captureViewScroll(view, view === "ext" ? extCur : current, navCur);
    }, delayMs);
  }
  function captureOnScrollSettle(ev) {
    if (!booted || !view || performance.now() < programmaticScrollUntil) return;
    const sc = viewScroller(view);
    if (!sc || ev.target !== sc || sc.clientHeight <= 0) return;
    scheduleScrollSettleCapture(120);
  }
  if ("onscrollend" in window) {
    document.addEventListener("scroll", (ev) => {
      if (!scrollEndTimer) return;
      const sc = viewScroller(view);
      if (sc && ev.target === sc) { clearTimeout(scrollEndTimer); scrollEndTimer = 0; }
    }, { capture: true, passive: true });
    document.addEventListener("scrollend", captureOnScrollSettle, { capture: true, passive: true });
  } else {
    document.addEventListener("scroll", (ev) => {
      if (!booted || !view || performance.now() < programmaticScrollUntil) return;
      const sc = viewScroller(view);
      if (!sc || ev.target !== sc) return;
      scheduleScrollSettleCapture(140);
    }, { capture: true, passive: true });
  }

  function syncHistoryIndex() {
    if (typeof history.state?.calicoIdx === "number") {
      navCur = history.state.calicoIdx;
    } else {
      navCur = booted ? navCur + 1 : 0;
      history.replaceState({ ...(history.state || {}), calicoIdx: navCur }, "");
    }
  }
  function replaceHash(hash) {
    history.replaceState({ ...(history.state || {}), calicoIdx: navCur }, "", hash);
  }
  // A new step in the history without route(): the caller has already shown what hash names.
  function pushHash(hash) {
    history.pushState({ calicoIdx: ++navCur }, "", hash);
  }
  function fallbackHash() {
    if (!narrow()) return "#/calico";
    if (view === "pane") {
      const v = find(current);
      if (v && isCalicoOwned(v)) return "#/calico";
    } else if (view === "ext" && extCur?.startsWith("h:")) {
      const h = hist.find((x) => x.id === extCur.slice(2));
      if (h && (h.name === ROUTER || getWorkerLookup().byName.has(h.name))) return "#/calico";
    }
    return "#/";
  }
  function goBack(replaceAtRoot = false) {
    if (navCur > 0) {
      history.back();
      return;
    }
    const dest = fallbackHash();
    if (location.hash === dest || (!location.hash && dest === "#/")) return;
    if (replaceAtRoot) { replaceHash(dest); route(); }
    else location.hash = dest;
  }
  document.addEventListener("click", (e) => {
    if (e.target.closest(".back")) { e.preventDefault(); goBack(); return; }
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target.closest('a[href^="#/"]');
    if (a && a.getAttribute("href") === location.hash) e.preventDefault();
  });

  let calicoMounted = false;
  let calicoBgHydrated = false;
  let calicoBgRAF = 0;
  let lastSuperFastSig = "";
  let paneOpenSeq = 0;
  let lastRenderedPaneId = "";
  function setCalicoParked(parked) {
    const col = $("#v-calico");
    if (!col) return;
    if (parked) {
      if (typeof finishDrawerGlide === "function") finishDrawerGlide(true);
      if (typeof syncComposerSuggest === "function") syncComposerSuggest({ ui: 1 });
      clearSuperEnterMarks($("#super-thread"));
      clearSuperFlipMarks($("#super-thread"));
      gmIn(col, "");
      if (calicoMounted || (!col.hidden && superBodyKey)) {
        calicoMounted = true;
        if (col.hidden || !col.classList.contains("is-parked")) {
          col.hidden = false;
          col.classList.add("is-parked");
          col.setAttribute("aria-hidden", "true");
        }
      } else if (!col.hidden || col.classList.contains("is-parked")) {
        col.hidden = true;
        col.classList.remove("is-parked");
        col.removeAttribute("aria-hidden");
      }
      flushParkedSuperRows(true);
    } else {
      const wasParked = col.classList.contains("is-parked");
      calicoMounted = true;
      if ("inert" in col && col.inert) col.inert = false;
      if (!col.hidden && !wasParked) return unparkNearViewportRows(viewScroller("calico"));
      col.hidden = false;
      col.classList.remove("is-parked");
      col.removeAttribute("aria-hidden");
      if (wasParked) syncHtmlCardsOnShow(col);
      if (wasParked && typeof isIOSWebKit === "function" && isIOSWebKit()) {
        // Force WebKit to refresh hit-test & compositor layer geometry when returning to #/calico.
        void col.offsetHeight;
        reconcileMobileViewportAfterReturn();
      }
      unparkNearViewportRows(viewScroller("calico"));
    }
  }
  function computeSuperFastSig(allEntries = null) {
    const entries = allEntries || chatEntries();
    const r = sup.router || {};
    const pend = activePending();
    return [
      entriesFingerprint(entries),
      r.status || "",
      r.replied ? 1 : 0,
      r.turn_kind || "",
      r.queued_chat ? 1 : 0,
      r.activity || "",
      r.alive ? 1 : 0,
      r.context || 0,
      r.handover ? 1 : 0,
      r.dreaming ? 1 : 0,
      r.pending ? 1 : 0,
      r.kind || "",
      r.model || "",
      r.effort || "",
      sup.paused ? 1 : 0,
      routerQueued() || 0,
      msgStatesFingerprint(sup.msg_states),
      workerStateFingerprint(),
      superThreadWorkerFingerprint(),
      pend.map((p) => `${p.id}:${pendingKindOf(p)}`).join(","),
      todoSig(),
      clapLocalFingerprint(),
      downvoteLocalFingerprint(),
      pendingChatDeleteSig(),
      delegateDecisionPrefSig(),
      thinkingPhrasePrefSig(),
      readCursorId || "",
      topicReadsSig(),
      sessionUnreadMarkerId || "",
      olderShowRow ? 1 : 0,
      dismissedLocal.size ? [...dismissedLocal].join(",") : "",
      pickedReplyOpts.size ? [...pickedReplyOpts.entries()].map(([k, v]) => `${k}:${v.sending ? 1 : 0}:${v.state || "picked"}:${v.text}`).join(",") : "",
      openInlineDecisionId || "",
      activeThreadRoot || "",
      dayBounds(),
    ].join("|");
  }

  let pendingJumpEntry = null, pendingJumpOpts = null;

  var _calicoLayoutRAF = 0;
  var _calicoLayoutPending = { topHeight: false, unreadAnchor: null, focusInput: false, notebookScrollEdge: false };
  function cancelCalicoLayoutBatch() {
    if (_calicoLayoutRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(_calicoLayoutRAF);
    }
    _calicoLayoutRAF = 0;
    _calicoLayoutPending.topHeight = false;
    _calicoLayoutPending.unreadAnchor = null;
    _calicoLayoutPending.focusInput = false;
    _calicoLayoutPending.notebookScrollEdge = false;
  }
  function flushCalicoLayoutBatch() {
    const needTopH = _calicoLayoutPending.topHeight;
    const pendingAnchor = _calicoLayoutPending.unreadAnchor;
    const anchorJob = pendingAnchor?.seq === ScrollController.progSeq ? pendingAnchor : null;
    const needFocus = _calicoLayoutPending.focusInput;
    const needNotebookEdge = _calicoLayoutPending.notebookScrollEdge;
    _calicoLayoutPending.topHeight = false;
    _calicoLayoutPending.unreadAnchor = null;
    _calicoLayoutPending.focusInput = false;
    _calicoLayoutPending.notebookScrollEdge = false;

    // ── READ PHASE: gather all layout metrics before any DOM write ──
    let topH = 0;
    if (needTopH) {
      topH = Math.round($("#v-calico .calico-top")?.offsetHeight || 0);
    }
    let preRead = null;
    if (anchorJob && view === "calico" && anchorJob.scroller) {
      const sc = anchorJob.scroller;
      const box = anchorJob.box;
      const ch = sc.clientHeight;
      const sepEl = ch > 0 && sessionUnreadMarkerId ? $("#unread-sep", box) : null;
      const firstEl = ch > 0 && sessionUnreadMarkerId ? findUnreadRowEl(box, sessionUnreadMarkerId) : null;
      preRead = {
        clientHeight: ch,
        scrollHeight: ch > 0 ? sc.scrollHeight : 0,
        scrollTop: ch > 0 ? sc.scrollTop : 0,
        scRect: ch > 0 && typeof sc.getBoundingClientRect === "function" ? sc.getBoundingClientRect() : null,
        sepEl,
        firstEl,
        sepRect: (sepEl && firstEl && typeof sepEl.getBoundingClientRect === "function") ? sepEl.getBoundingClientRect() : null,
      };
    }

    const notebookMore = needNotebookEdge ? readNotebookScrollEdge() : null;

    // ── WRITE PHASE: apply style & scroll updates without interleaved reads ──
    writeNotebookScrollEdge(notebookMore);
    if (needTopH && topH > 0 && typeof syncCalicoTopHeight === "function") {
      syncCalicoTopHeight(topH);
    }
    if (anchorJob?.seq === ScrollController.progSeq && view === "calico" && typeof applySuperUnreadAnchorScrollNow === "function") {
      applySuperUnreadAnchorScrollNow(anchorJob.scroller, anchorJob.box, anchorJob.allEntries, anchorJob.forceBottom, preRead);
    }
    if (needFocus && view === "calico" && shouldAutoFocusInput()
      && ($("#super-search")?.hidden ?? true)
      && !activeThreadRoot && !activeWorkerKey && !openInlineDecisionId
      && !document.querySelector?.("dialog[open]")
      && $("#login")?.hidden !== false) {
      const ae = document.activeElement;
      const inp = superInputEl();
      if (inp && ae !== inp && !isEditableActiveElement(ae)) {
        inp.focus?.({ preventScroll: true });
      }
    }
  }
  function isEditableActiveElement(el) {
    if (!el || el === document.body || el === document.documentElement) return false;
    const tag = String(el.tagName || "").toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
    if (el.isContentEditable) return true;
    const ce = el.getAttribute?.("contenteditable");
    return ce === "" || ce === "true" || ce === "plaintext-only";
  }
  function scheduleCalicoLayoutBatch(job = {}) {
    if (job.topHeight) _calicoLayoutPending.topHeight = true;
    if (job.unreadAnchor) _calicoLayoutPending.unreadAnchor = { ...job.unreadAnchor, seq: ScrollController.progSeq };
    if (job.focusInput) _calicoLayoutPending.focusInput = true;
    if (job.notebookScrollEdge) _calicoLayoutPending.notebookScrollEdge = true;
    if (typeof requestAnimationFrame === "function") {
      if (!_calicoLayoutRAF) {
        let fired = false;
        const id = requestAnimationFrame(() => {
          fired = true;
          _calicoLayoutRAF = 0;
          flushCalicoLayoutBatch();
        });
        if (!fired) _calicoLayoutRAF = id;
      }
      return;
    }
    flushCalicoLayoutBatch();
  }

  function route() {
    if (view !== undefined) dropAsks(); // undefined: boot (20) draws the same page again
    closePick();
    closeDirPick(false);
    if (chpOpen) closeCalicoHeadPop();
    // 11a: the sidebar's preview stays over the route it opened on; any other hash closes it (a session link too).
    if (typeof projCloseSidePreview === "function") projCloseSidePreview(location.hash);
    const prevView = view, prevId = view === "ext" ? extCur : current, prevIdx = navCur;
    const wasExistingIdx = typeof history.state?.calicoIdx === "number";
    syncHistoryIndex();
    let h = location.hash;
    let next = null, id = null, autoHashTab = "", prefsHashTab = "", calicoHashTopic = "", hashToday = null;
    const fromCite = h.startsWith("#/s/");
    if (fromCite) {
      h = sessionCiteRoute(h);
      replaceHash(h);
    }
    if (h.startsWith("#/w/")) {
      const wName = decodeURIComponent(h.slice(4)).trim();
      const livePane = wName ? paneOf(wName) : "";
      const supW = wName ? getWorkerLookup().byName.get(wName) : null;
      // A known worker's archive is its own (archiveForWorker); one the Hub no longer lists, by its handle alone.
      const pastH = !livePane && wName ? ((supW ? archiveForWorker(supW) : workerHist(wName, 0)) || null) : null;
      next = "calico";
      h = "#/calico";
      replaceHash(h);
      if (wName) {
        pendingOpenWorker = { worker: wName, paneId: livePane || "", histId: pastH?.id || "" };
      }
    } else if (h.startsWith("#/p/")) { next = "pane"; id = decodeURIComponent(h.slice(4)); }
    else if (h.startsWith("#/x/")) {
      next = "ext"; id = decodeURIComponent(h.slice(4));
      const pane = restoredExtPane(id); // its conversation runs in a pane now: the page, draft and files are that pane's
      if (pane) {
        next = "pane"; id = pane; h = "#/p/" + encodeURIComponent(pane);
        replaceHash(h);
      }
    }
    else if (h.startsWith("#/h/")) { next = "ext"; id = "h:" + decodeURIComponent(h.slice(4)); }
    else if (h.startsWith("#/s/")) { next = "ext"; id = "s:" + h.slice(4); }
    else if (h === "#/file" || h.startsWith("#/file?")) { next = "file"; id = h.slice(6); }
    else if (h === "#/calico" || h.startsWith("#/calico?")) {
      next = "calico";
      if (h.startsWith("#/calico?")) {
        const q = new URLSearchParams(h.slice(9));
        calicoHashTopic = String(q.get("topic") || "").trim();
        if (q.get("view") === "today") hashToday = q.get("date") || "";
      }
    }
    else if (h === "#/auto" || h.startsWith("#/auto?")) { next = "auto"; autoHashTab = parseAutoHashTab(h); }
    else if (h === "#/devices") next = "devices";
    else if (h === "#/new") next = "new"; // 07g: a new session's blank chat
    else if (h === "#/projects" || h.startsWith("#/projects/")) { next = "projects"; if (typeof projRoute === "function") projRoute(h); }
    else if (h === "#/prefs" || h.startsWith("#/prefs?")) { next = "prefs"; prefsHashTab = typeof parsePrefsHashTab === "function" ? parsePrefsHashTab(h) : ""; }
    else if (!narrow()) {
      // Desktop has no empty home: reopen where you were on fresh launch, else Calico.
      let dest = "#/calico";
      if (!booted && !h) {
        const last = store.get("last", "#/calico");
        const ok = last.startsWith("#/p/") ? !!find(decodeURIComponent(last.slice(4))) : /^#\/(calico|auto|devices|projects|prefs)$/.test(last);
        if (ok) dest = last;
      }
      replaceHash(dest);
      h = dest;
      if (h.startsWith("#/p/")) { next = "pane"; id = decodeURIComponent(h.slice(4)); }
      else next = h.slice(2);
    }
    if (typeof splitRoute === "function" && splitRoute(h, next)) return;
    if (next && next !== "file" && !SIDE_PAGE && !SPLIT_PAGE) store.set("last", next === "auto" ? "#/auto" : next === "prefs" ? "#/prefs" : next === "calico" ? "#/calico" : h);
    if (next === view && id === (next === "ext" ? extCur : current)) {
      if (next === "auto" && autoHashTab && autoHashTab !== autoTab) {
        if (performance.now() >= programmaticScrollUntil) captureViewScroll("auto", null, navCur);
        autoTab = autoHashTab;
        store.set("autoTab", autoTab);
        openAuto(scrollByRoute.get("auto:" + autoTab) || null);
      } else if (next === "prefs" && prefsHashTab && typeof setPrefsTab === "function") {
        setPrefsTab(prefsHashTab);
      } else if (next === "calico" && pendingOpenWorker) {
        const wantWorker = pendingOpenWorker;
        pendingOpenWorker = null;
        if (activeThreadRoot) syncTopicFilterHash(activeThreadRoot); // beside the topic shown
        else if (todayOpen) replaceHash(todayHash());
        openWorkerDrawer(wantWorker);
      } else if (next === "calico" && pendingOpenThread?.rootId) {
        const wantThread = pendingOpenThread;
        pendingOpenThread = null;
        openThreadDrawer(wantThread.rootId, wantThread.focusId || "", wantThread.focusId || "", wantThread);
      } else if (next === "calico" && pendingOpenThread?.topic) {
        const wantTopic = pendingOpenThread.topic;
        pendingOpenThread = null;
        openTopicByTitle(wantTopic);
      } else if (next === "calico" && pendingJumpEntry) {
        const wantEntry = pendingJumpEntry;
        const wantOpts = pendingJumpOpts;
        pendingJumpEntry = null;
        pendingJumpOpts = null;
        jumpToEntry(wantEntry, wantOpts || undefined);
      } else if (next === "calico" && hashToday !== null) {
        if (!todayOpen || hashToday !== todayDate) openToday(hashToday, { skipHash: true }); // Back comes here twice (popstate, hashchange)
        else clearPendingTopicSwitch({ cancel: true }); // back at Today, a topic was on its way
      } else if (next === "calico" && calicoHashTopic && !isSameActiveTopicTarget(calicoHashTopic, calicoHashTopic) && !cachePreAuth) {
        openHashTopic(calicoHashTopic);
      } else if (next === "calico" && calicoHashTopic) {
        clearPendingTopicSwitch({ cancel: true }); // back at the topic shown, another was on its way
      } else if (next === "calico" && todayOpen) {
        closeToday({ skipHash: true });
      } else if (next === "calico" && (_topicFilterHashSynced || pendingTopicSwitch)) {
        exitTopicFilter({ skipHash: true });
      }
      if (fromCite) revealSideRow(h);
      resetWideKeyboardInsetsOnRoute();
      return;
    }
    // Snapshot the departing view right before its DOM is hidden/parked.
    const covered = prevView === "calico" && !!pendingTopicSwitch?.skelEl;
    if (covered) clearPendingTopicSwitch({ cancel: true, rerender: false }); // the place kept is the list's, not the skeleton's
    if (prevView && (covered || performance.now() >= programmaticScrollUntil)) {
      captureViewScroll(prevView, prevId, prevIdx);
    }
    if (next === "file" || prevView === "file") cancelPendingLazyFileOpen();
    if ($("#app").classList.contains("has-file") && (next === "file" || !isDesktopDrawerViewport())) closeFilePane({ immediate: next === "file" });
    if ((next !== prevView || id !== prevId) && !(next === "calico" && pendingOpenWorker)) {
      cancelPendingLazyWorkerOpen();
      cancelPendingLazyLightbox();
      if (activeWorkerKey) closeWorkerDrawer({ immediate: true });
    }
    if (typeof closeSelectionBar === "function" && (view !== next || prevId !== id)) closeSelectionBar();
    if (prevView === "pane" || prevView === "ext") dropSessJumps(); // not boot's re-route
    if (view === "ext" && (next !== "ext" || id !== extCur)) closeExt();
    if (view === "pane" && (next !== "pane" || id !== current)) { resetPaneMode(); closeStream(); }
    if (view === "auto" && next !== "auto") { clearInterval(autoTimer); clearMemoryHighlights(); disconnectInboxObserver(); }
    if (view === "devices" && next !== "devices") { clearInterval(devTimer); devTimer = 0; disconnectDevAgentsObserver(); }
    if (view === "prefs" && next !== "prefs") { stopPhrasePreview(); }
    if (view === "projects" && next !== "projects") { closeProjectModal(); projCloseSession(); }
    if (prevView === "calico" && next !== "calico") {
      if (replyTo?.mode === "supplement" && isSuperComposerEmpty()) setReply(null);
      if (activeThreadRoot) {
        threadByIdx.set(prevIdx, {
          rootId: activeThreadRoot,
          anchorId: activeThreadAnchor,
          fallbackTopic: _topicFilterFallbackTopic,
          snap: saveViewScrollPos(viewScroller("calico")),
        });
      } else {
        threadByIdx.delete(prevIdx);
      }
    }
    if (next !== "calico") {
      cancelCalicoLayoutBatch();
      if (calicoBgRAF && typeof cancelAnimationFrame === "function") {
        cancelAnimationFrame(calicoBgRAF);
        calicoBgRAF = 0;
      }
      endCalicoUserScroll(true);
      clearScrollReadTimer();
      ScrollController.resetOnRouteLeave();
      skippedUnreadReturn = null;
      jumpReturnOrigin = null;
      preservedUpdateUnreadMarkerId = "";
      pendingUnreadAnchorOnVisible = false;
      pendingResumeAnchor = false;
      pendingOpen = false;
      if (superSearchOpen) closeSuperSearchFn?.(false);
      else hideSearchPanel();
      closeCalicoMenus();
      stopRouterHealthTick();
      drawerShell().closeAllForRouteLeave();
    }
    if (next !== "pane" || id !== current) disarmInterrupt("detail");
    // extCur is set here, before the sidebar sync below, so the session row highlights and pins now.
    view = next; current = next === "ext" ? null : id; extCur = next === "ext" ? id : null;
    if (typeof syncReplyOutputRoute === "function") syncReplyOutputRoute();
    if (prevView === "projects" && next !== "projects" && typeof projSideSync === "function") projSideSync();
    if (typeof syncSplitRoute === "function") syncSplitRoute();
    // Opening a pane settles its unread-done / error cue across devices.
    if (next === "pane" && id) markPaneSeen(id);
    syncPaneView();
    liveRevealTarget = next === "pane" || (next === "ext" && !id.startsWith("h:")) ? id : null;
    if (next === "auto" && autoHashTab) {
      autoTab = autoHashTab;
      store.set("autoTab", autoTab);
    }
    if (next === "prefs" && prefsHashTab && typeof prefsTab !== "undefined") {
      prefsTab = prefsHashTab;
      store.set("prefsTab", prefsTab);
    }
    const nextKey = routeKeyFor(next, id);
    const byIdx = wasExistingIdx ? scrollByIdx.get(navCur) : null;
    const saved = (byIdx && byIdx.routeKey === nextKey ? byIdx : null)
      || (next === "calico" || next === "auto" || next === "devices" || next === "prefs" || next === "file" ? scrollByRoute.get(nextKey) : null);

    document.body.classList.toggle("reading-file", next === "file");
    document.body.classList.toggle("show-main", !!next);
    ensureDockedSidebarInteractive();
    const colEl = $("#v-calico");
    const wasCalicoParked = !!colEl?.classList?.contains("is-parked");
    // Sync notebook state before showing #v-calico to avoid layout flash.
    if (next === "calico") {
      if (typeof armNotebookColdLoad === "function") armNotebookColdLoad();
      syncNotebookVisibility({ immediate: true });
    }
    setCalicoParked(next !== "calico");
    if (typeof messageActions !== "undefined") messageActions.syncView();
    syncDrawerScrimsForViewport({ force: next === "calico" && !drawerShell().isAnyRightOpen() });
    $("#v-auto").hidden = next !== "auto";
    $("#v-devices").hidden = next !== "devices";
    const projView = $("#v-projects");
    if (projView) projView.hidden = next !== "projects";
    const newView = $("#v-new");
    if (newView) newView.hidden = next !== "new";
    $("#v-prefs").hidden = next !== "prefs";
    $("#v-ext").hidden = next !== "ext";
    $("#detail").hidden = next !== "pane";
    // After #detail shows, so a restored draft measures its height. Both park first: a conversation going from one
    // composer to the other (its outside or ended page and its pane) arrives whole.
    paneComposer?.park();
    xComposer?.park();
    paneComposer?.syncScope();
    xComposer?.syncScope();
    if (typeof ncSyncScope === "function") ncSyncScope();
    if (typeof syncSidePanel === "function") syncSidePanel();
    $("#v-file").hidden = next !== "file";
    resetWideKeyboardInsetsOnRoute();
    if (prevView === "calico" && next !== "calico") syncNotebookVisibility({ immediate: true });
    if (!sideRenderedOnce || !syncSideActive()) {
      renderSide();
    }
    if (fromCite) revealSideRow(h);
    if (next === "calico") {
      if (_lastCalicoTopH <= 0) scheduleCalicoLayoutBatch({ topHeight: true });
      const wantWorker = pendingOpenWorker;
      pendingOpenWorker = null;
      const wantThread = pendingOpenThread;
      pendingOpenThread = null;
      const wantEntry = pendingJumpEntry;
      const wantEntryOpts = pendingJumpOpts;
      pendingJumpEntry = null;
      pendingJumpOpts = null;
      const savedThread = !wantThread && !wantEntry && !wantWorker && wasExistingIdx ? threadByIdx.get(navCur) : null;
      // A topic to show is drawn at once, the main chat not before it is gone back to.
      if (wantThread?.rootId) openThreadDrawer(wantThread.rootId, wantThread.focusId || "", wantThread.focusId || "", { ...wantThread, immediate: true });
      else if (wantThread?.topic) openTopicByTitle(wantThread.topic, { immediate: true });
      else if (savedThread?.rootId) openThreadDrawer(savedThread.rootId, "", savedThread.anchorId, { fallbackTopic: savedThread.fallbackTopic, immediate: true, focusInput: false, ...(savedThread.snap?.atBottom ? { ignoreSavedPos: true } : { restoreSnap: savedThread.snap }) });
      else if (calicoHashTopic && !wantEntry && !wantWorker) openHashTopic(calicoHashTopic, true);
      else if (hashToday !== null && !wantEntry && !wantWorker) openToday(hashToday, { skipHash: true, immediate: true });
      if (activeThreadRoot && saved && !saved.atBottom) _topicFilterSavedMainPos = saved;
      const superEl = $("#super-thread");
      const sc = superEl?.parentElement || null;
      const needRebuild = !superBodyKey || (canPatchSuperDom(superEl) && !superEl?.firstElementChild);
      const allEntries = chatEntries();
      const unreadNow = computeUnreadInfo(allEntries, readCursorId);
      const curCursorN = entryIdNum(readCursorId);
      const savedCursorN = entryIdNum(saved?.readCursorId);
      const savedAnchorN = entryIdNum(saved?.anchorId);
      const preferUnreadAnchor = !saved || saved.atBottom
        || (!wasExistingIdx && shouldDockUnread(unreadNow))
        || (saved.wasUnreadAnchor && curCursorN > 0 && savedAnchorN > 0 && savedAnchorN <= curCursorN)
        || (savedCursorN > 0 && curCursorN > savedCursorN);
      const fastSig = wasCalicoParked && !needRebuild ? computeSuperFastSig(allEntries) : "";
      const parkedUnchanged = wasCalicoParked && !needRebuild && fastSig === lastSuperFastSig && !!sc && sc.clientHeight > 0;
      const canSkipSuperRender = parkedUnchanged && (
        !preferUnreadAnchor
        || (unreadNow.count === 0 && (sc.scrollHeight - sc.scrollTop - sc.clientHeight) <= AT_BOTTOM_PX)
      );
      if (activeThreadRoot) syncCalicoResizeBaseline();
      else if (canSkipSuperRender) {
        unreadAnchorApplied = true;
        if (preferUnreadAnchor) {
          ScrollController.setBottomStick(true);
          scrollByRoute.delete("calico");
          if (typeof navCur === "number") scrollByIdx.delete(navCur);
          ScrollController.clearRestore();
        }
        syncCalicoResizeBaseline();
        updateSuperJump();
        if (typeof syncComposerSuggest === "function") syncComposerSuggest({ ui: 1 });
      } else if (!preferUnreadAnchor) {
        unreadAnchorApplied = true;
        renderSuper({ force: needRebuild, restore: saved });
      } else {
        scrollByRoute.delete("calico");
        if (typeof navCur === "number") scrollByIdx.delete(navCur);
        ScrollController.clearRestore();
        skippedUnreadReturn = null;
      jumpReturnOrigin = null;
        unreadAnchorApplied = false;
        sessionUnreadMarkerId = preservedUpdateUnreadMarkerId || "";
        renderSuper({ force: needRebuild, unreadAnchor: true, opened: true });
      }
      if (!cachePreAuth) {
        if (calicoBgHydrated && typeof requestAnimationFrame === "function") {
          if (calicoBgRAF) cancelAnimationFrame(calicoBgRAF);
          calicoBgRAF = requestAnimationFrame(() => {
            calicoBgRAF = 0;
            if (view !== "calico" || cachePreAuth) return;
            renderTarget(true);
            loadNotebook(false);
          });
        } else {
          calicoBgHydrated = true;
          renderTarget(true);
          loadNotebook(false);
        }
      }
      if (wantWorker) {
        openWorkerDrawer(wantWorker);
      } else if (wantEntry) {
        if (typeof requestAnimationFrame === "function") {
          ScrollController.scheduleFrame(() => jumpToEntry(wantEntry, wantEntryOpts || undefined));
        } else {
          jumpToEntry(wantEntry, wantEntryOpts || undefined);
        }
      }
      if (shouldAutoFocusInput() && ($("#super-search")?.hidden ?? true) && !activeThreadRoot && !activeWorkerKey && !openInlineDecisionId && !wantEntry) {
        scheduleCalicoLayoutBatch({ focusInput: true });
      }
    }
    if (!cachePreAuth) {
      if (next === "auto") openAuto(saved);
      if (next === "devices") openDevices(saved);
      if (next === "projects") openProjects();
      if (next === "new" && typeof ncOpen === "function") ncOpen();
      if (next === "prefs") (typeof openPrefs === "function" ? openPrefs(saved) : renderPrefs(saved));
      if (next === "file") openWideFile(id, saved);
      if (next === "ext") openExt(id, saved);
      if (next === "pane") {
        $("#gone").hidden = true;
        const paneChanged = lastRenderedPaneId !== id;
        lastRenderedPaneId = id;
        if (paneChanged) clearDetailModel(true);
        syncDetailEntryPeek(id);
        applyMode();
        renderHead();
        const m = curMode();
        if (paneChanged) {
          $("#log").textContent = "";
          // In any mode: the last pane's transcript (and plan) must not be redrawn once this one turns to chat.
          resetChat();
          if (m === "chat") {
            if (!threadCache.has("p:" + id)) $("#thread").innerHTML = SKELETON;
          } else if (m === "screen") {
            resetScreen();
          }
        }
        const seq = ++paneOpenSeq;
        const startPane = () => {
          if (seq !== paneOpenSeq || view !== "pane" || current !== id) return;
          if (!paneChanged && m === "screen") resetScreen();
          openStream(saved);
        };
        if (typeof requestAnimationFrame === "function") requestAnimationFrame(startPane);
        else startPane();
        if (shouldAutoFocusInput() && !SPLIT_PAGE && !splitPassive) paneInputEl().focus({ preventScroll: true });
      }
    }
    syncQuotaContext();
    if (toastHost?.children?.length > 0) syncToastTopOffset(toastHost);
    if (prevView !== undefined && (prevView !== next || ((next === "pane" || next === "ext") && id !== prevId))) {
      const vEl = (v) => v ? $(v === "pane" ? "#detail" : "#v-" + v) : (narrow() ? $(".side") : 0);
      if (prevView !== next) gmIn(vEl(prevView), "");
      gmIn(vEl(next), "is-gm-in", 1);
    }
  }
  addEventListener("popstate", () => {
    if (handleDrawerPopState()) return;
    route();
  });
  addEventListener("hashchange", route);
  addEventListener("resize", () => { if (booted && !view && !narrow()) route(); });

