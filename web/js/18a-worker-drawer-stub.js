  // ───────────────────────────── worker drawer: what the page itself needs of it; the drawer is /app-worker.js, loaded as it first opens
  const wdDrawer = $("#worker-drawer");
  const wdModelEl = $("#wd-model");
  const wdViewerEl = $("#wd-viewer");
  const wdThreadEl = $("#wd-thread");
  if (wdThreadEl) wdThreadEl._live = workerLiveCtx; // its tail is the open worker's

  let wdStream = null; // the terminal's; its chat is a view on the pane's feed (11-chat-feed)
  let wdLastLive = null;
  const wdHistoryEarlier = new Map();
  const wdHistoryFetchedAt = new Map();
  function keepWdEarlier(cacheKey, earlier) {
    if (!cacheKey) return;
    const val = Number(earlier) || 0;
    wdHistoryEarlier.delete(cacheKey);
    if (val > 0) {
      wdHistoryEarlier.set(cacheKey, val);
      while (wdHistoryEarlier.size > 24) wdHistoryEarlier.delete(wdHistoryEarlier.keys().next().value);
    }
  }
  // A Hub let go (01's releaseHub): what its logs left here, by any view's key its ids or machines mark ("!" + key, as
  // 00's tagged), goes with it: log, plan, pages and freshness. Other Hubs' and this Hub's stay. So do the reads its
  // chats still wait on, by their key or address (its mark the same, never by the Hubs linked now): a page back (its
  // paging starts over, as for another transcript), the list of my messages, a run's steps. Their answers land nowhere.
  function dropHubThreads(key) {
    const ofHub = (k) => !!k && k.split("!").slice(1).some((s) => s.startsWith(key) && /^([:/?#&]|$)/.test(s.slice(key.length)));
    const via = (url) => !!url && ofHub(decodeURIComponent(url));
    for (const m of [threadCache, threadPlanCache, threadEarlierCache, wdHistoryEarlier, wdHistoryFetchedAt]) {
      for (const k of m.keys()) if (ofHub(k)) m.delete(k);
    }
    for (const el of ["#thread", "#wd-thread", "#x-thread"].map((s) => $(s))) {
      if (!el) continue;
      if (el._earlierURL && (ofHub(el._earlierIdentity) || via(el._earlierURL(1)))) {
        const id = el._earlierIdentity;
        el._earlierIdentity = "";
        resetEarlier(el, el._earlierURL, id);
        syncEarlierRow(el, "none");
      }
      const card = sessCardOf(el);
      for (const url of card?.ovCache?.keys() || []) if (via(url)) card.ovCache.delete(url);
      if (card && via(card.ovURL)) clearSessCard(card);
      if (el._workSteps && el._workURL && via(el._workURL({ block: "" }))) el._workSteps = new Map();
    }
  }
  const wdMoreState = { cwdText: "", rawCwd: "" };
  let wdTerm = null;
  function formatLocalizedStepText(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    return s.replace(/\b(\d+)\s*\/\s*(\d+)\s*steps?\b/gi, (_, d, tot) =>
      tx("worker.todoSteps", "{done}/{total} 步", { done: d, total: tot }),
    );
  }
  function parseWorkerTodoMsg(m) {
    if (m?.kind !== "tool" || m.error || (!Array.isArray(m.plan_steps) && !tlIsPlanToolName(m.name))) return null;
    const items = [];
    const read = (steps) => {
      if (!Array.isArray(steps)) return;
      for (const s of steps) {
        const title = String(s?.title || s?.content || s?.step || s?.activeForm || "").trim();
        if (!title) continue;
        const st = String(s.status || "").trim().toLowerCase();
        const status = (st === "done" || st === "completed") ? "done"
          : (st === "in_progress" || st === "running" || st === "active") ? "active"
          : (st === "skipped" || st === "cancelled" || st === "canceled") ? "skipped"
          : (st === "failed" || st === "error") ? "failed"
          : "pending";
        items.push({ title, status, start: Number(s.started_at), end: Number(s.ended_at) });
      }
    };
    read(m.plan_steps);
    const detail = String(m.detail || "").trim();
    if (!items.length && detail) {
      for (const rawLine of detail.split("\n")) {
        const ln = rawLine.trim();
        const mm = ln.match(/^\[(x|>| |-|!)\]\s+(.+)$/i);
        if (!mm) continue;
        const mark = mm[1].toLowerCase();
        const status = mark === "x" ? "done"
          : mark === ">" ? "active"
          : mark === "-" ? "skipped"
          : mark === "!" ? "failed"
          : "pending";
        items.push({ title: mm[2].trim(), status });
      }
    }
    if (!items.length) {
      const rawJson = String(m.detail || m.input || "").trim();
      if (rawJson.startsWith("{") || rawJson.startsWith("[")) {
        try {
          const parsed = JSON.parse(rawJson);
          read(Array.isArray(parsed) ? parsed : (parsed?.steps || parsed?.todos || parsed?.plan || parsed?.items));
        } catch {}
      }
    }
    if (!items.length) return null;
    const done = items.filter((it) => it.status === "done").length;
    const activeIdx = items.findIndex((it) => it.status === "active");
    const total = items.length;
    const displayStep = activeIdx >= 0 ? activeIdx + 1 : done;
    const next = items[activeIdx] || items.find((it) => it.status === "pending" || it.status === "failed");
    const activeTitle = next?.title || (done === total ? tx("worker.todoAllDone", "全部步骤已完成") : tx("worker.todoSkipped", "已跳过"));
    return { items, done, total, displayStep, activeTitle };
  }
  // The worker run live on the drawer's pane, if any; what the drawer sends there names it (paneCmd's worker_id,
  // worker_run), taken as the user acts (wdCmd).
  function wdRun() {
    const w = resolveWorkerContext().supW;
    return w && !w.ended && w.pane_id === wdPaneId ? w : null;
  }
  function normTranscriptKind(kind) {
    const k = String(kind || "").trim().toLowerCase();
    return k === "antigravity" ? "agy" : k === "cursor-agent" ? "cursor" : k === "oh-my-pi" ? "omp" : k;
  }
  // An outside session's listing said it ended or went on again: its card (and the drawer showing one of its
  // sub-agents) says so, and one going on is read again.
  function syncSessCardEnded(card) {
    const ended = sessEnded(card);
    if (!card?.ovURL || ended === card.endedSeen) return;
    card.endedSeen = ended;
    renderSessOverview(card);
    if (activeWorkerKey && sessSubTargets.get(wdHistId)?.card === card) syncWorkerDrawerMeta();
    if (ended) sessHold(card); // nothing pending for it: no retry, no read asked meanwhile
    else void fetchSessOverview(card); // a card paused or gone stays so
  }
  // The sub-agent of this card whose process the drawer shows, if any.
  function sessSubOpen(card) {
    const t = activeWorkerKey ? sessSubTargets.get(wdHistId) : null;
    return t?.card === card ? t.sub : null;
  }
  function curWdMode() {
    if (!wdPaneId || !find(wdPaneId)) return "chat";
    if (isWdShell()) return prefs.devMode() ? (wdMode === "chat" ? "screen" : wdMode) : "screen";
    if (prefs.devMode()) return wdMode;
    return wdPeekMode === "screen" ? "screen" : "chat";
  }
  function syncDevModeUI() {
    if (!prefs.devMode()) detailPeekMode = "";
    const viewerEl = $("#viewer");
    const prevPaneMode = viewerEl?.dataset?.mode || "";
    applyMode();
    if (view === "pane" && current && viewerEl?.dataset?.mode !== prevPaneMode) {
      closeStream(); resetChat(); resetScreen(); openStream();
    }
    if (!prefs.devMode()) wdPeekMode = "";
    const prevWdMode = wdViewerEl?.dataset?.mode || "";
    applyWdModeUI();
    if (activeWorkerKey && wdPaneId && wdViewerEl?.dataset?.mode !== prevWdMode) {
      openWorkerDrawerStream();
    }
  }
  function isSameBriefText(a, b) {
    const norm = (s) => String(s || "")
      .replace(/\s+/g, "")
      .replace(/[`*_~>#"“”'‘’()（）[\]【】.,，。:：;；!?！？—\-·…]/g, "")
      .toLowerCase();
    const na = norm(a);
    const nb = norm(b);
    if (!na || !nb) return false;
    if (na === nb) return true;
    const minLen = Math.min(na.length, nb.length);
    if (minLen >= 10 && (na.startsWith(nb.slice(0, Math.min(18, minLen))) || nb.startsWith(na.slice(0, Math.min(18, minLen))))) return true;
    if (minLen >= 12 && (na.includes(nb.slice(0, 24)) || nb.includes(na.slice(0, 24)))) return true;
    return false;
  }
  function formatWorkerRetryStatusLabel(status, retryCount, isLive, archived = false, aborted = false) {
    const n = Number(retryCount) || 0;
    if (status === "retrying") {
      return n > 0
        ? tx("worker.statusRetryingCount", "重试中（第 {n} 次）", { n })
        : (STATUS_LABEL.retrying || status);
    }
    if (status === "error") {
      if (n > 0) {
        return n === 1
          ? tx("worker.statusErrorRetryOne", "出错（已重试 1 次）")
          : tx("worker.statusErrorRetryMany", "出错（已重试 {n} 次）", { n });
      }
      return isLive ? (STATUS_LABEL.error || status) : tx("st.error", "出错");
    }
    return isLive
      ? (STATUS_LABEL[status] || status)
      : (status === "failed" ? tx("st.execFailed", "执行失败")
        : aborted ? tx("dispatch.stopped", "已中止")
        : archived ? tx("st.archived", "已归档")
        : tx("st.ended", "已结束"));
  }
  const INTERRUPT_ARM_MS = 3000;
  const interruptArms = new Map(); // scope ("worker" | "detail") -> { btn, targetId, timer, defaultTitle, defaultAria, defaultText }
  function disarmInterrupt(scope) {
    if (!scope) {
      for (const k of [...interruptArms.keys()]) disarmInterrupt(k);
      return;
    }
    const st = interruptArms.get(scope);
    if (!st) return;
    clearTimeout(st.timer);
    interruptArms.delete(scope);
    if (st.btn) {
      st.btn.classList.remove("is-armed");
      st.btn.removeAttribute("data-armed");
      if (st.defaultTitle !== undefined) st.btn.title = st.defaultTitle;
      if (st.defaultAria !== undefined) st.btn.setAttribute("aria-label", st.defaultAria);
      const targetTextEl = st.labelEl || st.btn;
      if (st.defaultText !== undefined) targetTextEl.textContent = st.defaultText;
    }
  }
  function isInterruptArmed(scope, targetId) {
    const st = interruptArms.get(scope);
    return !!(st && st.targetId && st.targetId === targetId);
  }
  function triggerArmedInterrupt(scope, btn, targetId, sendFn, opts = {}) {
    if (!targetId || !btn) return false;
    const cur = interruptArms.get(scope);
    if (cur && cur.targetId === targetId) {
      disarmInterrupt(scope);
      sendFn();
      toast(tx("worker.interruptSent", "已发送中断 (Ctrl-C)"));
      return true;
    }
    disarmInterrupt(scope);
    const defaultTitle = btn.title || tx("worker.interruptTitle", "发送 Ctrl-C 中断当前执行");
    const defaultAria = btn.getAttribute("aria-label") || "";
    const labelEl = opts.labelEl || null;
    const targetTextEl = labelEl || btn;
    const defaultText = opts.replaceText ? targetTextEl.textContent : undefined;
    btn.classList.add("is-armed");
    btn.setAttribute("data-armed", "true");
    const armAgain = tx("worker.interruptArmAgain", "再点一次确认中断");
    btn.title = armAgain;
    if (defaultAria) btn.setAttribute("aria-label", armAgain);
    if (opts.replaceText) targetTextEl.textContent = armAgain;
    const timer = setTimeout(() => disarmInterrupt(scope), INTERRUPT_ARM_MS);
    interruptArms.set(scope, {
      btn,
      labelEl,
      targetId,
      timer,
      defaultTitle,
      defaultAria: defaultAria || undefined,
      defaultText,
    });
    toast(tx("worker.interruptArmToast", "再点一次确认中断（3 秒内有效）"), "attn");
    return false;
  }

  function openWorkerFromAnywhere(opts = {}) {
    const worker = String(opts.worker || "").trim();
    const paneId = String(opts.paneId || "").trim();
    const histId = String(opts.histId || "").trim();
    if (!worker && !paneId && !histId) return;
    if (view === "calico") {
      openWorkerDrawer({ ...opts, worker, paneId, histId });
      return;
    }
    pendingOpenWorker = { ...opts, worker, paneId, histId };
    if (location.hash === "#/calico" || location.hash.startsWith("#/calico?")) {
      route();
    } else {
      location.hash = "#/calico";
      if (view !== "calico") route();
    }
  }

  // The drawer's own (18-worker-drawer.js). Until it loads no drawer is open: these answer as for none.
  function _wdCall(m, a, d) { return _workerApi ? _workerApi[m](...a) : d; }
  function openWorkerDrawer(...a) {
    cancelPendingLazyFileOpen();
    return runLazyWorkerAction("openWorkerDrawer", a, { guarded: true });
  }
  function closeWorkerDrawer(...a) { cancelPendingLazyWorkerOpen(); return _wdCall("closeWorkerDrawer", a); }
  function openWorkerDrawerStream(...a) { return _wdCall("openWorkerDrawerStream", a); }
  function closeWorkerDrawerStream(...a) { return _wdCall("closeWorkerDrawerStream", a); }
  function syncWorkerDrawerMeta(...a) { return _wdCall("syncWorkerDrawerMeta", a); }
  function syncSessSubDrawer(...a) { return _wdCall("syncSessSubDrawer", a); }
  function resolveWorkerContext() {
    return _wdCall("resolveWorkerContext", [], { supW: null, livePaneId: "", livePane: null, liveAgent: null, name: "", workerName: "", past: null, transcriptTarget: null, archiveOnly: false });
  }
  function isKnownAgentWorker(...a) { return _wdCall("isKnownAgentWorker", a, false); }
  function isBootingAgentWorker(...a) { return _wdCall("isBootingAgentWorker", a, false); }
  function isWdShell() { return _wdCall("isWdShell", [], false); }
  function applyWdModeUI() { return _wdCall("applyWdModeUI", []); }
  function syncWorkerTodoUI(...a) { return _wdCall("syncWorkerTodoUI", a); }
  function syncWdSummaryBar() { return _wdCall("syncWdSummaryBar", []); }
  function closeWdMoreMenu(...a) { return _wdCall("closeWdMoreMenu", a); }
  function closeWdTopicMenu(...a) { return _wdCall("closeWdTopicMenu", a); }
  function setWorkerW(...a) { return _wdCall("setWorkerW", a); }
  function applyWorkerWidth() { return _wdCall("applyWorkerWidth", []); }
  function fitWdTerm() { return _wdCall("fitWdTerm", []); }
  function wdScreenNearBottom() { return _wdCall("wdScreenNearBottom", [], true); }
  function flushWdPendingLive() { return _wdCall("flushWdPendingLive", []); }
  function pinWdThreadBottomOnce(...a) { return _wdCall("pinWdThreadBottomOnce", a); }
  function isWdSlidePending() { return _wdCall("isWdSlidePending", [], false); }
  function scheduleAfterWdSlide(fn) { return _wdCall("scheduleAfterWdSlide", [fn]); }
