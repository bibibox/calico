  // ───────────────────────────── Calico-dispatched worker live task drawer (3rd mode of unified right drawer)
  const wdDrawer = $("#worker-drawer");
  const wdScrim = $("#worker-scrim");
  const wdTitleEl = $("#wd-title");
  const wdKindEl = $("#wd-kind");
  const wdMetaKindEl = $("#wd-meta-kind");
  const wdRoleEl = $("#wd-role");
  const wdStatusEl = $("#wd-status");
  const wdErrBanner = $("#wd-err-banner");
  const wdModelEl = $("#wd-model");
  const wdCwdEl = $("#wd-cwd");
  const wdPopoutBtn = $("#wd-popout");
  const wdWidenBtn = $("#wd-widen");
  const wdCloseBtn = $("#wd-close");
  const wdLocateCallBtn = $("#wd-locate-call"); // a session card's sub-agent: back to its call in the chat
  const wdTopicBtn = $("#wd-topic-btn");
  const wdTopicLabel = $("#wd-topic-label");
  const wdTopicCount = $("#wd-topic-count");
  const wdTopicMenu = $("#wd-topic-menu");
  const wdTopicList = $("#wd-topic-list");
  const wdMoreBtn = $("#wd-more-btn");
  const wdMoreMenu = $("#wd-more-menu");
  const wdMpInfo = $("#wd-mp-info");
  const wdMpCwd = $("#wd-mp-cwd");
  const wdMpCwdText = $("#wd-mp-cwd-text");
  const wdMpInfoSep = $("#wd-mp-info-sep");
  const wdMpScreen = $("#wd-mp-screen");
  const wdMpScreenLabel = $("#wd-mp-screen-label");
  const wdMpLog = $("#wd-mp-log");
  const wdMpLogLabel = $("#wd-mp-log-label");
  const wdMpWiden = $("#wd-mp-widen");
  const wdMpWidenLabel = $("#wd-mp-widen-label");
  const wdMpPopout = $("#wd-mp-popout");
  const wdMpPopoutLabel = $("#wd-mp-popout-label");
  const wdMpDangerSep = $("#wd-mp-danger-sep");
  const wdMpDangerGroup = $("#wd-mp-danger-group");
  const wdMpInterrupt = $("#wd-mp-interrupt");
  const wdMpInterruptLabel = $("#wd-mp-interrupt-label");
  const wdMpStop = $("#wd-mp-stop");
  const wdMpStopLabel = $("#wd-mp-stop-label");
  const wdGripEl = $("#wd-grip");
  const wdSummaryEl = $("#wd-summary");
  const wdSummaryTextEl = $("#wd-summary-text");
  const wdBarEl = $("#wd-bar");
  const wdModeSegEl = $("#wd-mode-seg");
  const wdThreadBtn = $("#wd-thread-btn");
  const wdInterruptBtn = $("#wd-interrupt");
  const wdStopBtn = $("#wd-stop-session");
  const wdViewerEl = $("#wd-viewer");
  const wdThreadEl = $("#wd-thread");
  if (wdThreadEl) wdThreadEl._live = workerLiveCtx; // its tail is the open worker's
  const wdLiveEl = $("#wd-live");
  const wdScreenEl = $("#wd-screen");
  const wdLogEl = $("#wd-log");
  const wdJumpBtn = $("#wd-jump");
  const wdGoneEl = $("#wd-gone");
  const wdKeysEl = $("#wd-keys");
  const wdKbdToggleBtn = $("#wd-kbd-toggle");
  const wdDockWrapEl = $("#wd-dock-wrap");
  const wdTodoSheetEl = $("#wd-todo-sheet");
  const wdTodoListEl = $("#wd-todo-list");
  const wdTodoTriggerEl = $("#wd-todo-trigger");
  const wdTodoCountEl = $("#wd-todo-count");
  const wdTodoCurEl = $("#wd-todo-cur");
  const wdTodoRingArcEl = $("#wd-todo-ring-arc");
  const wdPeekFootEl = $("#wd-peek-foot");
  const wdPeekNoteEl = $("#wd-peek-note");
  const wdInterjectBtn = $("#wd-interject-btn");
  const wdComposerEl = $("#wd-composer");
  const wdInputEl = $("#wd-input");
  const wdSendBtn = $("#wd-send");
  const wdHintEl = $("#wd-hint");
  const wdCollapseBtn = $("#wd-composer-collapse");
  const WD_TODO_RING_CIRC = 2 * Math.PI * 6.8;
  let wdTodosState = null;
  let wdWorkingNoteTail = "";
  let wdWorkingNoteActive = false;

  let wdStream = null; // the terminal's; its chat is a view on the pane's feed (11-chat-feed)
  let wdHideTimer = 0;
  let wdSkelTimer = 0;
  let wdSeq = 0;
  let wdLastLive = null;
  let wdPendingLive = null;
  let wdPrewarmTimer = 0;
  const wdLiveCache = new Map();
  let wdRead = null; // the drawer's read of an ended log (loadWdHistory), let go with its stream (closeWorkerDrawerStream)
  const wdHistoryEarlier = new Map();
  const wdHistoryFetchedAt = new Map();
  const wdWorkerDetailCache = new Map();
  const wdWorkerDetailInflight = new Map();
  const WD_SWITCH_SKEL_DELAY_MS = 200;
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
      if (card && via(card.ovURL)) clearSessCard(card);
      if (el._workSteps && el._workURL && via(el._workURL({ block: "" }))) el._workSteps = new Map();
    }
  }
  const WD_MOBILE_TAIL_GROUPS = 8;
  const WD_DESKTOP_TAIL_GROUPS = 2;
  function wdMobileTailGroups() {
    const vh = typeof innerHeight === "number" && innerHeight > 0 ? innerHeight : 0;
    if (vh <= 960) return WD_MOBILE_TAIL_GROUPS;
    return Math.min(32, Math.max(WD_MOBILE_TAIL_GROUPS, Math.ceil((vh / 700) * WD_MOBILE_TAIL_GROUPS)));
  }
  function wdDesktopTailGroups() {
    const vh = typeof innerHeight === "number" && innerHeight > 0 ? innerHeight : 0;
    if (vh <= 1080) return WD_DESKTOP_TAIL_GROUPS;
    return Math.min(6, Math.max(WD_DESKTOP_TAIL_GROUPS, Math.ceil((vh / 900) * 3)));
  }
  let wdShowRaw = false;
  let wdMoreClosedAt = 0;
  let wdTopicClosedAt = 0;
  let wdLinkedThreads = [];
  let wdLinkedTopicsSig = "";
  let wdTopicMode = "none"; // "none" | "direct" | "menu"
  let wdTopicDirectRoot = "";
  let wdModelKey = "";
  // Compact model & effort for the drawer header's second line (status · [icon] model · effort).
  let wdHeaderModel = "";
  let wdHeaderRawModel = "";
  let wdHeaderEffort = "";
  let wdHeaderModelInfo = null;
  function wdShortErrText(err) {
    const first = String(err || "").split(/\r?\n/)[0].replace(/\s+/g, " ").trim();
    if (!first) return "";
    if (/(?:server\s+error\s+mid-response|the\s+response\s+above\s+may\s+be\s+incomplete|upstream\s+stream\s+error|stream\s+error\b)/i.test(first)) {
      return tx("worker.shortErrStreamInterrupted", "上游流式中断");
    }
    return first.length > 28 ? first.slice(0, 28).trimEnd() + "…" : first;
  }
  const wdMoreState = { cwdText: "", rawCwd: "" };
  let wdLastStatusCtx = null;
  let wdComposerCtrl = null;
  // Whose draft the drawer's composer shows (its scope): syncWdDraftKey, as it opens on a target and on each refresh.
  let wdDraftKey = "";
  let wdTerm = null;
  let wdSize = { cols: 0, rows: 0 };
  let wdPrevScreenLines = null;
  let wdPendingScreen = null;
  let wdScreenFresh = true;
  let wdScreenSeq = 0;
  let wdScreenWriting = false;
  let wdScreenQueuedFrame = null;
  let wdScreenScrollRAF = 0;
  let wdScreenBufLines = 0;
  let wdScreenSelecting = false;
  let wdScreenCursorOffBottom = false;

  const setWorkerW = (w) => {
    const px = Math.round(w);
    _lastWorkerW = px;
    if (wdDrawer) wdDrawer.style.setProperty("--drawer-w", px + "px");
    setAppDrawerW(px);
  };
  const workerMax = () => drawerDragMaxW();
  function syncWorkerWidenUI() {
    const desktop = isDesktopDrawerViewport();
    const on = !!(activeWorkerKey && drawerWide && desktop);
    const lbl = on ? tx("drawer.restoreWidth", "还原宽度") : tx("drawer.widen", "拓宽抽屉");
    if (wdWidenBtn) {
      wdWidenBtn.setAttribute("aria-pressed", on ? "true" : "false");
      wdWidenBtn.title = lbl;
      wdWidenBtn.setAttribute("aria-label", lbl);
    }
    if (wdMpWiden) {
      wdMpWiden.hidden = !desktop;
      wdMpWiden.setAttribute("aria-pressed", on ? "true" : "false");
    }
    if (wdMpWidenLabel) setText(wdMpWidenLabel, lbl);
    syncAppDrawerClasses();
  }
  function applyWorkerWidth(overrideSideW) {
    if (!isDesktopDrawerViewport()) {
      if (wdDrawer?.style) wdDrawer.style.width = "";
      syncWorkerWidenUI();
      return;
    }
    setWorkerW(unifiedDrawerW(overrideSideW));
    syncWorkerWidenUI();
  }
  function formatLocalizedStepText(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    return s.replace(/\b(\d+)\s*\/\s*(\d+)\s*steps?\b/gi, (_, d, tot) =>
      tx("worker.todoSteps", "{done}/{total} 步", { done: d, total: tot }),
    );
  }
  function parseWorkerTodoMsg(m) {
    if (!m || m.kind !== "tool" || !tlIsPlanToolName(m.name)) return null;
    const items = [];
    const detail = String(m.detail || "").trim();
    if (detail) {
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
          const arr = Array.isArray(parsed) ? parsed : (parsed?.steps || parsed?.todos || parsed?.plan || parsed?.items);
          if (Array.isArray(arr)) {
            for (const s of arr) {
              if (!s || typeof s !== "object") continue;
              const st = String(s.status || "").toLowerCase();
              const title = String(s.title || s.content || s.step || s.activeForm || "").trim();
              if (!title) continue;
              const status = (st === "done" || st === "completed") ? "done"
                : (st === "in_progress" || st === "running" || st === "active") ? "active"
                : (st === "skipped" || st === "cancelled" || st === "canceled") ? "skipped"
                : (st === "failed" || st === "error") ? "failed"
                : "pending";
              items.push({ title, status });
            }
          }
        } catch {}
      }
    }
    if (!items.length) return null;
    const done = items.filter((it) => it.status === "done").length;
    const activeIdx = items.findIndex((it) => it.status === "active");
    const total = items.length;
    const displayStep = activeIdx >= 0 ? activeIdx + 1 : done;
    const activeTitle = activeIdx >= 0
      ? items[activeIdx].title
      : (done >= total ? tx("worker.todoAllDone", "全部步骤已完成") : (items[0]?.title || ""));
    return { items, done, total, displayStep, activeTitle };
  }
  function extractWorkerTodos(msgs, fallbackPlan = null) {
    if (Array.isArray(msgs) && msgs.length) {
      for (let i = msgs.length - 1; i >= 0; i--) {
        const parsed = parseWorkerTodoMsg(msgs[i]);
        if (parsed) return parsed;
      }
    }
    return fallbackPlan ? parseWorkerTodoMsg(fallbackPlan) : null;
  }
  function wdCompactCwdLabel(rawCwd, shortCwd, mach, machines) {
    const raw = String(rawCwd || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
    const shortS = String(shortCwd || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
    const machPrefix = (Array.isArray(machines) && machines.length > 1 && mach) ? machineName(mach) : "";
    const src = shortS || raw;
    let disp = "";
    if (!src) {
      disp = "";
    } else if (src === "~" || src === "/") {
      disp = src;
    } else if (src.startsWith("~/")) {
      const parts = src.slice(2).split("/").filter(Boolean);
      disp = parts.length > 2 ? `~/…/${parts.slice(-2).join("/")}` : `~/${parts.join("/")}`;
    } else if (src.startsWith("/")) {
      const parts = src.slice(1).split("/").filter(Boolean);
      disp = parts.length > 2 ? `/…/${parts.slice(-2).join("/")}` : `/${parts.join("/")}`;
    } else {
      const parts = src.split("/").filter(Boolean);
      disp = parts.length > 2 ? `…/${parts.slice(-2).join("/")}` : parts.join("/");
    }
    const label = machPrefix ? (disp ? `${machPrefix} · ${disp}` : machPrefix) : disp;
    const fullPath = raw || shortS;
    const fullTitle = machPrefix ? (fullPath ? `${machPrefix} · ${fullPath}` : machPrefix) : fullPath;
    return { label, fullTitle };
  }
  function setWdTodoOpen(open) {
    const want = !!(open && wdTodosState?.items?.length && !wdComposerOpen);
    if (!want) wdTodoSheetEl?._cancelSheetDrag?.();
    wdDockWrapEl?.classList?.toggle?.("is-todo-open", want);
    wdTodoTriggerEl?.setAttribute?.("aria-expanded", want ? "true" : "false");
    wdTodoSheetEl?.setAttribute?.("aria-hidden", want ? "false" : "true");
    if (wdTodoSheetEl) wdTodoSheetEl.inert = !want;
  }
  function renderWdPeekNote() {
    if (!wdPeekNoteEl) return;
    const hasTodos = !!(wdTodosState?.items?.length);
    if (!hasTodos) setWdTodoOpen(false);
    wdPeekNoteEl.hidden = hasTodos;
    if (wdTodoTriggerEl) wdTodoTriggerEl.hidden = !hasTodos;
    if (hasTodos) return;
    const { supW, liveAgent: ctxLiveAgent, past } = resolveWorkerContext();
    if (past?.sub || past?.cmd) { // a sub-agent's process, a command's output: read here, never sent to
      wdPeekNoteEl._mode = "plain";
      setText(wdPeekNoteEl, (past.cmd ? tx("sess.cmds", "后台命令") : tx("sess.subs", "子 agent")) + " · " + tx("ext.readonly", "只读"));
      return;
    }
    const paneMatch = wdPaneId ? find(wdPaneId) : null;
    const liveAgent = ctxLiveAgent || (paneMatch?.is_agent ? paneMatch : null);
    const effStatus = resolveEffectiveWorkerStatus(supW, paneMatch);
    const isEnded = !paneMatch || !!supW?.ended || effStatus === "gone" || effStatus === "stopped" || effStatus === "failed" || (!liveAgent && effStatus === "shell");
    if (isEnded) {
      wdWorkingNoteActive = false;
      wdWorkingNoteTail = "";
      if (wdPeekNoteEl._mode !== "plain") {
        wdPeekNoteEl._mode = "plain";
        wdPeekNoteEl.textContent = tx("worker.peekEnded", "任务已结束 · 只读记录");
      } else {
        setText(wdPeekNoteEl, tx("worker.peekEnded", "任务已结束 · 只读记录"));
      }
      return;
    }
    const stop = stopKind(effStatus, paneMatch, supW);
    const liveNotAsking = !!(wdLastLive && wdLastLive.status === "blocked" && (wdLastLive.asking === false || wdLastLive.ask_silenced === true));
    if (effStatus === "blocked" && isAgentPendingAskVisible(paneMatch) && !liveNotAsking) {
      wdWorkingNoteActive = false;
      const msg = stop === "quota" ? tx("worker.peekQuota", "额度已满 · 请在上方选择")
        : stop === "router" ? tx("worker.peekRouter", "等 Calico 处理 · 你也可以在上方选择")
        : tx("worker.peekBlocked", "等待你确认 · 请在上方审批");
      if (wdPeekNoteEl._mode !== "plain") {
        wdPeekNoteEl._mode = "plain";
        wdPeekNoteEl.textContent = msg;
      } else {
        setText(wdPeekNoteEl, msg);
      }
      return;
    }
    if (wdWorkingNoteActive && effStatus !== "working" && effStatus !== "starting" && wdLastLive?.status !== "working") {
      wdWorkingNoteActive = false;
      wdWorkingNoteTail = "";
    }
    if (wdWorkingNoteActive) {
      const label = formatLocalizedStepText(wdWorkingNoteTail) || tx("st.working", "工作中…");
      let txtEl = wdPeekNoteEl.querySelector?.(".wd-peek-note-txt");
      if (wdPeekNoteEl._mode !== "working" || !txtEl) {
        wdPeekNoteEl._mode = "working";
        wdPeekNoteEl.innerHTML = `<span class="tl-spin" aria-hidden="true"></span><span class="wd-peek-note-txt"></span>`;
        txtEl = wdPeekNoteEl.querySelector?.(".wd-peek-note-txt");
      }
      if (txtEl) {
        if (txtEl.textContent !== label) txtEl.textContent = label;
      } else if (wdPeekNoteEl.textContent !== label) {
        wdPeekNoteEl.textContent = label;
      }
      return;
    }
    const idleMsg = effStatus === "error" && stop ? `${stopKindLabel(stop)} · ${tx("side.errQuotaSub", "可换个模型继续，或等额度重置")}`
      : tx("worker.peekMonitoring", "由 Calico 持续盯控");
    if (wdPeekNoteEl._mode !== "plain") {
      wdPeekNoteEl._mode = "plain";
      wdPeekNoteEl.textContent = idleMsg;
    } else {
      setText(wdPeekNoteEl, idleMsg);
    }
  }
  // A plan's step count, current step and progress ring, and its step list, redrawn only when the
  // steps change, for the worker drawer's plan sheet; `live` spins the active step.
  function paintTodos(todos, live, { count, cur, arc, list }) {
    const { items, total, displayStep, activeTitle } = todos;
    setText(count, tx("worker.todoSteps", "{done}/{total} 步", { done: displayStep, total }));
    setText(cur, activeTitle);
    if (arc?.style) {
      const frac = Math.max(0.08, Math.min(1, displayStep / Math.max(1, total)));
      arc.style.strokeDasharray = WD_TODO_RING_CIRC.toFixed(2);
      arc.style.strokeDashoffset = (WD_TODO_RING_CIRC * (1 - frac)).toFixed(2);
    }
    const sig = curLang() + (live ? "|1|" : "|0|") + items.map((it) => `${it.status}:${it.title}`).join("\n");
    if (!list || sig === list._todoSig) return;
    list._todoSig = sig;
    const stLabel = {
      done: tx("md.stepDone", "已完成"), active: tx("md.stepActive", "进行中"), pending: tx("md.stepTodo", "待办"),
      failed: tx("md.stepError", "阻塞或失败"), skipped: tx("worker.todoSkipped", "已跳过"),
    };
    list.innerHTML = items.map((it) => {
      let ico = `<span class="wd-todo-dot" aria-hidden="true"></span>`;
      if (it.status === "done") {
        ico = `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3.5 8.4 6.6 11.4 12.6 4.8" stroke-width="1.7"/></svg>`;
      } else if (it.status === "active" && live) {
        ico = `<span class="tl-spin" aria-hidden="true"></span>`;
      } else if (it.status === "failed") {
        ico = `<span aria-hidden="true">!</span>`;
      } else if (it.status === "skipped") {
        ico = `<span aria-hidden="true">–</span>`;
      }
      return `<li class="wd-todo-item is-${esc(it.status)}"><span class="wd-todo-ico" role="img" aria-label="${esc(stLabel[it.status])}">${ico}</span><span>${esc(it.title)}</span></li>`;
    }).join("");
  }
  function syncWorkerTodoUI(todos) {
    wdTodosState = todos && todos.items?.length ? todos : null;
    if (!wdTodosState) {
      setWdTodoOpen(false);
      if (wdTodoListEl) wdTodoListEl._todoSig = "";
      if (wdTodoListEl && wdTodoListEl.innerHTML) wdTodoListEl.innerHTML = "";
      renderWdPeekNote();
      return;
    }
    paintTodos(wdTodosState, !!wdPaneId && !!find(wdPaneId), { count: wdTodoCountEl, cur: wdTodoCurEl, arc: wdTodoRingArcEl, list: wdTodoListEl });
    renderWdPeekNote();
    syncWdStatusLine();
  }
  // What the drawer may do with the run it shows: its worker's actions while that run is live on the drawer's
  // pane (workerActions), else the pane's own (a shell an ended run left); none without a listed pane. A run's
  // word holds only as far as its pane's, as listed now, bears each out: the Worker list, apart and maybe older,
  // never opens sending, keys or answers to a pane gone stale or no longer taking them.
  function wdActs() {
    const p = wdPaneId ? find(wdPaneId) : null;
    if (!p) return NO_ACTS;
    const w = wdRun(), pa = actsOf(p);
    if (!w) return pa;
    const out = {};
    for (const [k, v] of Object.entries(actsOf(w))) if (v && (k === "read" || pa[k])) out[k] = v;
    return out;
  }
  // The worker run live on the drawer's pane, if any; what the drawer sends there names it (paneCmd's worker_id,
  // worker_run), taken as the user acts (wdCmd).
  function wdRun() {
    const w = resolveWorkerContext().supW;
    return w && !w.ended && w.pane_id === wdPaneId ? w : null;
  }
  function wdCmd() {
    return paneCmd(find(wdPaneId), wdRun());
  }
  // The composer's draft scope: the worker run live on the drawer's pane, else the pane's run as listed, each run its
  // own; set as the drawer opens and on each refresh (syncWorkerComposerUI). A run changed under the open drawer parks
  // the last one's draft, where a send still out from it comes back (bindComposer), never into the new run's. A run
  // named where none was (opened on a stand-in, or on the pane run it rides) takes the draft along; none named for now
  // (its pane away, the Worker list behind) keeps the shown one.
  function syncWdDraftKey(opening = false) {
    if (!activeWorkerKey) return;
    const r = wdRun()?.worker_run, b = (wdPaneId && find(wdPaneId)?.binding) || "", pk = activeWorkerKey + "#";
    const k = r ? "wr:" + r : pk + b;
    if (!opening && (k === wdDraftKey || (!r && (!b || wdDraftKey.startsWith("wr:"))))) return;
    const carry = !opening && (wdDraftKey === pk || wdDraftKey === pk + b) ? wdComposerCtrl?.take(wdDraftKey) : null;
    wdDraftKey = k;
    wdComposerCtrl?.syncScope();
    if (carry && (carry.text || carry.files.length)) wdComposerCtrl.putBack(k, carry.text, carry.files);
  }
  function syncWorkerComposerUI() {
    syncWdDraftKey();
    const a = wdActs(), isLive = !!(a.send || a.terminal);
    syncAskActs(wdLiveEl, !!a.approve); // on each drawer refresh (syncWorkerDrawerMeta), whatever the card's HTML
    const showComposer = isLive && wdComposerOpen;
    if (showComposer) setWdTodoOpen(false);
    if (wdComposerEl) wdComposerEl.hidden = !showComposer;
    if (wdPeekFootEl) wdPeekFootEl.hidden = showComposer;
    if (wdInterjectBtn) wdInterjectBtn.hidden = !isLive;
    if (wdKeysEl && !showComposer) {
      wdKeysEl.classList.remove("open");
      wdKbdToggleBtn?.classList.remove("on");
      wdKbdToggleBtn?.setAttribute("aria-pressed", "false");
    }
    if (wdHintEl) {
      const isMac = /Mac|iPhone|iPad/.test(navigator.platform || "");
      const keyLabel = prefs.sendKey() === "mod" ? (isMac ? "⌘Enter" : "Ctrl+Enter") : "Enter";
      setText(wdHintEl, tx("worker.hint", "{key} 发送 · 直达该任务会话", { key: keyLabel }));
    }
  }
  function syncWorkerSendBtn(sending = wdComposerCtrl?.isSending?.() || false) {
    if (!wdSendBtn || !wdInputEl) return;
    const hasText = !!String(wdInputEl.value || "").trim();
    const hasFiles = !!(wdComposerEl?._files?.length);
    wdSendBtn.disabled = !!sending || (!hasText && !hasFiles);
  }
  function normTranscriptKind(kind) {
    const k = String(kind || "").trim().toLowerCase();
    return k === "antigravity" ? "agy" : k === "cursor-agent" ? "cursor" : k === "oh-my-pi" ? "omp" : k;
  }
  function wdTranscriptCacheKey(target) {
    if (!target) return "";
    if (target.id) return "h:" + target.id;
    if (target._cacheKey) return target._cacheKey;
    if (target.session && target.kind) return `s:${target.machine || ""}:${normTranscriptKind(target.kind)}:${target.session}`;
    return "";
  }
  function makeWorkerTranscriptTarget(w, nameHint = "") {
    if (!w?.session || !w?.kind) return null;
    const kind = normTranscriptKind(w.kind);
    if (!kind) return null;
    return {
      id: "",
      _cacheKey: `s:${w.machine || ""}:${kind}:${w.session}`,
      kind,
      session: w.session,
      cwd: w.cwd || "",
      machine: w.machine || "",
      name: nameHint || w.name || "",
      _fromWorker: true,
    };
  }
  function wdDetailCacheKey(name, supW = null) {
    return `${name}|${supW?.report_at || ""}|${supW?.ended ? 1 : 0}|${supW?.status || ""}`;
  }
  function isClippedWorkerSummary(w) {
    if (!w) return false;
    if (w.task_clipped || w.last_report_clipped || w.last_error_clipped || w.note_clipped || w._indexOnly) return true;
    const rep = String(w.last_report || "").trim();
    const err = String(w.last_error || "").trim();
    return (rep.length >= 200 && (rep.endsWith("…") || rep.endsWith("...")))
      || (err.length >= 200 && (err.endsWith("…") || err.endsWith("...")));
  }
  function cachedWorkerDetailByName(name) {
    if (!name) return null;
    const direct = wdWorkerDetailCache.get(wdDetailCacheKey(name, null));
    if (direct?.worker) return direct;
    const prefix = name + "|";
    for (const [k, v] of wdWorkerDetailCache) {
      if (k.startsWith(prefix) && v?.worker) return v;
    }
    return null;
  }
  function fetchWdWorkerDetail(name, supW = null) {
    if (!name) return Promise.resolve(null);
    const key = wdDetailCacheKey(name, supW);
    if (wdWorkerDetailCache.has(key)) return Promise.resolve(wdWorkerDetailCache.get(key));
    const existing = wdWorkerDetailInflight.get(key);
    if (existing) return existing;
    const p = api(`/api/super/worker/${encodeURIComponent(name)}`).then((r) => {
      if (r?.worker) {
        wdWorkerDetailCache.set(key, r);
        while (wdWorkerDetailCache.size > 24) wdWorkerDetailCache.delete(wdWorkerDetailCache.keys().next().value);
        return r;
      }
      return null;
    }).catch(() => null).finally(() => {
      if (wdWorkerDetailInflight.get(key) === p) wdWorkerDetailInflight.delete(key);
    });
    wdWorkerDetailInflight.set(key, p);
    return p;
  }
  function mergeWorkerDetail(supW, detail) {
    if (!detail?.worker) return supW;
    return { ...(supW || {}), ...detail.worker, task_clipped: false, last_report_clipped: false, last_error_clipped: false, note_clipped: false, _indexOnly: false };
  }
  function detailToTranscriptTarget(detail, mergedW, nameHint = "") {
    if (detail?.history?.session && detail.history.kind) {
      return detail.history;
    }
    return makeWorkerTranscriptTarget(mergedW || detail?.worker, nameHint);
  }
  function renderWdEndedFallback(w, emptyErrMsg = "") {
    if (!wdThreadEl) return;
    const rep = String(w?.last_report || "").trim();
    const errTxt = String(w?.last_error || "").trim();
    const rawTask = String(w?.task || "").trim();
    if (rep) {
      let html = `<div class="msg assistant">${md(rep)}</div>`;
      if (errTxt && !rep.includes(errTxt)) html += `<div class="msg assistant">${md("⚠ " + errTxt)}</div>`;
      wdThreadEl.innerHTML = html;
      wdThreadEl._renderedWorkerKey = activeWorkerKey || "";
      hydrateRichContent(wdThreadEl);
    } else if (errTxt) {
      const briefHtml = rawTask ? renderWorkerTaskBriefHtml(rawTask, wdThreadEl, { startupAutoExpand: false }) : "";
      wdThreadEl._hasTaskBriefFold = !!briefHtml;
      wdThreadEl._taskBriefPreview = rawTask ? (extractCleanIntent(rawTask) || firstCleanThreadLine(rawTask) || "") : "";
      wdThreadEl.innerHTML = briefHtml + `<div class="msg assistant">${md("⚠ " + errTxt)}</div>`;
      wdThreadEl._renderedWorkerKey = activeWorkerKey || "";
      hydrateRichContent(wdThreadEl);
    } else if (rawTask) {
      const briefHtml = renderWorkerTaskBriefHtml(rawTask, wdThreadEl, { startupAutoExpand: false });
      wdThreadEl._hasTaskBriefFold = !!briefHtml;
      wdThreadEl._taskBriefPreview = extractCleanIntent(rawTask) || firstCleanThreadLine(rawTask) || "";
      wdThreadEl.innerHTML = briefHtml + `<div class="thread-empty">${esc(emptyErrMsg || tx("worker.endedNoHist", "该任务已结束，暂无可读取的历史会话记录。"))}</div>`;
      wdThreadEl._renderedWorkerKey = activeWorkerKey || "";
      if (briefHtml) hydrateRichContent(wdThreadEl);
    } else {
      wdThreadEl.innerHTML = `<div class="thread-empty">${esc(emptyErrMsg || tx("worker.endedNoHist", "该任务已结束，暂无可读取的历史会话记录。"))}</div>`;
    }
  }
  function workerMatchesHist(w, h) {
    if (!w || !h) return false;
    if (w.session && h.session) return transcriptKey(w) === transcriptKey(h);
    if (w.session && !h.session) return false;
    return !!(w.name && h.name && w.name === h.name && (w.hub || "") === (h.hub || "") && (w.machine || "") === (h.machine || ""));
  }
  function detailMatchesTarget(detail, target, archiveOnly = false) {
    const dw = detail?.worker;
    if (!dw) return false;
    if (archiveOnly) {
      if (!target?.session) return false;
      return !!(dw.session && dw.session === target.session
        && (!target.kind || normTranscriptKind(dw.kind) === normTranscriptKind(target.kind))
        && (dw.machine || "") === (target.machine || ""));
    }
    if (target?.session && dw.session && dw.session !== target.session) return false;
    return true;
  }
  function resolveWorkerContextFor(workerName, paneHint = "", histHint = "", archiveOnly = false) {
    const { byName } = getWorkerLookup();
    const histByHint = histHint ? getHistIndex().byId.get(histHint) || (sessSubTargets.get(histHint) || null) : null; // the index has every record by id; a session card's sub-agent is its own
    if (archiveOnly) {
      const name = histByHint?.name || workerName || "";
      const rawSupW = name ? (byName.get(name) || null) : null;
      const supW = rawSupW && rawSupW.ended && workerMatchesHist(rawSupW, histByHint) ? rawSupW : null;
      const past = histByHint;
      const transcriptTarget = past?.session ? past : (makeWorkerTranscriptTarget(supW, name) || past || null);
      return { supW, livePaneId: "", livePane: null, liveAgent: null, name: name || supW?.name || "", workerName: workerName || "", past, transcriptTarget, archiveOnly: true };
    }
    const paneObj = paneHint ? find(paneHint) : null;
    const rawSupW = (workerName ? byName.get(workerName) : null) || (paneHint ? findWorkerForPane(paneHint, paneObj) : null) || null;
    const cachedDet = (!rawSupW && workerName) ? cachedWorkerDetailByName(workerName) : null;
    const supW = rawSupW || (cachedDet?.worker ? mergeWorkerDetail(null, cachedDet) : null);
    // Never a linked Hub's pane or a personal session (duty), nor an agent pane whose machine, agent or conversation is another's.
    const ownPane = (id) => {
      const p = id ? find(id) : null;
      return !!p && !p.hub && !p.duty && (!p.is_agent || !supW || (sameAgentHost(p, supW)
        && (!p.session || !supW.session || p.session === supW.session)));
    };
    const livePaneId = supW?.ended
      ? (ownPane(paneHint) && !paneObj.is_agent ? paneHint : "")
      : [paneHint, workerName ? paneOf(workerName) : "", supW?.pane_id].find(ownPane) || "";
    const livePane = livePaneId ? find(livePaneId) : null;
    const liveAgent = livePane && livePane.is_agent ? livePane : null;
    const name = workerName || liveAgent?.name || livePane?.name || supW?.name || histByHint?.name || "";
    const past = !liveAgent ? (histByHint || (supW ? archiveForWorker(supW) : null)) : histByHint;
    const transcriptTarget = !liveAgent
      ? (past?.session ? past : (makeWorkerTranscriptTarget(supW, name) || past || null))
      : (past || null);
    return { supW, livePaneId, livePane, liveAgent, name, workerName: workerName || "", past, transcriptTarget, archiveOnly: false };
  }
  // A read landed: the drawer showing one of this card's sub-agents takes its row as now; while it runs (or
  // as it settles) the drawer reads its log again, unless I scrolled up there to read.
  function syncSessSubDrawer(card) {
    const t = activeWorkerKey ? sessSubTargets.get(wdHistId) : null, what = t?.cmd ? "cmd" : "sub";
    const row = t?.card === card ? (what === "cmd" ? card.ov?.commands : card.ov?.subagents)?.find((s) => s.id === t[what].id) : null;
    if (!row) return;
    const was = t[what].status, wasAt = t[what].changed_at; // resumed and done again between two reads: its time moved
    t[what] = row;
    syncWorkerDrawerMeta({ skipThreadRedraw: true });
    if (was !== row.status || wasAt !== row.changed_at || (row.status === "running" && wdThreadEl?._trackedAtBottom !== false)) refreshSessSubDrawer(t);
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
  // One read of a sub-agent's log at a time, its first as the drawer opens too (a read begun aborts the one
  // before): one asked meanwhile runs once it is back, if the drawer still shows that sub-agent. A read again
  // (not the opening one) reads its log, never the page just kept from the read before.
  function refreshSessSubDrawer(t, opts = { preserve: true, _quietUpgrade: true, _fresh: true }) {
    if (t.reading) { t.again = true; return t.reading; }
    t.reading = Promise.resolve(loadWdHistory(t, null, { ...opts, _subRead: true })).finally(() => {
      t.reading = null;
      if (t.again && activeWorkerKey && wdHistId === t.id) { t.again = false; refreshSessSubDrawer(t); }
    });
    return t.reading;
  }
  function resolveWorkerContext() {
    return resolveWorkerContextFor(wdWorkerName, wdPaneId, wdHistId, wdArchiveOnly);
  }
  // A background command in the drawer, read-only as plain text: what it runs, then the end of what it wrote
  // (said so when only its end shows). No chat here: its messages none, nothing to draw again.
  async function loadSessCmd(t) {
    const seq = ++wdSeq; // the drawer's latest read: one before it landing late changes nothing
    let r;
    try {
      r = await api(t.url);
    } catch (err) {
      r = { error: err.message || tx("worker.histUnavailable", "暂时读不到历史记录") };
    }
    if (seq !== wdSeq || !activeWorkerKey || wdHistId !== t.id || !wdThreadEl) return;
    const sc = scroller(wdThreadEl), atEnd = !wdThreadEl._cmdShown || sc.scrollHeight - sc.scrollTop - sc.clientHeight < 24;
    resetWdChatStateOnly();
    wdThreadEl._msgs = []; wdThreadEl._redraw = null; wdThreadEl._awaitingLoad = false; wdThreadEl._cmdShown = t.id;
    wdThreadEl.innerHTML = r.error ? `<div class="thread-empty">${esc(r.error)}</div>`
      : `<div class="wd-cmd"><pre class="wd-cmd-line">${esc(r.command || "")}</pre>`
        + (r.truncated ? `<p class="wd-cmd-note">${esc(tx("sess.cmdTail", "仅显示末尾"))}</p>` : "")
        + `<pre class="wd-cmd-out">${esc(r.output || "")}</pre></div>`;
    if (atEnd) sc.scrollTop = sc.scrollHeight; // following its end, as a chat follows its latest
  }
  // Its log through 11a's shared read (one request per Hub and query on its way), kept for the drawer's next open.
  // signal: the drawer's own read; none for a prefetch.
  function fetchWdTranscript(target, signal = null) {
    const cacheKey = wdTranscriptCacheKey(target);
    if (!cacheKey || !target?.session || !target?.kind) return Promise.resolve(null);
    const q = new URLSearchParams({ kind: target.kind, session: target.session, cwd: target.cwd || "" });
    if (target.machine) q.set("machine", target.machine);
    const hub = target.hub ? (hubs.find((h) => h.key === target.hub) || null) : null;
    return (target.url ? api(target.url, { signal }) : readTranscript(q, { hub, signal })).then((r) => { // a sub-agent's: its own read
      const nextMsgs = r?.messages || [];
      const nextEarlier = r?.earlier || 0;
      const nextPlan = r?.plan || null;
      keepThread(cacheKey, nextMsgs);
      keepThreadPlan(cacheKey, nextPlan);
      keepWdEarlier(cacheKey, nextEarlier);
      wdHistoryFetchedAt.set(cacheKey, performance.now());
      while (wdHistoryFetchedAt.size > 24) wdHistoryFetchedAt.delete(wdHistoryFetchedAt.keys().next().value);
      return { messages: nextMsgs, earlier: nextEarlier, plan: nextPlan, q };
    });
  }
  function prefetchWdHistory(target) {
    const cacheKey = wdTranscriptCacheKey(target);
    if (!cacheKey || !target?.session || !target?.kind) return;
    const fetchedAt = wdHistoryFetchedAt.get(cacheKey) || 0;
    if (threadCache.has(cacheKey) && (performance.now() - fetchedAt) < 5000) return;
    fetchWdTranscript(target).then((res) => {
      const msgs = res?.messages;
      if (!msgs || !msgs.length) return;
      const tailCap = wdMobileTailGroups();
      const todo = [];
      for (let i = msgs.length - 1; i >= 0 && todo.length < tailCap; i--) {
        const m = msgs[i];
        if (m && m.kind !== "user" && m.kind !== "tool" && m.kind !== "ask" && m.kind !== "compaction" && m.kind !== "retry" && !m.err_kind && m.text) {
          const rawKey = String(m.text);
          if (!mdCache.has(rawKey)) todo.push(rawKey);
        }
      }
      if (!todo.length) return;
      let idx = 0;
      const step = () => {
        const t0 = performance.now();
        while (idx < todo.length) {
          md(todo[idx++]);
          if (performance.now() - t0 >= 3) break;
        }
        if (idx < todo.length) setTimeout(step, 8);
      };
      step();
    }).catch(() => {});
  }
  const WD_PREFETCH_SEL = 'a[data-open-worker], a.item[data-side-worker], a.item[data-archive-only], a.sr-agent[data-rail-worker], a.chip[data-worker], a.td-worker[data-td-worker], button.np-item[data-np-worker], button.np-adhoc-link[data-np-worker], a.event[href], a.need[href], .ask-head a[href], a[href^="#/w/"], a[href^="#/p/"], a[href^="#/h/"]';
  function prefetchWdFromTarget(targetEl) {
    if (!targetEl?.closest) return;
    const link = targetEl.closest(WD_PREFETCH_SEL);
    if (!link) return;
    const target = extractWorkerTargetFromEl(link);
    if (!target) return;
    const { liveAgent, transcriptTarget } = resolveWorkerContextFor(target.worker, target.paneId, target.histId, !!target.archiveOnly);
    if (!liveAgent && transcriptTarget?.session) prefetchWdHistory(transcriptTarget);
  }
  function isBootingAgentWorker(ctx = null) {
    const c = ctx || resolveWorkerContext();
    const w = c?.supW;
    if (!isActiveWorker(w)) return false;
    if (w.status === "starting") return true;
    const createdMs = parseCreatedMs(w.created_at);
    const age = createdMs ? Date.now() - createdMs : 45000;
    return age >= -60000 && age < 45000;
  }
  function isKnownAgentWorker(ctx = null) {
    const c = ctx || resolveWorkerContext();
    if (c?.liveAgent?.is_agent || c?.livePane?.is_agent || isActiveWorker(c?.supW)) return true;
    const wName = c?.workerName !== undefined ? c.workerName : wdWorkerName;
    return !!(wName && !c?.supW && !c?.past);
  }
  function isWdShell() {
    const v = wdPaneId ? find(wdPaneId) : null;
    if (!v || v.is_agent) return false;
    if (isKnownAgentWorker()) return false;
    return true;
  }
  function isWdPopOpen(pop) {
    return !!(pop && (pop.matches?.(":popover-open") || pop.classList?.contains(":popover-open") || pop.classList?.contains("is-open")));
  }
  function clearWdPopInlinePos(pop) {
    clearPopoverAnchorStyles(pop, ["top", "right", "left"]);
  }
  function positionWdPopFallback(pop, btn, estH) {
    anchorPopover(pop, btn, {
      checkNativeAnchor: "area",
      clearOnNative: ["top", "right", "left"],
      align: "right-inset",
      gap: 6,
      margin: 12,
      fallbackVW: 390,
      fallbackVH: 844,
      estHeight: estH,
      requireAnchorWidth: true,
      clampTop: true,
    });
  }
  function closeWdPop(pop, opts = {}) {
    if (!pop) return;
    const immediate = !!opts.immediate;
    const wasOpen = isWdPopOpen(pop);
    if (immediate) releasePopoverClosePin(pop);
    if (wasOpen) {
      if (immediate) pop._skipClosePin = true;
      else pinPopoverForClose(pop);
      if (typeof pop.hidePopover === "function") { try { pop.hidePopover(); } catch {} }
      if (immediate) { pop._skipClosePin = false; releasePopoverClosePin(pop); }
    }
    pop.classList?.remove("is-open");
    clearWdPopInlinePos(pop);
  }
  const isWdMoreOpen = () => isWdPopOpen(wdMoreMenu);
  const clearWdMoreInlinePos = () => clearWdPopInlinePos(wdMoreMenu);
  const positionWdMoreMenuFallback = () => positionWdPopFallback(wdMoreMenu, wdMoreBtn, 220);
  function closeWdMoreMenu(opts = {}) {
    closeWdPop(wdMoreMenu, opts);
    wdMoreBtn?.setAttribute("aria-expanded", "false");
    disarmInterrupt("worker-more");
  }
  const isWdTopicMenuOpen = () => isWdPopOpen(wdTopicMenu);
  const clearWdTopicInlinePos = () => clearWdPopInlinePos(wdTopicMenu);
  const positionWdTopicMenuFallback = () => positionWdPopFallback(wdTopicMenu, wdTopicBtn, 180);
  function activeWorkerSourceThread(tInfo = null) {
    const top = peekDrawerReturn();
    if (top?.kind !== "thread" || !top.entryId) return { rootId: "", title: "" };
    const info = tInfo || (() => {
      const entries = allKnownEntries();
      return entries.length ? computeReplyThreads(entries) : null;
    })();
    const resolved = info ? resolveThread(info, top.entryId, top.anchorId || top.entryId) : null;
    const rootId = resolved?.rootId || top.entryId;
    const title = resolveReturnThreadTitle(top) || cleanTopicText(resolved?.title) || cleanTopicText(resolved?.topic) || "";
    return { rootId, title };
  }
  function closeWdTopicMenu(opts = {}) {
    closeWdPop(wdTopicMenu, opts);
    if (wdTopicMode === "menu") wdTopicBtn?.setAttribute("aria-expanded", "false");
    else wdTopicBtn?.removeAttribute("aria-expanded");
  }
  function syncWdLinkedTopics(threads, opts = {}) {
    const seen = new Set();
    const list = [];
    for (const t of Array.isArray(threads) ? threads : []) {
      if (!t || !t.rootId || seen.has(t.rootId)) continue;
      seen.add(t.rootId);
      list.push(t);
    }
    wdLinkedThreads = list;
    const sourceRoot = String(opts?.sourceRoot || "").trim();
    const sourceTitleHint = cleanTopicText(opts?.sourceTitle);
    const fallbackLbl = tx("worker.linkedThread", "关联话题");
    const wdHeadEl = wdDrawer?.querySelector?.(".wd-head");
    const otherList = sourceRoot ? list.filter((t) => t.rootId !== sourceRoot) : list;
    const sourceItem = sourceRoot ? (list.find((t) => t.rootId === sourceRoot) || null) : null;

    // Hide the right topic capsule when there are no topics, or when drilled down
    // from a topic drawer and the worker only belongs to that source topic.
    if (!list.length || (sourceRoot && !otherList.length)) {
      wdTopicMode = "none";
      wdTopicDirectRoot = "";
      if (isWdTopicMenuOpen()) closeWdTopicMenu({ immediate: true });
      wdHeadEl?.classList?.toggle("has-other-topics", false);
      if (wdTopicBtn) {
        wdTopicBtn.hidden = true;
        wdTopicBtn.classList?.remove("is-other-topics");
        wdTopicBtn.dataset.wdThread = "";
        wdTopicBtn.removeAttribute("popovertarget");
        wdTopicBtn.removeAttribute("aria-expanded");
        wdTopicBtn.removeAttribute("aria-controls");
        wdTopicBtn.title = "";
        wdTopicBtn.removeAttribute("aria-label");
      }
      if (wdTopicLabel) setText(wdTopicLabel, "");
      if (wdTopicCount) { setText(wdTopicCount, ""); wdTopicCount.hidden = true; }
      if (wdTopicList) setHTML(wdTopicList, "");
      wdLinkedTopicsSig = "";
      return;
    }

    if (sourceRoot) {
      wdTopicMode = "menu";
      wdTopicDirectRoot = "";
      const otherCount = otherList.length;
      const pillLabel = otherCount === 1
        ? tx("worker.otherTopicsOne", "+1 话题")
        : tx("worker.otherTopicsMany", "+{n} 话题", { n: otherCount });
      const btnTip = tx("worker.otherTopicsTitle", "其他关联话题（{label}）", { label: pillLabel });
      const srcTitle = String(sourceItem?.title || sourceTitleHint || "").trim() || fallbackLbl;
      const sig = `${curLang()}|src:${sourceRoot}:${srcTitle}|` + otherList.map((t) => `${t.rootId}:${t.title || ""}:${t.latestAt || 0}:${t.topicMatch ? 1 : 0}`).join("\n");
      wdHeadEl?.classList?.toggle("has-other-topics", true);
      if (wdTopicBtn) {
        wdTopicBtn.hidden = false;
        wdTopicBtn.classList?.add("is-other-topics");
        wdTopicBtn.dataset.wdThread = "";
        if (wdTopicBtn.getAttribute("popovertarget") !== "wd-topic-menu") wdTopicBtn.setAttribute("popovertarget", "wd-topic-menu");
        if (wdTopicBtn.getAttribute("aria-controls") !== "wd-topic-menu") wdTopicBtn.setAttribute("aria-controls", "wd-topic-menu");
        wdTopicBtn.setAttribute("aria-expanded", isWdTopicMenuOpen() ? "true" : "false");
        if (wdTopicBtn.title !== btnTip) wdTopicBtn.title = btnTip;
        if (wdTopicBtn.getAttribute("aria-label") !== btnTip) wdTopicBtn.setAttribute("aria-label", btnTip);
      }
      if (wdTopicLabel) setText(wdTopicLabel, pillLabel);
      if (wdTopicCount) { setText(wdTopicCount, ""); wdTopicCount.hidden = true; }
      if (wdTopicList && sig !== wdLinkedTopicsSig) {
        wdLinkedTopicsSig = sig;
        const primaryRoot = list[0]?.rootId || "";
        const itemsHtml = otherList.map((t) => {
          const ttl = String(t.title || "").trim() || fallbackLbl;
          const timeTxt = t.latestAt ? when(t.latestAt) : "";
          const isPrimary = t.rootId === primaryRoot;
          return `<button type="button" class="wd-topic-item${isPrimary ? " is-primary" : ""}" data-wd-thread-root="${esc(t.rootId)}" title="${esc(ttl)}"><span class="wd-topic-item-title">${esc(ttl)}</span>${timeTxt ? `<span class="wd-topic-item-meta">${esc(timeTxt)}</span>` : ""}</button>`;
        }).join("");
        const srcTag = tx("worker.sourceTopicTag", "来源话题");
        const srcFullTip = tx("worker.sourceTopicTitle", "当前来源话题：{title}", { title: srcTitle });
        const sourceHtml = `<hr class="wd-topic-sep" aria-hidden="true"><div class="wd-topic-source" data-wd-source-root="${esc(sourceRoot)}" title="${esc(srcFullTip)}"><span class="wd-topic-source-tag">${esc(srcTag)}</span><span class="wd-topic-source-title">${esc(srcTitle)}</span></div>`;
        setHTML(wdTopicList, itemsHtml + sourceHtml);
      }
      return;
    }

    const primary = list[0];
    const primaryTitle = String(primary.title || "").trim() || fallbackLbl;
    const multi = list.length >= 2;
    wdTopicMode = multi ? "menu" : "direct";
    wdTopicDirectRoot = multi ? "" : primary.rootId;
    const sig = `${curLang()}|direct|` + list.map((t) => `${t.rootId}:${t.title || ""}:${t.latestAt || 0}:${t.topicMatch ? 1 : 0}`).join("\n");
    wdHeadEl?.classList?.toggle("has-other-topics", false);
    if (!multi && isWdTopicMenuOpen()) closeWdTopicMenu({ immediate: true });
    if (wdTopicBtn) {
      wdTopicBtn.hidden = false;
      wdTopicBtn.classList?.remove("is-other-topics");
      wdTopicBtn.dataset.wdThread = multi ? "" : primary.rootId;
      if (multi) {
        if (wdTopicBtn.getAttribute("popovertarget") !== "wd-topic-menu") wdTopicBtn.setAttribute("popovertarget", "wd-topic-menu");
        if (wdTopicBtn.getAttribute("aria-controls") !== "wd-topic-menu") wdTopicBtn.setAttribute("aria-controls", "wd-topic-menu");
        wdTopicBtn.setAttribute("aria-expanded", isWdTopicMenuOpen() ? "true" : "false");
      } else {
        wdTopicBtn.removeAttribute("popovertarget");
        wdTopicBtn.removeAttribute("aria-controls");
        wdTopicBtn.removeAttribute("aria-expanded");
      }
      const btnTip = multi
        ? tx("worker.linkedTopicsTitle", "共 {n} 个关联话题：{title}", { n: list.length, title: primaryTitle })
        : tx("worker.openLinkedTopicTitle", "打开关联话题：{title}", { title: primaryTitle });
      if (wdTopicBtn.title !== btnTip) wdTopicBtn.title = btnTip;
      if (wdTopicBtn.getAttribute("aria-label") !== btnTip) wdTopicBtn.setAttribute("aria-label", btnTip);
    }
    if (wdTopicLabel) setText(wdTopicLabel, primaryTitle);
    if (wdTopicCount) {
      if (multi) {
        setText(wdTopicCount, `+${list.length - 1}`);
        wdTopicCount.hidden = false;
      } else {
        setText(wdTopicCount, "");
        wdTopicCount.hidden = true;
      }
    }
    if (wdTopicList && sig !== wdLinkedTopicsSig) {
      wdLinkedTopicsSig = sig;
      if (multi) {
        const html = list.map((t, idx) => {
          const ttl = String(t.title || "").trim() || fallbackLbl;
          const timeTxt = t.latestAt ? when(t.latestAt) : "";
          return `<button type="button" class="wd-topic-item${idx === 0 ? " is-primary" : ""}" data-wd-thread-root="${esc(t.rootId)}" title="${esc(ttl)}"><span class="wd-topic-item-title">${esc(ttl)}</span>${timeTxt ? `<span class="wd-topic-item-meta">${esc(timeTxt)}</span>` : ""}</button>`;
        }).join("");
        setHTML(wdTopicList, html);
      } else {
        setHTML(wdTopicList, "");
      }
    }
  }
  function syncWdMoreSep() {
    if (!wdMpInfoSep) return;
    const hasInfo = !!wdMoreState.cwdText;
    const hasBelow = !!(
      (wdMpScreen && !wdMpScreen.hidden)
      || (wdMpLog && !wdMpLog.hidden)
      || (wdMpWiden && !wdMpWiden.hidden)
      || (wdMpPopout && !wdMpPopout.hidden)
      || (wdMpDangerGroup && !wdMpDangerGroup.hidden)
    );
    const showSep = hasInfo && hasBelow;
    if (wdMpInfoSep.hidden !== !showSep) wdMpInfoSep.hidden = !showSep;
  }
  function syncWdMoreMenuInfo() {
    if (!wdMoreMenu) return;
    if (wdMpCwd && wdMpCwdText) {
      setText(wdMpCwdText, wdMoreState.cwdText || "");
      if (wdMpCwd.dataset.cwd !== (wdMoreState.rawCwd || "")) wdMpCwd.dataset.cwd = wdMoreState.rawCwd || "";
      if (wdMpCwd.hidden !== !wdMoreState.cwdText) wdMpCwd.hidden = !wdMoreState.cwdText;
    }
    const hasInfo = !!wdMoreState.cwdText;
    if (wdMpInfo && wdMpInfo.hidden !== !hasInfo) wdMpInfo.hidden = !hasInfo;
    syncWdMoreSep();
  }
  function curWdMode() {
    if (!wdPaneId || !find(wdPaneId)) return "chat";
    if (isWdShell()) return prefs.devMode() ? (wdMode === "chat" ? "screen" : wdMode) : "screen";
    if (prefs.devMode()) return wdMode;
    return wdPeekMode === "screen" ? "screen" : "chat";
  }
  function wdCloseTarget(ctx = null) {
    const c = ctx || resolveWorkerContext();
    const activePane = c.liveAgent || (!c.past ? c.livePane : null);
    if (!activePane) return null;
    const isManaged = !!(c.supW && !c.supW.ended && !activePane.hub);
    if (!isManaged && !activePane.workspace_id) return null;
    return {
      pane: activePane,
      paneId: activePane.pane_id || wdPaneId || "",
      worker: isManaged ? c.supW.name : "",
      supW: isManaged ? c.supW : null,
      workspaceId: activePane.workspace_id || "",
      isManaged,
    };
  }
  function syncWdStopUI(ctx = null) {
    const tgt = wdCloseTarget(ctx);
    const show = !!tgt;
    const titleTxt = tgt?.isManaged
      ? tx("worker.stopSessionTitle", "停止任务并关闭会话")
      : tx("worker.closeSessionTitle", "关闭会话（结束后台进程）");
    const ariaTxt = tgt?.isManaged
      ? tx("worker.stopSessionAria", "停止任务并关闭会话")
      : tx("worker.closeSessionAria", "关闭会话（结束后台进程）");
    const menuTxt = tgt?.isManaged
      ? tx("worker.moreStop", "停止任务并关闭会话")
      : tx("worker.moreClose", "关闭会话（结束后台进程）");
    if (wdStopBtn) {
      if (wdStopBtn.hidden !== !show) wdStopBtn.hidden = !show;
      if (show) {
        if (wdStopBtn.title !== titleTxt) wdStopBtn.title = titleTxt;
        if (wdStopBtn.getAttribute("aria-label") !== ariaTxt) wdStopBtn.setAttribute("aria-label", ariaTxt);
      }
    }
    if (wdMpStop) {
      if (wdMpStop.hidden !== !show) wdMpStop.hidden = !show;
      if (show && wdMpStopLabel) setText(wdMpStopLabel, menuTxt);
    }
  }
  function applyWdModeUI() {
    const m = curWdMode();
    const isLive = !!wdPaneId && !!find(wdPaneId);
    // Keep the top header strictly 2 lines in default chat view; show mode switch bar only when viewing screen/log.
    const showModeBar = isLive && m !== "chat" && (prefs.devMode() || (!isWdShell() && wdPeekMode === "screen"));
    if (wdViewerEl) wdViewerEl.dataset.mode = m;
    if (wdJumpBtn && m === "chat") wdJumpBtn.hidden = true;
    if (wdModeSegEl) {
      wdModeSegEl.hidden = !showModeBar;
      wdModeSegEl.querySelectorAll("button").forEach((b) => {
        const bm = b.dataset.wdMode;
        const on = bm === m;
        b.classList.toggle("on", on);
        b.setAttribute("aria-pressed", on ? "true" : "false");
        if (bm === "chat") b.hidden = isWdShell();
        if (bm === "log") b.hidden = !prefs.devMode();
      });
    }
    // Ctrl-C shows only where its click acts (wdActs().interrupt): a read-only run gets no dead button.
    const canInterrupt = isLive && !!wdActs().interrupt;
    if (wdInterruptBtn) {
      wdInterruptBtn.hidden = !canInterrupt;
      if (!canInterrupt) disarmInterrupt("worker");
    }
    if (wdMpInterrupt) wdMpInterrupt.hidden = !canInterrupt;
    if (wdMpScreen) {
      const canToggleScreen = isLive && !isWdShell();
      wdMpScreen.hidden = !canToggleScreen;
      if (canToggleScreen && wdMpScreenLabel) {
        wdMpScreenLabel.textContent = m === "screen"
          ? tx("worker.moreViewChat", "返回对话视图")
          : tx("worker.moreViewScreen", "查看终端屏幕");
      }
    }
    if (wdMpLog) {
      const canToggleLog = isLive && prefs.devMode();
      wdMpLog.hidden = !canToggleLog;
      if (canToggleLog && wdMpLogLabel) {
        wdMpLogLabel.textContent = m === "log"
          ? tx("worker.moreViewChat", "返回对话视图")
          : tx("worker.moreViewLog", "查看原始日志");
      }
    }
    if (!canInterrupt) disarmInterrupt("worker-more");
    syncWdStopUI();
    // The danger group (interrupt, stop) and its separator only while one of them shows.
    const showDanger = canInterrupt || !!(isLive && wdMpStop && !wdMpStop.hidden);
    if (wdMpDangerSep) wdMpDangerSep.hidden = !showDanger;
    if (wdMpDangerGroup) wdMpDangerGroup.hidden = !showDanger;
    syncWorkerWidenUI();
    syncWdMoreSep();
    if (wdBarEl) wdBarEl.hidden = !showModeBar;
    wdDrawer?.querySelector?.(".wd-top")?.classList?.toggle("has-bar", !!showModeBar);
    syncWdSummaryBar();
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
  function closeWorkerDrawerStream(opts = {}) {
    leaveChatFeed(wdThreadEl);
    clearStartupFallback(wdThreadEl);
    clearTimeout(wdSkelTimer);
    wdSkelTimer = 0;
    if (wdStreamRetryTimer) { clearTimeout(wdStreamRetryTimer); wdStreamRetryTimer = 0; }
    if (!opts.keepRetryAttempt) wdStreamRetryAttempt = 0;
    wdScreenSeq++;
    wdScreenWriting = false;
    wdScreenQueuedFrame = null;
    if (wdScreenScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(wdScreenScrollRAF);
      wdScreenScrollRAF = 0;
    }
    wdStream?.close();
    wdStream = null;
    wdRead?.abort();
    wdRead = null;
    wdTerm?.blur?.();
  }
  function attachWdStreamRecovery(es, id, modeName) {
    es.onopen = () => {
      if (wdStream === es) wdStreamRetryAttempt = 0;
    };
    es.onerror = async () => {
      if (wdStream !== es || es.readyState !== esClosedState()) return;
      try { await api("/api/session"); } catch {}
      if (wdStream !== es || isLoginVisible() || !activeWorkerKey || wdPaneId !== id || curWdMode() !== modeName) return;
      if (wdStreamRetryTimer) return;
      const delay = Math.min(15000, 1500 * Math.pow(2, Math.min(wdStreamRetryAttempt, 3)));
      wdStreamRetryAttempt++;
      wdStreamRetryTimer = setTimeout(() => {
        wdStreamRetryTimer = 0;
        if (wdStream === es && !isLoginVisible() && !document.hidden && activeWorkerKey && wdPaneId === id && curWdMode() === modeName) {
          openWorkerDrawerStream({ preserve: true, _isRetry: true });
        }
      }, delay);
    };
  }
  function cancelWdPrewarm() {
    if (wdPrewarmTimer) { clearTimeout(wdPrewarmTimer); wdPrewarmTimer = 0; }
  }
  function prewarmWdThreadMd(msgs, isAlive) {
    cancelWdPrewarm();
    if (!msgs || !msgs.length || !isWdSlidePending()) return;
    const todo = [];
    for (let i = msgs.length - 1; i >= 0; i--) {
      const m = msgs[i];
      if (m && m.kind !== "user" && m.kind !== "tool" && m.kind !== "thought" && m.kind !== "ask" && m.kind !== "compaction" && m.kind !== "retry" && !m.err_kind && m.text) {
        const rawKey = String(m.text);
        if (!mdCache.has(rawKey)) todo.push(rawKey);
      }
    }
    if (!todo.length) return;
    let idx = 0;
    const step = () => {
      wdPrewarmTimer = 0;
      if ((isAlive && !isAlive()) || !isWdSlidePending()) return;
      const t0 = performance.now();
      if (wdDrawer?._slideSettleAt && t0 >= wdDrawer._slideSettleAt - 28) return;
      while (idx < todo.length) {
        md(todo[idx++]);
        if (performance.now() - t0 >= 4) break;
      }
      if (idx < todo.length && isWdSlidePending()) {
        wdPrewarmTimer = setTimeout(step, 8);
      }
    };
    wdPrewarmTimer = setTimeout(step, 24);
  }
  function resetWdChatStateOnly(opts = null) {
    if (!wdThreadEl) return;
    clearStartupFallback(wdThreadEl);
    cancelWdPrewarm();
    if (!opts?.preserveBriefPref) {
      cancelBriefAutoCollapse(wdThreadEl);
      wdThreadEl._taskBriefManualState = null;
      wdThreadEl._startupBriefAutoExpanded = false;
      wdThreadEl._hadRealProgress = false;
    } else if (wdThreadEl._hadRealProgress) {
      cancelBriefAutoCollapse(wdThreadEl);
      wdThreadEl._startupBriefAutoExpanded = false;
    }
    clearTimeout(wdThreadEl._chunkTimer);
    wdThreadEl._chunkTimer = 0;
    wdThreadEl._chunking = false;
    wdThreadEl._backfilling = false;
    wdThreadEl._startBackfill = null;
    wdThreadEl._fillViewportTail = null;
    wdThreadEl._chunkState = null;
    wdThreadEl._needsPostPrepHydrate = false;
    clearWdContentReveal(wdThreadEl);
    clearWdSkelVeil(wdThreadEl);
    clearWdSwitchFade(wdThreadEl);
    wdThreadEl._awaitingLoad = false;
    wdThreadEl.classList?.remove("is-content-reveal", "is-switching-load", "is-worker-swap");
    stopTlLiveTicker(wdThreadEl);
    clearEarlierLoadTimers(wdThreadEl);
    wdThreadEl._hasInitialTaskAtTop = false;
    cancelChatDraw(wdThreadEl);
    cancelThreadStreamPacer(wdThreadEl);
    wdThreadEl._streamSeenSegs = null;
    stopStreamBottomFollow(wdThreadEl);
    cancelThreadScrollPin(wdThreadEl);
    wdThreadEl._earlierIdentity = "";
    wdThreadEl._pendingReconnectAnchor = null;
    wdThreadEl._loadingEarlier = false;
    wdThreadEl._earlierLeaving = false;
    wdThreadEl._keepEmptyEarlierSlot = false;
    wdThreadEl._animateEarlierPrepend = false;
    wdThreadEl._deferEarlierRowSync = false;
    const keepTl = opts?.preserveTlState ? wdThreadEl._tlState : null;
    wdThreadEl._sig = ""; wdThreadEl._dataSigAll = ""; wdThreadEl._rawMsgsSig = ""; wdThreadEl._tailRawSig = ""; wdThreadEl._tailCacheKey = ""; wdThreadEl._msgs = null; wdThreadEl._serverPlan = null; wdThreadEl._blocks = null; wdThreadEl._turnIds = null; wdThreadEl._turnDataSigs = null; wdThreadEl._turnContentKeys = null; wdThreadEl._tlState = keepTl; wdThreadEl._hasRunningStep = false; wdThreadEl._hasTimedLiveDur = false; wdThreadEl._isEnded = false; wdThreadEl._lastLiveWorking = undefined; wdThreadEl._lastLiveWaiting = undefined; wdThreadEl._hasTaskBriefFold = false; wdThreadEl._taskBriefPreview = ""; wdThreadEl._lazyRuns = null; wdThreadEl._older = null; wdThreadEl._restore = null; wdThreadEl._expandedPromptKeys = null; wdThreadEl._openCompactKeys = null;
    wdThreadEl._renderedCacheKey = "";
    wdThreadEl._loadingTranscriptSession = "";
    if (!opts?.keepRenderedWorkerKey) {
      wdThreadEl._renderedWorkerKey = "";
      wdThreadEl._failedTranscriptKey = "";
    }
    wdThreadEl._fresh = true;
    wdThreadEl._trackedAtBottom = true;
    wdLastLive = null; wdShowRaw = false;
  }
  function resetWdScreen() {
    closeTermLinkMenu?.();
    wdScreenSeq++;
    wdScreenWriting = false;
    wdScreenQueuedFrame = null;
    preXtermWdFrame = null;
    if (wdScreenScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(wdScreenScrollRAF);
      wdScreenScrollRAF = 0;
    }
    wdPrevScreenLines = null;
    wdPendingScreen = null;
    wdScreenFresh = true;
    wdScreenBufLines = 0;
    wdScreenSelecting = false;
    wdScreenCursorOffBottom = false;
    wdSize = { cols: 0, rows: 0 };
    if (wdJumpBtn) wdJumpBtn.hidden = true;
    if (wdTerm) {
      termFrameWraps.delete(wdTerm);
      wdTerm.reset();
      if (wdScreenEl) { wdScreenEl.scrollTop = 0; wdScreenEl.scrollLeft = 0; }
    }
  }
  const isWdSheetPrepping = () => !isDesktopDrawerViewport() && !!wdDrawer?.classList?.contains("is-sheet-prep");
  const isWdSlidePending = () => !isDesktopDrawerViewport() && !!wdDrawer?._slideSettleAt && wdDrawer._slideSettleAt > performance.now() + 16;
  const isWdSheetAnimating = () => !isDesktopDrawerViewport() && (!!wdDrawer?.classList?.contains("is-sheet-opening") || isWdSlidePending());
  const wdScreenNearBottom = () => {
    const buf = wdTerm?.buffer?.active;
    if (buf) return (buf.baseY - buf.viewportY) <= 2;
    return !wdScreenEl || (wdScreenEl.scrollHeight - wdScreenEl.scrollTop - wdScreenEl.clientHeight < 40);
  };
  function computeWdTermFontSize(cols) {
    if (!wdScreenEl || !wdScreenEl.clientWidth || !cols) return 12;
    const cs = typeof getComputedStyle === "function" ? getComputedStyle(wdScreenEl) : null;
    const pad = cs ? ((parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0) || 28) : 28;
    const fitW = Math.floor(((wdScreenEl.clientWidth - pad) / cols / 0.602) * 2) / 2;
    return Math.max(7.5, Math.min(13, fitW));
  }
  function desiredWdTermRows(el, paneRows, skipCachedCellH = false, fontSizeHint = 0) {
    const fallback = Math.max(TERM_MIN_ROWS, Math.min(TERM_MAX_ROWS, paneRows || wdSize.rows || 32));
    if (!el || !el.clientHeight) return fallback;
    const cs = typeof getComputedStyle === "function" ? getComputedStyle(el) : null;
    const padY = cs ? ((parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0)) : 0;
    const avail = el.clientHeight - padY;
    if (avail <= 0) return fallback;
    const cellH = skipCachedCellH ? 0 : (wdTerm?._core?._renderService?.dimensions?.css?.cell?.height || 0);
    const fs = fontSizeHint || wdTerm?.options?.fontSize || 12;
    const estH = cellH > 4 ? cellH : Math.max(10, Math.ceil(fs * (wdTerm?.options?.lineHeight || 1.15) * 1.18));
    return Math.max(TERM_MIN_ROWS, Math.min(TERM_MAX_ROWS, Math.floor(avail / estH)));
  }
  function applyWdTermFontSize(fs) {
    if (!wdTerm || wdTerm.options.fontSize === fs) return { fsChanged: false, cellStale: false };
    const prevCellH = wdTerm._core?._renderService?.dimensions?.css?.cell?.height || 0;
    wdTerm.options.fontSize = fs;
    try { wdTerm._core?._charSizeService?.measure?.(); } catch {}
    const nextCellH = wdTerm._core?._renderService?.dimensions?.css?.cell?.height || 0;
    const cellStale = !(nextCellH > 4 && nextCellH !== prevCellH);
    return { fsChanged: true, cellStale };
  }
  function fitWdTerm() {
    if (!wdTerm || !wdSize.cols || !wdScreenEl || !wdScreenEl.clientWidth) return;
    if (isWdSheetAnimating()) return;
    const was = wdScreenNearBottom();
    const fs = computeWdTermFontSize(wdSize.cols);
    const { fsChanged, cellStale } = applyWdTermFontSize(fs);
    const wantRows = desiredWdTermRows(wdScreenEl, wdSize.rows, cellStale, fs);
    if (wdTerm.rows !== wantRows && !wdScreenWriting && !wdScreenSelecting && !wdTerm.hasSelection?.() && wdPrevScreenLines) {
      const replay = { text: wdPrevScreenLines.join("\n"), cols: wdSize.cols, rows: wdSize.rows, soft_wraps: termFrameWraps.get(wdTerm)?.rows };
      wdPrevScreenLines = null;
      drawWdScreen(replay, was ? { atBottom: true } : { atBottom: false, termLine: wdTerm.buffer?.active?.viewportY || 0 });
    } else if (fsChanged && was) {
      const buf = wdTerm.buffer?.active;
      if (!buf || buf.viewportY !== buf.baseY) wdTerm.scrollToBottom?.();
      if (wdJumpBtn) wdJumpBtn.hidden = true;
    }
    syncScreenOverflowX(wdScreenEl);
  }
  function ensureWdTerm(initCols = 0, initPaneRows = 0) {
    if (wdTerm || !window.Terminal || !wdScreenEl) return;
    const css = getComputedStyle(document.documentElement);
    const cols = initCols || wdSize.cols || 120;
    const paneRows = initPaneRows || wdSize.rows || 32;
    const initFs = computeWdTermFontSize(cols);
    const initRows = desiredWdTermRows(wdScreenEl, paneRows, true, initFs);
    wdTerm = new Terminal({
      cols, rows: initRows,
      fontFamily: css.getPropertyValue("--mono"), fontSize: initFs, lineHeight: 1.15,
      cursorBlink: termCursorBlink(), scrollback: TERM_SCROLLBACK, allowTransparency: false, minimumContrastRatio: 4.5, theme: termTheme(),
      linkHandler: {
        activate(ev, url) {
          if (ev && typeof ev.button === "number" && ev.button !== 0) return;
          if (wdTerm?.hasSelection?.()) return;
          if (parseSafeExternalUrl(url)) openSafeExternalUrl(url);
        },
      },
    });
    bindTermScrollUX(wdTerm, wdScreenEl);
    wdScreenEl.addEventListener("scroll", () => {
      syncScreenOverflowX(wdScreenEl);
    }, { passive: true });
    wdTerm.open(wdScreenEl);
    // Measure real cell height right after open so initial row count matches the first frame cleanly.
    try { wdTerm._core?._charSizeService?.measure?.(); } catch {}
    const exactRows = desiredWdTermRows(wdScreenEl, paneRows, false, initFs);
    if (exactRows !== wdTerm.rows) {
      try { wdTerm.resize(cols, exactRows); } catch {}
    }
    wdTerm.onData((data) => { if (wdPaneId) typeIntoSpecificPane(find(wdPaneId), data, wdRun()); });
    wdTerm.onScroll(() => {
      if (curWdMode() !== "screen") return;
      if (wdScreenNearBottom()) {
        if (wdJumpBtn) wdJumpBtn.hidden = true;
        if (wdPendingScreen) { const p = wdPendingScreen; wdPendingScreen = null; drawWdScreen(p); }
      } else if (wdJumpBtn) wdJumpBtn.hidden = false;
    });
    bindTermUX(wdTerm, wdScreenEl, {
      setSelecting: (v) => { wdScreenSelecting = v; },
      isSelecting: () => wdScreenSelecting,
      onClearSelection: () => {
        if (wdPendingScreen && activeWorkerKey && curWdMode() === "screen") {
          const p = wdPendingScreen;
          wdPendingScreen = null;
          drawWdScreen(p);
        }
      },
    });
    wdScreenEl.addEventListener("click", () => { if (!wdTerm.hasSelection()) wdTerm.focus(); });
    darkMQ?.addEventListener?.("change", () => { if (wdTerm) wdTerm.options.theme = termTheme(); });
    addEventListener("calico:theme", () => { if (wdTerm) wdTerm.options.theme = termTheme(); });
    if (typeof ResizeObserver === "function") {
      let fitRAF = 0, lastW = 0, lastH = 0;
      const ro = new ResizeObserver((entries) => {
        if (isLayoutGliding() || isWdSheetAnimating() || !activeWorkerKey || curWdMode() !== "screen" || !wdSize.cols) return;
        const rect = entries?.[0]?.contentRect;
        const w = Math.round(rect?.width ?? wdScreenEl.clientWidth ?? 0);
        const h = Math.round(rect?.height ?? wdScreenEl.clientHeight ?? 0);
        if (w <= 0 || h <= 0) { lastW = 0; lastH = 0; return; }
        if (Math.abs(w - lastW) < 2 && Math.abs(h - lastH) < 2) return;
        lastW = w;
        lastH = h;
        if (fitRAF) return;
        fitRAF = requestAnimationFrame(() => {
          fitRAF = 0;
          if (!isLayoutGliding() && !isWdSheetAnimating() && activeWorkerKey && curWdMode() === "screen") fitWdTerm();
        });
      });
      try { ro.observe(wdScreenEl); } catch {}
    }
  }
  function drawWdScreen(f, restore = null) {
    if (isWdSlidePending()) {
      wdPendingScreen = f;
      scheduleAfterWdSlide(() => {
        if (activeWorkerKey && curWdMode() === "screen" && wdPendingScreen) {
          const pf = wdPendingScreen;
          wdPendingScreen = null;
          drawWdScreen(pf);
        }
      });
      return;
    }
    if (!wdTerm) {
      if (typeof window !== "undefined" && window.Terminal) {
        ensureWdTerm(f.cols || 120, f.rows || 32);
      } else if (typeof window !== "undefined" && !window.Terminal) {
        preXtermWdFrame = f;
        ensureXterm().then(() => {
          if (activeWorkerKey && curWdMode() === "screen") {
            const pf = preXtermWdFrame;
            preXtermWdFrame = null;
            ensureWdTerm(pf?.cols || 120, pf?.rows || 32);
            if (wdTerm && pf) drawWdScreen(pf);
          }
        }).catch(() => {});
      }
      if (!wdTerm) return;
    }
    if (!wdScreenFresh && (wdScreenSelecting || wdTerm.hasSelection?.())) { wdPendingScreen = f; return; }
    if (wdScreenWriting && !restore) { wdScreenQueuedFrame = f; return; }
    const stick = restore ? !!restore.atBottom : (wdScreenFresh || wdScreenNearBottom());
    const raw = (f.text || "").replace(/\r\n/g, "\n").replace(/\r/g, "");
    const lines = raw ? raw.split("\n") : [""];
    if (!stick && wdPrevScreenLines) {
      const check = Math.min(6, wdPrevScreenLines.length);
      const sameHead = lines.length >= wdPrevScreenLines.length &&
        wdPrevScreenLines.slice(0, check).every((l, i) => lines[i] === l);
      if (!sameHead) {
        wdPendingScreen = f;
        if (wdJumpBtn) wdJumpBtn.hidden = false;
        return;
      }
    }
    wdPendingScreen = null;
    const savedLine = restore && !restore.atBottom && typeof restore.termLine === "number"
      ? restore.termLine
      : (wdTerm.buffer?.active?.viewportY ?? 0);
    const cols = f.cols || wdSize.cols || 120;
    const paneRows = f.rows || wdSize.rows || 32;
    const dimChanged = cols !== wdSize.cols || paneRows !== wdSize.rows;
    if (dimChanged) wdSize = { cols, rows: paneRows };
    let cellStale = false;
    if (dimChanged && wdScreenEl?.clientWidth) {
      const fs = computeWdTermFontSize(cols);
      cellStale = applyWdTermFontSize(fs).cellStale;
    }
    const visRows = desiredWdTermRows(wdScreenEl, paneRows, cellStale);
    const needResize = cols !== wdTerm.cols || visRows !== wdTerm.rows;
    const delta = (!wdPrevScreenLines || needResize)
      ? computeScreenDelta(null, lines, visRows, cols, f.cursor, false, wdScreenBufLines)
      : computeScreenDelta(wdPrevScreenLines, lines, visRows, cols, f.cursor, wdScreenCursorOffBottom, wdScreenBufLines);
    if (delta.kind === "full") {
      if (wdPrevScreenLines || needResize) wdTerm.reset();
      if (needResize) wdTerm.resize(cols, visRows);
    }
    wdPrevScreenLines = lines;
    wdScreenFresh = false;
    wdScreenBufLines = delta.bufLines;
    wdScreenCursorOffBottom = !!delta.cursorOffBottom;
    const applyScroll = () => {
      updateTermFrameWraps(wdTerm, f.soft_wraps, delta.bufLines - lines.length);
      const buf = wdTerm?.buffer?.active;
      if (stick) {
        if (!buf || buf.viewportY !== buf.baseY) wdTerm.scrollToBottom?.();
        if (wdJumpBtn) wdJumpBtn.hidden = true;
      } else {
        if (buf && buf.viewportY !== savedLine) wdTerm.scrollToLine?.(savedLine);
        if (wdJumpBtn) wdJumpBtn.hidden = wdScreenNearBottom();
      }
    };
    if (delta.kind === "noop" || !delta.out) { applyScroll(); return; }
    const seq = wdScreenSeq;
    wdScreenWriting = true;
    termFrameWraps.delete(wdTerm);
    wdTerm.write(delta.out, () => {
      if (seq !== wdScreenSeq) return;
      wdScreenWriting = false;
      applyScroll();
      syncScreenOverflowX(wdScreenEl);
      if (wdScreenQueuedFrame) {
        const nextF = wdScreenQueuedFrame;
        wdScreenQueuedFrame = null;
        wdScreenScrollRAF = requestAnimationFrame(() => {
          wdScreenScrollRAF = 0;
          if (seq === wdScreenSeq && curWdMode() === "screen") drawWdScreen(nextF);
        });
      }
    });
  }
  function clearWdLive(paneId = wdPaneId, opts = {}) {
    wdLastLive = null;
    wdPendingLive = null;
    if (!opts.keepCache) {
      if (paneId) wdLiveCache.delete(paneId);
      if (wdLastLivePaneId) wdLiveCache.delete(wdLastLivePaneId);
    }
    if (wdLiveEl) {
      wdLiveEl.hidden = true;
      wdLiveEl.classList?.remove("is-working");
      wdLiveEl.innerHTML = "";
      wdLiveEl._html = "";
      wdLiveEl._lastTail = "";
      wdLiveEl._paneId = "";
      wdLiveEl._prevLiveStatus = "";
    }
    wdWorkingNoteActive = false;
    wdWorkingNoteTail = "";
    if (!opts.keepPeekNote) renderWdPeekNote();
    wdThreadEl?.classList?.remove("asking");
  }
  function mountWdWorkingBar(tail = "", meta = "") {
    if (!wdLiveEl) return;
    const norm = splitLiveTailMeta(tail, meta);
    if (norm.tail) wdLiveEl._lastTail = norm.tail;
    const shownTail = norm.tail || wdLiveEl._lastTail || tx("st.working", "工作中…");
    const metaStr = norm.meta;
    wdWorkingNoteActive = true;
    wdWorkingNoteTail = metaStr ? `${shownTail} · ${metaStr}` : shownTail;
    if (!wdLiveEl.hidden || wdLiveEl.classList?.contains?.("is-working")) {
      wdLiveEl.classList?.remove("is-working");
      wdLiveEl.hidden = true;
    }
    mountOrPatchAskBox(wdLiveEl, ""); // a card an answer left behind too
    renderWdPeekNote();
    syncWdStatusLine();
  }
  function primeWdLiveForOpen(id, liveAgent, supW) {
    if (!wdLiveEl) return;
    wdPendingLive = null;
    const cachedLive = id ? wdLiveCache.get(id) : null;
    const liveStatus = resolveEffectiveWorkerStatus(supW, liveAgent);
    if (liveStatus === "working") {
      const cachedWorking = cachedLive && cachedLive.status === "working" ? cachedLive : null;
      wdLiveEl._prevLiveStatus = "working";
      wdThreadEl?.classList?.remove("asking");
      if (wdLiveEl._paneId !== id) {
        wdLiveEl._lastTail = "";
        wdLiveEl._paneId = id;
      }
      mountWdWorkingBar(cachedWorking?.tail || "", cachedWorking?.meta || "");
      return;
    }
    if (liveStatus === "blocked" && cachedLive && cachedLive.status === "blocked" && !cachedLive.ask_silenced && cachedLive.asking !== false && cachedLive.approval) {
      wdLiveEl._prevLiveStatus = "blocked";
      if (isWdSheetPrepping()) {
        wdThreadEl?.classList?.add("asking");
        wdLiveEl.classList?.remove("is-working");
        wdLiveEl._lastTail = "";
        wdLiveEl._paneId = id;
        wdWorkingNoteActive = false;
        wdWorkingNoteTail = "";
        const savedRaw = showRaw;
        showRaw = wdShowRaw;
        const html = askHTML(liveCardAsk(id, cachedLive), liveAgent ? title(liveAgent) : (wdWorkerName || "agent"), false, cachedLive.blocked_kind ?? stopKind("blocked", liveAgent, supW));
        showRaw = savedRaw;
        mountOrPatchAskBox(wdLiveEl, html, id);
        syncAskActs(wdLiveEl, !!wdActs().approve);
        wdLiveEl.hidden = !html;
        renderWdPeekNote();
      } else {
        drawWdLive(cachedLive);
      }
      return;
    }
    // Idle / waiting / done / unknown: clear any stale cached working bar so non-working workers leave zero void.
    if (cachedLive && cachedLive.status !== liveStatus) wdLiveCache.delete(id);
    wdLiveEl._prevLiveStatus = liveStatus || "";
    wdThreadEl?.classList?.remove("asking");
    wdLiveEl.hidden = true;
    wdLiveEl.classList?.remove("is-working");
    wdLiveEl.innerHTML = "";
    wdLiveEl._html = "";
    wdLiveEl._lastTail = "";
    wdLiveEl._paneId = "";
    wdWorkingNoteActive = false;
    wdWorkingNoteTail = "";
    renderWdPeekNote();
    syncWdStatusLine();
  }
  function flushWdPendingLive() {
    if (!wdPendingLive) return;
    const next = wdPendingLive;
    wdPendingLive = null;
    if (activeWorkerKey && wdPaneId && curWdMode() === "chat") drawWdLive(next);
  }
  function handleWdLiveEnded(fallbackTitle = "", endedStatus = "", aborted = false) {
    if (!activeWorkerKey) return false;
    const endedPane = wdPaneId || wdLastLivePaneId;
    if (!wdWasLive) {
      clearWdLive(endedPane);
      if (wdGoneEl) wdGoneEl.hidden = true;
      return false;
    }
    const doneTitle = String(fallbackTitle || wdLastLiveTitle || wdTitleEl?.textContent || wdWorkerName || tx("worker.taskFallback", "任务")).trim();
    wdWasLive = false;
    wdLastLiveTitle = "";
    wdLastLivePaneId = "";
    clearWdLive(endedPane, { keepPeekNote: true });
    if (wdGoneEl) wdGoneEl.hidden = true;
    closeWorkerDrawer({ dismissAll: true });
    if (endedStatus === "error" || endedStatus === "failed") {
      toast(tx("worker.errorToast", "{title} 已出错", { title: doneTitle }));
    } else if (aborted) {
      toast(tx("worker.abortedToast", "{title} 已中止", { title: doneTitle }));
    } else {
      toast(tx("worker.doneToast", "{title} 已完成", { title: doneTitle }));
    }
    return true;
  }
  function drawWdLive(l) {
    const paneMatch = wdPaneId ? find(wdPaneId) : null;
    if (!activeWorkerKey || !wdPaneId || !paneMatch) {
      clearWdLive(wdPaneId);
      return;
    }
    const { supW, liveAgent } = resolveWorkerContext();
    const effSt = resolveEffectiveWorkerStatus(supW, paneMatch);
    if (supW?.ended || effSt === "gone" || effSt === "stopped" || effSt === "failed" || (!liveAgent && effSt === "shell")) {
      clearWdLive(wdPaneId);
      return;
    }
    wdLastLive = l;
    const isBlockedAsk = !!(l && l.status === "blocked" && !l.ask_silenced && l.asking !== false && l.approval);
    const card = isBlockedAsk ? liveCardAsk(wdPaneId, l, wdLiveCache.get(wdPaneId)) : null; // before the cache takes l
    if (wdPaneId) {
      if (l && (l.status === "working" || isBlockedAsk)) {
        wdLiveCache.set(wdPaneId, l);
        while (wdLiveCache.size > 24) wdLiveCache.delete(wdLiveCache.keys().next().value);
      } else {
        wdLiveCache.delete(wdPaneId);
      }
    }
    if (!wdLiveEl || !wdThreadEl) return;
    if (isWdSlidePending()) {
      wdPendingLive = l;
      return;
    }
    wdPendingLive = null;
    const wasHidden = !!wdLiveEl.hidden;
    const wasWorking = !!wdLiveEl.classList?.contains("is-working");
    const prevLiveWorking = wdLiveEl._prevLiveStatus === "working";
    const prevLiveWaiting = wdLiveEl._prevLiveStatus === "waiting";
    const nextLiveWorking = l.status === "working";
    const nextLiveWaiting = l.status === "waiting";
    wdLiveEl._prevLiveStatus = l.status || "";
    if (wdPaneId && l && l.status && typeof syncSuperAskFromLive === "function") {
      syncSuperAskFromLive(wdPaneId, wdWorkerName || "", l);
    }
    wdThreadEl.classList.toggle("asking", isBlockedAsk);

    if (nextLiveWorking) {
      if (wdLiveEl._paneId !== wdPaneId) {
        wdLiveEl._lastTail = "";
        wdLiveEl._paneId = wdPaneId;
      }
      mountWdWorkingBar(l.tail, l.meta);
      syncTlLiveWhisper(wdThreadEl, l.tail);
      const needWorkingRedraw = wdThreadEl._lastLiveWorking === undefined
        ? (!prevLiveWorking || prevLiveWaiting)
        : (!wdThreadEl._lastLiveWorking || !!wdThreadEl._lastLiveWaiting);
      if (needWorkingRedraw && wdThreadEl._msgs?.length && typeof wdThreadEl._redraw === "function") {
        queueMicrotask(() => { if (activeWorkerKey && wdPaneId && !isWdSlidePending()) wdThreadEl._redraw?.(); });
      }
      return;
    }

    const was = nearBottom(wdThreadEl);
    settleOnceTyped(wdThreadEl);
    wdLiveEl.classList?.remove("is-working");
    wdLiveEl._lastTail = "";
    wdWorkingNoteActive = false;
    wdWorkingNoteTail = "";
    let html = "";
    if (isBlockedAsk) {
      const v = wdPaneId ? find(wdPaneId) : null;
      const savedRaw = showRaw;
      showRaw = wdShowRaw;
      html = askHTML(card, v ? title(v) : (wdWorkerName || "agent"), false, l.blocked_kind ?? stopKind("blocked", v, supW));
      showRaw = savedRaw;
    }
    mountOrPatchAskBox(wdLiveEl, html, wdPaneId);
    syncAskActs(wdLiveEl, !!wdActs().approve);
    const nextHidden = !html;
    wdLiveEl.hidden = nextHidden;
    renderWdPeekNote();
    if (wasHidden !== nextHidden || wasWorking) stick(wdThreadEl, was);
    const needIdleRedraw = wdThreadEl._lastLiveWorking === undefined
      ? (prevLiveWorking || prevLiveWaiting !== nextLiveWaiting)
      : (!!wdThreadEl._lastLiveWorking || !!wdThreadEl._lastLiveWaiting !== nextLiveWaiting);
    if (needIdleRedraw && wdThreadEl._msgs?.length && typeof wdThreadEl._redraw === "function") {
      queueMicrotask(() => { if (activeWorkerKey && wdPaneId && !isWdSlidePending()) wdThreadEl._redraw?.(); });
    }
  }
  function clearWdModelDisplay(syncMenu = false) {
    if (wdModelEl) {
      wdModelEl._html = "";
      wdModelEl._modelText = "";
      wdModelEl.hidden = true;
      wdModelEl.textContent = "";
      wdModelEl.title = "";
    }
    wdHeaderModel = "";
    wdHeaderRawModel = "";
    wdHeaderEffort = "";
    wdHeaderModelInfo = null;
    if (syncMenu) syncWdMoreMenuInfo();
    syncWdStatusLine();
  }
  function resetWdModel(syncMenu = false) {
    wdModelKey = "";
    if (wdModelEl) wdModelEl._key = "";
    clearWdModelDisplay(syncMenu);
  }
  function applyWdModelDisplay(disp, info = null) {
    if (wdModelEl) {
      if (disp.modelEffort) {
        setHTML(wdModelEl, `<span class="wd-model-name">${esc(disp.modelMain)}</span><span class="wd-model-effort"> · ${esc(disp.modelEffort)}</span>`);
      } else {
        setText(wdModelEl, disp.modelMain);
      }
      wdModelEl._modelText = disp.modelStr;
      wdModelEl.title = disp.modelTitle || disp.modelStr;
      wdModelEl.hidden = false;
    }
    wdHeaderModel = disp.model ? String(disp.modelName || disp.modelMain || "").trim() : "";
    wdHeaderRawModel = disp.rawModel || disp.model || "";
    wdHeaderEffort = normalizeEffortValue(disp.effort);
    wdHeaderModelInfo = info || null;
    syncWdStatusLine();
  }
  function pickWdRun(v, supW, past) {
    return resolveWorkerRunTuple(v, supW, past);
  }
  async function renderWdModel(v, supW, past = null) {
    const run = pickWdRun(v, supW, past);
    // Same rule as the header label: a matched Calico worker's kind is the
    // engine it was launched with. Its model catalog (and cache key) must use
    // that plugin kind, not the underlying CLI kind reported on the pane.
    const kind = normModelKind(supW?.kind || v?.kind || past?.kind);
    const machine = v?.machine ?? supW?.machine ?? past?.machine ?? "";
    const key = run ? [v?.pane_id || supW?.name || past?.id || "", kind, machine, ...run].join("|") : "";
    if (wdModelKey === key) return;
    wdModelKey = key;
    if (wdModelEl) wdModelEl._key = key;
    if (!key) {
      clearWdModelDisplay(true);
      return;
    }
    // A plugin catalog that does not list this kind's models gets no model
    // segment at all (rather than borrowing another engine's default).
    const catalogMissing = (info) => !run[0] && !run[1] && !info?.default && !hasModelCatalog(info);
    const isPeer = !!(v?.pane_id && hubOf(v.pane_id));
    const cachedInfo = isPeer ? {} : modelInfoResolved[kind + "@" + (machine || "")];
    if (cachedInfo) {
      if (catalogMissing(cachedInfo)) clearWdModelDisplay(true);
      else applyWdModelDisplay(formatRunModelDisplay(run, kind, cachedInfo), cachedInfo);
      syncQuotaContext();
      return;
    }
    if (run[0] || run[1]) {
      applyWdModelDisplay(formatRunModelDisplay(run, kind, {}), {});
    } else {
      clearWdModelDisplay(true);
    }
    const info = await modelsFor(kind, machine || "", { passive: true }).catch(() => ({}));
    if (!activeWorkerKey || wdModelKey !== key) return;
    if (catalogMissing(info)) {
      clearWdModelDisplay(true);
    } else {
      applyWdModelDisplay(formatRunModelDisplay(run, kind, info), info);
    }
    syncQuotaContext();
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
  function syncWdSummaryBar() {
    // Task summary is tucked inside the "More" details popover so the drawer opens straight to progress.
    if (wdSummaryEl && !wdSummaryEl.hidden) wdSummaryEl.hidden = true;
    wdDrawer?.querySelector?.(".wd-top")?.classList?.remove("has-summary");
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
  function syncWdErrBanner(ctx = wdLastStatusCtx) {
    if (!wdErrBanner) return;
    if (!ctx) {
      if (!wdErrBanner.hidden) wdErrBanner.hidden = true;
      return;
    }
    const { status, lastErr, retryCount, stop } = ctx;
    const isErrOrRetry = status === "retrying" || status === "error" || (status === "failed" && !!stop);
    const errText = String(lastErr || "").trim();
    const n = Number(retryCount) || 0;
    if (!isErrOrRetry || (!errText && n <= 0)) {
      if (!wdErrBanner.hidden) wdErrBanner.hidden = true;
      return;
    }
    const isRetrying = status === "retrying";
    const wantCls = `wd-err-banner ${isRetrying ? "is-retrying" : "is-error"}`;
    if (wdErrBanner.className !== wantCls) wdErrBanner.className = wantCls;
    const headTitle = isRetrying
      ? (n > 0
        ? tx("worker.errBannerRetryingCount", "自动重试中 · 第 {n} 次尝试", { n })
        : tx("worker.errBannerRetrying", "自动重试中"))
      : stopKindLabel(stop) || (n > 0
        ? (n === 1
          ? tx("worker.errBannerExhaustedOne", "自动重试已耗尽 · 共重试 1 次")
          : tx("worker.errBannerExhaustedMany", "自动重试已耗尽 · 共重试 {n} 次", { n }))
        : tx("worker.errBannerError", "执行出错"));
    const hintHtml = isRetrying
      ? `<span class="wd-err-hint">${esc(tx("worker.errBannerRetryingHint", "系统自动兜底，无需介入"))}</span>`
      : stop ? `<span class="wd-err-hint">${esc(tx("side.errQuotaSub", "可换个模型继续，或等额度重置"))}</span>` : "";
    const detailHtml = errText
      ? `<div class="wd-err-detail mono">${esc(errText)}</div>`
      : "";
    setHTML(
      wdErrBanner,
      `<div class="wd-err-head"><span class="dot ${isRetrying ? "retrying" : "error"}" aria-hidden="true"></span><span class="wd-err-title">${esc(headTitle)}</span>${hintHtml}</div>${detailHtml}`
    );
    if (wdErrBanner.hidden) wdErrBanner.hidden = false;
  }
  // Header second line: `状态 · [引擎图标] 模型 · 思考强度`. Live run state / token
  // summary belongs to the drawer footer bar, so it is never repeated here.
  function syncWdStatusLine(ctx = wdLastStatusCtx) {
    if (!wdStatusEl || !ctx) return;
    const { status, isLive, lastErr, retryCount, kind, stop } = ctx;
    const stCls = status + (stop ? ` is-${stop}` : ""), wantCls = "status " + stCls;
    if (wdStatusEl.className !== wantCls) wdStatusEl.className = wantCls;
    if (status === "blocked") syncAskStop(wdLiveEl, wdLiveCache.get(wdPaneId), stop);
    const stLabel = ctx.label || (isLive && status === "blocked" ? blockedWorkerLabel(ctx.activePane, undefined, ctx.supW)
      : stopKindLabel(stop) || formatWorkerRetryStatusLabel(status, retryCount, isLive, !!ctx.archived, !!ctx.aborted));
    const showErr = !(isLive && status === "working") && !!lastErr;
    const badge = renderEngineModelBadge({
      kind,
      model: wdHeaderRawModel || wdHeaderModel,
      effort: wdHeaderEffort,
      info: wdHeaderModelInfo || undefined,
      allowCatalogDefault: false,
    });
    const parts = [`<span class="wd-status-state">${esc(stLabel)}</span>`];
    if (showErr) {
      parts.push(`<span class="wd-status-sep" aria-hidden="true">·</span><span class="wd-status-err">${esc(wdShortErrText(lastErr))}</span>`);
    }
    if (badge.html) {
      parts.push(`<span class="wd-status-sep" aria-hidden="true">·</span>${badge.html}`);
    }
    const tip = [stLabel, showErr ? String(lastErr).replace(/\s+/g, " ").trim() : "", badge.tip].filter(Boolean).join(" · ");
    if (wdStatusEl.title !== tip) wdStatusEl.title = tip;
    setHTML(wdStatusEl, `<span class="dot ${esc(stCls)}" aria-hidden="true"></span><span class="wd-status-txt">${parts.join("")}</span>`);
    syncWdErrBanner(ctx);
  }
  function syncWorkerDrawerMeta(opts = null) {
    if (!activeWorkerKey || !wdDrawer) return;
    const { supW, livePaneId, livePane, liveAgent, name, past, transcriptTarget } = resolveWorkerContext();
    if (livePaneId && livePaneId !== wdPaneId) DrawerShell.setWorkerPaneId(livePaneId);
    if (past?.id) wdHistId = past.id;
    const activePane = liveAgent || (!past ? livePane : null);
    // A matched Calico worker keeps the engine it was launched with; compatible
    // CLI plugin workers (minimax-claude/deepseek-claude) surface the underlying
    // CLI kind (claude) on the pane, which must not relabel the engine.
    const kind = supW?.kind || activePane?.kind || past?.kind || "";
    let status = resolveEffectiveWorkerStatus(supW, activePane) || "gone";
    const sub = past?.sub || past?.cmd || null; // a session card's sub-agent or command: how it stands, as its card says
    if (sub) status = sub.status === "running" && !sessEnded(past.card) ? "working" : sub.status === "error" ? "error" : "gone";
    const lastLiveStatus = hubDisplayStatus(wdLastLive);
    if (!liveAgent && (status === "shell" || status === "starting") && lastLiveStatus && lastLiveStatus !== "shell" &&
      !(wdLastLive.ask_silenced && hubDisplayStatus(supW) === "starting")) status = lastLiveStatus;
    const stop = sub ? "" : stopKind(status, activePane, supW);
    const lastErr = (status === "error" || status === "retrying" || (status === "failed" && stop)) ? effectiveAgentLastError(activePane, supW) : "";
    const retryCount = (status === "error" || status === "retrying") ? effectiveAgentRetryCount(activePane, supW) : 0;
    const workerEnded = !!(supW?.ended || status === "gone" || status === "stopped" || status === "failed");
    const aborted = workerEnded && status !== "failed" && status !== "error" && isWorkerAborted(supW, past);
    const isLive = !!activePane;
    if (workerEnded) {
      clearWdLive(wdPaneId || wdLastLivePaneId);
    } else if (isLive && wdWorkingNoteActive && status !== "working" && status !== "starting" && wdLastLive?.status !== "working") {
      wdWorkingNoteActive = false;
      wdWorkingNoteTail = "";
    }
    const pastLbl = workerLabelOf(past) || (past?.title && !isDirtyHistTitle(past.title) ? cleanLabel(past.title) : "");
    const workerLbl = (activePane ? agentLabelOf(activePane) : "") || workerLabelOf(supW) || pastLbl;
    const dispTitle = workerLbl || name || (past ? histName(past) : "") || wdTaskTitle || (activePane ? title(activePane) : tx("worker.defaultTitle", "进行中任务"));
    if (isLive) {
      const becameLive = !wdWasLive;
      wdWasLive = true;
      wdLastLiveTitle = dispTitle;
      wdLastLivePaneId = activePane.pane_id || wdPaneId || "";
      if (!liveAgent && isWdShell() && wdViewerEl?.dataset?.mode === "chat" && !wdThreadEl?._msgs?.length) {
        applyWdModeUI();
        openWorkerDrawerStream();
      } else if (liveAgent && wdViewerEl?.dataset?.mode === "screen" && curWdMode() === "chat") {
        applyWdModeUI();
        resetWdScreen();
        openWorkerDrawerStream();
      } else if (becameLive && !wdStream && !wdThreadEl?._chatView && livePaneId) {
        applyWdModeUI();
        openWorkerDrawerStream({ preserve: true });
      }
      if (curWdMode() === "chat") syncStartupTask(wdThreadEl, supW?.task);
    } else {
      if (wdWasLive) {
        handleWdLiveEnded(dispTitle, status, aborted);
        return;
      }
      clearWdLive(wdPaneId || wdLastLivePaneId);
      if (wdGoneEl) wdGoneEl.hidden = true;
      if (!opts?.skipThreadRedraw && wdThreadEl && !wdThreadEl._msgs && !wdThreadEl._awaitingLoad && curWdMode() === "chat" && transcriptTarget?.session) {
        const tKey = wdTranscriptCacheKey(transcriptTarget);
        if (tKey && wdThreadEl._failedTranscriptKey !== tKey) {
          loadWdHistory(transcriptTarget, supW, { preserve: true, _quietUpgrade: true });
        }
      }
    }
    if (wdTitleEl) {
      const fullTip = workerLbl && name && workerLbl !== name ? `${workerLbl} (${name})` : dispTitle;
      setText(wdTitleEl, dispTitle);
      if (wdTitleEl.title !== fullTip) wdTitleEl.title = fullTip;
    }
    const kl = kind ? (pluginLabelOf(kind) || kind) : "";
    if (wdKindEl) {
      setText(wdKindEl, kl);
      if (wdKindEl.hidden !== !kl) wdKindEl.hidden = !kl;
    }
    if (wdMetaKindEl) {
      setText(wdMetaKindEl, kl);
      if (wdMetaKindEl.hidden !== !kl) wdMetaKindEl.hidden = !kl;
    }
    const showRole = !!(isWorker(name) || supW || past?.created_by || wdArchiveOnly);
    if (wdRoleEl) {
      if (wdRoleEl.hidden !== !showRole) wdRoleEl.hidden = !showRole;
    }
    wdLastStatusCtx = { status, stop, isLive, activePane, supW, lastErr, retryCount, kind, archived: !!(wdArchiveOnly && !supW), aborted, label: past?.cmd ? sessCmdStatus(past.cmd, sessEnded(past.card)) || tx("sess.cmds", "后台命令") : sub ? sessSubStatus(sub.status, sessEnded(past.card)) || tx("sess.subs", "子 agent") : "" };
    if (wdLocateCallBtn) wdLocateCallBtn.hidden = !sub?.call;
    syncWdStatusLine(wdLastStatusCtx);
    renderWdPeekNote();
    const rawCwd = activePane?.cwd || supW?.cwd || past?.cwd || "";
    const mach = activePane?.machine ?? supW?.machine ?? past?.machine ?? "";
    const ms = state.machines || [];
    const home = ms.find((m) => m.id === mach)?.home;
    const shortCwd = rawCwd ? (home && rawCwd.startsWith(home) ? "~" + rawCwd.slice(home.length) : tilde(rawCwd)) : "";
    const cwdTxt = (ms.length > 1 && mach ? machineName(mach) + (shortCwd ? " · " : "") : "") + shortCwd;
    const cwdDisp = wdCompactCwdLabel(rawCwd, shortCwd, mach, ms);
    if (wdCwdEl) {
      setText(wdCwdEl, cwdDisp.label);
      if (wdCwdEl.title !== cwdDisp.fullTitle) wdCwdEl.title = cwdDisp.fullTitle;
      if (wdCwdEl.hidden !== !cwdDisp.label) wdCwdEl.hidden = !cwdDisp.label;
    }
    renderWdModel(liveAgent, supW, past);
    const popHref = isLive
      ? `#/p/${encodeURIComponent(activePane.pane_id)}`
      : (!wdArchiveOnly && past) ? `#/h/${encodeURIComponent(past.id)}` : "";
    const popLabel = isLive ? tx("worker.popoutLive", "独立全屏打开会话") : tx("worker.popoutHist", "独立全屏查看记录");
    if (wdPopoutBtn) {
      if (wdPopoutBtn.hidden !== !popHref) wdPopoutBtn.hidden = !popHref;
      if (popHref) {
        if (wdPopoutBtn.getAttribute?.("href") !== popHref) wdPopoutBtn.href = popHref;
        if (wdPopoutBtn.title !== popLabel) wdPopoutBtn.title = popLabel;
      }
    }
    if (wdMpPopout) {
      if (wdMpPopout.hidden !== !popHref) wdMpPopout.hidden = !popHref;
      if (popHref && wdMpPopout.getAttribute?.("href") !== popHref) wdMpPopout.href = popHref;
      if (wdMpPopoutLabel) setText(wdMpPopoutLabel, popLabel);
    }
    const wtMap = computeWorkerThreadMap();
    const mapped = (!wdArchiveOnly || supW) && name ? wtMap.get(name) : null;
    const linkedThreads = Array.isArray(mapped?.threads) ? [...mapped.threads] : (mapped?.rootId ? [mapped] : []);
    const topReturn = peekDrawerReturn();
    const needThreadInfo = !!(wdFromThread || (topReturn?.kind === "thread" && topReturn.entryId));
    const entries = needThreadInfo ? allKnownEntries() : null;
    const tInfo = entries?.length ? computeReplyThreads(entries) : null;
    const source = activeWorkerSourceThread(tInfo);
    const ensureThreadInLinked = (rawId, titleHint = "") => {
      if (!rawId) return;
      const resolved = tInfo ? resolveThread(tInfo, rawId, rawId) : null;
      const rootId = resolved?.rootId || rawId;
      if (linkedThreads.some((t) => t.rootId === rootId)) return;
      const srvHit = Array.isArray(sup?.topics) ? sup.topics.find((x) => x && (x.root_id === rootId || x.latest_id === rootId)) : null;
      const title = cleanTopicText(titleHint) || resolved?.title || cleanTopicText(resolved?.topic) || cleanTopicText(srvHit?.topic) || cleanTopicText(srvHit?.title) || tx("worker.linkedThread", "关联话题");
      const latestAt = (+new Date(resolved?.latest?.at || srvHit?.latest_at || 0)) || 0;
      linkedThreads.unshift({
        rootId,
        focusId: entryKey(resolved?.latest) || srvHit?.latest_id || rootId,
        title,
        topic: resolved?.topic || cleanTopicText(srvHit?.topic) || "",
        list: resolved?.list || [],
        lastMentionAt: latestAt,
        structured: true,
        topicMatch: false,
        totalCount: resolved?.totalCount || Number(srvHit?.total_count) || 1,
        latestAt,
      });
    };
    if (wdFromThread) ensureThreadInLinked(wdFromThread, source.rootId ? source.title : "");
    if (source.rootId) ensureThreadInLinked(source.rootId, source.title);
    const primaryRoot = linkedThreads[0]?.rootId || "";
    if (wdThreadBtn) {
      const showLegacyThreadBtn = !!primaryRoot && (!source.rootId || linkedThreads.some((t) => t.rootId !== source.rootId));
      if (wdThreadBtn.hidden !== !showLegacyThreadBtn) wdThreadBtn.hidden = !showLegacyThreadBtn;
      if (wdThreadBtn.dataset.wdThread !== primaryRoot) wdThreadBtn.dataset.wdThread = primaryRoot;
    }
    syncWdLinkedTopics(linkedThreads, source.rootId ? { sourceRoot: source.rootId, sourceTitle: source.title } : {});
    wdMoreState.cwdText = cwdTxt;
    wdMoreState.rawCwd = rawCwd;
    syncWdSummaryBar();
    syncWdMoreMenuInfo();
    if (wdGoneEl && !wdGoneEl.hidden) wdGoneEl.hidden = true;
    applyWdModeUI();
    syncWorkerComposerUI();
    syncQuotaContext();
    if (!opts?.skipThreadRedraw && wdThreadEl && wdThreadEl._msgs?.length && typeof wdThreadEl._redraw === "function" && !isWdSlidePending()) {
      const nextLiveCtx = resolveThreadLiveContext(wdThreadEl);
      const nextLiveWorking = !!nextLiveCtx.isLiveWorking;
      const nextLiveWaiting = !!nextLiveCtx.isWaiting;
      const nextLiveRetrying = !!nextLiveCtx.isRetrying;
      const nextEnded = !!nextLiveCtx.isEnded;
      const workingChanged = wdThreadEl._lastLiveWorking !== undefined && wdThreadEl._lastLiveWorking !== nextLiveWorking;
      const waitingChanged = wdThreadEl._lastLiveWaiting !== undefined && wdThreadEl._lastLiveWaiting !== nextLiveWaiting;
      const retryingChanged = wdThreadEl._lastLiveRetrying !== undefined && wdThreadEl._lastLiveRetrying !== nextLiveRetrying;
      const endedChanged = wdThreadEl._isEnded !== undefined && wdThreadEl._isEnded !== nextEnded;
      if (workingChanged || waitingChanged || retryingChanged || endedChanged) {
        const seq = wdSeq;
        const sched = typeof queueMicrotask === "function" ? queueMicrotask : (fn) => Promise.resolve().then(fn);
        sched(() => { if (activeWorkerKey && wdSeq === seq && !isWdSlidePending()) wdThreadEl._redraw?.(); });
      }
    }
  }
  function scheduleAfterWdSlide(fn) {
    clearTimeout(wdDrawer?._deferredDrawTimer);
    if (wdDrawer) {
      wdDrawer._deferredDrawTimer = 0;
      wdDrawer._onSlideSettled = null;
    }
    const remain = !isDesktopDrawerViewport() && wdDrawer?._slideSettleAt
      ? (wdDrawer._slideSettleAt - performance.now())
      : 0;
    if (remain > 16) {
      let ran = false;
      const runOnce = () => {
        if (ran) return;
        ran = true;
        clearTimeout(wdDrawer._deferredDrawTimer);
        wdDrawer._deferredDrawTimer = 0;
        wdDrawer._onSlideSettled = null;
        wdDrawer._slideSettleAt = 0;
        cancelWdPrewarm();
        fn();
        flushWdPendingLive();
      };
      wdDrawer._onSlideSettled = runOnce;
      wdDrawer._deferredDrawTimer = setTimeout(runOnce, Math.min(480, Math.ceil(remain) + 25));
      return true;
    }
    if (wdDrawer) wdDrawer._slideSettleAt = 0;
    cancelWdPrewarm();
    fn();
    flushWdPendingLive();
    return false;
  }
  function clearWdScrollRestore() {
    wdScrollRestoreGen++;
    wdScrollRestoreActive = false;
    if (wdThreadEl) wdThreadEl._restore = null;
  }
  function scheduleWdScrollRestore(top) {
    if (!wdThreadEl) return;
    cancelThreadScrollPin(wdThreadEl);
    bindThreadScrollPinAbort(wdThreadEl);
    wdThreadEl._onUserScrollAbort = () => {
      if (wdScrollRestoreActive) clearWdScrollRestore();
    };
    const target = Math.max(0, Math.round(Number(top) || 0));
    const gen = ++wdScrollRestoreGen;
    wdScrollRestoreActive = true;
    const apply = () => {
      if (gen !== wdScrollRestoreGen || !activeWorkerKey) return;
      markProgrammaticScroll(160);
      wdThreadEl.scrollTop = target;
    };
    wdThreadEl._restore = { scrollTop: target, atBottom: false };
    apply();
    if (typeof requestAnimationFrame === "function") {
      requestAnimationFrame(apply);
      requestAnimationFrame(() => requestAnimationFrame(apply));
    }
    for (const delay of [60, 220, 520]) {
      setTimeout(() => {
        if (gen !== wdScrollRestoreGen || !activeWorkerKey) return;
        apply();
        if (delay === 520 && gen === wdScrollRestoreGen) wdScrollRestoreActive = false;
      }, delay);
    }
  }
  function pinWdThreadBottomOnce(el) {
    if (!el || el._trackedAtBottom === false || el._restore) return;
    const sc = scroller(el);
    if (!sc) return;
    const sh = sc.scrollHeight;
    const ch = sc.clientHeight;
    if (ch > 0 && sh > ch && (sh - sc.scrollTop - ch) > 1) {
      markProgrammaticScroll(120);
      sc.scrollTop = sh;
    }
    el._trackedAtBottom = true;
  }
  function armWdBottomPinWhenReady(alive) {
    if (!wdThreadEl || wdThreadEl._trackedAtBottom === false || wdThreadEl._restore) return;
    if ((isWdSheetPrepping() || (!isDesktopDrawerViewport() && isWdSlidePending())) && wdDrawer) {
      wdDrawer._onPrepFrame = () => {
        if (!alive() || !wdThreadEl || wdThreadEl._trackedAtBottom === false || wdThreadEl._restore) return;
        pinWdThreadBottomOnce(wdThreadEl);
      };
      scheduleAfterWdSlide(() => {
        if (!alive() || !wdThreadEl || wdThreadEl._trackedAtBottom === false || wdThreadEl._restore) return;
        armThreadBottomPin(wdThreadEl);
      });
    } else {
      armThreadBottomPin(wdThreadEl);
    }
  }
  function mountWdThread(msgs, emptyMsg, opts = {}) {
    if (!wdThreadEl) return;
    const { cacheKey = "", rawSig = "", isAlive = null, allowReveal = false, switchFade = false, noBirthPace = false } = opts;
    const mobile = !isDesktopDrawerViewport();
    const alive = () => !isAlive || isAlive();
    const desktopGlideOpen = !mobile && _drawerGlideState?.drawerEl === wdDrawer && _drawerGlideState?.kind === "open";
    const desktopColdSlice = !mobile && !wdThreadEl._sig && Array.isArray(msgs) && msgs.length > (switchFade ? 24 : 6);
    const useDesktopTail = desktopGlideOpen ? (Array.isArray(msgs) && msgs.length > 6) : desktopColdSlice;
    const paintNow = (tailOnlyPrepping) => {
      if (!alive()) return;
      const sliceDesktop = !tailOnlyPrepping && useDesktopTail;
      const deferDesktopBackfill = sliceDesktop && desktopGlideOpen;
      drawThread(msgs, wdThreadEl, emptyMsg, {
        tailGroups: tailOnlyPrepping ? wdMobileTailGroups() : ((mobile || sliceDesktop) ? wdDesktopTailGroups() : 0),
        deferBackfill: tailOnlyPrepping || deferDesktopBackfill,
        skipSyncScroll: tailOnlyPrepping,
        revealFromSkel: !tailOnlyPrepping && allowReveal,
        noBirthPace: !!noBirthPace,
        cacheKey,
        rawSig,
        isAlive: alive,
      });
      if (tailOnlyPrepping) wdThreadEl._needsPostPrepHydrate = true;
      else if (wdThreadEl._needsPostPrepHydrate) {
        wdThreadEl._needsPostPrepHydrate = false;
        syncExpandedPrompts(wdThreadEl);
        hydrateRichContent(wdThreadEl);
      }
      if (!wdThreadEl._chunking) {
        wdThreadEl._renderedCacheKey = cacheKey;
        wdThreadEl._rawMsgsSig = rawSig;
      }
      if (deferDesktopBackfill && wdThreadEl._chunking && wdDrawer) {
        wdDrawer._onDesktopGlideSettled = () => {
          if (!alive()) return;
          hydrateRichContent(wdThreadEl);
          wdThreadEl._startBackfill?.();
        };
      }
      if (!tailOnlyPrepping && switchFade && !allowReveal && !wdThreadEl.classList?.contains?.("is-content-reveal")) {
        triggerWdSwitchFade(wdThreadEl);
      }
      if (tailOnlyPrepping && wdDrawer) {
        wdDrawer._onPrepFrame = () => {
          if (!alive()) return;
          wdThreadEl._fillViewportTail?.();
          syncExpandedPrompts(wdThreadEl);
          if (wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) {
            pinWdThreadBottomOnce(wdThreadEl);
          }
        };
        scheduleAfterWdSlide(() => {
          if (!alive()) return;
          wdThreadEl._needsPostPrepHydrate = false;
          hydrateRichContent(wdThreadEl);
          wdThreadEl._startBackfill?.();
          if (wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) {
            armThreadBottomPin(wdThreadEl);
          }
        });
      }
    };
    if (mobile && isWdSheetPrepping()) {
      if ((!msgs || !msgs.length) && wdThreadEl.querySelector?.(".thread-skel")) {
        scheduleAfterWdSlide(() => paintNow(false));
        return;
      }
      paintNow(true);
      return;
    }
    if (mobile && isWdSlidePending()) {
      prewarmWdThreadMd(msgs, alive);
      scheduleAfterWdSlide(() => paintNow(false));
      return;
    }
    paintNow(false);
  }
  function prepareWdColdLoad(preserve, alive, opts = null) {
    if (!wdThreadEl) return;
    clearWdSkelVeil(wdThreadEl);
    if (opts?.quietUpgrade) {
      wdThreadEl._awaitingLoad = true;
      return;
    }
    if (preserve && wdThreadEl.childElementCount > 0) {
      wdThreadEl._awaitingLoad = true;
      wdThreadEl.classList?.add?.("is-switching-load");
      wdSkelTimer = setTimeout(() => {
        wdSkelTimer = 0;
        if (alive() && !wdThreadEl._msgs) {
          wdThreadEl.classList?.remove?.("is-switching-load");
          wdThreadEl.innerHTML = SKELETON;
        }
      }, WD_SWITCH_SKEL_DELAY_MS);
      return;
    }
    wdThreadEl._awaitingLoad = true;
    wdThreadEl.classList?.remove?.("is-switching-load");
    if (isDesktopDrawerViewport()) {
      if (wdThreadEl.innerHTML) wdThreadEl.innerHTML = "";
      wdSkelTimer = setTimeout(() => {
        wdSkelTimer = 0;
        if (alive() && !wdThreadEl._msgs) {
          wdThreadEl.innerHTML = SKELETON;
        }
      }, 90);
    } else {
      if (!wdThreadEl.querySelector?.(".thread-skel")) {
        wdThreadEl.innerHTML = SKELETON;
      }
    }
  }
  async function loadWdHistory(past, supW, opts = {}) {
    if (!wdThreadEl) return;
    if ((past?.sub || past?.cmd) && !opts._subRead) return refreshSessSubDrawer(past, opts); // a session card's sub-agent or command: one read at a time
    if (past?.cmd) return loadSessCmd(past);
    const seq = ++wdSeq;
    wdRead?.abort();
    const read = wdRead = new AbortController();
    const preserve = !!opts.preserve;
    const alive = () => seq === wdSeq && !!activeWorkerKey && !read.signal.aborted; // a read let go paints nothing, nor its error
    clearTimeout(wdSkelTimer);
    wdSkelTimer = 0;
    clearTimeout(wdDrawer?._deferredDrawTimer);
    if (wdDrawer) {
      wdDrawer._deferredDrawTimer = 0;
      wdDrawer._onSlideSettled = null;
    }
    const target = past?.session ? past : (makeWorkerTranscriptTarget(supW, wdWorkerName || supW?.name || "") || null);
    if (!target) {
      resetWdChatStateOnly();
      clearWdLive(wdPaneId);
      if (isBootingAgentWorker({ supW })) {
        renderStartupPlaceholder(wdThreadEl, supW?.task || "");
        return;
      }
      if (wdArchiveOnly && !opts._afterHistRefresh && wdHistId && typeof loadHistory === "function") {
        prepareWdColdLoad(preserve, alive);
        loadHistory().then(() => {
          if (!alive()) return;
          const nextCtx = resolveWorkerContext();
          loadWdHistory(nextCtx.transcriptTarget || nextCtx.past, nextCtx.supW, {
            preserve: false,
            _afterHistRefresh: true,
            _afterDetailRefresh: true,
          });
        }).catch(() => {
          if (!alive()) return;
          loadWdHistory(null, null, { preserve: false, _afterHistRefresh: true, _afterDetailRefresh: true });
        });
        return;
      }
      const cachedDetail = !wdArchiveOnly && wdWorkerName ? wdWorkerDetailCache.get(wdDetailCacheKey(wdWorkerName, supW)) : null;
      const effW = mergeWorkerDetail(supW, cachedDetail);
      const cachedTarget = detailToTranscriptTarget(cachedDetail, effW, wdWorkerName || effW?.name || "");
      if (cachedTarget && wdThreadEl._failedTranscriptKey !== wdTranscriptCacheKey(cachedTarget)) {
        loadWdHistory(cachedTarget, effW, { preserve, _afterHistRefresh: !!opts._afterHistRefresh, _afterDetailRefresh: true });
        return;
      }
      const rep = String(effW?.last_report || "").trim();
      const errTxt = String(effW?.last_error || "").trim();
      const clipped = isClippedWorkerSummary(effW);
      if (!wdArchiveOnly && ((!rep && !errTxt) || clipped) && !opts._afterDetailRefresh && wdWorkerName) {
        prepareWdColdLoad(preserve, alive);
        const needHist = !opts._afterHistRefresh && typeof loadHistory === "function";
        const histP = needHist ? loadHistory().catch(() => {}) : Promise.resolve();
        fetchWdWorkerDetail(wdWorkerName, effW).then((detail) => {
          if (!alive()) return;
          const curCtx = resolveWorkerContext();
          const mergedW = mergeWorkerDetail(curCtx.supW || effW, detail);
          if (detail?.worker && !effW) syncWorkerDrawerMeta({ skipThreadRedraw: true });
          const fastTarget = curCtx.transcriptTarget || detailToTranscriptTarget(detail, mergedW, wdWorkerName || mergedW?.name || "");
          if (fastTarget) {
            if (curCtx.past?.id) wdHistId = curCtx.past.id;
            loadWdHistory(fastTarget, mergedW, { preserve: false, _afterHistRefresh: !needHist, _afterDetailRefresh: true });
            return;
          }
          if (detail?.worker && wdLastStatusCtx && (wdLastStatusCtx.status === "error" || wdLastStatusCtx.status === "retrying")) {
            const fullErr = String(mergedW?.last_error || "").trim();
            const fullRetries = effectiveAgentRetryCount(null, mergedW);
            if ((fullErr && fullErr !== wdLastStatusCtx.lastErr) || fullRetries !== wdLastStatusCtx.retryCount) {
              wdLastStatusCtx = { ...wdLastStatusCtx, lastErr: fullErr || wdLastStatusCtx.lastErr, retryCount: fullRetries || wdLastStatusCtx.retryCount };
              syncWdStatusLine(wdLastStatusCtx);
            }
          }
          if (detail?.worker && (String(mergedW?.last_report || "").trim() || String(mergedW?.last_error || "").trim())) {
            loadWdHistory(null, mergedW, { preserve: false, _afterHistRefresh: true, _afterDetailRefresh: true });
            const nextSeq = wdSeq;
            if (needHist) {
              histP.then(() => {
                if (wdSeq !== nextSeq || !activeWorkerKey || wdThreadEl._msgs) return;
                const nextCtx = resolveWorkerContext();
                if (nextCtx.transcriptTarget) {
                  if (nextCtx.past?.id) wdHistId = nextCtx.past.id;
                  loadWdHistory(nextCtx.transcriptTarget, nextCtx.supW || mergedW, {
                    preserve: !isWdSheetPrepping(),
                    _afterHistRefresh: true,
                    _afterDetailRefresh: true,
                    _quietUpgrade: !isWdSheetPrepping(),
                  });
                }
              });
            }
            return;
          }
          histP.then(() => {
            if (!alive()) return;
            const nextCtx = resolveWorkerContext();
            const finalW = mergeWorkerDetail(nextCtx.supW || effW, detail);
            // A worker outside the SSE snapshot may have an older namesake
            // in history. Prefer the requested worker's own detail first.
            const fallback = !finalW ? workerHist(wdWorkerName, 0) : null;
            const nextTarget = nextCtx.transcriptTarget || detailToTranscriptTarget(detail, finalW, wdWorkerName || finalW?.name || "") || fallback;
            if (nextTarget) {
              if (nextCtx.past?.id || fallback?.id) wdHistId = nextCtx.past?.id || fallback.id;
              loadWdHistory(nextTarget, finalW, { preserve: false, _afterHistRefresh: true, _afterDetailRefresh: true });
            } else {
              loadWdHistory(null, finalW, { preserve: false, _afterHistRefresh: true, _afterDetailRefresh: true });
            }
          });
        }).catch(() => {
          if (!alive()) return;
          loadWdHistory(null, effW, { preserve: false, _afterHistRefresh: true, _afterDetailRefresh: true });
        });
        return;
      }
      const hadSkel = !!wdThreadEl.querySelector?.(".thread-skel");
      const skelOpacity = hadSkel ? captureWdSkelOpacity(wdThreadEl) : "";
      const hadCold = hadSkel || !!wdThreadEl._awaitingLoad || !!wdThreadEl.classList?.contains?.("is-switching-load");
      wdThreadEl._awaitingLoad = false;
      wdThreadEl.classList?.remove?.("is-switching-load");
      renderWdEndedFallback(effW);
      if (activeWorkerKey) syncWdSummaryBar();
      if (hadCold && !isWdSheetPrepping() && !isWdSlidePending()) triggerWdContentReveal(wdThreadEl, { fromSkel: hadSkel, skelOpacity });
      else if (preserve && !isWdSheetPrepping() && !isWdSlidePending()) triggerWdSwitchFade(wdThreadEl);
      if (!opts._afterHistRefresh && (wdWorkerName || wdHistId) && typeof loadHistory === "function") {
        loadHistory().then(() => {
          if (!alive()) return;
          const nextCtx = resolveWorkerContext();
          const nextTarget = nextCtx.transcriptTarget || nextCtx.past;
          if (nextTarget) {
            if (nextCtx.past?.id) wdHistId = nextCtx.past.id;
            const prepNow = isWdSheetPrepping();
            loadWdHistory(nextTarget, nextCtx.supW || effW, {
              preserve: !prepNow,
              _afterHistRefresh: true,
              _afterDetailRefresh: !!opts._afterDetailRefresh,
              _quietUpgrade: !prepNow && (!!rep || !!errTxt || !!effW?.task || isWdSlidePending()),
            });
          } else if (!opts._afterDetailRefresh && effW?.ended && !effW?.session) {
            fetchWdWorkerDetail(wdWorkerName, effW).then((detail) => {
              if (!alive() || !detail) return;
              const mergedW = mergeWorkerDetail(resolveWorkerContext().supW || effW, detail);
              const detailTarget = detailToTranscriptTarget(detail, mergedW, wdWorkerName || mergedW?.name || "");
              if (detailTarget) {
                const prepNow = isWdSheetPrepping();
                loadWdHistory(detailTarget, mergedW, {
                  preserve: !prepNow,
                  _afterHistRefresh: true,
                  _afterDetailRefresh: true,
                  _quietUpgrade: !prepNow && (!!rep || !!errTxt || !!mergedW?.task || isWdSlidePending()),
                });
              } else if (String(mergedW?.last_report || "").trim() !== rep || String(mergedW?.last_error || "").trim() !== errTxt) {
                renderWdEndedFallback(mergedW);
              }
            }).catch(() => {});
          }
        }).catch(() => {});
      }
      return;
    }
    const cacheKey = wdTranscriptCacheKey(target);
    const earlierCached = getThreadEarlierCache(cacheKey);
    const cached = (earlierCached?.msgs?.length ? earlierCached.msgs : null) || threadCache.get(cacheKey);
    const sameRendered = wdThreadEl._renderedCacheKey === cacheKey && !!wdThreadEl._sig;
    const q = new URLSearchParams({ kind: target.kind, session: target.session, cwd: target.cwd || "" });
    if (target.machine) q.set("machine", target.machine);
    const bindHistoryMeta = (msgs, earlier, plan = null) => {
      resetEarlier(wdThreadEl, (c) => target.url ? `${target.url}&before=${c}` : `/api/transcript?${q}&before=${c}`, cacheKey);
      wdThreadEl._msgs = msgs;
      wdThreadEl._liveEarlier = earlier || 0;
      wdThreadEl._serverPlan = plan || null;
      wdThreadEl._redraw = () => {
        if (alive()) {
          const allMsgs = threadMsgs(wdThreadEl);
          const curRawSig = workerMsgsRawSig(allMsgs, earlierCursor(wdThreadEl), wdThreadEl._serverPlan || null);
          drawThread(allMsgs, wdThreadEl, tx("worker.noMsgs", "这个任务会话没有消息记录。"), { rawSig: curRawSig });
          wdThreadEl._renderedCacheKey = cacheKey;
          wdThreadEl._rawMsgsSig = curRawSig;
        }
      };
    };
    const emptyMsg = tx("worker.noMsgs", "这个任务会话没有消息记录。");
    if (!sameRendered) {
      const sameWorkerContentMounted = !!(
        activeWorkerKey &&
        wdThreadEl._renderedWorkerKey === activeWorkerKey &&
        (wdThreadEl.querySelector?.('.msg.user.is-task-fold[data-initial-task="1"]') ||
          wdThreadEl.querySelector?.(".wd-startup-note") ||
          wdThreadEl.querySelector?.(".msg.assistant"))
      );
      resetWdChatStateOnly(sameWorkerContentMounted ? { preserveBriefPref: true, keepRenderedWorkerKey: true } : null);
      clearWdLive(wdPaneId);
      if (cached) {
        const cachedEarlier = earlierCached ? earlierCached.earlier : (wdHistoryEarlier.get(cacheKey) || 0);
        const cachedPlan = threadPlanCache.get(cacheKey) || null;
        const cachedRawSig = workerMsgsRawSig(cached, cachedEarlier, cachedPlan);
        bindHistoryMeta(cached, cachedEarlier, cachedPlan);
        if (isWdSheetPrepping() || !isWdSlidePending()) {
          mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: false, switchFade: preserve && !isWdSheetPrepping() });
          wdThreadEl._fresh = true;
          const fetchedAt = wdHistoryFetchedAt.get(cacheKey) || 0;
          if (fetchedAt && (performance.now() - fetchedAt) < 3000 && !opts._fresh) return;
        } else if (preserve && wdThreadEl.childElementCount > 0) {
          wdThreadEl.classList?.add?.("is-switching-load");
          mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: false, switchFade: true });
          wdThreadEl._fresh = true;
        } else {
          if (!wdThreadEl.querySelector?.(".thread-skel")) wdThreadEl.innerHTML = SKELETON;
          mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: true });
          wdThreadEl._fresh = true;
        }
      } else {
        prepareWdColdLoad(preserve, alive, (opts._quietUpgrade || sameWorkerContentMounted) ? { quietUpgrade: true } : null);
      }
    } else {
      clearWdSkelVeil(wdThreadEl);
      wdThreadEl._awaitingLoad = false;
      wdThreadEl.classList?.remove?.("is-switching-load");
      wdThreadEl._serverPlan = wdThreadEl._serverPlan || threadPlanCache.get(cacheKey) || null;
      syncWorkerTodoUI(extractWorkerTodos(threadMsgs(wdThreadEl), wdThreadEl._serverPlan || null));
      clearWdLive(wdPaneId);
      if (wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) wdThreadEl._fresh = true;
      armWdBottomPinWhenReady(alive);
    }
    wdThreadEl._loadingTranscriptSession = target.session || "";
    if (target._fromWorker && !opts._afterHistRefresh && wdWorkerName && typeof loadHistory === "function") {
      loadHistory().catch(() => {});
    }
    try {
      const r = await fetchWdTranscript(target, read.signal);
      if (!alive() || !r) return;
      wdThreadEl._loadingTranscriptSession = "";
      wdThreadEl._failedTranscriptKey = "";
      clearTimeout(wdSkelTimer);
      wdSkelTimer = 0;
      const nextMsgs = r.messages || [];
      const nextEarlier = r.earlier || 0;
      const nextPlan = r.plan || null;
      if (!nextMsgs.length && !nextEarlier && (supW?.last_report || supW?.last_error || isClippedWorkerSummary(supW) || (!supW && (wdWorkerName || target?.name)) || (wdArchiveOnly && (wdWorkerName || target?.name)))) {
        let effW = supW;
        const detailName = wdWorkerName || supW?.name || target?.name || "";
        if (detailName && !opts._afterDetailRefresh && (isClippedWorkerSummary(effW) || !effW || effW?.ended || (wdArchiveOnly && !effW))) {
          const detail = await fetchWdWorkerDetail(detailName, effW);
          if (!alive()) return;
          if (detailMatchesTarget(detail, target, wdArchiveOnly)) {
            effW = mergeWorkerDetail(effW, detail);
            if (!supW && detail?.worker && !wdArchiveOnly) syncWorkerDrawerMeta({ skipThreadRedraw: true });
          }
        }
        if (effW?.last_report || effW?.last_error || effW?.task) {
          const hadSkel = !!wdThreadEl.querySelector?.(".thread-skel");
          const skelOpacity = hadSkel ? captureWdSkelOpacity(wdThreadEl) : "";
          const hadCold = hadSkel || !!wdThreadEl._awaitingLoad || !!wdThreadEl.classList?.contains?.("is-switching-load");
          wdThreadEl._awaitingLoad = false;
          wdThreadEl.classList?.remove?.("is-switching-load");
          renderWdEndedFallback(effW);
          if (activeWorkerKey) syncWdSummaryBar();
          if (hadCold) triggerWdContentReveal(wdThreadEl, { fromSkel: hadSkel, skelOpacity });
          return;
        }
      }
      bindHistoryMeta(nextMsgs, nextEarlier, nextPlan);
      const liveEarlierCached = getThreadEarlierCache(cacheKey);
      if (liveEarlierCached?.msgs?.length) {
        const overlapIdx = findCachedPrefixOverlap(liveEarlierCached.msgs, nextMsgs);
        if (overlapIdx > 0) {
          wdThreadEl._older = liveEarlierCached.msgs.slice(0, overlapIdx);
          wdThreadEl._olderEarlier = liveEarlierCached.earlier;
          keepThreadEarlier(cacheKey, threadMsgs(wdThreadEl), earlierCursor(wdThreadEl));
        } else if (overlapIdx < 0) {
          clearThreadEarlierCache(cacheKey);
        }
      }
      const allMsgs = threadMsgs(wdThreadEl);
      const nextRawSig = workerMsgsRawSig(allMsgs, earlierCursor(wdThreadEl), nextPlan);
      if (wdThreadEl._renderedCacheKey === cacheKey && wdThreadEl._rawMsgsSig && wdThreadEl._rawMsgsSig === nextRawSig && wdThreadEl._sig) {
        wdThreadEl._pendingReconnectAnchor = null;
        syncWorkerTodoUI(extractWorkerTodos(allMsgs, wdThreadEl._serverPlan || null));
        if (!wdThreadEl._scrollPin && wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore && !isWdSlidePending()) {
          armThreadBottomPin(wdThreadEl);
        }
        scheduleAutoLoadEarlier(wdThreadEl); // the cached draw had no messages to page from
        return;
      }
      if (wdThreadEl._tailCacheKey === cacheKey && wdThreadEl._tailRawSig && wdThreadEl._tailRawSig === nextRawSig && wdThreadEl._startBackfill) {
        syncWorkerTodoUI(extractWorkerTodos(allMsgs, wdThreadEl._serverPlan || null));
        scheduleAfterWdSlide(() => {
          if (!alive()) return;
          hydrateRichContent(wdThreadEl);
          wdThreadEl._startBackfill?.();
          if (wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) armThreadBottomPin(wdThreadEl);
        });
        return;
      }
      mountWdThread(allMsgs, emptyMsg, { cacheKey, rawSig: nextRawSig, isAlive: alive, allowReveal: true });
    } catch (err) {
      if (!alive()) return;
      wdThreadEl._loadingTranscriptSession = "";
      wdThreadEl._failedTranscriptKey = cacheKey;
      clearTimeout(wdSkelTimer);
      wdSkelTimer = 0;
      if (sameRendered) return;
      let effW = supW;
      const detailName = wdWorkerName || supW?.name || target?.name || "";
      if (detailName && !opts._afterDetailRefresh && (isClippedWorkerSummary(effW) || !effW || effW.ended || !effW.last_report)) {
        const detail = await fetchWdWorkerDetail(detailName, effW);
        if (!alive()) return;
        if (detail && detailMatchesTarget(detail, target, wdArchiveOnly)) {
          effW = mergeWorkerDetail(effW, detail);
          if (!supW && detail?.worker && !wdArchiveOnly) syncWorkerDrawerMeta({ skipThreadRedraw: true });
          const altTarget = !wdArchiveOnly ? detailToTranscriptTarget(detail, effW, detailName) : null;
          const altKey = wdTranscriptCacheKey(altTarget);
          if (altTarget && altKey && altKey !== cacheKey && altTarget.session !== target.session && !opts._retriedDetailSession) {
            loadWdHistory(altTarget, effW, {
              preserve: false,
              _afterHistRefresh: true,
              _afterDetailRefresh: true,
              _retriedDetailSession: true,
            });
            return;
          }
        }
      }
      const hadSkel = !!wdThreadEl.querySelector?.(".thread-skel");
      const skelOpacity = hadSkel ? captureWdSkelOpacity(wdThreadEl) : "";
      const hadCold = hadSkel || !!wdThreadEl._awaitingLoad || !!wdThreadEl.classList?.contains?.("is-switching-load");
      wdThreadEl._awaitingLoad = false;
      wdThreadEl.classList?.remove?.("is-switching-load");
      renderWdEndedFallback(effW, err.message || tx("worker.histUnavailable", "暂时读不到历史记录"));
      if (activeWorkerKey) syncWdSummaryBar();
      if (hadCold) triggerWdContentReveal(wdThreadEl, { fromSkel: hadSkel, skelOpacity });
    }
  }
  function openWorkerDrawerStream(opts = {}) {
    closeWorkerDrawerStream({ keepRetryAttempt: !!opts._isRetry });
    const preserve = !!opts.preserve;
    const { supW, livePaneId, livePane, liveAgent, past, transcriptTarget } = resolveWorkerContext();
    const activePane = liveAgent || (!past ? livePane : null);
    DrawerShell.setWorkerPaneId(livePaneId);
    applyWdModeUI();
    if (!activePane || !livePaneId) {
      loadWdHistory(transcriptTarget, supW, { preserve });
      return;
    }
    const id = livePaneId;
    const m = curWdMode();
    if (wdGoneEl && !wdGoneEl.hidden) wdGoneEl.hidden = true;
    if (m === "chat") {
      const seq = ++wdSeq;
      const cacheKey = "p:" + id;
      const earlierCached = getThreadEarlierCache(cacheKey);
      const cached = (earlierCached?.msgs?.length ? earlierCached.msgs : null) || threadCache.get(cacheKey);
      const sameRendered = wdThreadEl._renderedCacheKey === cacheKey && !!wdThreadEl._sig;
      const isBgReconnect = !!(opts._isRetry || opts._isReconnect);
      const alive = () => seq === wdSeq && !!activeWorkerKey && wdPaneId === id && curWdMode() === "chat";
      const emptyMsg = tx("worker.waitingOutput", "等待任务输出…");
      const sameWorkerBriefMounted = !!(
        !sameRendered &&
        activeWorkerKey &&
        wdThreadEl._renderedWorkerKey === activeWorkerKey &&
        (wdThreadEl.querySelector?.('.msg.user.is-task-fold[data-initial-task="1"]') ||
          wdThreadEl.querySelector?.(".wd-startup-note") ||
          wdThreadEl.querySelector?.(".msg.assistant"))
      );
      if (!sameRendered) {
        resetWdChatStateOnly(
          (opts._isRetry || sameWorkerBriefMounted)
            ? { preserveBriefPref: true, preserveTlState: !!opts._isRetry, keepRenderedWorkerKey: sameWorkerBriefMounted }
            : null
        );
      } else {
        clearWdSkelVeil(wdThreadEl);
        wdThreadEl._awaitingLoad = false;
        wdThreadEl.classList?.remove?.("is-switching-load");
        wdThreadEl._serverPlan = wdThreadEl._serverPlan || threadPlanCache.get(cacheKey) || null;
        syncWorkerTodoUI(extractWorkerTodos(threadMsgs(wdThreadEl), wdThreadEl._serverPlan || null));
      }
      resetEarlier(wdThreadEl, (c) => paneURL(id, "earlier") + "?before=" + c, cacheKey);
      wdThreadEl.classList.remove("asking");
      const wasLiveHidden = !!wdLiveEl?.hidden;
      primeWdLiveForOpen(id, activePane, supW);
      if (!sameRendered) {
        if (cached) {
          if (Array.isArray(cached) && (cached.length > 1 || (cached.length === 1 && cached[0]?.kind !== "user"))) {
            wdThreadEl._hadRealProgress = true;
          }
          const cachedEarlier = earlierCached ? earlierCached.earlier : (wdHistoryEarlier.get(cacheKey) || 0);
          wdThreadEl._liveEarlier = cachedEarlier;
          const cachedPlan = threadPlanCache.get(cacheKey) || null;
          wdThreadEl._serverPlan = cachedPlan;
          const cachedRawSig = workerMsgsRawSig(cached, cachedEarlier, cachedPlan);
          if (isWdSheetPrepping() || !isWdSlidePending()) {
            mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: false, switchFade: preserve && !isWdSheetPrepping(), noBirthPace: true });
            wdThreadEl._fresh = true;
          } else if (preserve && wdThreadEl.childElementCount > 0) {
            wdThreadEl.classList?.add?.("is-switching-load");
            mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: false, switchFade: true, noBirthPace: true });
            wdThreadEl._fresh = true;
          } else {
            if (!wdThreadEl.querySelector?.(".thread-skel")) wdThreadEl.innerHTML = SKELETON;
            mountWdThread(cached, emptyMsg, { cacheKey, rawSig: cachedRawSig, isAlive: alive, allowReveal: true, noBirthPace: true });
            wdThreadEl._fresh = true;
          }
        } else {
          prepareWdColdLoad(preserve, alive, sameWorkerBriefMounted ? { quietUpgrade: true } : null);
        }
      } else if (!isBgReconnect) {
        if (wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) wdThreadEl._fresh = true;
        armWdBottomPinWhenReady(alive);
      } else if (!isWdSlidePending() && wasLiveHidden && wdLiveEl && !wdLiveEl.hidden && wdThreadEl._trackedAtBottom !== false) {
        stick(wdThreadEl, true);
      }
      wdThreadEl._redraw = () => {
        if (!alive() || flushChatDraw(wdThreadEl)) return;
        const allMsgs = threadMsgs(wdThreadEl);
        const curRawSig = workerMsgsRawSig(allMsgs, earlierCursor(wdThreadEl), wdThreadEl._serverPlan || null);
        const glidingOpen = isDesktopDrawerViewport() && _drawerGlideState?.drawerEl === wdDrawer && _drawerGlideState?.kind === "open";
        drawThread(allMsgs, wdThreadEl, emptyMsg, { cacheKey, rawSig: curRawSig, deferBackfill: glidingOpen });
        if (!wdThreadEl._chunking) {
          wdThreadEl._renderedCacheKey = cacheKey;
          wdThreadEl._rawMsgsSig = curRawSig;
        }
      };
      const clearSkel = () => { if (wdSkelTimer) { clearTimeout(wdSkelTimer); wdSkelTimer = 0; } };
      const showPane = (msgs) => {
        if (!msgs || !msgs.length) {
          const ctx = resolveWorkerContext();
          if (isMatureLiveWorker(ctx) && !wdThreadEl._msgs?.length && (wdThreadEl._awaitingLoad || wdThreadEl._hadRealProgress || wdThreadEl.querySelector?.(".thread-skel"))) {
            showStartup();
            return;
          }
        }
        clearSkel();
        if (wdThreadEl._matureStartupGraceTimer) {
          clearTimeout(wdThreadEl._matureStartupGraceTimer);
          wdThreadEl._matureStartupGraceTimer = 0;
        }
        keepThread(cacheKey, msgs);
        keepThreadPlan(cacheKey, wdThreadEl._serverPlan || null);
        const curEarlier = earlierCursor(wdThreadEl);
        if (wdThreadEl._older && wdThreadEl._older.length) {
          keepThreadEarlier(cacheKey, msgs, curEarlier);
        }
        keepWdEarlier(cacheKey, (Array.isArray(msgs) && msgs.length <= 240) ? curEarlier : 0);
        const curRawSig = workerMsgsRawSig(msgs, curEarlier, wdThreadEl._serverPlan || null);
        if (wdThreadEl._renderedCacheKey === cacheKey && wdThreadEl._rawMsgsSig && wdThreadEl._rawMsgsSig === curRawSig && wdThreadEl._sig) {
          wdThreadEl._pendingReconnectAnchor = null;
          syncWorkerTodoUI(extractWorkerTodos(msgs, wdThreadEl._serverPlan || null));
          if (!isBgReconnect && !wdThreadEl._scrollPin && wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore && !isWdSlidePending()) {
            armThreadBottomPin(wdThreadEl);
          }
          scheduleAutoLoadEarlier(wdThreadEl); // the cached draw had no messages to page from
          return;
        }
        if (wdThreadEl._tailCacheKey === cacheKey && wdThreadEl._tailRawSig && wdThreadEl._tailRawSig === curRawSig && wdThreadEl._startBackfill) {
          syncWorkerTodoUI(extractWorkerTodos(msgs, wdThreadEl._serverPlan || null));
          if (isDesktopDrawerViewport() && _drawerGlideState?.drawerEl === wdDrawer && _drawerGlideState?.kind === "open") {
            return;
          }
          scheduleAfterWdSlide(() => {
            if (!alive()) return;
            hydrateRichContent(wdThreadEl);
            wdThreadEl._startBackfill?.();
            if (!isBgReconnect && wdThreadEl._trackedAtBottom !== false && !wdThreadEl._restore) {
              armThreadBottomPin(wdThreadEl);
            }
          });
          return;
        }
        mountWdThread(msgs, emptyMsg, { cacheKey, rawSig: curRawSig, isAlive: alive, allowReveal: true });
      };
      // The drawer's view on the pane's feed (11-chat-feed), shared with the pane itself when it shows too.
      const chat = {
        now: isWdSheetPrepping, // a sheet being laid out draws at once
        draw: (explicitMsgs) => {
          if (!alive()) return;
          const msgs = explicitMsgs !== null ? explicitMsgs : threadMsgs(wdThreadEl);
          showPane(msgs);
        },
      };
      let wdMetaAgent = false;
      let wdMetaStatus = "";
      let receivedPatch = false;
      const showStartup = (logText = null, logMeta = null) => {
        if (!alive() || wdThreadEl._msgs?.length) return;
        const ctx = resolveWorkerContext();
        const isStillAgent = isKnownAgentWorker(ctx) || wdMetaAgent;
        if (!isStillAgent) {
          clearSkel();
          if (logText !== null) {
            renderPlainShellFallback(wdThreadEl, logText);
          } else {
            clearStartupFallback(wdThreadEl);
          }
          return;
        }
        const task = ctx.supW?.task || "";
        const stOpts = {
          task,
          paneId: id,
          scope: "wd",
          isAlive: alive,
          liveAgent: ctx.liveAgent || { status: ctx.supW?.status || "starting", created_at: ctx.supW?.created_at },
          supW: ctx.supW,
          status: wdMetaStatus,
          alert: logMeta?.alert,
          bootOnly: logMeta?.boot_only,
          ready: logMeta?.ready,
          detail: logMeta?.detail,
        };
        const paint = () => {
          if (!alive() || wdThreadEl._msgs?.length) return;
          clearSkel();
          if (logText !== null) {
            recordStartupLog(wdThreadEl, logText, stOpts);
          } else {
            scheduleStartupFallback(wdThreadEl, stOpts);
            renderStartupPlaceholder(wdThreadEl, task);
          }
        };
        const hasCachedFrame = !!(wdThreadEl._renderedCacheKey === cacheKey && wdThreadEl._sig);
        if (isMatureLiveWorker(ctx) || hasCachedFrame) {
          const alertHit = logText !== null ? resolveStartupLogAlert(cleanLog(logText), stOpts) : "";
          const readyHit = !!logMeta?.ready;
          if (wdThreadEl._matureStartupGraceTimer && !alertHit && !readyHit) return;
          if (!alertHit && !readyHit && !wdThreadEl._startup && (hasCachedFrame || wdThreadEl._awaitingLoad || wdThreadEl._hadRealProgress || wdThreadEl.querySelector?.(".thread-skel"))) {
            scheduleStartupFallback(wdThreadEl, stOpts);
            wdThreadEl._matureStartupGraceTimer = setTimeout(() => {
              wdThreadEl._matureStartupGraceTimer = 0;
              if (!alive() || wdThreadEl._msgs?.length) return;
              const paintGrace = () => {
                if (!alive() || wdThreadEl._msgs?.length) return;
                clearSkel();
                renderStartupPlaceholder(wdThreadEl, task);
              };
              if (!isDesktopDrawerViewport() && isWdSlidePending()) {
                scheduleAfterWdSlide(paintGrace);
              } else {
                paintGrace();
              }
            }, 950);
            return;
          }
          if ((alertHit || readyHit) && wdThreadEl._matureStartupGraceTimer) {
            clearTimeout(wdThreadEl._matureStartupGraceTimer);
            wdThreadEl._matureStartupGraceTimer = 0;
          }
        }
        clearSkel();
        if (!isDesktopDrawerViewport() && isWdSlidePending()) {
          scheduleAfterWdSlide(paint);
        } else {
          paint();
        }
      };
      chat.reset = () => {
        if (!alive()) return;
        const hasMountedSame = !receivedPatch && (
          (wdThreadEl._renderedCacheKey === cacheKey && !!(wdThreadEl._blocks || wdThreadEl._sig)) ||
          (wdThreadEl._tailCacheKey === cacheKey && !!wdThreadEl._chunking)
        );
        if (hasMountedSame) {
          wdThreadEl._msgs = null;
          wdThreadEl._base = undefined;
          wdThreadEl._older = null;
          wdThreadEl._olderEarlier = 0;
          return;
        }
        if (receivedPatch) clearThreadEarlierCache(cacheKey);
        resetWdChatStateOnly({ preserveBriefPref: true, preserveTlState: true });
      };
      chat.meta = (meta) => {
        if (!alive()) return;
        wdMetaAgent = !!(meta && meta.kind && meta.status !== "shell");
        wdMetaStatus = meta?.status || "";
        if (meta && meta.structured === true) {
          syncStartupStatus(wdThreadEl, meta.status || "", { structured: true });
          return;
        }
        if (meta && meta.status && !wdThreadEl._msgs?.length) {
          syncStartupStatus(wdThreadEl, meta.status);
        }
        if (meta && meta.structured === false) showStartup();
      };
      chat.applied = () => {
        receivedPatch = true;
        if (wdThreadEl._msgs?.length) clearStartupFallback(wdThreadEl);
      };
      chat.log = (d) => {
        if (alive()) showStartup(d.text || "", d);
      };
      chat.live = (lv) => {
        if (!alive()) return;
        if (lv && lv.status) {
          wdMetaStatus = lv.status;
          if (!wdThreadEl._msgs?.length) syncStartupStatus(wdThreadEl, lv.status, lv);
        }
        drawWdLive(lv);
        if (lv && lv.status && lv.status !== "shell" && /\b(starting|shell)\b/.test(wdStatusEl?.className || "")) {
          syncWorkerDrawerMeta();
        }
      };
      chat.gone = () => {
        clearSkel();
        flushThreadStreamPacer(wdThreadEl);
        closeWorkerDrawerStream();
        if (!handleWdLiveEnded(wdTitleEl?.textContent || wdWorkerName)) {
          clearWdLive(id);
          syncWorkerDrawerMeta();
        }
      };
      joinChatFeed(wdThreadEl, paneURL(id, "chat"), chat, find(id)?.binding);
      return;
    }
    if (m === "screen") {
      resetWdScreen();
      if (!wdTerm) {
        const initWdScreen = () => {
          if (!activeWorkerKey || wdPaneId !== id || curWdMode() !== "screen") return;
          const pf = wdPendingScreen;
          wdPendingScreen = null;
          if (window.Terminal) {
            ensureWdTerm(pf?.cols || 120, pf?.rows || 32);
            if (wdTerm && pf) drawWdScreen(pf);
          } else {
            if (pf) preXtermWdFrame = pf;
            ensureXterm().then(() => {
              if (activeWorkerKey && wdPaneId === id && curWdMode() === "screen") {
                const nextF = preXtermWdFrame;
                preXtermWdFrame = null;
                ensureWdTerm(nextF?.cols || 120, nextF?.rows || 32);
                if (wdTerm && nextF) drawWdScreen(nextF);
              }
            }).catch(() => {});
          }
        };
        if (isWdSlidePending()) scheduleAfterWdSlide(initWdScreen);
        else initWdScreen();
      }
    } else if (wdLogEl && !preserve) {
      wdLogEl.textContent = "";
      wdLogEl._lastText = "";
    }
    wdStream = openES(paneURL(id, "stream") + "?mode=" + m);
    attachWdStreamRecovery(wdStream, id, m);
    wdStream.addEventListener("frame", (e) => {
      if (!activeWorkerKey || wdPaneId !== id) return;
      const f = JSON.parse(e.data);
      if (m === "screen") drawWdScreen(f);
      else if (wdLogEl) {
        const cleaned = cleanLog(f.text || "");
        if (cleaned === wdLogEl._lastText) return;
        const atBottom = wdLogEl.scrollHeight - wdLogEl.scrollTop - wdLogEl.clientHeight < 40;
        wdLogEl._lastText = cleaned;
        wdLogEl.textContent = cleaned;
        if (atBottom) { wdLogEl.scrollTop = wdLogEl.scrollHeight; if (wdJumpBtn) wdJumpBtn.hidden = true; }
        else if (wdJumpBtn) wdJumpBtn.hidden = false;
      }
    });
    wdStream.addEventListener("gone", () => {
      closeWorkerDrawerStream();
      if (!handleWdLiveEnded(wdTitleEl?.textContent || wdWorkerName)) {
        clearWdLive(id);
        syncWorkerDrawerMeta();
      }
    });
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
    if (location.hash === "#/calico") {
      route();
    } else {
      location.hash = "#/calico";
      if (view !== "calico") route();
    }
  }
  function openWorkerDrawer(opts = {}) {
    if (!wdDrawer) return;
    clearWdScrollRestore();
    const worker = String(opts.worker || "").trim();
    const paneHint = String(opts.paneId || "").trim();
    const histHint = String(opts.histId || "").trim();
    const archiveOnly = !!opts.archiveOnly;
    if (!worker && !paneHint && !histHint) return;
    const appEl = $("#app");
    const hadWorker = !!appEl.classList.contains("has-worker");
    const nextKey = archiveOnly && histHint ? ("h:" + histHint) : (worker || paneHint || (histHint ? "h:" + histHint : ""));
    const switchedTarget = activeWorkerKey !== nextKey;
    const wantMode = opts.mode && ["chat", "screen", "log"].includes(opts.mode) ? opts.mode : "";
    const modeChanged = !!(wantMode && wantMode !== wdMode);
    if (hadWorker && !switchedTarget && !wdDrawer.hidden && !modeChanged) {
      applyDrawerReturnOnOpen(opts);
      if (opts.fromThreadRoot !== undefined) wdFromThread = opts.fromThreadRoot || "";
      if (opts.title !== undefined) wdTaskTitle = opts.title || "";
      if (opts.note !== undefined) wdTaskNote = opts.note || "";
      syncWorkerDrawerMeta();
      syncWorkerSendBtn();
      syncDrawerBackButtons();
      syncSideActive({ skipBadge: true });
      if (typeof opts.restoreScrollTop === "number") {
        scheduleWdScrollRestore(opts.restoreScrollTop);
      } else if (curWdMode() === "chat" && wdThreadEl && wdThreadEl._trackedAtBottom !== false) {
        armThreadBottomPin(wdThreadEl);
      }
      if (curWdMode() === "chat" && !wdPaneId && wdThreadEl && !wdThreadEl._msgs && !wdThreadEl._awaitingLoad) {
        const curCtx = resolveWorkerContext();
        const tKey = wdTranscriptCacheKey(curCtx.transcriptTarget);
        if (curCtx.transcriptTarget?.session && tKey && wdThreadEl._failedTranscriptKey !== tKey) {
          openWorkerDrawerStream({ preserve: true });
        }
      }
      return;
    }
    const wasAnyDrawer = isAnyRightDrawerOpen();
    const closingNotesOverlay = !isWideNotesViewport() && notesOpen;
    const prevOpenW = wasAnyDrawer ? (_drawerGlideState ? _drawerGlideState.targetW : _lastDrawerW) : 0;
    const desktopMode = isDesktopDrawerViewport();
    const sc = desktopMode && view === "calico" ? viewScroller("calico") : null;
    const preM = desktopMode ? captureDesktopDrawerMetrics(sc, { skipLockSnap: hadWorker }) : null;
    const preSideW = preM ? preM.sideW : -1;
    const preGutter = preM ? preM.gutter : -1;
    const lockSnap = preM ? preM.lockSnap : null;
    const prevVisualShift = desktopMode ? captureCalicoVisualShift(wasAnyDrawer, prevOpenW, preSideW, preGutter) : 0;
    const targetNextW = desktopMode ? unifiedDrawerW(preSideW) : (_lastWorkerW || _lastDrawerW || 480);
    if (desktopMode && !hadWorker && !wasAnyDrawer && !opts.immediate && sc && mainColWidthChangesForDrawer(targetNextW, preSideW, preGutter)) {
      parkOffscreenSuperRows(sc);
    }
    applyDrawerReturnOnOpen(opts);
    closePick();
    closeDirPick(false);
    if (calicoMenuOpen) closeCalicoMenus();
    if (pendingOpen) { pendingOpen = false; renderPendingBar(); }
    if (superSearchOpen) closeSuperSearchFn?.(false);
    if (appEl.classList.contains("has-file")) closeFilePane({ immediate: true, switching: true });
    cancelPendingLazyThreadOpen();
    if (activeThreadRoot) closeThreadDrawer({ immediate: true, rerender: false, switching: true });
    if (!desktopMode) {
      const ae = document.activeElement;
      if (ae && (!wdDrawer.contains?.(ae) || (switchedTarget && wdComposerOpen && ae === wdInputEl)) && typeof ae.blur === "function") {
        ae.blur();
      }
    }
    const closingSideOverlay = !desktopMode && sideOverlayOpen && isOverlaySidebarViewport();
    if (closingSideOverlay) setSideOverlayOpen(false);
    clearTimeout(wdHideTimer);
    wdHideTimer = 0;
    if (wdDrawer) wdDrawer._sdHideTimer = 0;
    const wasClosingOverlay = !desktopMode && !hadWorker && !!wdDrawer && !wdDrawer.hidden;
    if (!hadWorker) resetDrawerMotion(wdDrawer, { keepWillChange: wasClosingOverlay });
    if (switchedTarget) {
      clearTimeout(wdDrawer._deferredDrawTimer);
      wdDrawer._deferredDrawTimer = 0;
      wdDrawer._onSlideSettled = null;
      wdDrawer._onPrepFrame = null;
      clearWdSwitchFade(wdThreadEl);
      disarmInterrupt("worker");
      disarmInterrupt("worker-more");
      closeWdMoreMenu();
      closeWdTopicMenu();
      wdPeekMode = "";
      resetWdModel();
    }
    const initSupW = !archiveOnly && worker ? getWorkerLookup().byName.get(worker) : null;
    const initPaneObj = !archiveOnly && paneHint ? find(paneHint) : null;
    const initPaneId = archiveOnly
      ? ""
      : initSupW?.ended
        ? (paneHint && initPaneObj && !initPaneObj.is_agent ? paneHint : "")
        : (paneHint || (worker ? paneOf(worker) || "" : ""));
    DrawerShell.setWorkerTarget({
      key: nextKey,
      worker,
      paneId: initPaneId,
      histId: histHint,
      archiveOnly,
      fromThread: opts.fromThreadRoot || "",
      title: opts.title || "",
      note: opts.note || "",
      mode: wantMode || "",
    });
    const initCtx = resolveWorkerContext();
    const nextTargetCacheKey = initCtx.livePaneId ? ("p:" + initCtx.livePaneId) : wdTranscriptCacheKey(initCtx.transcriptTarget);
    const willReuseRendered = !!(wdThreadEl && nextTargetCacheKey && wdThreadEl._renderedCacheKey === nextTargetCacheKey && wdThreadEl._sig);
    if (wdThreadEl && !willReuseRendered) {
      wdThreadEl._hasTaskBriefFold = false;
      wdThreadEl._taskBriefPreview = "";
    }
    wdWasLive = !!(initCtx.liveAgent || (!initCtx.past ? initCtx.livePane : null));
    wdLastLivePaneId = initCtx.livePaneId || wdPaneId || "";
    if (wdLastLivePaneId) markPaneSeen(wdLastLivePaneId);
    wdLastLiveTitle = "";
    if (wdGoneEl && !wdGoneEl.hidden) wdGoneEl.hidden = true;
    syncWorkerTodoUI(null);
    // Its draft is the target's as opened (syncWdDraftKey). A message that failed goes back there (bindComposer), never
    // into another worker's, a new run of the same name's or the pane's next run's.
    syncWdDraftKey(true);
    wdSummaryEl?.classList?.remove("is-expanded");

    if (closingNotesOverlay) {
      DrawerShell.clearNotesOverlay({ force: true, sync: true, immediate: true });
    }
    applyWorkerWidth(preSideW >= 0 ? preSideW : undefined);
    const nextW = _lastWorkerW || _lastDrawerW || 480;
    const mobileSwap = !desktopMode && (!!opts.returnTo || !!opts.restoring || closingNotesOverlay || wasAnyDrawer);
    const handoffScrim = (wasAnyDrawer || closingNotesOverlay) && !desktopMode;
    if (wdScrim && !handoffScrim) {
      clearMobileSheetOpen(wdScrim);
      wdScrim.classList.remove("is-dragging", "is-scrim-closing", "is-drag-dismissing");
      clearSheetDismissMotion(wdScrim);
      wdScrim.style.opacity = "";
      if (desktopMode) {
        wdScrim.hidden = true;
      } else {
        if (mobileSwap || closingSideOverlay) holdScrimImmediate(wdScrim);
        wdScrim.hidden = false;
      }
    }
    if (!desktopMode && rootVHSyncTimer) syncRootVHNow();
    else if (!desktopMode && rootVHSyncPending) syncRootVHNow(true);
    applyWdModeUI();
    if (curWdMode() === "chat") resetWdScreen();
    const wasHidden = !!wdDrawer.hidden;
    if (wasHidden) wdDrawer.hidden = false;
    if ("inert" in wdDrawer) wdDrawer.inert = false;
    if (!desktopMode && !hadWorker) {
      const openScrim = (handoffScrim || closingSideOverlay) ? null : wdScrim;
      if (wasHidden && !mobileSwap && !opts.immediate) {
        playMobileSheetOpen(wdDrawer, openScrim);
      } else if (!wasHidden && !mobileSwap && !opts.immediate) {
        playMobileSheetOpen(wdDrawer, openScrim, { resume: true });
      } else {
        promoteSheetWillChange(wdDrawer, "transform", 340);
        if (wdScrim) promoteSheetWillChange(wdScrim, "opacity", 340);
      }
    }
    let preStaged = "";
    const workerStageKind = (!hadWorker && desktopMode)
      ? (!wasAnyDrawer ? "open" : (nextW > prevOpenW + 1 ? "widen" : (nextW < prevOpenW - 1 ? "narrow" : "")))
      : "";
    if (workerStageKind) {
      preStaged = preStageDesktopDrawer(appEl, workerStageKind, wasAnyDrawer ? prevOpenW : 0, nextW);
    }
    wdDrawer.setAttribute("aria-hidden", "false");
    appEl.classList.add("has-worker");
    if (wdScrim && handoffScrim) {
      clearMobileSheetOpen(wdScrim);
      wdScrim.classList.remove("is-dragging");
      wdScrim.style.opacity = "";
      if (mobileSwap) holdScrimImmediate(wdScrim);
      wdScrim.hidden = false;
    }
    syncWorkerWidenUI();
    syncDrawerBackButtons();
    if (!closingNotesOverlay) {
      syncNotebookVisibility({ immediate: wasAnyDrawer, deferShift: !hadWorker && desktopMode, sideW: preSideW });
    }
    wdDrawer._onDesktopGlideSettled = null;
    const onWdOpenPostGlide = () => {
      const cb = wdDrawer._onDesktopGlideSettled;
      wdDrawer._onDesktopGlideSettled = null;
      if (cb) cb();
    };
    let glided = false;
    if (mobileSwap && !hadWorker) {
      playMobileSheetSwap(wdDrawer, opts.restoring ? "return" : "drill");
    } else if (!hadWorker) {
      if (!wasAnyDrawer) {
        glided = runDesktopDrawerGlide({
          kind: "open", drawerEl: wdDrawer, fromW: 0, toW: nextW, startOffset: prevVisualShift, lockSnap,
          sideW: preSideW, gutter: preGutter, onPostGlide: onWdOpenPostGlide,
        });
        if (!glided && desktopMode && !opts.immediate) playDrawerTransition(wdDrawer, false);
      } else {
        if (nextW > prevOpenW + 1) glided = runDesktopDrawerGlide({ kind: "widen", drawerEl: wdDrawer, fromW: prevOpenW, toW: nextW, lockSnap, sideW: preSideW, gutter: preGutter, onPostGlide: onWdOpenPostGlide });
        else if (nextW < prevOpenW - 1) glided = runDesktopDrawerGlide({ kind: "narrow", drawerEl: wdDrawer, fromW: prevOpenW, toW: nextW, lockSnap, sideW: preSideW, gutter: preGutter, onPostGlide: onWdOpenPostGlide });
        if (desktopMode && !opts.immediate) playDrawerTransition(wdDrawer, true);
      }
      if (!glided && preStaged) clearPreStagedDesktopDrawer(appEl, preStaged);
      if (!glided && _parkedSuperRows.length) scheduleUnparkSuperRows(sc);
      if (desktopMode && lockSnap && view === "calico") {
        beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 240, skipInitialApply: glided });
      }
    } else if (preStaged) {
      clearPreStagedDesktopDrawer(appEl, preStaged);
    }
    syncWorkerDrawerMeta({ skipThreadRedraw: true });
    syncWorkerSendBtn();
    if (innerWidth > 760) syncSideActive({ skipBadge: true });
    if (typeof opts.restoreScrollTop !== "number" && wdThreadEl) {
      wdThreadEl._trackedAtBottom = true;
    }
    openWorkerDrawerStream({ preserve: hadWorker && switchedTarget });
    if (typeof opts.restoreScrollTop === "number") {
      scheduleWdScrollRestore(opts.restoreScrollTop);
    }
  }
  function closeWorkerDrawer(opts = {}) {
    if (!wdDrawer) return;
    const appEl = $("#app");
    const hadWorker = appEl.classList.contains("has-worker");
    const wasOpen = !!activeWorkerKey || !wdDrawer.hidden;
    const switching = !!opts.switching;
    const desktopMode = isDesktopDrawerViewport();
    const dismissAll = !!opts.dismissAll;
    if (!opts.immediate && !switching && !activeWorkerKey && !hadWorker && !wdDrawer.hidden && (wdDrawer.classList?.contains("is-closing") || wdDrawer.classList?.contains("is-sheet-closing"))) {
      return;
    }
    if (!switching && !opts.immediate && !dismissAll && !opts.skipReturnPop && activeWorkerKey && drawerReturnStack.length > 0) {
      if (popDrawerReturnStack()) return;
    }
    if (!switching && (dismissAll || opts.immediate)) {
      if (dismissAll) DrawerShell.clearNotesOverlay();
      clearDrawerReturnStack({ syncHistory: dismissAll });
    }
    const sc = desktopMode && wasOpen && !switching && view === "calico" ? viewScroller("calico") : null;
    const closingW = _lastWorkerW || _lastDrawerW || 480;
    const preM = desktopMode && !switching && hadWorker ? captureDesktopDrawerMetrics(sc, { captureMine: true }) : null;
    const preSideW = preM ? preM.sideW : -1;
    const preGutter = preM ? preM.gutter : -1;
    const lockSnap = preM ? preM.lockSnap : (sc ? (calicoLayoutLock?.snap || captureCalicoPos(sc)) : null);
    const startOffset = desktopMode && !switching && hadWorker ? captureCalicoVisualShift(true, closingW, preSideW, preGutter) : 0;
    if (switching || opts.immediate) finishDrawerGlide(true);
    const dragMotion = wdDrawer._pendingDismissMotion || null;
    wdDrawer._pendingDismissMotion = null;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const wasPreppingOffscreen = !desktopMode && !!wdDrawer.classList?.contains("is-sheet-prep");
    const desktopCloseAnim = !opts.immediate && !switching && !reduced && hadWorker && desktopMode && !wdDrawer.hidden;
    const overlayCloseAnim = !opts.immediate && !switching && !reduced && !desktopMode && wasOpen && !wdDrawer.hidden && !wasPreppingOffscreen;
    if (desktopCloseAnim && sc && mainColWidthChangesForDrawer(closingW, preSideW, preGutter)) {
      parkOffscreenSuperRows(sc);
    }
    wdDrawer._onDesktopGlideSettled = null;

    disarmInterrupt("worker");
    disarmInterrupt("worker-more");
    closeTermLinkMenu?.();
    closeWdMoreMenu({ immediate: true });
    closeWdTopicMenu({ immediate: true });
    if (wdModelEl) wdModelEl._key = "";
    wdPeekMode = "";
    const ae = document.activeElement;
    if (ae && wdDrawer.contains?.(ae) && typeof ae.blur === "function") ae.blur();
    clearTimeout(wdDrawer._deferredDrawTimer);
    wdDrawer._deferredDrawTimer = 0;
    wdDrawer._onSlideSettled = null;
    wdDrawer._onPrepFrame = null;
    wdDrawer._slideSettleAt = 0;
    cancelWdPrewarm();
    clearTimeout(wdThreadEl?._chunkTimer);
    if (wdThreadEl) {
      stopTlLiveTicker(wdThreadEl);
      cancelThreadStreamPacer(wdThreadEl, { keepMeta: true });
      stopStreamBottomFollow(wdThreadEl);
      cancelThreadScrollPin(wdThreadEl);
      clearEarlierLoadTimers(wdThreadEl);
      wdThreadEl._pendingReconnectAnchor = null;
      wdThreadEl._chunkTimer = 0;
      wdThreadEl._chunking = false;
      wdThreadEl._backfilling = false;
      wdThreadEl._startBackfill = null;
      wdThreadEl._fillViewportTail = null;
      wdThreadEl._chunkState = null;
    wdThreadEl._needsPostPrepHydrate = false;
      wdThreadEl._tailCacheKey = "";
      wdThreadEl._tailRawSig = "";
      clearWdContentReveal(wdThreadEl);
      clearWdSkelVeil(wdThreadEl);
      clearWdSwitchFade(wdThreadEl);
      wdThreadEl._wdTouchActive = false;
      clearTimeout(wdThreadEl._wdTouchTimer);
      wdThreadEl._wdTouchTimer = 0;
      wdThreadEl._awaitingLoad = false;
      wdThreadEl.classList?.remove("is-content-reveal", "is-switching-load", "is-worker-swap");
    }
    if (wdLogEl) wdLogEl._lastText = "";
    wdSeq++;
    const prevWdPane = wdPaneId || wdLastLivePaneId;
    const prevStillLive = !!(prevWdPane && find(prevWdPane));
    wdWasLive = false;
    wdLastLiveTitle = "";
    wdLastLivePaneId = "";
    if (!desktopCloseAnim && !overlayCloseAnim) {
      clearWdLive(prevWdPane, { keepCache: prevStillLive });
    } else if (!prevStillLive) {
      clearWdLive(prevWdPane, { keepPeekNote: true });
    } else {
      wdLastLive = null;
      wdPendingLive = null;
    }
    if (!desktopCloseAnim && !overlayCloseAnim && wdGoneEl) wdGoneEl.hidden = true;
    closeWorkerDrawerStream();
    clearWdScrollRestore();
    const closingPaneId = wdPaneId || wdLastLivePaneId;
    if (closingPaneId) markPaneSeen(closingPaneId);
    DrawerShell.clearWorkerTarget();
    if (!desktopCloseAnim && !overlayCloseAnim) {
      syncWorkerTodoUI(null);
    } else {
      setWdTodoOpen(false);
    }
    if (desktopCloseAnim) {
      resetDrawerMotion(wdDrawer);
      wdDrawer.style.setProperty("--drawer-close-w", closingW + "px");
      wdDrawer.classList.add("is-closing");
      if (appEl.classList.contains("drawer-wide")) wdDrawer.classList.add("is-closing-wide");
    } else if (overlayCloseAnim) {
      resetDrawerMotion(wdDrawer, { keepWillChange: true });
      wdDrawer.classList.add("is-sheet-closing");
      promoteSheetWillChange(wdDrawer, "transform", 0);
    } else {
      resetDrawerMotion(wdDrawer);
    }
    if (wdScrim) {
      clearMobileSheetOpen(wdScrim);
      wdScrim.classList.remove("is-dragging", "is-scrim-closing", "is-drag-dismissing");
      clearSheetDismissMotion(wdScrim);
      wdScrim.style.opacity = "";
      if (overlayCloseAnim) {
        wdScrim.classList.add("is-scrim-closing");
        promoteSheetWillChange(wdScrim, "opacity", 0);
      } else clearSheetWillChange(wdScrim);
      if (desktopMode) wdScrim.hidden = true;
    }
    appEl.classList.remove("has-worker");
    if (!switching) syncAppDrawerClasses();
    syncWorkerWidenUI();
    if (!switching) syncDrawerBackButtons();
    if (!switching) ensureDockedSidebarInteractive();
    if (!switching && sideRenderedOnce) renderSide();
    else syncSideActive({ skipBadge: true });
    if (!switching) syncNotebookVisibility({ immediate: !!opts.immediate, deferShift: desktopCloseAnim, fromDrawerClose: desktopCloseAnim, sideW: preSideW });
    wdDrawer.setAttribute("aria-hidden", "true");
    syncQuotaContext();
    clearTimeout(wdHideTimer);
    wdHideTimer = 0;
    if (wdDrawer) wdDrawer._sdHideTimer = 0;
    const hideNow = () => {
      wdHideTimer = 0;
      if (wdDrawer) wdDrawer._sdHideTimer = 0;
      if (activeWorkerKey || appEl.classList.contains("has-worker")) return;
      resetDrawerMotion(wdDrawer);
      if (!activeWorkerKey) {
        clearWdLive("", { keepCache: true });
        syncWorkerTodoUI(null);
        resetWdModel(true);
        if (wdViewerEl) wdViewerEl.dataset.mode = "chat";
        resetWdScreen();
      }
      if (wdGoneEl) wdGoneEl.hidden = true;
      if (wdErrBanner) wdErrBanner.hidden = true;
      wdDrawer.hidden = true;
      if ("inert" in wdDrawer) wdDrawer.inert = true;
      if (wdScrim) {
        wdScrim.classList.remove("is-dragging", "is-scrim-prep", "is-scrim-opening", "is-scrim-closing", "is-scrim-hold", "is-drag-dismissing");
        clearSheetDismissMotion(wdScrim);
        clearSheetWillChange(wdScrim);
        wdScrim.style.opacity = "";
        wdScrim.hidden = true;
      }
      if (!desktopMode && !switching) {
        reconcileMobileViewportAfterReturn();
        flushPendingUnreadAnchor();
      }
    };
    let glided = false;
    if (opts.immediate || switching || reduced) {
      hideNow();
    } else if (desktopCloseAnim) {
      const targetShift = view === "calico" && $("#v-calico")?.classList?.contains("has-notes") && isWideNotesViewport()
        ? computeCalicoShiftPx(280, preSideW) : 0;
      glided = runDesktopDrawerGlide({
        kind: "close", drawerEl: wdDrawer, fromW: closingW, toW: 0, startOffset, targetShift, lockSnap,
        sideW: preSideW, gutter: preGutter, mineEls: preM?.mineEls || [],
        onDone: hideNow,
      });
      if (!glided) wdHideTimer = playDesktopDrawerClose(wdDrawer, hideNow);
    } else if (overlayCloseAnim) {
      wdHideTimer = playOverlaySheetClose(wdDrawer, wdScrim, hideNow, dragMotion);
    } else {
      hideNow();
    }
    if (!desktopMode && !switching) {
      if (isKbFlipActive()) clearKbFlip({ flushVH: true });
      reconcileMobileViewportAfterReturn();
    }
    if (desktopMode && lockSnap && view === "calico") {
      beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 240, skipInitialApply: glided });
    }
  }

  if (wdDrawer) {
    if (wdThreadEl && typeof wdThreadEl.addEventListener === "function") {
      const clearWdTouch = () => {
        clearTimeout(wdThreadEl._wdTouchTimer);
        wdThreadEl._wdTouchTimer = 0;
        wdThreadEl._wdTouchActive = false;
      };
      wdThreadEl.addEventListener("touchstart", () => {
        wdThreadEl._wdTouchActive = true;
        clearTimeout(wdThreadEl._wdTouchTimer);
        wdThreadEl._wdTouchTimer = setTimeout(clearWdTouch, 4000);
      }, { passive: true });
      wdThreadEl.addEventListener("touchend", clearWdTouch, { passive: true });
      wdThreadEl.addEventListener("touchcancel", clearWdTouch, { passive: true });
    }
    wdCloseBtn?.addEventListener("click", () => closeWorkerDrawer({ dismissAll: true }));
    wdLocateCallBtn?.addEventListener("click", () => jumpToSessCall(resolveWorkerContext().past));
    wdScrim?.addEventListener("click", () => closeWorkerDrawer({ dismissAll: true }));
    bindDrawerSheetDrag(
      wdDrawer,
      wdScrim,
      [$("#wd-handle"), wdDrawer.querySelector(".wd-head")],
      () => !!activeWorkerKey,
      () => {
        DrawerShell.clearNotesOverlay();
        closeWorkerDrawer({ dismissAll: true });
      },
      {
        scrollAreas: [wdThreadEl, wdLogEl],
        canPullContent: () => {
          const domMode = wdViewerEl?.dataset?.mode || "";
          const mode = domMode || curWdMode();
          if (mode === "screen" || curWdMode() === "screen") return false;
          if (mode === "log") return true;
          if (mode !== "chat" || !wdThreadEl) return false;
          // In chat mode, never steal scroll-to-top from earlier-history loading (only pull-dismiss once all earlier history is loaded).
          return !wdThreadEl._awaitingLoad && !wdThreadEl._loadingEarlier && earlierCursor(wdThreadEl) <= 0;
        },
      },
    );
    if (wdTodoSheetEl) {
      bindDrawerSheetDrag(
        wdTodoSheetEl,
        null,
        [],
        () => !!wdDockWrapEl?.classList?.contains?.("is-todo-open"),
        () => setWdTodoOpen(false),
        {
          scrollAreas: [$("#wd-todo-list")],
          isSheetMode: () => true,
          handleClickCloses: false,
          slideOutOnDismiss: true,
          stopTouchPropagation: true,
          thresholdRatio: 0.24,
          thresholdMin: 56,
          thresholdMax: 84,
        },
      );
    }
    const toggleWorkerDrawerWiden = (triggerEl, ev) => {
      if (!isDesktopDrawerViewport() || !activeWorkerKey) return;
      if (ev?.detail > 0 && typeof triggerEl?.blur === "function") triggerEl.blur();
      const midW = (_drawerGlideState?.drawerEl === wdDrawer && _drawerGlideState?.curW > 0) ? _drawerGlideState.curW : 0;
      finishDrawerGlide(true);
      const prevW = midW || _lastWorkerW || _lastDrawerW || drawerDefaultW();
      const resizeSnap = captureDrawerResizeSnapshot(wdDrawer);
      const lockSnap = resizeSnap.lockSnap;
      const appEl = $("#app");
      setUnifiedDrawerWide(!drawerWide, { fromToggle: true });
      const targetW = unifiedDrawerW(resizeSnap.sideW);
      const stageKind = targetW > prevW + 1 ? "widen" : (targetW < prevW - 1 ? "narrow" : "");
      const preStaged = stageKind ? preStageDesktopDrawer(appEl, stageKind, prevW, targetW) : "";
      applyWorkerWidth(resizeSnap.sideW);
      const nextW = _lastWorkerW || _lastDrawerW || drawerDefaultW(resizeSnap.sideW);
      let glided = false;
      if (nextW > prevW + 1) glided = runDesktopDrawerGlide({ kind: "widen", drawerEl: wdDrawer, fromW: prevW, toW: nextW, lockSnap, resizeSnap });
      else if (nextW < prevW - 1) glided = runDesktopDrawerGlide({ kind: "narrow", drawerEl: wdDrawer, fromW: prevW, toW: nextW, lockSnap, resizeSnap });
      if (!glided && preStaged) clearPreStagedDesktopDrawer(appEl, preStaged);
      if (!glided && _parkedSuperRows.length) scheduleUnparkSuperRows(viewScroller("calico"));
      if (curWdMode() === "screen" && !isLayoutGliding()) requestAnimationFrame(() => fitWdTerm());
      if (lockSnap && view === "calico") beginCalicoLayoutLock(lockSnap, { trackTransition: false, duration: 300, skipInitialApply: glided });
    };
    const openLinkedWorkerThread = (rootId) => {
      if (!rootId) return;
      if (view === "calico") {
        const top = peekDrawerReturn();
        if (top?.kind === "thread") {
          const info = computeReplyThreads(allKnownEntries());
          const wantRoot = resolveThread(info, rootId, rootId)?.rootId || rootId;
          const topRoot = resolveThread(info, top.entryId, top.anchorId || top.entryId)?.rootId || top.entryId;
          if (wantRoot === topRoot) {
            popDrawerReturnStack();
            return;
          }
        }
        trimDrawerReturnToKind("notes");
        openThreadDrawer(rootId, "", rootId, { preserveReturnStack: true });
        return;
      }
      openThreadFromAnywhere(rootId, "");
    };
    wdWidenBtn?.addEventListener("click", (e) => toggleWorkerDrawerWiden(wdWidenBtn, e));
    wdPopoutBtn?.addEventListener("click", (e) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
      closeWorkerDrawer({ immediate: true });
    });
    const toggleWdSummary = () => {
      const exp = wdSummaryEl?.classList?.toggle("is-expanded");
      wdSummaryTextEl?.setAttribute("aria-expanded", exp ? "true" : "false");
    };
    wdSummaryTextEl?.addEventListener("click", toggleWdSummary);
    wdSummaryTextEl?.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggleWdSummary(); }
    });
    wdModeSegEl?.addEventListener("click", (e) => {
      const b = e.target.closest("button[data-wd-mode]");
      if (!b || !activeWorkerKey) return;
      const nextM = b.dataset.wdMode;
      if (!nextM || nextM === curWdMode()) return;
      DrawerShell.switchWorkerMode(nextM);
    });
    wdThreadBtn?.addEventListener("click", () => openLinkedWorkerThread(wdThreadBtn.dataset.wdThread || ""));
    if (wdTopicBtn && wdTopicMenu) {
      wdTopicBtn.addEventListener("click", () => {
        if (wdTopicMode === "direct" && wdTopicDirectRoot) {
          openLinkedWorkerThread(wdTopicDirectRoot);
          return;
        }
        if (wdTopicMode !== "menu") return;
        pinPopoverForClose(wdTopicMenu);
        if (typeof wdTopicMenu.showPopover === "function") return;
        const willOpen = !wdTopicMenu.classList.contains("is-open");
        wdTopicMenu.classList.toggle("is-open", willOpen);
        wdTopicBtn.setAttribute("aria-expanded", willOpen ? "true" : "false");
        if (willOpen) { releasePopoverClosePin(wdTopicMenu); positionWdTopicMenuFallback(); }
        else { pinPopoverForClose(wdTopicMenu); clearWdTopicInlinePos(); }
      });
      wdTopicBtn.addEventListener("keydown", (e) => {
        if (e.key !== "ArrowDown" || wdTopicMode !== "menu") return;
        e.preventDefault();
        if (!isWdTopicMenuOpen()) {
          if (typeof wdTopicMenu.showPopover === "function") {
            try { wdTopicMenu.showPopover(); } catch {}
          } else {
            wdTopicMenu.classList.add("is-open");
            wdTopicBtn.setAttribute("aria-expanded", "true");
            releasePopoverClosePin(wdTopicMenu);
            positionWdTopicMenuFallback();
          }
        }
        wdTopicList?.querySelector?.(".wd-topic-item[data-wd-thread-root]")?.focus?.({ preventScroll: true });
      });
      wdTopicMenu.addEventListener("toggle", (ev) => {
        const isOpen = ev.newState === "open";
        if (wdTopicMode === "menu") wdTopicBtn.setAttribute("aria-expanded", isOpen ? "true" : "false");
        if (isOpen) {
          releasePopoverClosePin(wdTopicMenu);
          positionWdTopicMenuFallback();
        } else {
          if (wdDrawer.hidden || !activeWorkerKey) releasePopoverClosePin(wdTopicMenu);
          else pinPopoverForClose(wdTopicMenu);
          wdTopicClosedAt = performance.now();
          clearWdTopicInlinePos();
        }
      });
      wdTopicMenu.addEventListener("keydown", (e) => {
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          closeWdTopicMenu();
          wdTopicBtn?.focus?.({ preventScroll: true });
          return;
        }
        if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
        const items = [...(wdTopicList?.querySelectorAll?.(".wd-topic-item[data-wd-thread-root]") || [])].filter((el) => !el.disabled);
        if (!items.length) return;
        const cur = items.indexOf(document.activeElement);
        const next = e.key === "Home" ? 0
          : e.key === "End" ? items.length - 1
          : cur < 0 ? (e.key === "ArrowUp" ? items.length - 1 : 0)
          : (cur + (e.key === "ArrowUp" ? -1 : 1) + items.length) % items.length;
        e.preventDefault();
        items[next]?.focus?.({ preventScroll: true });
      });
      wdTopicList?.addEventListener("click", (e) => {
        const btn = e.target?.closest?.(".wd-topic-item[data-wd-thread-root]");
        if (!btn) return;
        const rootId = btn.dataset.wdThreadRoot || "";
        closeWdTopicMenu();
        openLinkedWorkerThread(rootId);
      });
      document.addEventListener("pointerdown", (e) => {
        if (typeof wdTopicMenu.showPopover === "function" || !isWdTopicMenuOpen()) return;
        const t = e.target;
        if (t && (wdTopicMenu.contains?.(t) || wdTopicBtn.contains?.(t))) return;
        closeWdTopicMenu();
      }, true);
    }
    wdInterruptBtn?.addEventListener("click", () => {
      if (!wdPaneId || !wdActs().interrupt) return;
      const c = wdCmd();
      triggerArmedInterrupt("worker", wdInterruptBtn, cmdKey(c), () => {
        sendToTargetPane(c, "interrupt", {});
      });
    });
    wdStopBtn?.addEventListener("click", () => {
      const tgt = wdCloseTarget();
      if (tgt) void closeLiveSession(tgt);
    });
    if (wdMoreBtn && wdMoreMenu) {
      wdMoreBtn.addEventListener("click", () => {
        pinPopoverForClose(wdMoreMenu);
        if (typeof wdMoreMenu.showPopover === "function") return;
        const willOpen = !wdMoreMenu.classList.contains("is-open");
        wdMoreMenu.classList.toggle("is-open", willOpen);
        wdMoreBtn.setAttribute("aria-expanded", willOpen ? "true" : "false");
        if (willOpen) { releasePopoverClosePin(wdMoreMenu); positionWdMoreMenuFallback(); }
        else { pinPopoverForClose(wdMoreMenu); clearWdMoreInlinePos(); disarmInterrupt("worker-more"); }
      });
      wdMoreMenu.addEventListener("toggle", (ev) => {
        const isOpen = ev.newState === "open";
        wdMoreBtn.setAttribute("aria-expanded", isOpen ? "true" : "false");
        if (isOpen) {
          releasePopoverClosePin(wdMoreMenu);
          positionWdMoreMenuFallback();
        } else {
          if (wdDrawer.hidden || !activeWorkerKey) releasePopoverClosePin(wdMoreMenu);
          else pinPopoverForClose(wdMoreMenu);
          wdMoreClosedAt = performance.now();
          clearWdMoreInlinePos();
          disarmInterrupt("worker-more");
        }
      });
      wdMpCwd?.addEventListener("click", async () => {
        const cwd = wdMpCwd.dataset.cwd || wdMoreState.rawCwd || "";
        closeWdMoreMenu();
        if (!cwd) return;
        try {
          if (!await copyText(cwd)) throw new Error("copy failed");
          toast(tx("worker.moreCwdCopied", "已复制工作目录"), "ok");
        } catch {
          toast(tx("worker.moreCwdCopyFail", "复制工作目录失败"), "attn");
        }
      });
      wdMpScreen?.addEventListener("click", () => {
        closeWdMoreMenu();
        if (!activeWorkerKey || !wdPaneId || isWdShell()) return;
        DrawerShell.switchWorkerMode(curWdMode() === "screen" ? "chat" : "screen");
      });
      wdMpLog?.addEventListener("click", () => {
        closeWdMoreMenu();
        if (!activeWorkerKey || !wdPaneId || !prefs.devMode()) return;
        DrawerShell.switchWorkerMode(curWdMode() === "log" ? "chat" : "log");
      });
      wdMpWiden?.addEventListener("click", (e) => {
        closeWdMoreMenu();
        toggleWorkerDrawerWiden(wdMpWiden, e);
      });
      wdMpPopout?.addEventListener("click", (e) => {
        closeWdMoreMenu({ immediate: true });
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
        closeWorkerDrawer({ immediate: true });
      });
      wdMpInterrupt?.addEventListener("click", () => {
        if (!wdPaneId || !wdActs().interrupt) return;
        const c = wdCmd();
        triggerArmedInterrupt("worker-more", wdMpInterrupt, cmdKey(c), () => {
          sendToTargetPane(c, "interrupt", {});
          closeWdMoreMenu();
        }, { replaceText: true, labelEl: wdMpInterruptLabel });
      });
      wdMpStop?.addEventListener("click", () => {
        const tgt = wdCloseTarget();
        closeWdMoreMenu();
        if (tgt) void closeLiveSession(tgt);
      });
    }
    wdTodoTriggerEl?.addEventListener("click", (e) => {
      e.stopPropagation();
      const isOpen = !!wdDockWrapEl?.classList?.contains?.("is-todo-open");
      setWdTodoOpen(!isOpen);
    });
    document.addEventListener("pointerdown", (e) => {
      if (!wdDockWrapEl?.classList?.contains?.("is-todo-open")) return;
      const tgt = e.target?.nodeType === 1 ? e.target : e.target?.parentElement;
      if (tgt?.closest?.("#wd-todo-sheet, #wd-todo-trigger")) return;
      setWdTodoOpen(false);
    }, true);
    wdDrawer?.addEventListener("paste", (e) => {
      if (!activeWorkerKey || !wdPaneId || wdDrawer.hidden || wdComposerOpen) return;
      const a = wdActs();
      if (!a.send && !a.terminal) return;
      const ae = document.activeElement;
      if (ae && (ae.tagName === "INPUT" || ae.tagName === "TEXTAREA" || ae.isContentEditable)) return;
      const dt = e.clipboardData;
      const rawFiles = collectTransferFiles(dt);
      const html = dt?.getData?.("text/html") || "";
      const plain = dt?.getData?.("text/plain") || "";
      const htmlImgs = extractHtmlDataImages(html);
      const hasImgPaste = rawFiles.length > 0 || (!plain.trim() && (htmlImgs.length > 0 || /<img\b[^>]*\bsrc\s*=/i.test(html)));
      if (!hasImgPaste) return;
      wdComposerOpen = true;
      syncWorkerComposerUI();
      syncWorkerSendBtn();
      wdInputEl?.focus?.({ preventScroll: true });
      wdComposerEl?._handlePaste?.(e);
    });
    wdInterjectBtn?.addEventListener("click", () => {
      const a = wdActs();
      if (!wdPaneId || (!a.send && !a.terminal)) return;
      setWdTodoOpen(false);
      const wasAtBottom = wdThreadEl && nearBottom(wdThreadEl);
      wdComposerOpen = true;
      syncWorkerComposerUI();
      syncWorkerSendBtn();
      if (wasAtBottom && wdThreadEl && typeof requestAnimationFrame === "function") {
        requestAnimationFrame(() => { if (wdThreadEl) wdThreadEl.scrollTop = wdThreadEl.scrollHeight; });
      }
      wdInputEl?.focus({ preventScroll: true });
    });
    wdCollapseBtn?.addEventListener("click", () => {
      wdComposerOpen = false;
      syncWorkerComposerUI();
    });
    wdKbdToggleBtn?.addEventListener("click", () => {
      const on = wdKeysEl?.classList.toggle("open");
      wdKbdToggleBtn.classList.toggle("on", !!on);
      wdKbdToggleBtn.setAttribute("aria-pressed", on ? "true" : "false");
    });
    wdKeysEl?.addEventListener("mousedown", (e) => e.preventDefault());
    wdKeysEl?.addEventListener("click", (e) => {
      const b = e.target.closest("button");
      if (!b || !wdPaneId || !wdActs().terminal) return;
      if (b.dataset.k) sendToTargetPane(wdCmd(), "keys", { keys: [b.dataset.k] });
      else if (b.dataset.t) sendToTargetPane(wdCmd(), "text", { text: b.dataset.t });
    });
    wdLiveEl?.addEventListener("mousedown", (e) => { if (e.target.closest(".ask button")) e.preventDefault(); });
    wdLiveEl?.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && (e.isComposing || e.keyCode === 229) && e.target?.closest?.(".ask-freeform-input")) {
        e.preventDefault();
      }
    });
    wdLiveEl?.addEventListener("submit", (e) => {
      const form = e.target?.closest?.(".ask-freeform");
      if (!form || !wdPaneId) return;
      e.preventDefault();
      submitAskFreeform(form, wdPaneId, wdLiveEl, wdCmd(), wdActs().approve);
    });
    wdLiveEl?.addEventListener("click", (e) => {
      const b = e.target.closest("button");
      if (!b || !wdPaneId) return;
      if (b.hasAttribute("data-ask-fold")) { toggleAskFold(b, wdThreadEl); return; }
      if (b.hasAttribute("data-ask-full")) { toggleAskFull(b, wdThreadEl); return; }
      if (b.hasAttribute("data-raw")) { wdShowRaw = !wdShowRaw; if (wdLastLive) drawWdLive(wdLastLive); return; }
      if (!wdActs().approve) return; // choices and keys: only where the drawer's run and its pane take dialog answers
      const ask = b.closest(".ask");
      if (ask?.dataset.busy) return;
      const id = ask?.dataset.askId, it = ask?.dataset.askInteraction || "";
      let p;
      if (b.dataset.choice != null) {
        p = answerLiveChoice(wdPaneId, wdLastLive?.approval, +b.dataset.choice, (kind, body) => sendToTargetPane(wdCmd(), kind, body), id, it);
        if (!p) return;
      } else if (b.dataset.k) {
        p = answerLiveKey(wdPaneId, b.dataset.k, (kind, body) => sendToTargetPane(wdCmd(), kind, body), id, it);
      } else return;
      if (ask) {
        ask.dataset.busy = "1";
        ask.style.opacity = ".5";
        askSettled(p, ask, () => { if (wdLiveEl) wdLiveEl._html = ""; });
      }
    });
    wdLogEl?.addEventListener("scroll", () => {
      if (curWdMode() !== "log" || !wdJumpBtn) return;
      wdJumpBtn.hidden = wdLogEl.scrollHeight - wdLogEl.scrollTop - wdLogEl.clientHeight < 40;
    }, { passive: true });
    wdThreadEl?.addEventListener("scroll", () => {
      if (!wdThreadEl || wdDrawer.hidden || isWdSheetPrepping()) return;
      wdThreadEl._trackedAtBottom = (wdThreadEl.scrollHeight - wdThreadEl.scrollTop - wdThreadEl.clientHeight) < 80;
    }, { passive: true });
    let wdHoverPrefetchTimer = 0;
    let wdHoverPrefetchEl = null;
    document.addEventListener("pointerdown", (e) => {
      if ((view !== "calico" && !e.target?.closest?.(".side")) || (e.pointerType !== "touch" && e.button !== 0)) return;
      if (wdHoverPrefetchTimer) { clearTimeout(wdHoverPrefetchTimer); wdHoverPrefetchTimer = 0; wdHoverPrefetchEl = null; }
      prefetchWdFromTarget(e.target);
    }, { passive: true });
    document.addEventListener("pointerover", (e) => {
      if (e.pointerType !== "mouse") return;
      if (view !== "calico" && !e.target?.closest?.(".side")) return;
      const link = e.target?.closest?.(WD_PREFETCH_SEL);
      if (!link || link === wdHoverPrefetchEl) return;
      if (wdHoverPrefetchTimer) clearTimeout(wdHoverPrefetchTimer);
      wdHoverPrefetchEl = link;
      wdHoverPrefetchTimer = setTimeout(() => {
        wdHoverPrefetchTimer = 0;
        const el = wdHoverPrefetchEl;
        wdHoverPrefetchEl = null;
        if (el && el.isConnected !== false) prefetchWdFromTarget(el);
      }, 70);
    }, { passive: true });
    document.addEventListener("pointerout", (e) => {
      if (!wdHoverPrefetchEl) return;
      if (e.target?.closest?.(WD_PREFETCH_SEL) === wdHoverPrefetchEl && !wdHoverPrefetchEl.contains?.(e.relatedTarget)) {
        clearTimeout(wdHoverPrefetchTimer);
        wdHoverPrefetchTimer = 0;
        wdHoverPrefetchEl = null;
      }
    }, { passive: true });
    wdJumpBtn?.addEventListener("click", () => {
      if (curWdMode() === "screen") {
        if (wdTerm?.scrollToBottom) wdTerm.scrollToBottom();
        else if (wdScreenEl) wdScreenEl.scrollTop = wdScreenEl.scrollHeight;
        wdJumpBtn.hidden = true;
        if (wdPendingScreen) { const p = wdPendingScreen; wdPendingScreen = null; drawWdScreen(p); }
      } else if (wdLogEl) {
        wdLogEl.scrollTop = wdLogEl.scrollHeight;
        wdJumpBtn.hidden = true;
      }
    });
    if (wdComposerEl && wdInputEl) {
      wdComposerCtrl = bindComposer(wdComposerEl, wdInputEl, async (text, { id, v, w, op, here }) => {
        if (!id) return;
        // A live worker's run takes the drawer's message only into its agent's prompt: its run says send=worker and
        // its pane send=prompt. A pane that is a bare shell for now (the agent still starting) or a read-only run
        // keeps the draft (bindComposer puts it back), never typed into the terminal. Other panes: as before. Both
        // as the user sent it (beforeSend, with its delivery's op), whatever the drawer shows once its files are up.
        if (w) {
          if (actsOf(w).send !== "worker") throw new Error(tx("detail.cantSend", "这个会话现在不能从这里发送；草稿会保留"));
          if (actsOf(v).send !== "prompt") throw new Error(tx("launch.notReady", "会话还在启动，就绪后再发送；草稿会保留"));
        }
        await sendMessageToPane(id, text, here, v, w, op);
      }, () => (wdPaneId || "").includes("@") ? wdPaneId.slice(wdPaneId.lastIndexOf("@") + 1) : "", {
        sendBtn: wdSendBtn,
        syncSendBtn: syncWorkerSendBtn,
        trim: true,
        scope: () => wdDraftKey,
        // here: the drawer still open on the run it was sent from (its scope), else no question about the pane's input.
        beforeSend: () => {
          const key = wdDraftKey;
          return { id: wdPaneId, v: asSent(find(wdPaneId)), w: asSent(wdRun()), op: newOpId(), here: () => !!activeWorkerKey && wdDraftKey === key };
        },
      });
    }
    wdGripEl?.addEventListener("pointerdown", (e) => {
      if (!isDesktopDrawerViewport()) return;
      e.preventDefault();
      finishDrawerGlide(true);
      const grip = e.currentTarget;
      grip.setPointerCapture(e.pointerId);
      document.body.classList.add("dragging");
      const sc = view === "calico" ? viewScroller("calico") : null;
      const dragSnap = sc ? captureCalicoPos(sc) : null;
      const max = workerMax();
      const startX = e.clientX;
      let moved = false;
      const move = (ev) => {
        if (!moved && Math.abs(ev.clientX - startX) < 2) return;
        moved = true;
        const nextW = Math.max(360, Math.min(Math.round(innerWidth - ev.clientX), max));
        if (nextW === _lastWorkerW) return;
        setWorkerW(nextW);
        if (dragSnap && sc && view === "calico") applyCalicoPos(sc, dragSnap);
      };
      let ended = false;
      const up = () => {
        if (ended) return;
        ended = true;
        grip.removeEventListener("pointermove", move);
        grip.removeEventListener("pointerup", up);
        grip.removeEventListener("pointercancel", up);
        grip.removeEventListener("lostpointercapture", up);
        document.body.classList.remove("dragging");
        if (moved) {
          const finalW = _lastWorkerW || drawerDefaultW();
          if (finalW >= drawerGripWideCut()) {
            setUnifiedDrawerWide(true);
          } else {
            setUnifiedDrawerWide(false);
            store.set("drawerW", finalW);
          }
          syncWorkerWidenUI();
        }
        if (curWdMode() === "screen") requestAnimationFrame(() => fitWdTerm());
        if (dragSnap && sc && view === "calico") applyCalicoPos(sc, dragSnap);
      };
      grip.addEventListener("pointermove", move);
      grip.addEventListener("pointerup", up, { once: true });
      grip.addEventListener("pointercancel", up, { once: true });
      grip.addEventListener("lostpointercapture", up, { once: true });
    });
    document.addEventListener("keydown", (e) => {
      if (e.key !== "Escape" || e.defaultPrevented || !activeWorkerKey || wdDrawer.hidden) return;
      if (e.isComposing || e.keyCode === 229) return;
      if (superSearchOpen || document.querySelector("dialog[open]") || pickOpen || dirCtx) return;
      if (isWdTopicMenuOpen()) {
        e.preventDefault();
        closeWdTopicMenu();
        wdTopicBtn?.focus?.({ preventScroll: true });
        return;
      }
      if (isWdMoreOpen()) {
        e.preventDefault();
        closeWdMoreMenu();
        return;
      }
      if (performance.now() - wdMoreClosedAt < 80 || performance.now() - wdTopicClosedAt < 80) return;
      e.preventDefault();
      if (wdDockWrapEl?.classList?.contains?.("is-todo-open")) {
        const returnFocus = wdTodoSheetEl?.contains?.(document.activeElement);
        setWdTodoOpen(false);
        if (returnFocus) wdTodoTriggerEl?.focus?.({ preventScroll: true });
        return;
      }
      if (wdComposerOpen && document.activeElement === wdInputEl && !String(wdInputEl?.value || "").trim()) {
        wdComposerOpen = false;
        syncWorkerComposerUI();
        return;
      }
      closeWorkerDrawer({ dismissAll: true });
    });
  }

