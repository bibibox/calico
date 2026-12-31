  // ───────────────────────────── Unified Minimalist Right Floating Side Card（「小本本」）
  const NOTES_COMPACT_TODOS = 3, NOTES_COMPACT_PLANS = 2, NOTES_COMPACT_FILES = 2, NOTES_COMPACT_TIMERS = 1, NOTES_COMPACT_TOPIC_FILES = 3, NOTES_COMPACT_TOPIC_TIMERS = 2, THREADS_COMPACT_ACTIVE = 3;
  const NOTES_TABS = ["threads", "pins", "links"], NOTES_REF_KEYS = ["todos", "plans", "files", "timers"], NOTES_TOPIC_KEYS = ["topic-files", "topic-timers"];
  const NP_ICON_EXPAND = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 4h6v6M10 20H4v-6M20 4l-6.5 6.5M4 20l6.5-6.5"/></svg>';
  const NP_ICON_SHRINK = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 14h6v6M20 10h-6V4M14 10l6.5-6.5M10 14l-6.5 6.5"/></svg>';
  const notesPane = $("#notes-pane"), notesScrim = $("#notes-scrim"), notesBtn = $("#open-notes-btn");
  const npTabsEl = $("#np-tabs"), npTabThreadsBtn = $("#np-tab-threads"), npTabPinsBtn = $("#np-tab-pins"), npTabLinksBtn = $("#np-tab-links");
  const npSecTasksEl = $("#np-sec-tasks"), npPanelThreadsEl = $("#np-panel-threads"), npPanelPinsEl = $("#np-panel-pins"), npPanelLinksEl = $("#np-panel-links");
  const npThreadsMoreEl = $("#np-threads-more"), npPinsMoreEl = $("#np-pins-more"), npLinksMoreEl = $("#np-links-more");
  const npExpBtn = $("#np-exp-btn");
  const npTodosSecEl = $("#np-sec-todos"), npTodosListEl = $("#np-todos-list"), npTodosMoreEl = $("#np-todos-more");
  const npSecPlansEl = $("#np-sec-plans"), npPlansCountEl = $("#np-plans-count"), npPlansMoreEl = $("#np-plans-more");
  const npPlansListEl = $("#np-plans-list"), npPlansTreeEl = $("#np-plans-tree"), npPlansGroupsEl = $("#np-plans-groups"), npPlansFootEl = $("#np-plans-foot");
  const npFilesSecEl = $("#np-sec-files"), npTimersSecEl = $("#np-sec-timers");
  const npDateEl = $("#np-date"), npHeadEl = $("#np-head"), npBodyEl = $("#np-body"), npRefEl = $("#np-ref");
  const thPopList = $("#calico-threads-list");

  function normalizeNotesTab(v) { return NOTES_TABS.includes(v) ? v : "threads"; }
  const normalizeSidePanePref = (v) => (v === "none" || NOTES_TABS.includes(v)) ? v : v === "notes" ? "threads" : "";
  let sidePanePref = normalizeSidePanePref(store.get("sidePane", "")) || (store.get("notesClosed", false) ? "none" : "threads");
  var sidePaneActiveMode = normalizeNotesTab(sidePanePref);
  let notebookData = null, notebookFetching = false, notebookRefreshTimer = 0, notebookLastRefreshSig = "";
  let notebookRefreshPendingSigChanged = false;
  let _nbLoadSettled = false, _nbInitialLoadArmed = false, _nbFetchSeq = 0, _nbFetchPromise = null, _nbFetchStartedAt = 0, _nbLastFetchedAt = 0;
  let threadsExpanded = store.get("notesExpanded", false) === true, _npHasExtraThreads = false, _npHasExtraPlans = false;
  var notesExpanded = threadsExpanded, _npHasExtraPins = false, _npHasExtraLinks = false, _lastNotesDrawerMode = null;
  let _npRefExtras = { todos: 0, plans: 0, files: 0, timers: 0 }, _npPlansMoreDoneOnly = false, _lastCalicoTopH = 0, _lastNotebookRenderKey = "", _lastNbTasksKey = "";
  let _npTodosSig = "", _npRefTotals = { todos: 0, plans: 0, files: 0, timers: 0 };
  let _lastNbDateSig = "", _lastNbPlansSig = "", _lastNbFilesSig = "", _lastNbTimersSig = "", _lastNbColdLoading = false;
  function isNotebookColdLoading() {
    return !notebookData && (notebookFetching || _nbInitialLoadArmed);
  }
  function armNotebookColdLoad() {
    if (!notebookData && !_nbLoadSettled) _nbInitialLoadArmed = true;
  }
  function needsNotebookWarmup() {
    return !notebookData && !notebookFetching && !_nbLoadSettled;
  }
  function warmNotebook() {
    if (!notebookData && !notebookFetching) loadNotebook(false);
  }
  function stripNotebookInternalPrefix(raw) {
    let s = typeof raw === "string" ? raw.trim() : "";
    while (s) {
      const low = s.toLowerCase();
      if (low.startsWith("topic:")) { s = s.slice(6).trim(); continue; }
      if (low.startsWith("t:")) { s = s.slice(2).trim(); continue; }
      if (low.startsWith("task:")) { s = s.slice(5).trim(); continue; }
      if (low.startsWith("worker:")) { s = s.slice(7).trim(); continue; }
      if (low.startsWith("w:") && /^w:[a-z0-9_.-]/i.test(s)) { s = s.slice(2).trim(); continue; }
      if (low.startsWith("root:") || low.startsWith("r:")) {
        const sub = (low.startsWith("root:") ? s.slice(5) : s.slice(2)).trim();
        if (!sub || /^[a-z]?\d+$/i.test(sub)) return "";
        s = sub;
        continue;
      }
      return s;
    }
    return "";
  }
  function cleanNotebookTitle(raw) {
    const stripped = stripNotebookInternalPrefix(raw);
    return typeof cleanTopicText === "function" ? cleanTopicText(stripped) : stripped;
  }
  function taskProgressRatio(done, doing, total, state, hasRunning = false) {
    if (total <= 0) return 0;
    if (done >= total) return 1;
    const raw = (done + doing * 0.45) / total;
    const inFlight = doing > 0 || !!hasRunning || state === "active";
    if (done === 0 && (inFlight || state === "stuck")) {
      return Math.max(state === "stuck" ? 0.25 : 0.22, Math.min(0.95, raw));
    }
    if (raw > 0) return Math.max(0.18, Math.min(0.95, raw));
    return state === "stuck" ? 0.25 : 0;
  }
  function taskRingSVG(done, doing, total, state, hasRunning = false) {
    const isDone = total > 0 && done >= total;
    const cls = (state === "stuck" ? " is-stuck" : state === "attn" ? " is-attn" : state === "idle" ? " is-idle" : "") + (isDone ? " is-done" : "");
    if (isDone) {
      return `<svg class="np-ring np-task-ring${cls}" viewBox="0 0 12 12" aria-hidden="true"><circle class="np-ring-fl" cx="6" cy="6" r="4.85"/><path class="np-ring-chk" d="M3.7 6.15l1.55 1.55 3.1-3.25"/></svg>`;
    }
    const r = 4.75, c = 2 * Math.PI * r;
    const pct = taskProgressRatio(done, doing, total, state, hasRunning);
    const arcStyle = pct <= 0 ? ' stroke-opacity="0"' : "";
    return `<svg class="np-ring np-task-ring${cls}" viewBox="0 0 12 12" aria-hidden="true"><circle class="np-ring-tr" cx="6" cy="6" r="${r}"/><circle class="np-ring-fl" cx="6" cy="6" r="${r}" stroke-dasharray="${(c * pct).toFixed(2)} ${c.toFixed(2)}"${arcStyle}/></svg>`;
  }
  function isWorkerStuckStatus(w) {
    if (!w || w.ended) return false;
    const st = typeof workerStatus === "function" ? workerStatus(w) : (w.status || "");
    return st === "blocked" || st === "error";
  }
  function notebookUrgentCue(stuck, pendingKind) {
    if (stuck) return { kind: "stuck", label: tx("notes.stuckCue", "卡住"), prefix: tx("notes.stuckPrefix", "卡住，") };
    if (pendingKind === "opt") return { kind: "opt", label: tx("calico.needsDecision", "待拍板"), prefix: tx("notes.decisionPrefix", "待拍板，") };
    if (pendingKind === "check") return { kind: "check", label: tx("calico.todoCue", "待处理"), prefix: tx("notes.pendingPrefix", "待处理，") };
    return null;
  }
  function notebookTasksFingerprint(data = notebookData) {
    const raw = Array.isArray(data?.tasks) ? data.tasks : [];
    if (!raw.length) return "0";
    return raw.map((tk) => [
      tk?.id || "", tk?.kind || "", tk?.ad_hoc ? 1 : 0, tk?.title || "", tk?.note || "", tk?.tone || "",
      tk?.pending_kind || "", tk?.worker || "", tk?.entry_id || "", tk?.topic || "", tk?.file_path || tk?.path || "",
      tk?.updated_at || "",
      Number(tk?.progress_done) || 0, Number(tk?.progress_in_progress) || 0, Number(tk?.progress_total) || 0,
      Array.isArray(tk?.workers) ? tk.workers.map((w) => `${w?.name || ""}:${w?.status || ""}:${w?.label || ""}`).join(",") : "",
    ].join("|")).join("\x1e");
  }
  function notebookPlanItemSig(p) {
    if (!p || typeof p !== "object") return "";
    return [
      p.id || "", p.title || "", p.status || "", p.state || "",
      typeof p.progress === "number" && Number.isFinite(p.progress) ? p.progress : "",
      p.detail || "", p.trigger || "", p.trigger_detail || "", p.objective || "",
      p.file_path || "", Number(p.line) || 0,
    ].join("|");
  }
  function notebookPlansFingerprint(data = notebookData) {
    const plans = Array.isArray(data?.plans) ? data.plans : [];
    const okr = data?.okr && typeof data.okr === "object" ? data.okr : null;
    const objs = Array.isArray(okr?.objectives)
      ? okr.objectives.filter((o) => o && Array.isArray(o.items) && o.items.length > 0)
      : [];
    const plansPart = plans.length ? plans.map(notebookPlanItemSig).join("\x1e") : "0";
    const okrPart = okr
      ? [
          okr.exists ? 1 : 0, okr.file_path || "", okr.done_exists ? 1 : 0, okr.done_file_path || "",
          objs.map((o) => [o.id || "", o.title || "", Number(o.line) || 0, o.items.map(notebookPlanItemSig).join("\x1d")].join("|")).join("\x1e"),
        ].join("\x1c")
      : "0";
    return `${plansPart}\x1b${okrPart}`;
  }
  function notebookArtifactsFingerprint(data = notebookData) {
    const files = Array.isArray(data?.artifacts) ? data.artifacts : [];
    if (!files.length) return "0";
    return files.map((f) => [f?.path || f?.url || "", f?.name || "", f?.title || "", f?.ext || "", f?.topic || "", f?.root_id || "", f?.at || ""].join("|")).join("\x1e");
  }
  // What the sections below the topics show while one is shown: its own. null: the overview.
  var nbScoped = false; // whether they were last drawn for a topic
  function notebookTopicScope() {
    if (!activeThreadRoot) return null;
    const th = resolveActiveTopicThread();
    return {
      key: activeTopicKey(th), ids: new Set([activeThreadRoot, th?.rootId, ...(th?.entryIDs || [])].filter(Boolean)),
      workers: new Set((th?.workers || []).filter((n) => isTopicOwnWorker(th.workerLinks, n))),
    };
  }
  // id: a message of its thread. A thread without a name goes by that alone: the Hub gives its files its title as topic.
  function inTopicScope(scope, topic, id) {
    const k = normalizeTopicKey(topic || "");
    return k && scope.key ? k === scope.key : scope.ids.has(id);
  }
  // The Hub knows a topic's older artifacts too. Fetched, the topic brought them (activeThreadTopic); shown from the
  // messages on the page, it is asked for them once per opening. Either way again after messages were deleted or moved.
  var _nbTopicFiles = { root: "", rev: 0, list: null };
  function loadTopicArtifacts() {
    const root = activeThreadRoot, rev = sup.chat_revision || 0, had = _nbTopicFiles, detail = activeThreadTopic();
    if (had.root !== root) _nbTopicFiles = { root: "", rev: 0, list: null };
    else if (had.rev === rev) return;
    if (!/^e\d+$/.test(root || "") || cachePreAuth || pendingTopicSwitch || (!detail && hasTopicSliceMissing(resolveActiveTopicThread()))) return;
    const mine = _nbTopicFiles = { root, rev, list: had.root === root ? had.list : null };
    if (detail && had.root !== root) return;
    api(`/api/super/topics/view?entry=${encodeURIComponent(root)}&tail=1&limit=1`).then((r) => {
      if (_nbTopicFiles !== mine) return;
      mine.list = r?.artifacts || [];
      if (notesOpen) renderNotebook({ noMorph: true, skipTasks: true });
    }).catch(() => {}); // what there is stays
  }
  // Links are told apart as by the Hub (artifactURLKey): not by fragment, last slash or tracking.
  function artifactKey(f) {
    const u = f.kind === "link" ? parseSafeExternalUrl(f.url) : null;
    if (!u) return f.path || f.url;
    for (const k of [...u.searchParams.keys()]) {
      if (/^(utm_.*|from|from_source|source|ref|ref_src|fbclid|gclid|yclid|mc_[ce]id|spm|scm|share_token|share_id|doc_from|open_in_browser|from_web|fromscene|pre_pathname|si)$/i.test(k)) u.searchParams.delete(k);
    }
    u.searchParams.sort();
    return `${u.host}${u.pathname.replace(/\/+$/, "")}?${u.searchParams}`;
  }
  // The Hub's list for the topic shown, and what the notebook learned of since.
  function topicArtifacts(all, scope) {
    const own = new Map();
    for (const f of [...((_nbTopicFiles.root === activeThreadRoot && _nbTopicFiles.list) || activeThreadTopic()?.artifacts || []), ...all.filter((f) => inTopicScope(scope, f.topic, f.root_id))]) {
      const k = artifactKey(f), had = own.get(k);
      if (!had || toValidTs(f.at) > toValidTs(had.at)) own.set(k, f);
    }
    return [...own.values()].sort((a, b) => toValidTs(b.at) - toValidTs(a.at));
  }
  function notebookTimersFingerprint(data = notebookData) {
    const timers = Array.isArray(data?.timers) ? data.timers : [];
    const dayKey = typeof dayBounds === "function" ? dayBounds() : "";
    if (!timers.length) return `0|${dayKey}`;
    return `${dayKey}|${timers.map((tm) => [tm?.id || "", tm?.spec || "", tm?.text || "", tm?.next_run || "", tm?.topic || "", tm?.root_id || "", tm?.target || ""].join("|")).join("\x1e")}`;
  }
  function notebookPinnedTopicsSig(list) {
    if (!Array.isArray(list) || !list.length) return "";
    return list.map((x) => (typeof extractPinnedTopicKeys === "function" ? extractPinnedTopicKeys(x).join(",") : String(x ?? "").trim().toLowerCase())).join("|");
  }
  function notebookBodyFingerprint(data = notebookData) {
    if (!data || typeof data !== "object") return "";
    return [
      data.date || "",
      notebookTasksFingerprint(data),
      notebookPlansFingerprint(data),
      notebookArtifactsFingerprint(data),
      notebookTimersFingerprint(data),
    ].join("\x1f");
  }
  // The sections folded the other way than they start: the overview's start open, a topic's files and timers folded.
  const notesFolded = new Set((Array.isArray(store.get("notesFold", [])) ? store.get("notesFold", []) : []).filter((k) => NOTES_TOPIC_KEYS.includes(k) || (k !== "todos" && NOTES_REF_KEYS.includes(k))));
  const notesRefExpanded = new Set();
  const nbSecKey = (key) => (nbScoped && NOTES_TOPIC_KEYS.includes("topic-" + key) ? "topic-" + key : key);
  const isNbSecFolded = (key) => { const k = nbSecKey(key); return notesFolded.has(k) !== NOTES_TOPIC_KEYS.includes(k); };
  let _calicoShiftMode = null, _calicoShiftCur = 0, _calicoShiftTarget = 0, _npModeAnimTimer = 0;
  var _calicoShiftTimer = 0, _calicoShiftEndCleanup = null;

  function isWideNotesViewport() {
    if (innerWidth < NOTES_WIDE_MIN) return false;
    if (typeof matchMedia === "function" && matchMedia("(min-width: 1px)").matches && (matchMedia("(max-width: 1279px)").matches || matchMedia("(hover: none)").matches || matchMedia("(pointer: coarse)").matches)) return false;
    return true;
  }
  function isNotesDrawerMode() { return !isWideNotesViewport(); }
  function isNotebookExpanded() { return !!notesExpanded || isNotesDrawerMode(); }
  function currentColW() { return Math.max(780, Math.min(880, 480 + innerWidth * (100 / 480))); }
  function computeCalicoShiftPx(reservePx = 280, overrideSideW) {
    if (reservePx <= 0) return 0;
    const sideW = (typeof overrideSideW === "number" && overrideSideW >= 0) ? overrideSideW : currentSideW();
    const free = (Math.max(0, innerWidth - sideW) - currentColW()) / 2;
    return Math.round(-Math.min(reservePx / 2, Math.max(0, free - 20))) || 0;
  }
  function syncCalicoTopThreadClearance(px) {
    const colEl = $("#v-calico"), topEl = $("#v-calico .calico-top");
    if (px > 0) {
      const v = Math.round(px) + "px";
      topEl?.style?.setProperty("--thread-top-pr", v);
      colEl?.style?.setProperty("--notes-stage-pr", v);
    } else {
      topEl?.style?.removeProperty("--thread-top-pr");
      colEl?.style?.removeProperty("--notes-stage-pr");
    }
  }
  function stopCalicoShiftTransition() {
    if (_calicoShiftTimer) { clearTimeout(_calicoShiftTimer); _calicoShiftTimer = 0; }
    if (_calicoShiftEndCleanup) { const fn = _calicoShiftEndCleanup; _calicoShiftEndCleanup = null; fn(); }
  }
  function clearCalicoShiftInline() {
    stopCalicoShiftTransition();
    $("#v-calico")?.classList?.remove("is-calico-gliding", "is-notes-shifting");
    for (const el of [$("#super-thread"), $("#super-working"), $("#today-body"), $("#super-composer")]) if (el?.style) el.style.transform = "";
  }
  function syncCalicoLeftShift(mode, opts = {}) {
    const nextMode = mode === "notes" && isWideNotesViewport() ? "notes" : "none";
    const reserve = nextMode === "notes" ? 280 : 0;
    const targetX = reserve > 0 ? computeCalicoShiftPx(reserve, opts.sideW) : 0;
    syncCalicoTopThreadClearance(0);
    const prevMode = _calicoShiftMode, prevTarget = _calicoShiftTarget;
    const wasActive = !!_calicoShiftTimer;
    _calicoShiftMode = nextMode; _calicoShiftTarget = targetX;
    const colEl = $("#v-calico"), els = [$("#super-thread"), $("#super-working"), $("#today-body"), $("#super-composer")].filter((e) => e?.style);
    const settle = () => {
      stopCalicoShiftTransition();
      _calicoShiftCur = targetX;
      colEl?.classList?.remove("is-calico-gliding", "is-notes-shifting");
      for (const el of els) el.style.transform = "";
    };
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!opts.immediate && !reduced && prevMode === nextMode && Math.abs(prevTarget - targetX) < 0.5 && wasActive) return;
    const changed = wasActive ? (prevMode !== nextMode || Math.abs(prevTarget - targetX) >= 0.5) : Math.abs(targetX - _calicoShiftCur) >= 0.5;
    if (opts.immediate || prevMode === null || (prevMode === nextMode && Math.abs(prevTarget - targetX) < 0.5) || reduced || !els.length || !changed) {
      settle(); return;
    }
    stopCalicoShiftTransition();
    for (const el of els) if (el.style.transform) el.style.transform = "";
    colEl?.classList?.add("is-calico-gliding", "is-notes-shifting");
    const watchEl = $("#super-composer") || els[0];
    if (watchEl?.addEventListener) {
      const onEnd = (ev) => {
        if (ev && ev.target && ev.target !== watchEl) return;
        if (ev && ev.propertyName && ev.propertyName !== "transform") return;
        settle();
      };
      watchEl.addEventListener("transitionend", onEnd);
      watchEl.addEventListener("transitioncancel", onEnd);
      _calicoShiftEndCleanup = () => {
        watchEl.removeEventListener?.("transitionend", onEnd);
        watchEl.removeEventListener?.("transitioncancel", onEnd);
      };
    }
    // Match the 340ms CSS transform transition (+40ms buffer) so transitionend
    // finishes naturally without a premature 70ms cutoff snap.
    _calicoShiftTimer = setTimeout(settle, 380);
  }
  // .notes-off: the notebook card is put away, so other chats keep no room for a card either.
  // Every write to sidePanePref follows it with this.
  function markNotesOff() { $("#app")?.classList?.toggle?.("notes-off", sidePanePref === "none"); }
  markNotesOff();
  function persistSidePanePref(next) {
    sidePanePref = normalizeSidePanePref(next) || "none";
    store.set("sidePane", sidePanePref);
    store.set("notesClosed", sidePanePref === "none");
    markNotesOff();
  }
  function syncCalicoTopHeight(measuredH) {
    if (!notesPane) return;
    let h = typeof measuredH === "number" && measuredH > 0 ? Math.round(measuredH) : Math.round($("#v-calico .calico-top")?.offsetHeight || 0);
    if (!h) return;
    if (h !== _lastCalicoTopH) { _lastCalicoTopH = h; notesPane.style.setProperty("--calico-top-h", h + "px"); }
    if (toastHost?.children?.length > 0) syncToastTopOffset(toastHost);
  }
  function syncSection1MorePills() {
    const exp = isNotebookExpanded();
    for (const [mode, pill, extra] of [["threads", npThreadsMoreEl, _npHasExtraThreads], ["pins", npPinsMoreEl, _npHasExtraPins], ["links", npLinksMoreEl, _npHasExtraLinks]]) {
      if (!pill) continue;
      const off = mode !== sidePaneActiveMode || exp || !extra;
      pill.hidden = off;
      pill.tabIndex = off ? -1 : 0;
      pill.setAttribute("aria-hidden", off ? "true" : "false");
    }
  }
  function renderNotebookSaved() {
    if (typeof renderNotebookPins === "function") renderNotebookPins();
    if (typeof renderNotebookLinks === "function") renderNotebookLinks();
  }
  function formatNotebookDate(isoDate) {
    const d = isoDate ? new Date(isoDate + "T00:00:00") : new Date();
    return Number.isNaN(d.getTime()) ? "" : tx("common.monthDay", "{m} 月 {d} 日", { m: d.getMonth() + 1, d: d.getDate() });
  }
  function formatNotebookTimerClock(nextRunIso) {
    const d = new Date(nextRunIso);
    if (Number.isNaN(d.getTime())) return "";
    const now = new Date(), hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return hm;
    const tmr = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
    if (d.getFullYear() === tmr.getFullYear() && d.getMonth() === tmr.getMonth() && d.getDate() === tmr.getDate()) return tx("common.tomorrowShort", "明 {hm}", { hm });
    return `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
  }
  function formatNotebookTimerFreq(spec) {
    const k = String(spec || "").trim().split(/\s+/)[0];
    return k === "daily" ? tx("timer.modeDaily", "每天") : k === "weekdays" ? tx("timer.modeWeekdays", "工作日") : k === "weekly" ? tx("timer.modeWeekly", "每周") : k === "every" ? tx("timer.badgeEvery", "循环") : (k === "in" || k === "at") ? tx("timer.badgeOnce", "单次") : "";
  }
  var _inNotebookColdReveal = false;
  var _inNotebookSilentUpdate = false;
  var _nbColdHydrateTimer = 0;
  function clearNotebookColdHydrating(reveal = true) {
    if (_nbColdHydrateTimer) { clearTimeout(_nbColdHydrateTimer); _nbColdHydrateTimer = 0; }
    if (!notesPane?.classList?.contains("is-np-cold-hydrating")) return;
    notesPane.classList.remove("is-np-cold-hydrating");
    if (reveal && notesOpen && !notesPane.classList.contains("is-hidden") && gmLive()) {
      gmIn(notesPane, "is-np-reveal");
    }
  }
  var _npTrans = null;
  var _inNotebookTransition = false;
  function stopNotebookTransition() {
    clearNotesSlotMotion();
    if (typeof stopNotebookListAnims === "function") stopNotebookListAnims();
    const t = _npTrans;
    if (!t) return;
    _npTrans = null;
    if (t.timer) { clearTimeout(t.timer); t.timer = 0; }
    for (const a of t.anims) {
      if (!a) continue;
      a.onfinish = a.oncancel = null;
      try { a.cancel(); } catch {}
    }
    if (notesPane?.style) notesPane.style.height = "";
    scheduleNotebookScrollEdge();
  }
  function runNotebookTransition(mutateFn, opts = {}) {
    const canAnim = !!(notesPane && notesOpen && gmLive()
      && !notesPane.classList.contains("is-hidden")
      && !$("#v-calico")?.classList?.contains("no-notes-anim"));
    if (!canAnim || typeof notesPane.animate !== "function") {
      stopNotebookTransition();
      mutateFn();
      if (opts.resetScrollTop && npBodyEl) npBodyEl.scrollTop = 0;
      if (opts.revealEl && canAnim) gmIn(opts.revealEl, opts.revealCls === "is-gm-swap" ? "is-gm-swap" : "is-np-reveal");
      scheduleNotebookScrollEdge();
      return;
    }
    const wide = isWideNotesViewport();
    const curLiveH = _npTrans && _npTrans.fromH > 0 ? (() => {
      const p = _npTrans.cardAnim?.effect?.getComputedTiming?.()?.progress;
      const frac = (typeof p === "number" && Number.isFinite(p)) ? p : Math.min(1, Math.max(0, (performance.now() - _npTrans.t0) / Math.max(1, _npTrans.dur)));
      return _npTrans.fromH + (_npTrans.toH - _npTrans.fromH) * frac;
    })() : 0;
    const fromH = wide ? (curLiveH || (notesPane.getBoundingClientRect?.()?.height || 0)) : 0;
    const snapY = (el) => { const r = el && !el.hidden && el.isConnected && el.getBoundingClientRect?.(); return (r && r.height > 0) ? r.top : null; };
    const refSecs = [npRefEl, npTodosSecEl, npSecPlansEl, npFilesSecEl, npTimersSecEl].filter(Boolean);
    const beforeY = new Map();
    if (!opts.resetScrollTop || !(npBodyEl?.scrollTop > 1)) {
      for (const s of refSecs) { const y = snapY(s); if (y !== null) beforeY.set(s, y); }
    }
    stopNotebookTransition();
    _inNotebookTransition = true;
    let toH = 0;
    try {
      mutateFn();
      if (opts.resetScrollTop && npBodyEl) npBodyEl.scrollTop = 0;
      if (wide) toH = notesPane.getBoundingClientRect?.()?.height || 0;
    } finally {
      _inNotebookTransition = false;
    }
    const deltaH = (wide && fromH > 0 && toH > 0) ? (toH - fromH) : 0;
    const closing = opts.isCollapse != null ? !!opts.isCollapse : deltaH < -0.5;
    const dur = closing ? 240 : 280;
    const easing = closing ? "cubic-bezier(0.32, 0.72, 0, 1)" : "cubic-bezier(0.22, 1, 0.36, 1)";
    const afterY = new Map([...beforeY.keys()].map((s) => [s, snapY(s)]));
    const anims = [];
    let cardAnim = null;
    if (Math.abs(deltaH) >= 1) {
      const maxHeight = Math.max(fromH, toH).toFixed(1) + "px"; // opening and closing are capped at other heights
      try {
        cardAnim = notesPane.animate([{ height: fromH.toFixed(1) + "px", maxHeight }, { height: toH.toFixed(1) + "px", maxHeight }], { duration: dur, easing, fill: "none" });
        if (cardAnim) anims.push(cardAnim);
      } catch {}
    }
    let refDy = 0; // the sections move along with npRefEl
    for (const [s, bY] of beforeY) {
      const aY = afterY.get(s);
      if (aY === null) continue;
      const dy = Math.max(-240, Math.min(240, bY - aY - refDy));
      if (Math.abs(dy) < 1) continue;
      if (s === npRefEl) refDy = dy;
      try {
        const a = s.animate([{ transform: `translate3d(0, ${dy.toFixed(1)}px, 0)` }, { transform: "translate3d(0, 0, 0)" }], { duration: dur, easing });
        if (a) anims.push(a);
      } catch {}
    }
    if (opts.revealEl) gmIn(opts.revealEl, opts.revealCls === "is-gm-swap" ? "is-gm-swap" : "is-np-reveal");
    if (!anims.length) {
      scheduleNotebookScrollEdge();
      return;
    }
    const st = { anims, cardAnim, fromH, toH, dur, t0: performance.now(), timer: 0 };
    _npTrans = st;
    const finish = () => { if (_npTrans === st) stopNotebookTransition(); };
    if (cardAnim) cardAnim.onfinish = finish;
    else anims[0].onfinish = finish;
    st.timer = setTimeout(finish, dur + 60);
  }
  const gmNotes = () => {
    if (_inNotebookTransition || _npTrans || thPopList?._nbAnims
      || _inNotebookColdReveal
      || _inNotebookSilentUpdate
      || (notesPane?._slideSettleAt && notesPane._slideSettleAt > performance.now() + 16)) return null;
    const b = notesOpen && gmSnap([npTodosSecEl, npSecPlansEl, npFilesSecEl, npTimersSecEl]);
    return () => { if (!b) return; gmFlip(b, npBodyEl, 190); };
  };
  // Whether more lies below the card's lower edge; null while it moves.
  function readNotebookScrollEdge() {
    if (!notesPane || !npBodyEl || _inNotebookTransition || _npTrans || thPopList?._nbAnims) return null;
    return isWideNotesViewport()
      && notesOpen
      && !notesPane.classList.contains("is-hidden")
      && (npBodyEl.scrollHeight - npBodyEl.scrollTop - npBodyEl.clientHeight) > 2;
  }
  function writeNotebookScrollEdge(more) { if (more !== null) notesPane.classList.toggle("has-scroll-bottom", more); }
  function scheduleNotebookScrollEdge() { scheduleCalicoLayoutBatch({ notebookScrollEdge: true }); }
  function syncNotebookRefSections() {
    const allOpen = isNotebookExpanded();
    for (const [key, sec, moreBtn, titleKey, titleDef] of [
      ["todos", npTodosSecEl, npTodosMoreEl, "calico.todoCue", "待处理"],
      ["plans", npSecPlansEl, npPlansMoreEl, "notes.morePlansTitle", "展开查看全部 {n} 项目标"],
      ["files", npFilesSecEl, $("#np-files-more"), "notes.moreFilesTitle", "展开查看全部 {n} 个产物"],
      ["timers", npTimersSecEl, $("#np-timers-more"), "notes.moreTimersTitle", "展开查看全部 {n} 条定时"],
    ]) {
      if (!sec) continue;
      const folded = isNbSecFolded(key), refOpen = allOpen || notesRefExpanded.has(nbSecKey(key)), total = _npRefTotals[key];
      sec.classList.toggle("is-folded", folded);
      sec.classList.toggle("is-ref-open", refOpen && !folded);
      sec.querySelector?.(`[data-np-fold="${key}"]`)?.setAttribute("aria-expanded", folded ? "false" : "true");
      if (key === "plans") {
        const showTree = !sec.hidden && refOpen && !folded;
        if (npPlansListEl) npPlansListEl.hidden = showTree;
        if (npPlansTreeEl) npPlansTreeEl.hidden = !showTree;
      }
      const rem = _npRefExtras[key] || 0;
      if (moreBtn) {
        const hideMore = allOpen || folded || rem <= 0;
        moreBtn.hidden = hideMore;
        moreBtn.tabIndex = hideMore ? -1 : 0;
        moreBtn.setAttribute("aria-hidden", hideMore ? "true" : "false");
        moreBtn.setAttribute("aria-expanded", refOpen ? "true" : "false");
        if (!hideMore) {
          moreBtn.textContent = refOpen
            ? tx("notes.shrink", "收起")
            : (key === "plans" && _npPlansMoreDoneOnly ? tx("notes.morePlansDone", "+{n} 已完成", { n: rem }) : `+${rem}`);
          moreBtn.title = refOpen ? tx("notes.shrink", "收起") : tx(titleKey, titleDef, { n: total });
        }
      }
      const inertVal = folded || !refOpen;
      for (const el of sec.querySelectorAll?.(".np-fold-more") || []) {
        if ("inert" in el && el.inert !== inertVal) el.inert = inertVal;
        el.setAttribute?.("aria-hidden", inertVal ? "true" : "false");
      }
    }
    if (npRefEl) npRefEl.hidden = [npTodosSecEl, npSecPlansEl, npFilesSecEl, npTimersSecEl].every((el) => !el || el.hidden);
    scheduleNotebookScrollEdge();
  }
  function syncNotebookExpanded() {
    if (!notesPane) return;
    const drawer = isNotesDrawerMode(), exp = drawer || !!notesExpanded;
    notesPane.classList.toggle("is-expanded", exp);
    notesPane.setAttribute("data-expanded", exp ? "true" : "false");
    if (npHeadEl) {
      npHeadEl.title = drawer ? "" : tx("notes.headTitle", "点击空白处切换紧凑或展开");
      if (drawer) npHeadEl.removeAttribute?.("title");
    }
    if (npExpBtn) {
      if (drawer && document.activeElement === npExpBtn && typeof npExpBtn.blur === "function") npExpBtn.blur();
      npExpBtn.hidden = drawer;
      npExpBtn.tabIndex = drawer ? -1 : 0;
      npExpBtn.setAttribute("aria-hidden", drawer ? "true" : "false");
      if (!drawer) {
        const lbl = exp ? tx("notes.shrink", "收起") : tx("notes.expand", "展开");
        npExpBtn.innerHTML = exp ? NP_ICON_SHRINK : NP_ICON_EXPAND;
        npExpBtn.title = lbl;
        npExpBtn.setAttribute("aria-label", lbl);
        npExpBtn.setAttribute("aria-pressed", exp ? "true" : "false");
      }
    }
    for (const el of npSecTasksEl?.querySelectorAll?.(".np-fold-more") || []) {
      if ("inert" in el && el.inert !== !exp) el.inert = !exp;
      if (el.getAttribute?.("aria-hidden") !== (exp ? "false" : "true")) el.setAttribute?.("aria-hidden", exp ? "false" : "true");
    }
    syncSection1MorePills();
    renderNbTodos({ skipRefSync: true });
    syncNotebookRefSections();
  }
  function setNotesExpanded(next) {
    if (isNotesDrawerMode()) {
      syncNotebookExpanded();
      renderNotebookSaved();
      return;
    }
    const want = !!next;
    threadsExpanded = want;
    const changed = want !== notesExpanded;
    notesExpanded = want;
    if (changed) store.set("notesExpanded", want);
    if (!changed) {
      syncNotebookExpanded();
      renderNotebookSaved();
      return;
    }
    if (!want) {
      notesRefExpanded.clear();
    }
    runNotebookTransition(() => {
      if (activeThreadRoot) renderCalicoThreadsMenu(); // where its row goes
      syncNotebookExpanded();
      renderNotebookSaved();
    }, { isCollapse: !want, resetScrollTop: true });
  }
  function toggleNotebookRefFold(key) {
    if (key === "todos" || !NOTES_REF_KEYS.includes(key)) return;
    const bodyEl = $(`#np-body-${key}`);
    const willFold = !isNbSecFolded(key), k = nbSecKey(key);
    runNotebookTransition(() => {
      notesFolded.has(k) ? notesFolded.delete(k) : notesFolded.add(k);
      store.set("notesFold", [...notesFolded]);
      syncNotebookRefSections();
    }, { isCollapse: willFold, revealEl: !willFold ? bodyEl : null, revealCls: "is-np-reveal" });
  }
  function toggleNotebookRefExpand(key) {
    if (!NOTES_REF_KEYS.includes(key) || isNotebookExpanded()) return;
    const k = nbSecKey(key), willOpen = !notesRefExpanded.has(k);
    runNotebookTransition(() => {
      willOpen ? notesRefExpanded.add(k) : notesRefExpanded.delete(k);
      if (key === "todos") renderNbTodos({ skipRefSync: true });
      syncNotebookRefSections();
    }, {
      isCollapse: !willOpen,
      revealEl: key === "plans" ? (willOpen ? npPlansTreeEl : npPlansListEl) : key === "todos" ? npTodosListEl : null,
      revealCls: key === "plans" ? (willOpen ? "is-np-reveal" : "is-gm-swap") : "is-np-reveal",
    });
  }
  function renderNbTodos(opts = {}) {
    if (!npTodosSecEl || !npTodosListEl) return;
    const scope = notebookTopicScope();
    const list = (sup.todos || []).filter((t) => t?.id && (!scope || inTopicScope(scope, t.topic, t.id)) && !optimisticallyResolved(t) && !(typeof isPendingChatDelete === "function" && isPendingChatDelete(t.id)));
    const open = isNotebookExpanded() || notesRefExpanded.has("todos");
    const shown = open ? list : list.slice(0, NOTES_COMPACT_TODOS);
    const extra = Math.max(0, list.length - NOTES_COMPACT_TODOS);
    const prevExtra = _npRefExtras.todos, prevHidden = !!npTodosSecEl.hidden;
    _npRefTotals.todos = list.length;
    _npRefExtras.todos = extra;
    const sig = `${curLang()}|${dayBounds()}|${open ? 1 : 0}|${extra}|` + shown.map((t) => `${t.id}:${t.remind_at || ""}:${t.at || ""}:${t.summary || ""}`).join("|");
    if (sig !== _npTodosSig) {
      _npTodosSig = sig;
      const mark = esc(tx("calico.markHandled", "标为已处理"));
      npTodosListEl.innerHTML = shown.map((t) => {
        const cue = t.remind_at ? formatNotebookTimerClock(t.remind_at) : sepTime(t.at);
        return `<li class="np-todo"><button type="button" class="np-todo-ck" data-dismiss="${esc(t.id)}" title="${mark}" aria-label="${mark}"><svg class="np-ring" viewBox="0 0 12 12" aria-hidden="true"><circle class="np-ring-tr" cx="6" cy="6" r="4.75"/><path class="np-todo-tick" d="M3.8 6.1l1.5 1.5 2.9-3"/></svg></button><button type="button" class="np-plan-row" data-goto-pending="${esc(t.id)}" title="${esc(t.summary)}"><span class="np-plan-main"><span class="np-plan-title">${esc(t.summary)}</span><span class="np-plan-cue${t.remind_at ? " is-at" : ""}">${esc(cue)}</span></span></button></li>`;
      }).join("");
    }
    const nextHidden = !list.length && !npTodosListEl.childElementCount;
    if (npTodosSecEl.hidden !== nextHidden) npTodosSecEl.hidden = nextHidden;
    if (!opts.skipRefSync && (prevHidden !== nextHidden || prevExtra !== extra || !nextHidden)) {
      syncNotebookRefSections();
    }
  }
  // The click has already updated the queue. Keep only the departing row for its check and fold.
  // A rollback (or another list) replaces it immediately through renderNbTodos.
  function finishNotebookTodo(row, at, filled) {
    const last = npTodosSecEl.hidden;
    if (last) npTodosSecEl.hidden = npRefEl.hidden = false;
    row.inert = true;
    row.classList.add("is-handled");
    npTodosListEl.insertBefore(row, npTodosListEl.children[at] || null);
    const full = { height: row.offsetHeight + "px", opacity: 1, marginBottom: "0px" };
    const gone = { height: "0px", opacity: 0, marginBottom: "-2px" }; // list gap
    const timing = { delay: 145, duration: 195, easing: "cubic-bezier(.22,1,.36,1)", fill: "both" };
    if (filled) npTodosListEl.lastElementChild.animate([gone, full], { ...timing, fill: "backwards" });
    row.animate([full, gone], timing).onfinish = () => {
      if (!row.isConnected) return;
      row.remove();
      if (last) renderNbTodos();
      else scheduleNotebookScrollEdge();
    };
  }
  function pickCompactGoals(allPlans, limit = NOTES_COMPACT_PLANS) {
    const doing = [], ready = [], confirm = [], waiting = [];
    for (const p of allPlans) {
      if (!p) continue;
      if (p.status === "doing" || p.state === "doing") doing.push(p);
      else if (p.status !== "done") (p.state === "ready" ? ready : p.state === "confirm" ? confirm : waiting).push(p);
    }
    const active = [...doing, ...ready, ...confirm, ...waiting];
    return (active.length ? active : allPlans).slice(0, limit);
  }
  function planProgress(p) {
    if (!p) return 0;
    if (p.status === "done" || p.state === "done") return 1;
    if (typeof p.progress === "number" && Number.isFinite(p.progress)) return Math.max(0, Math.min(1, p.progress));
    const txt = `${p.title || ""} ${p.detail || ""} ${p.trigger_detail || ""}`;
    const pm = /(\d{1,3})\s*%/.exec(txt);
    if (pm) return Math.max(0.08, Math.min(0.95, Number(pm[1]) / 100));
    const rm = /(?:已完成|完成|已读|达成|进度|done|completed)\D{0,4}(\d{1,3})\s*\/\s*(\d{1,3})/i.exec(txt) || /(\d{1,3})\s*\/\s*(\d{1,3})\s*(?:项|条|个|本|次|步)/.exec(txt);
    if (rm && Number(rm[2]) > 0 && Number(rm[1]) <= Number(rm[2])) return Math.max(0.08, Math.min(0.95, Number(rm[1]) / Number(rm[2])));
    return (p.status === "doing" || p.state === "doing") ? 0.55 : p.state === "ready" ? 0.3 : 0;
  }
  function planRingSVG(p) {
    if (p && (p.status === "done" || p.state === "done")) {
      return '<svg class="np-ring" viewBox="0 0 12 12" aria-hidden="true"><circle cx="6" cy="6" r="5.25" fill="var(--fg-3)" stroke="none"/><path d="M3.8 6.1l1.5 1.5 2.9-3" stroke="var(--bg)" stroke-width="1.4" fill="none" stroke-linecap="round" stroke-linejoin="round"/></svg>';
    }
    const r = 4.75, c = 2 * Math.PI * r;
    return `<svg class="np-ring" viewBox="0 0 12 12" aria-hidden="true"><circle class="np-ring-tr" cx="6" cy="6" r="${r}"/><circle class="np-ring-fl" cx="6" cy="6" r="${r}" stroke-dasharray="${(c * planProgress(p)).toFixed(2)} ${c.toFixed(2)}"/></svg>`;
  }
  function planCueText(p) {
    if (!p) return "";
    if (p.trigger) return String(p.trigger);
    return p.status === "doing" ? tx("notes.planDoing", "推进中") : p.status === "done" ? tx("notes.planDone", "已完成") : p.state === "ready" ? tx("notes.planReady", "条件已就绪") : p.state === "confirm" ? tx("notes.planConfirm", "待确认") : "";
  }
  function setThreadsExpanded(next) { setNotesExpanded(next); }
  function notebookFileRowHTML(f) {
    const link = f.kind === "link", ext = String(f.ext || "").toLowerCase(), title = f.title || f.name || "";
    const sub = [(!nbScoped && cleanNotebookTitle(f.topic || "")) || (title !== f.name ? f.name : ""), formatCalendarTimeCompact(f.at)].filter(Boolean).join(" · ");
    const inner = `<div class="np-file-main"><svg class="np-file-ico" viewBox="0 0 24 24" aria-hidden="true">${link ? '<path d="M7 17L17 7M9 7h8v8"/>' : '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>'}</svg><span class="np-file-title">${esc(title)}</span><span class="np-file-ext${ext === "html" || ext === "htm" ? " is-html" : ""}">${esc(ext.toUpperCase())}</span></div>${sub ? `<div class="np-fold" style="--stagger: 25ms"><div class="np-fold-inner"><div class="np-file-sub">${esc(sub)}</div></div></div>` : ""}`;
    return link
      ? `<li><a class="np-file" href="${esc(parseSafeExternalUrl(f.url)?.href || "")}" target="_blank" rel="noopener noreferrer" title="${esc(`${title}\n${f.url}`)}">${inner}</a></li>`
      : `<li><button type="button" class="np-file" data-np-file="${esc(f.path)}" title="${esc(f.path)}">${inner}</button></li>`;
  }
  function notebookTimerRowHTML(tm) {
    const freq = formatNotebookTimerFreq(tm.spec), tip = tx("notes.timerOpenTitle", "查看定时详情：{text}", { text: tm.text || "" });
    return `<li><button type="button" class="np-timer np-timer-btn" data-np-timer="${esc(tm.id || "")}" data-np-timer-spec="${esc(tm.spec || "")}" data-np-timer-text="${esc(tm.text || "")}" data-np-timer-next="${esc(tm.next_run || "")}" title="${esc(tip)}"><span class="np-timer-at">${esc(formatNotebookTimerClock(tm.next_run))}</span><span class="np-timer-txt">${esc(tm.text)}</span>${freq ? `<span class="np-timer-freq">${esc(freq)}</span>` : "<span></span>"}</button></li>`;
  }
  function renderNotebook(opts = {}) {
    clearNotesIdlePreRender();
    if (!notesPane) return;
    if (notesOpen) loadTopicArtifacts();
    const coldLoading = isNotebookColdLoading();
    const data = notebookData || { date: "", tasks: [], plans: [], okr: null, artifacts: [], timers: [] };
    const lang = curLang();
    const loadTag = coldLoading ? "L" : "R";
    const dateSig = `${lang}|${loadTag}|${data.date || ""}`;
    const tasksSig = `${loadTag}|${notebookTasksFingerprint(data)}`;
    const scope = notebookTopicScope(), scopeSig = scope ? "T" + scope.key : "";
    let allPlans = Array.isArray(data.plans) ? data.plans : [];
    let allFiles = Array.isArray(data.artifacts) ? data.artifacts : [];
    let allTimers = Array.isArray(data.timers) ? data.timers : [];
    if (scope) {
      allFiles = topicArtifacts(allFiles, scope);
      allTimers = allTimers.filter((tm) => inTopicScope(scope, tm.topic, tm.root_id) || (!tm.topic && scope.workers.has(tm.target)));
    }
    const plansSig = `${lang}|${loadTag}|${scopeSig}|${notebookPlansFingerprint(data)}`;
    const filesSig = `${lang}|${loadTag}|${scopeSig}|${notebookArtifactsFingerprint({ artifacts: allFiles })}`;
    const timersSig = `${lang}|${loadTag}|${scopeSig}|${notebookTimersFingerprint({ timers: allTimers })}`;
    nbScoped = !!scope;
    const renderKey = `${dateSig}\x1f${tasksSig}\x1f${plansSig}\x1f${filesSig}\x1f${timersSig}`;
    const forceAll = !_lastNotebookRenderKey;
    const tasksChanged = !opts.skipTasks && (forceAll || tasksSig !== _lastNbTasksKey || !!opts.forceTasksRender);
    if (!forceAll && renderKey === _lastNotebookRenderKey && !opts.forceTasksRender) {
      notesPane.classList.toggle("is-np-loading", coldLoading);
      if (npRefEl) npRefEl.setAttribute("aria-busy", coldLoading ? "true" : "false");
      if (!coldLoading) clearNotebookColdHydrating(true);
      if (!opts.skipSyncExpanded) syncNotebookExpanded();
      return;
    }

    const prevColdLoading = _lastNbColdLoading;
    const dateChanged = forceAll || dateSig !== _lastNbDateSig;
    const plansChanged = forceAll || plansSig !== _lastNbPlansSig;
    const filesChanged = forceAll || filesSig !== _lastNbFilesSig;
    const timersChanged = forceAll || timersSig !== _lastNbTimersSig;

    _lastNotebookRenderKey = renderKey;
    _lastNbColdLoading = coldLoading;
    _lastNbDateSig = dateSig;
    if (!opts.skipTasks) _lastNbTasksKey = tasksSig;
    _lastNbPlansSig = plansSig;
    _lastNbFilesSig = filesSig;
    _lastNbTimersSig = timersSig;

    const okr = data.okr && typeof data.okr === "object" ? data.okr : null;

    const slideSettled = !notesPane._slideSettleAt || performance.now() >= notesPane._slideSettleAt - 16;
    const wantSmooth = !!opts.smooth && !opts.noMorph && !forceAll && notesOpen
      && !notesPane.classList.contains("is-hidden") && slideSettled && gmLive();
    const isColdReveal = prevColdLoading && !coldLoading;
    const wantColdReveal = wantSmooth && isColdReveal;
    const changedEls = [];
    const skelRowHTML = (wPct) => `<li class="np-skel-row" aria-hidden="true"><span class="np-skel-bar" style="--skel-w:${wPct}%"></span></li>`;

    const drawNbRows = (key, sec, rows, rowHTML, { limit, empty, skelW, titleKey, title }) => {
      if (!sec) return;
      const listEl = $(`#np-${key}-list`), titleEl = $(`#np-${key}-title`), extra = rows.slice(limit);
      _npRefTotals[key] = rows.length;
      _npRefExtras[key] = extra.length;
      sec.hidden = !!scope && !rows.length;
      titleEl.dataset.i18n = titleKey;
      titleEl.textContent = tx(titleKey, title);
      $(`#np-${key}-count`).textContent = rows.length || "";
      listEl.innerHTML = coldLoading ? skelRowHTML(skelW)
        : !rows.length ? `<li class="np-empty">${esc(empty)}</li>`
        : rows.slice(0, limit).map(rowHTML).join("") + (extra.length ? `<li class="np-fold np-fold-more" style="--stagger: 45ms"><div class="np-fold-inner"><ul class="np-list">${extra.map(rowHTML).join("")}</ul></div></li>` : "");
      if (wantColdReveal && !coldLoading && !isNbSecFolded(key)) changedEls.push(listEl);
    };

    const applyDom = () => {
      notesPane.classList.toggle("is-np-loading", coldLoading);
      if (npRefEl) npRefEl.setAttribute("aria-busy", coldLoading ? "true" : "false");
      if (dateChanged && npDateEl) {
        npDateEl.textContent = coldLoading && !data.date ? "" : formatNotebookDate(data.date);
      }
      if (tasksChanged && thPopList && typeof renderCalicoThreadsMenu === "function") {
        const prevThHtml = wantColdReveal ? thPopList.innerHTML : "";
        renderCalicoThreadsMenu();
        if (wantColdReveal && !coldLoading && sidePaneActiveMode === "threads" && thPopList.innerHTML !== prevThHtml) {
          changedEls.push(thPopList);
        }
      }

      if (plansChanged) {
        const wasPlansHidden = !!npSecPlansEl?.hidden;
        if (coldLoading) {
          if (npSecPlansEl) npSecPlansEl.hidden = true;
          _npPlansMoreDoneOnly = false;
          _npRefExtras.plans = 0;
          _npHasExtraPlans = false;
          if (npPlansCountEl) npPlansCountEl.textContent = "";
          if (npPlansListEl) npPlansListEl.innerHTML = "";
          if (npPlansGroupsEl) npPlansGroupsEl.innerHTML = "";
          if (npPlansFootEl) { npPlansFootEl.innerHTML = ""; npPlansFootEl.hidden = true; }
        } else {
          const rawObjs = Array.isArray(okr?.objectives) ? okr.objectives.filter((o) => o && Array.isArray(o.items) && o.items.length > 0) : [];
          let planGroups = rawObjs.length ? rawObjs : (allPlans.length ? [{ id: "obj-all", title: "", line: 0, items: allPlans }] : []);
          if (scope?.key.length > 1) { // the goals that name the topic come first
            const rank = (p) => (p && [p.objective, p.title, p.detail].some((v) => normalizeTopicKey(v || "").includes(scope.key)) ? 0 : 1);
            const byRank = (list) => [...list].sort((a, b) => rank(a) - rank(b));
            allPlans = byRank(allPlans);
            planGroups = planGroups.map((g) => ({ ...g, items: byRank(g.items) })).sort((a, b) => Math.min(rank(a), rank(a.items[0])) - Math.min(rank(b), rank(b.items[0])));
          }
          const hasGoals = allPlans.length > 0;
          if (npSecPlansEl) npSecPlansEl.hidden = !hasGoals;
          const topPlans = hasGoals ? pickCompactGoals(allPlans, NOTES_COMPACT_PLANS) : [];
          _npRefTotals.plans = allPlans.length;
          const activePlansCnt = hasGoals ? allPlans.filter((p) => p && p.status !== "done" && p.state !== "done").length : 0;
          const donePlansCnt = hasGoals ? Math.max(0, allPlans.length - activePlansCnt) : 0;
          const extraActivePlans = activePlansCnt > 0 ? Math.max(0, activePlansCnt - topPlans.length) : 0;
          _npPlansMoreDoneOnly = hasGoals && activePlansCnt > 0 && extraActivePlans === 0 && donePlansCnt > 0;
          _npRefExtras.plans = !hasGoals ? 0 : (activePlansCnt > 0 ? (extraActivePlans || donePlansCnt) : Math.max(0, allPlans.length - topPlans.length));
          _npHasExtraPlans = _npRefExtras.plans > 0;
          const okrFilePath = okr?.file_path || "", okrDoneFilePath = okr?.done_file_path || "";
          if (npPlansCountEl) {
            const cnt = activePlansCnt || allPlans.length;
            npPlansCountEl.textContent = hasGoals && cnt > 0 ? String(cnt) : "";
          }
          const planRowHTML = (p) => {
            const st = p.state || (p.status === "done" ? "done" : p.status === "doing" ? "doing" : "waiting");
            const rowCls = st === "ready" ? " is-ready" : st === "confirm" ? " is-confirm" : st === "done" ? " is-done" : st === "doing" ? " is-doing" : "";
            const cue = planCueText(p);
            const planTitle = stripNotebookInternalPrefix(p.title) || String(p.title || "");
            const planObj = stripNotebookInternalPrefix(p.objective) || String(p.objective || "");
            const fp = p.file_path || okrFilePath, lineNum = Number(p.line) > 0 ? String(Number(p.line)) : "";
            const aria = [planTitle, cue].filter(Boolean).join(" · "), tip = [planObj, planTitle, p.trigger_detail || p.detail || cue].filter(Boolean).join(" · ");
            return `<li><button type="button" class="np-plan-row${rowCls}" data-np-plan="${esc(p.id || "")}" data-np-file-path="${esc(fp)}" data-np-anchor-kind="item" data-np-anchor-title="${esc(p.title || "")}" data-np-anchor-obj="${esc(p.objective || "")}" data-np-anchor-line="${esc(lineNum)}" aria-label="${esc(aria)}" title="${esc(tip)}"><div class="np-plan-main">${planRingSVG(p)}<span class="np-plan-title">${esc(planTitle)}</span>${cue ? `<span class="np-plan-cue">${esc(cue)}</span>` : "<span></span>"}</div></button></li>`;
          };
          if (npPlansListEl) npPlansListEl.innerHTML = topPlans.length ? topPlans.map(planRowHTML).join("") : `<li class="np-empty">${esc(tx("notes.emptyPlans", "暂无目标"))}</li>`;
          if (npPlansGroupsEl) {
            npPlansGroupsEl.innerHTML = planGroups.map((g) => {
              const objLine = Number(g.line) > 0 ? String(Number(g.line)) : "", objFp = okrFilePath || g.items?.[0]?.file_path || "";
              const objTitle = stripNotebookInternalPrefix(g.title) || String(g.title || "");
              const cntSpan = `<span class="np-okr-obj-cnt">${g.items.filter((it) => it && (it.status === "done" || it.state === "done")).length}/${g.items.length}</span>`;
              const headHtml = objTitle
                ? (objFp
                  ? `<h4 class="np-okr-obj"><button type="button" class="np-okr-obj-btn" data-np-okr-obj="${esc(g.id || "")}" data-np-file-path="${esc(objFp)}" data-np-anchor-kind="heading" data-np-anchor-title="${esc(g.title)}" data-np-anchor-line="${esc(objLine)}" title="${esc(objTitle)}"><span class="np-okr-obj-txt">${esc(objTitle)}</span>${cntSpan}</button></h4>`
                  : `<h4 class="np-okr-obj" title="${esc(objTitle)}"><span class="np-okr-obj-txt">${esc(objTitle)}</span>${cntSpan}</h4>`)
                : "";
              return `<div class="np-okr-group">${headHtml}<ul class="np-list" role="list">${g.items.map(planRowHTML).join("")}</ul></div>`;
            }).join("");
          }
          if (npPlansFootEl) {
            if (okr?.exists && okrFilePath) {
              const parts = [`<button type="button" class="np-plan-src-link" data-np-okr-open data-np-file-path="${esc(okrFilePath)}" title="${esc(okrFilePath)}">${esc(tx("notes.plansFile", "okr.md"))}</button>`];
              if (okr.done_exists && okrDoneFilePath) parts.push(`<span class="np-plan-foot-sep" aria-hidden="true">·</span><button type="button" class="np-plan-src-link" data-np-okr-open data-np-file-path="${esc(okrDoneFilePath)}" title="${esc(okrDoneFilePath)}">${esc(tx("notes.plansArchive", "已归档"))} okr-done.md</button>`);
              npPlansFootEl.innerHTML = parts.join(""); npPlansFootEl.hidden = false;
            } else { npPlansFootEl.innerHTML = ""; npPlansFootEl.hidden = true; }
          }
          if (wantColdReveal && hasGoals && npSecPlansEl && !notesFolded.has("plans")) {
            if (wasPlansHidden) changedEls.push(npSecPlansEl);
            else {
              const showTree = isNotebookExpanded() || notesRefExpanded.has("plans");
              changedEls.push(showTree ? npPlansGroupsEl : npPlansListEl);
            }
          }
        }
      }

      if (filesChanged) drawNbRows("files", npFilesSecEl, allFiles, notebookFileRowHTML, {
        limit: scope ? NOTES_COMPACT_TOPIC_FILES : NOTES_COMPACT_FILES, empty: tx("notes.emptyFiles", "暂无近期产物"), skelW: 66,
        titleKey: scope ? "notes.topicFiles" : "notes.todayFiles", title: scope ? "本话题产物" : "近期产物",
      });
      if (timersChanged) drawNbRows("timers", npTimersSecEl, allTimers, notebookTimerRowHTML, {
        limit: scope ? NOTES_COMPACT_TOPIC_TIMERS : NOTES_COMPACT_TIMERS, empty: tx("notes.emptyTimers", "暂无待跑定时"), skelW: 54,
        titleKey: scope ? "notes.topicTimers" : "notes.nextTimer", title: scope ? "本话题定时" : "下一条定时",
      });

      if (!opts.skipSyncExpanded) syncNotebookExpanded();
      else syncNotebookRefSections();
    };

    const doneSilent = (wantSmooth && !isColdReveal) ? gmNotes() : null;
    _inNotebookColdReveal = isColdReveal;
    _inNotebookSilentUpdate = !!doneSilent;
    try { applyDom(); } finally {
      _inNotebookColdReveal = false;
      _inNotebookSilentUpdate = false;
    }
    if (doneSilent) doneSilent();
    if (!coldLoading) clearNotebookColdHydrating(true);
    if (wantColdReveal) for (const el of changedEls) if (el && !el.hidden) gmIn(el, "is-np-reveal");
  }

  let _noNotesAnimRAF = 0, _notesClosingTimer = 0, _notesCloseOnEnd = null;
  let _notesSlotTimer = 0, _notesSlotOnEnd = null, _notesSlotPhase = "";
  const NOTES_SLOT_CLASSES = ["is-slot-exit-right", "is-slot-exit-left", "is-slot-enter-left", "is-slot-enter-right", "is-slot-delayed"];
  function clearNotesSlotMotion() {
    if (_notesSlotTimer) { clearTimeout(_notesSlotTimer); _notesSlotTimer = 0; }
    if (_notesSlotOnEnd && notesPane) {
      notesPane.removeEventListener?.("animationend", _notesSlotOnEnd);
      notesPane.removeEventListener?.("animationcancel", _notesSlotOnEnd);
      _notesSlotOnEnd = null;
    }
    _notesSlotPhase = "";
    if (notesPane) {
      notesPane.classList?.remove(...NOTES_SLOT_CLASSES);
      notesPane.style?.removeProperty?.("--np-exit-dx");
    }
  }
  function computeLeftNotesExitDx(sideShiftDx = 0) {
    const prevDrawerW = isDesktopDrawerViewport() ? (_lastDrawerW || drawerDefaultW(SIDE_RAIL_W)) : 0;
    const prevStageW = Math.max(320, innerWidth - SIDE_RAIL_W - prevDrawerW);
    const prevLeft = computeLeftNotesGutter(prevStageW, currentColW());
    return sideShiftDx + (prevLeft - 16);
  }
  function playNotesSlotMotion(kind, opts = {}) {
    if (!notesPane) return;
    const prevPhase = _notesSlotPhase;
    clearNotesSlotMotion();
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (reduced || !isWideNotesViewport()) return;
    const startEnter = (targetSide, delayed = false) => {
      if (!notesPane || notesPane.classList.contains("is-hidden")) { clearNotesSlotMotion(); return; }
      const enterCls = targetSide === "left" ? "is-slot-enter-left" : "is-slot-enter-right";
      const animName = targetSide === "left" ? "np-slot-enter-left" : "np-slot-enter-right";
      _notesSlotPhase = targetSide === "left" ? "enter-left" : "enter-right";
      notesPane.classList.add(enterCls);
      if (delayed) notesPane.classList.add("is-slot-delayed");
      const done = (ev) => {
        if (ev && ev.target !== notesPane) return;
        if (ev && ev.animationName && ev.animationName !== animName) return;
        clearNotesSlotMotion();
      };
      _notesSlotOnEnd = done;
      notesPane.addEventListener?.("animationend", done);
      notesPane.addEventListener?.("animationcancel", done);
      _notesSlotTimer = setTimeout(done, delayed ? 390 : 300);
    };
    if (kind === "enter-left" || kind === "enter-right") {
      startEnter(kind === "enter-left" ? "left" : "right", !!opts.delayed);
      return;
    }
    if (kind === "to-right" && prevPhase === "exit-right") { startEnter("right", false); return; }
    if (kind === "to-left" && prevPhase === "exit-left") { startEnter("left", false); return; }
    const exitLeft = kind === "to-right" || kind === "hide-left";
    const exitCls = exitLeft ? "is-slot-exit-left" : "is-slot-exit-right";
    const exitAnim = exitLeft ? "np-slot-exit-left" : "np-slot-exit-right";
    _notesSlotPhase = exitLeft ? "exit-left" : "exit-right";
    if (exitLeft && typeof opts.exitDx === "number" && Math.abs(opts.exitDx) >= 0.5) {
      notesPane.style?.setProperty?.("--np-exit-dx", Math.round(opts.exitDx) + "px");
    }
    notesPane.classList.add(exitCls);
    const finishExit = (ev) => {
      if (ev && ev.target !== notesPane) return;
      if (ev && ev.animationName && ev.animationName !== exitAnim) return;
      clearNotesSlotMotion();
      if (kind === "to-left") startEnter("left", false);
      else if (kind === "to-right") startEnter("right", false);
    };
    _notesSlotOnEnd = finishExit;
    notesPane.addEventListener?.("animationend", finishExit);
    notesPane.addEventListener?.("animationcancel", finishExit);
    _notesSlotTimer = setTimeout(finishExit, 115);
  }
  function clearNotesPendingTimers() {
    clearTimeout(_notesReturnAnimTimer); _notesReturnAnimTimer = 0;
    clearTimeout(_notesDeferredRenderTimer); _notesDeferredRenderTimer = 0;
  }
  function clearNotesDismissMotion(col = $("#v-calico")) {
    if (_notesClosingTimer) { clearTimeout(_notesClosingTimer); _notesClosingTimer = 0; }
    if (_notesCloseOnEnd && notesPane) {
      notesPane.removeEventListener?.("transitionend", _notesCloseOnEnd);
      notesPane.removeEventListener?.("transitioncancel", _notesCloseOnEnd);
      _notesCloseOnEnd = null;
    }
    col?.classList?.remove("is-notes-closing");
    if (notesPane) {
      notesPane.classList?.remove("is-drag-dismissing");
      clearSheetDismissMotion(notesPane);
    }
    if (notesScrim) {
      notesScrim.classList?.remove("is-drag-dismissing");
      clearSheetDismissMotion(notesScrim);
    }
  }
  function syncNotebookVisibility(opts = {}) {
    const col = $("#v-calico");
    if (!col || !notesPane) return;
    const immediate = !!opts.immediate, appEl = $("#app");
    const wideNotes = isWideNotesViewport(), drawerMode = !wideNotes;
    const hasRightDrawer = drawerMode ? isAnyRightDrawerOpen() : isRightDrawerDocked();
    const blockedByDrawer = hasRightDrawer && !wideNotes;
    const blockedByPopover = hasTopRightOverlay();
    if (view !== "calico" && wideNotes) {
      stopNotebookTransition();
      sidePaneOverlay = ""; notesOpen = false;
      document.body?.classList?.toggle("calico-has-notes", false);
      if (sidebarAutoCollapsedByNotes && !isOverlaySidebarViewport()) {
        sidebarAutoCollapsedByNotes = false;
        if (sideCollapsed) setSideCollapsed(false, { skipPersist: true, immediate: true, fromNotebook: true });
      }
      return;
    }
    const prevMode = notesPane.getAttribute("data-side-mode") || sidePaneActiveMode;
    const drawerChanged = _lastNotesDrawerMode !== null && _lastNotesDrawerMode !== drawerMode;
    const wasHidden = notesPane.classList.contains("is-hidden"), hadNotes = col.classList.contains("has-notes");
    const wasNotesLeft = col.classList.contains("notes-left");
    let wantOpen = false, keepSlot = false;
    if (view === "calico" && !blockedByDrawer) {
      if (wideNotes) {
        sidePaneOverlay = "";
        const allowDrawerNotes = !hasRightDrawer || sideCollapsed || drawerLeftSlot !== "sidebar";
        keepSlot = sidePanePref !== "none" && allowDrawerNotes && (!opts.fromDrawer || !hasRightDrawer || notesOpen || hadNotes);
        wantOpen = keepSlot && !blockedByPopover;
        if (sidePanePref !== "none") sidePaneActiveMode = normalizeNotesTab(sidePanePref);
      } else {
        if (blockedByPopover) sidePaneOverlay = "";
        wantOpen = keepSlot = !!sidePaneOverlay;
        if (sidePaneOverlay) sidePaneActiveMode = normalizeNotesTab(sidePaneOverlay);
      }
    } else sidePaneOverlay = "";
    const notesLeft = view === "calico" && wideNotes && hasRightDrawer && keepSlot;
    const wantLeftNotes = notesLeft && keepSlot;
    const autoCollapseSide = wantLeftNotes && !sideCollapsed && !opts.fromSidebar && !isOverlaySidebarViewport();
    const autoRestoreSide = !wantLeftNotes && sidebarAutoCollapsedByNotes && !opts.fromSidebar && !isOverlaySidebarViewport();
    const stateUnchanged = (wasHidden === !wantOpen) && (hadNotes === keepSlot) && (wasNotesLeft === notesLeft), modeChanged = prevMode !== sidePaneActiveMode;
    if (stateUnchanged && !modeChanged && !drawerChanged && !wantOpen && !opts.force && !autoRestoreSide) {
      if (_lastNotesDrawerMode === null) _lastNotesDrawerMode = drawerMode;
      notesOpen = false;
      return;
    }
    const notesClassChanging = view === "calico" && !opts.skipScrollAnchor && !(opts.fromDrawer && opts.deferShift) && (wasNotesLeft !== notesLeft || autoCollapseSide || autoRestoreSide);
    if (notesClassChanging && !opts.fromDrawer && !opts.fromSidebar && calicoLayoutLock) cancelCalicoLayoutLock();
    const notesSc = notesClassChanging && !calicoInitialAnchor && !activeJump ? viewScroller("calico") : null;
    const notesScrollSnap = notesSc && notesSc.clientHeight > 0
      ? (((opts.fromDrawer || opts.fromSidebar) && calicoLayoutLock?.snap) || captureCalicoPos(notesSc, { pinScreen: true }))
      : null;
    if (autoCollapseSide) {
      sidebarAutoCollapsedByNotes = true;
      setSideCollapsed(true, { skipPersist: true, immediate: !!opts.fromDrawer || immediate, fromNotebook: true, fromDrawer: !!opts.fromDrawer, deferShift: !!opts.deferShift, leftNotesDock: true });
    }
    if (autoRestoreSide) {
      sidebarAutoCollapsedByNotes = false;
      if ((opts.fromDrawer || opts.deferShift || immediate) && sideCollapsed) {
        setSideCollapsed(false, { skipPersist: true, immediate: true, fromNotebook: true, fromDrawer: !!opts.fromDrawer, deferShift: !!opts.deferShift });
      }
    }
    _lastNotesDrawerMode = drawerMode;
    if (!wantOpen) {
      if (typeof cancelNotesTopicRename === "function") cancelNotesTopicRename({ skipRender: true });
      if (typeof hideTopicMergeBar === "function") hideTopicMergeBar("notes");
    }
    const hideImmediate = immediate || (autoRestoreSide && !wantOpen);
    if (!wantOpen || hideImmediate || drawerChanged) stopNotebookTransition();
    const suppressAnim = hideImmediate && (!stateUnchanged || drawerChanged);
    if (suppressAnim) {
      col.classList.add("no-notes-anim");
      if (_noNotesAnimRAF && typeof cancelAnimationFrame === "function") { cancelAnimationFrame(_noNotesAnimRAF); _noNotesAnimRAF = 0; }
    }
    if (drawerChanged) {
      clearNotesPendingTimers();
      clearNotesDismissMotion(col);
      notesPane._pendingDismissMotion = null;
      notesPane.classList.remove("is-handoff-in", "is-return-in", "is-dragging", "is-sheet-spring");
      if (notesPane.style) notesPane.style.transform = "";
      if (notesScrim?.style) notesScrim.style.opacity = "";
      if (npBodyEl && !drawerMode && !notesExpanded) npBodyEl.scrollTop = 0;
    }
    const mode = normalizeNotesTab(sidePaneActiveMode);
    sidePaneActiveMode = mode;
    const sideChanged = autoCollapseSide || autoRestoreSide;
    const preSideW = (!sideChanged && typeof opts.sideW === "number" && opts.sideW >= 0)
      ? opts.sideW
      : (view === "calico" && !blockedByDrawer && keepSlot && wideNotes
          ? ((immediate || sideChanged) ? resolvedPostSideW(opts.sideW) : currentSideW())
          : -1);
    const dragMotion = notesPane._pendingDismissMotion || null;
    notesPane._pendingDismissMotion = null;
    const reducedMotion = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const slotSideSwapped = wideNotes && !drawerChanged && !wasHidden && wantOpen && (wasNotesLeft !== notesLeft);
    const leftHidingBySidebar = wideNotes && !drawerChanged && wasNotesLeft && !wasHidden && !wantOpen && !!opts.fromSidebar;
    const leftEnteringWithSideCollapse = wideNotes && !drawerChanged && wasHidden && wantOpen && notesLeft && (!!opts.fromSideCollapseRecall || (autoCollapseSide && !opts.fromDrawer));
    if (immediate || reducedMotion || drawerChanged || !wideNotes) clearNotesSlotMotion();
    notesOpen = wantOpen;
    if (wasNotesLeft !== notesLeft) col.classList.toggle("notes-left", notesLeft);
    if (hadNotes !== keepSlot) col.classList.toggle("has-notes", keepSlot);
    const shiftMode = view === "calico" && !hasRightDrawer && keepSlot ? "notes" : "none";
    if (opts.deferShift) {
      _calicoShiftMode = shiftMode;
      _calicoShiftTarget = shiftMode === "notes" && wideNotes ? computeCalicoShiftPx(280, preSideW) : 0;
    } else syncCalicoLeftShift(shiftMode, { immediate: immediate || view !== "calico" || hasRightDrawer, sideW: preSideW });
    if (notesScrollSnap) {
      applyCalicoPos(notesSc, notesScrollSnap);
      syncCalicoResizeBaseline();
    }
    if (keepSlot || wideNotes || immediate || reducedMotion) {
      clearNotesDismissMotion(col);
    } else if ((hadNotes || !wasHidden) && !keepSlot && !wideNotes) {
      clearNotesDismissMotion(col);
      col.classList.add("is-notes-closing");
      if (dragMotion) {
        notesPane.classList.add("is-drag-dismissing");
        if (notesScrim) notesScrim.classList.add("is-drag-dismissing");
        applySheetDismissMotion(notesPane, notesScrim, dragMotion);
      }
      const closeMs = dragMotion ? dragMotion.durationMs : (innerWidth <= 760 ? 200 : 195);
      const settleClose = (ev) => {
        if (ev && ev.target !== notesPane) return;
        if (ev && ev.propertyName && ev.propertyName !== "transform") return;
        clearNotesDismissMotion(col);
        clearSheetWillChange(notesPane);
        if (notesScrim) clearSheetWillChange(notesScrim);
      };
      _notesCloseOnEnd = settleClose;
      notesPane.addEventListener?.("transitionend", settleClose);
      _notesClosingTimer = setTimeout(settleClose, closeMs + 60);
    }
    const wantBodyNotes = keepSlot && wideNotes;
    if (document.body?.classList?.contains("calico-has-notes") !== wantBodyNotes) {
      document.body?.classList?.toggle("calico-has-notes", wantBodyNotes);
      if (toastHost?.children?.length > 0) syncToastTopOffset(toastHost);
    }
    if (wasHidden !== !wantOpen) {
      const openSettleMs = opts.fromDrawerClose ? 430 : (wideNotes ? 380 : 370);
      notesPane._slideSettleAt = (!immediate && wantOpen) ? performance.now() + openSettleMs : 0;
      if (innerWidth <= 760 || (!wantOpen && !wideNotes)) {
        if (immediate || reducedMotion) { clearSheetWillChange(notesPane); if (notesScrim) clearSheetWillChange(notesScrim); }
        else {
          const wcMs = !wantOpen ? ((dragMotion ? dragMotion.durationMs : (innerWidth <= 760 ? 200 : 195)) + 60) : 300;
          promoteSheetWillChange(notesPane, "transform", wcMs);
          if (notesScrim) promoteSheetWillChange(notesScrim, "opacity", wcMs);
        }
      }
      notesPane.classList.toggle("is-handoff-in", !!(wantOpen && opts.fromDrawerClose && !immediate));
      notesPane.classList.toggle("is-hidden", !wantOpen);
      if (!wantOpen) { clearNotesPendingTimers(); clearNotebookColdHydrating(false); notesPane.classList.remove("is-return-in"); }
    } else if (!wantOpen) {
      notesPane._slideSettleAt = 0; clearNotesPendingTimers(); clearNotebookColdHydrating(false); notesPane.classList.remove("is-handoff-in", "is-return-in");
    }
    if (!immediate && !reducedMotion && !suppressAnim) {
      if (slotSideSwapped) {
        notesPane.classList.remove("is-handoff-in", "is-return-in");
        notesPane._slideSettleAt = performance.now() + 380;
        playNotesSlotMotion(notesLeft ? "to-left" : "to-right", { exitDx: !notesLeft ? computeLeftNotesExitDx(autoRestoreSide ? (SIDE_RAIL_W - expandedSideW()) : 0) : 0 });
      } else if (leftHidingBySidebar) {
        playNotesSlotMotion("hide-left", { exitDx: computeLeftNotesExitDx(typeof opts.sideExitDx === "number" ? opts.sideExitDx : (SIDE_RAIL_W - expandedSideW())) });
      } else if (leftEnteringWithSideCollapse) {
        notesPane.classList.remove("is-handoff-in");
        notesPane._slideSettleAt = performance.now() + 380;
        playNotesSlotMotion("enter-left", { delayed: true });
      } else if (wasHidden !== !wantOpen) {
        clearNotesSlotMotion();
      }
    }
    notesPane.setAttribute("data-side-mode", mode);
    notesPane.setAttribute("aria-label", mode === "pins" ? tx("notes.titlePins", "小本本 · 书签") : mode === "links" ? tx("notes.titleLinks", "小本本 · 链接") : tx("notes.titleThreads", "小本本 · 话题"));
    if (!wantOpen) {
      const ae = document.activeElement;
      if (ae && notesPane.contains?.(ae) && typeof ae.blur === "function") ae.blur();
    }
    notesPane.setAttribute("aria-hidden", wantOpen ? "false" : "true");
    if ("inert" in notesPane) notesPane.inert = !wantOpen;
    if (drawerMode && wantOpen) {
      notesPane.setAttribute("role", "dialog");
      notesPane.setAttribute("aria-modal", "true");
    } else {
      notesPane.removeAttribute?.("role");
      notesPane.removeAttribute?.("aria-modal");
    }
    const tabMap = { threads: ["np-tab-threads", npTabThreadsBtn, npPanelThreadsEl], pins: ["np-tab-pins", npTabPinsBtn, npPanelPinsEl], links: ["np-tab-links", npTabLinksBtn, npPanelLinksEl] };
    npSecTasksEl?.setAttribute("aria-labelledby", tabMap[mode][0]);
    for (const k of NOTES_TABS) {
      const [, btn, panel] = tabMap[k];
      const on = k === mode;
      if (btn) { btn.classList.toggle("on", on); btn.setAttribute("aria-selected", on ? "true" : "false"); btn.tabIndex = on ? 0 : -1; }
      if (panel) panel.hidden = !on;
    }
    const swapDone = opts.animateModeSwap && !opts.skipSwapFlip && modeChanged && !wasHidden && !immediate && wantOpen && gmNotes();
    if (notesBtn) {
      notesBtn.classList.toggle("on", wantOpen);
      notesBtn.classList.toggle("is-card-open", wantOpen);
      notesBtn.setAttribute("aria-pressed", wantOpen ? "true" : "false");
      notesBtn.setAttribute("aria-hidden", wantOpen ? "true" : "false");
      notesBtn.tabIndex = wantOpen ? -1 : 0;
      if (wantOpen && document.activeElement === notesBtn && typeof notesBtn.blur === "function") notesBtn.blur();
    }
    if (wantOpen) {
      if (immediate && wideNotes && isNotebookColdLoading()) {
        notesPane.classList.add("is-np-cold-hydrating");
        if (_nbColdHydrateTimer) clearTimeout(_nbColdHydrateTimer);
        _nbColdHydrateTimer = setTimeout(() => clearNotebookColdHydrating(true), 450);
      } else if (!immediate) {
        clearNotebookColdHydrating(false);
      }
      if (wideNotes && !col.hidden && !col.classList.contains("is-parked") && (_lastCalicoTopH <= 0 || drawerChanged)) scheduleCalicoLayoutBatch({ topHeight: true });
      renderNotebook({ noMorph: true, skipSyncExpanded: true });
      if (mode === "threads") renderCalicoThreadsMenu();
      renderNotebookSaved();
      if (opts.animateModeSwap && modeChanged && !wasHidden && !immediate) {
        const incoming = tabMap[mode][2];
        for (const k of NOTES_TABS) if (k !== mode) tabMap[k][2]?.classList?.remove("is-mode-entering");
        if (incoming) {
          clearTimeout(_npModeAnimTimer);
          incoming.classList.remove("is-mode-entering"); void incoming.offsetWidth; incoming.classList.add("is-mode-entering");
          _npModeAnimTimer = setTimeout(() => { _npModeAnimTimer = 0; incoming.classList.remove("is-mode-entering"); }, 200);
        }
        if (swapDone) swapDone();
      }
    } else if (drawerChanged) renderNotebookSaved();
    syncNotebookExpanded();
    scheduleNotebookScrollEdge();
    if (hasRightDrawer) syncDrawerBackButtons();
    if (autoRestoreSide && sideCollapsed) {
      setSideCollapsed(false, { skipPersist: true, immediate, fromNotebook: true });
      if (notesScrollSnap) {
        applyCalicoPos(notesSc, notesScrollSnap);
        syncCalicoResizeBaseline();
      }
    }
    if (!wantOpen && !wasHidden) flushPendingUnreadAnchor();
    if (suppressAnim) {
      if (typeof requestAnimationFrame === "function") {
        _noNotesAnimRAF = requestAnimationFrame(() => { _noNotesAnimRAF = requestAnimationFrame(() => { _noNotesAnimRAF = 0; col.classList.remove("no-notes-anim"); }); });
      } else col.classList.remove("no-notes-anim");
    }
  }
  function switchNotebookTab(nextTab) {
    const mode = normalizeNotesTab(nextTab);
    if (sidePaneActiveMode === mode && notesOpen) return;
    const shouldTransition = notesOpen && !notesPane?.classList?.contains("is-hidden");
    const run = () => {
      if (typeof cancelNotesTopicRename === "function") cancelNotesTopicRename({ skipRender: mode === "threads" });
      if (typeof hideTopicMergeBar === "function") hideTopicMergeBar("notes");
      sidePaneActiveMode = mode;
      if (isWideNotesViewport()) persistSidePanePref(mode);
      else sidePaneOverlay = mode;
      if (mode === "threads") {
        if (!notebookData) loadNotebook(false);
        const entries = allKnownEntries();
        renderCalicoThreadsMenu(computeReplyThreads(entries), entries);
      }
      syncNotebookVisibility({ animateModeSwap: true, skipSwapFlip: true });
    };
    if (shouldTransition) runNotebookTransition(run, { resetScrollTop: true });
    else { run(); if (npBodyEl) npBodyEl.scrollTop = 0; scheduleNotebookScrollEdge(); }
  }
  let _notesDeferredRenderTimer = 0, _notesIdlePreRenderTimer = 0, _notesIdlePreRenderIdle = 0;
  function clearNotesIdlePreRender() {
    if (_notesIdlePreRenderTimer) { clearTimeout(_notesIdlePreRenderTimer); _notesIdlePreRenderTimer = 0; }
    if (_notesIdlePreRenderIdle && typeof cancelIdleCallback === "function") { cancelIdleCallback(_notesIdlePreRenderIdle); _notesIdlePreRenderIdle = 0; }
  }
  function scheduleNotesIdlePreRender() {
    clearNotesIdlePreRender();
    if (!notesPane || notesOpen || !notebookData || view !== "calico") return;
    const run = () => {
      clearNotesIdlePreRender();
      if (!notesOpen && notebookData && view === "calico") {
        renderNotebook({ noMorph: true });
        if (typeof renderCalicoThreadsMenu === "function") renderCalicoThreadsMenu();
        renderNotebookSaved();
      }
    };
    if (typeof requestIdleCallback === "function") _notesIdlePreRenderIdle = requestIdleCallback(run, { timeout: 220 });
    else _notesIdlePreRenderTimer = setTimeout(run, 120);
  }
  function loadNotebook(force = false) {
    if (_nbFetchPromise) {
      if (!force || (performance.now() - _nbFetchStartedAt) < 1200) return _nbFetchPromise;
    } else if (notebookFetching && !force) {
      return Promise.resolve();
    }
    const mySeq = ++_nbFetchSeq;
    const wasColdLoading = isNotebookColdLoading();
    notebookFetching = true;
    _nbInitialLoadArmed = false;
    _nbFetchStartedAt = performance.now();
    if (!notebookData) apiEtags.delete("notebook");
    if (typeof loadSavedLinks === "function") loadSavedLinks();
    const pinSeqBefore = _topicPinSeq;
    const p = (async () => {
      try {
        const r = await api("/api/super/notebook?artifacts=recent", { etagKey: "notebook" });
        if (mySeq !== _nbFetchSeq) return;
        if (r?._notModified) {
          _nbLastFetchedAt = performance.now();
          _nbLoadSettled = true;
          return;
        }
        if (r && typeof r === "object") {
          const prevData = notebookData;
          const prevBodySig = prevData ? notebookBodyFingerprint(prevData) : "";
          const nextBodySig = notebookBodyFingerprint(r);
          notebookData = r;
          _nbLastFetchedAt = performance.now();
          _nbLoadSettled = true;
          const bodyUnchanged = !!prevData && !wasColdLoading && !_lastNbColdLoading && nextBodySig === prevBodySig && !!_lastNotebookRenderKey;
          const canCheckPins = hasExplicitPinnedTopics(r) && _topicPinSeq === pinSeqBefore && !pinnedTopicsLocal.size && !_pinnedTopicsMigrating;
          const pinsUnchanged = !canCheckPins || (serverHasPinnedTopics && notebookPinnedTopicsSig(r.pinned_topics) === notebookPinnedTopicsSig(sup?.pinned_topics));
          if (bodyUnchanged && pinsUnchanged) return;
          const applyLoaded = () => {
            let pinsChanged = false;
            if (hasExplicitPinnedTopics(r) && _topicPinSeq === pinSeqBefore && !pinnedTopicsLocal.size && !_pinnedTopicsMigrating) {
              pinsChanged = reconcileNotebookPinnedTopics(r.pinned_topics, { skipRender: notesOpen }) === true;
            }
            if (notesOpen) {
              renderNotebook({ smooth: true, forceTasksRender: pinsChanged });
            }
          };
          if (notesOpen) {
            const remain = notesPane?._slideSettleAt ? (notesPane._slideSettleAt - performance.now()) : 0;
            if (remain > 16) {
              clearTimeout(_notesDeferredRenderTimer);
              _notesDeferredRenderTimer = setTimeout(() => { _notesDeferredRenderTimer = 0; if (notesOpen) applyLoaded(); }, Math.min(420, Math.ceil(remain)));
            } else applyLoaded();
          } else if (typeof isLayoutGliding === "function" && isLayoutGliding()) {
            clearTimeout(_notesDeferredRenderTimer);
            _notesDeferredRenderTimer = setTimeout(() => {
              _notesDeferredRenderTimer = 0;
              if (notesOpen) {
                const rem = notesPane?._slideSettleAt ? (notesPane._slideSettleAt - performance.now()) : 0;
                if (rem > 16) {
                  _notesDeferredRenderTimer = setTimeout(() => { _notesDeferredRenderTimer = 0; if (notesOpen) applyLoaded(); }, Math.min(420, Math.ceil(rem)));
                } else applyLoaded();
              } else {
                if (hasExplicitPinnedTopics(r) && _topicPinSeq === pinSeqBefore && !pinnedTopicsLocal.size && !_pinnedTopicsMigrating) {
                  reconcileNotebookPinnedTopics(r.pinned_topics);
                }
                scheduleNotesIdlePreRender();
              }
            }, 340);
          } else {
            if (hasExplicitPinnedTopics(r) && _topicPinSeq === pinSeqBefore && !pinnedTopicsLocal.size && !_pinnedTopicsMigrating) {
              reconcileNotebookPinnedTopics(r.pinned_topics);
            }
            scheduleNotesIdlePreRender();
          }
        }
      } catch {
        if (mySeq === _nbFetchSeq) {
          _nbLoadSettled = true;
          notebookFetching = false;
          _nbInitialLoadArmed = false;
          if (!notebookData && notesOpen && _lastNbColdLoading) {
            const remain = notesPane?._slideSettleAt ? (notesPane._slideSettleAt - performance.now()) : 0;
            if (remain > 16) {
              clearTimeout(_notesDeferredRenderTimer);
              _notesDeferredRenderTimer = setTimeout(() => { _notesDeferredRenderTimer = 0; if (notesOpen && !notebookData) renderNotebook({ smooth: true }); }, Math.min(420, Math.ceil(remain)));
            } else renderNotebook({ smooth: true });
          }
        }
      } finally {
        if (mySeq === _nbFetchSeq) {
          notebookFetching = false;
          _nbInitialLoadArmed = false;
          _nbFetchPromise = null;
        }
      }
    })();
    _nbFetchPromise = p;
    return p;
  }
  const NB_RECENT_FETCH_SKIP_MS = 3000;
  function isNotebookRecentlyFetched() {
    const lastAt = Math.max(_nbFetchStartedAt, _nbLastFetchedAt);
    return !!(notebookData && lastAt > 0 && (performance.now() - lastAt) < NB_RECENT_FETCH_SKIP_MS);
  }
  function resetNotebookCacheState() {
    if (notebookRefreshTimer) { clearTimeout(notebookRefreshTimer); notebookRefreshTimer = 0; }
    if (_notesDeferredRenderTimer) { clearTimeout(_notesDeferredRenderTimer); _notesDeferredRenderTimer = 0; }
    if (_notesIdlePreRenderTimer) { clearTimeout(_notesIdlePreRenderTimer); _notesIdlePreRenderTimer = 0; }
    if (_notesIdlePreRenderIdle && typeof cancelIdleCallback === "function") {
      try { cancelIdleCallback(_notesIdlePreRenderIdle); } catch {}
    }
    _notesIdlePreRenderIdle = 0;
    _nbFetchSeq++;
    notebookData = null;
    notebookFetching = false;
    notebookLastRefreshSig = "";
    notebookRefreshPendingSigChanged = false;
    _nbLoadSettled = false;
    _nbInitialLoadArmed = false;
    _nbFetchPromise = null;
    _nbFetchStartedAt = 0;
    _nbLastFetchedAt = 0;
    apiEtags.delete("notebook");
    if (typeof resetSavedLinks === "function") resetSavedLinks();
  }
  function scheduleNotebookRefresh(sig = "") {
    if (!notesOpen) return;
    if (sig && sig === notebookLastRefreshSig && notebookData) return;
    const isInitialSig = !notebookLastRefreshSig;
    const sigChanged = !isInitialSig && !!sig && sig !== notebookLastRefreshSig;
    if (sig) notebookLastRefreshSig = sig;
    if (isInitialSig && (notebookFetching || isNotebookRecentlyFetched())) return;
    if (sigChanged) notebookRefreshPendingSigChanged = true;
    if (notebookRefreshTimer) return;
    notebookRefreshTimer = setTimeout(() => {
      notebookRefreshTimer = 0;
      const hadSigChanged = notebookRefreshPendingSigChanged;
      notebookRefreshPendingSigChanged = false;
      if (view !== "calico" || !notesOpen) return;
      if (!hadSigChanged && isNotebookRecentlyFetched()) return;
      loadNotebook(false);
    }, 2500);
  }
  function openFromNotebook(fn) {
    const ret = captureNotesReturnTo();
    if (!isWideNotesViewport()) sidePaneOverlay = "";
    fn(ret);
  }
  notesBtn?.addEventListener("click", () => {
    if (view !== "calico") return;
    clearDrawerReturnStack({ syncHistory: true });
    if (notesOpen) {
      if (isWideNotesViewport()) persistSidePanePref("none");
      else sidePaneOverlay = "";
      syncNotebookVisibility();
      return;
    }
    closeAllCalicoPopovers();
    const targetMode = normalizeNotesTab(sidePaneActiveMode);
    if (isWideNotesViewport()) persistSidePanePref(targetMode);
    else sidePaneOverlay = targetMode;
    if (!notebookData) _nbInitialLoadArmed = true;
    const hadWorker = !!activeWorkerKey, hadFile = !!$("#app")?.classList?.contains("has-file");
    const keepRightDrawer = (hadWorker || hadFile) && isWideNotesViewport();
    if (keepRightDrawer) setDrawerLeftSlot("notes");
    if ((hadWorker || hadFile) && !keepRightDrawer) {
      if (targetMode === "threads") { const entries = allKnownEntries(); renderCalicoThreadsMenu(computeReplyThreads(entries), entries); }
      if (hadWorker) closeWorkerDrawer({ dismissAll: true });
      if (hadFile) closeFilePane({ dismissAll: true });
    } else {
      if (targetMode === "threads") { const entries = allKnownEntries(); renderCalicoThreadsMenu(computeReplyThreads(entries), entries); }
      syncNotebookVisibility();
    }
    loadNotebook(true);
  });
  const hideNotebookFromCard = (ev) => {
    ev?.stopPropagation?.();
    if (isWideNotesViewport()) persistSidePanePref("none");
    else sidePaneOverlay = "";
    syncNotebookVisibility();
  };
  $("#np-close")?.addEventListener("click", hideNotebookFromCard);
  npExpBtn?.addEventListener("click", (ev) => { ev.preventDefault(); ev.stopPropagation(); setNotesExpanded(!notesExpanded); });
  notesScrim?.addEventListener("click", hideNotebookFromCard);
  bindDrawerSheetDrag(
    notesPane,
    notesScrim,
    [$("#np-handle"), npHeadEl],
    () => notesOpen && !isWideNotesViewport(),
    () => { fileNavStack = []; clearDrawerReturnStack({ syncHistory: true }); hideNotebookFromCard(); },
    { scrollAreas: [$("#np-body")] },
  );
  for (const [k, btn] of [["threads", npTabThreadsBtn], ["pins", npTabPinsBtn], ["links", npTabLinksBtn]]) {
    btn?.addEventListener("click", (ev) => { ev.preventDefault(); ev.stopPropagation(); switchNotebookTab(k); });
  }
  npTabsEl?.addEventListener("keydown", (ev) => {
    if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(ev.key)) return;
    ev.preventDefault();
    const cur = NOTES_TABS.indexOf(normalizeNotesTab(sidePaneActiveMode));
    const nextTab = NOTES_TABS[ev.key === "Home" ? 0 : ev.key === "End" ? NOTES_TABS.length - 1 : (cur + (ev.key === "ArrowRight" ? 1 : -1) + NOTES_TABS.length) % NOTES_TABS.length];
    switchNotebookTab(nextTab);
    ({ threads: npTabThreadsBtn, pins: npTabPinsBtn, links: npTabLinksBtn })[nextTab]?.focus?.();
  });
  notesPane?.addEventListener("keydown", (ev) => {
    if ((ev.key !== "ArrowDown" && ev.key !== "ArrowUp") || ev.target?.matches?.("[role=tab], input, textarea")) return;
    const rowSel = ".th-pop-item, .th-wk-sub, .th-wk-toggle, .np-pin-row, a.np-link-a, .np-plan-row, .np-file, .np-timer-btn";
    const rows = [...(notesPane.querySelectorAll?.(rowSel) || [])].filter((el) => el.offsetParent !== null);
    if (!rows.length) return;
    const i = rows.indexOf(ev.target?.closest?.(rowSel));
    const next = rows[ev.key === "ArrowDown" ? Math.min(rows.length - 1, i + 1) : Math.max(0, i < 0 ? 0 : i - 1)];
    if (next) { ev.preventDefault(); next.focus?.(); }
  });
  npTodosListEl?.addEventListener("click", (ev) => {
    const go = ev.target.closest("[data-goto-pending]");
    if (go && !isWideNotesViewport()) {
      ev.preventDefault(); ev.stopPropagation();
      DrawerShell.clearNotesOverlay({ force: true, sync: true });
      const id = go.dataset.gotoPending;
      const delay = typeof prefersReducedMotion === "function" && prefersReducedMotion() ? 0 : 180;
      if (delay > 0) setTimeout(() => jumpToEntry(id), delay);
      else jumpToEntry(id);
      return;
    }
    // Marking one done by keyboard redraws the list: stay on the ring that takes its place.
    const ring = ev.target.closest(".np-todo-ck");
    const rings = ring && [...npTodosListEl.querySelectorAll(".np-todo-ck")].filter((r) => !r.parentElement?.inert);
    const at = ring ? rings.indexOf(ring) : -1;
    pqWrapClick(ev);
    if (at >= 0) {
      const next = npTodosListEl.querySelectorAll(".np-todo-ck");
      if (ev.detail === 0) next[Math.min(at, next.length - 1)]?.focus();
      if (ring.animate && !ring.isConnected && dismissedLocal.has(ring.dataset.dismiss) && gmLive()) {
        finishNotebookTodo(ring.parentElement, at, rings.length === next.length);
      }
    }
  });
  notesPane?.addEventListener("click", (ev) => {
    if (ev.target.closest("#np-close, #np-handle, #np-exp-btn, .topic-merge-hint, .th-inline-form, .np-pin-grp, .np-todo, [data-unpin], [data-goto-pin]")) return;
    const tabBtn = ev.target.closest("[data-np-tab]");
    if (tabBtn) { ev.preventDefault(); ev.stopPropagation(); switchNotebookTab(tabBtn.dataset.npTab); return; }
    if (ev.target.closest("#np-tabs, [data-th-pick], [data-th-rename], [data-th-pin], [data-th-continue], [data-th-worker], [data-th-wk-more], [data-th-standalone-worker], [data-th-inactive-toggle], [data-th-search]")) return;
    const foldBtn = ev.target.closest("[data-np-fold]");
    if (foldBtn) { ev.preventDefault(); ev.stopPropagation(); toggleNotebookRefFold(foldBtn.dataset.npFold); return; }
    const refMoreBtn = ev.target.closest("[data-np-ref-more]");
    if (refMoreBtn) { ev.preventDefault(); ev.stopPropagation(); toggleNotebookRefExpand(refMoreBtn.dataset.npRefMore); return; }
    const planBtn = ev.target.closest("[data-np-plan], [data-np-okr-obj], [data-np-okr-open]");
    if (planBtn) {
      ev.preventDefault(); ev.stopPropagation();
      const fp = planBtn.dataset.npFilePath || notebookData?.okr?.file_path || "";
      if (fp) {
        openFromNotebook((ret) => {
          const anchorTitle = String(planBtn.dataset.npAnchorTitle || "").trim(), anchorLine = Number(planBtn.dataset.npAnchorLine) || 0;
          const anchor = (anchorTitle || anchorLine > 0) ? { kind: String(planBtn.dataset.npAnchorKind || "").trim() || "item", title: anchorTitle, objective: String(planBtn.dataset.npAnchorObj || "").trim(), line: anchorLine } : null;
          const openOpts = {};
          if (ret) openOpts.returnTo = ret;
          if (anchor) openOpts.anchor = anchor;
          openFile(fp, Object.keys(openOpts).length ? openOpts : undefined);
        });
      }
      return;
    }
    const fBtn = ev.target.closest("[data-np-file]");
    if (fBtn) {
      ev.preventDefault();
      const fp = fBtn.dataset.npFile;
      if (fp) {
        if (IMG_EXT.test(fp)) {
          const { items, index } = collectNotebookImageGallery(fp, fBtn.closest?.("#np-files-list") || $("#np-files-list"));
          if (items.length) openLightbox(items, index);
          return;
        }
        if (HTML_EXT.test(fp)) return openFile(fp); // over the notebook, as a picture
        openFromNotebook((ret) => openFile(fp, ret ? { returnTo: ret } : undefined));
      }
      return;
    }
    const tmBtn = ev.target.closest("[data-np-timer]");
    if (tmBtn) {
      ev.preventDefault(); ev.stopPropagation();
      const tmId = String(tmBtn.dataset.npTimer || "").trim();
      if (!isWideNotesViewport()) {
        sidePaneOverlay = "";
        syncNotebookVisibility();
      }
      clearDrawerReturnStack({ syncHistory: false });
      openTimerDetail(tmId);
      return;
    }
    if (ev.target.closest("[data-np-expand]")) { ev.preventDefault(); ev.stopPropagation(); setNotesExpanded(true); return; }
    if (!isWideNotesViewport()) return;
    if (ev.target.closest("button, a, input, textarea, select, [role='button'], [role='tab'], .th-row-wrap, .np-pin-row, .np-link-row")) return;
    const sel = window.getSelection?.();
    if (sel && !sel.isCollapsed && typeof notesPane.contains === "function" && notesPane.contains(sel.anchorNode)) return;
    ev.preventDefault();
    setNotesExpanded(!notesExpanded);
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || ev.defaultPrevented || ev.isComposing || ev.keyCode === 229) return;
    if (!notesOpen || superSearchOpen || document.querySelector("dialog[open]")) return;
    if (typeof isTopicRenameOrMergeActive === "function" && isTopicRenameOrMergeActive()) return;
    if (!isWideNotesViewport()) { ev.preventDefault(); sidePaneOverlay = ""; syncNotebookVisibility(); }
    else if (notesExpanded && !activeThreadRoot && (!isAnyRightDrawerOpen() || isRightDrawerDocked())) { ev.preventDefault(); setNotesExpanded(false); }
  });
  npBodyEl?.addEventListener("scroll", scheduleNotebookScrollEdge, { passive: true });
  if (typeof ResizeObserver === "function") {
    const calicoTopEl = $("#v-calico .calico-top");
    if (calicoTopEl) new ResizeObserver((entries) => {
      if (isLayoutGliding()) return;
      syncCalicoTopHeight(entries?.[0]?.borderBoxSize?.[0]?.blockSize || entries?.[0]?.contentRect?.height || 0);
    }).observe(calicoTopEl);
    if (npBodyEl) {
      const npScrollRO = new ResizeObserver(() => {
        if (!isLayoutGliding() && !_npTrans && !thPopList?._nbAnims) scheduleNotebookScrollEdge();
      });
      npScrollRO.observe(npBodyEl);
      if (npSecTasksEl) npScrollRO.observe(npSecTasksEl);
      if (npRefEl) npScrollRO.observe(npRefEl);
    }
  }
  _onSideExpandCloseNotebook = (opts = {}) => {
    if (view !== "calico" || !isWideNotesViewport() || !isRightDrawerDocked()) return;
    syncNotebookVisibility({ immediate: !!opts.immediate, fromSidebar: true, sideExitDx: opts.exitDx, skipScrollAnchor: !!opts.skipScrollAnchor });
  };
  _canRecallLeftNotes = () => sidePanePref !== "none";
  _onSideCollapseRecallNotebook = (opts = {}) => {
    if (view !== "calico" || !isWideNotesViewport() || !isRightDrawerDocked()) return false;
    if (sidePanePref === "none") return false;
    setDrawerLeftSlot("notes");
    syncNotebookVisibility({ immediate: !!opts.immediate, fromSidebar: true, fromSideCollapseRecall: !opts.immediate, skipScrollAnchor: !!opts.skipScrollAnchor });
    return true;
  };
  let lastLayoutResizeW = innerWidth;
  window.addEventListener("resize", () => {
    const wChanged = innerWidth !== lastLayoutResizeW;
    const nbModeChanged = _lastNotesDrawerMode !== null && _lastNotesDrawerMode !== isNotesDrawerMode();
    lastLayoutResizeW = innerWidth;
    if (!wChanged && !nbModeChanged && !activeWorkerKey && (!pane || pane.hidden)) return;
    finishDrawerGlide(true); finishSideGlide(true);
    if (view === "calico" && (wChanged || nbModeChanged)) { stopNotebookTransition(); clearCalicoShiftInline(); syncCalicoTopHeight(); syncNotebookVisibility({ immediate: true }); }
    if (wChanged) {
      const histSyncNow = isDrawerHistorySyncEnabled();
      if (histSyncNow !== drawerHistorySyncActive) { drawerHistorySyncActive = histSyncNow; if (!histSyncNow) drawerHistoryGen++; }
      syncDrawerBackButtons();
    }
    const desktopMode = isDesktopDrawerViewport();
    if (!desktopMode) for (const el of [pane, wdDrawer]) if (el?.style) el.style.width = "";
    if (pane && !pane.hidden) { if (desktopMode) setFileW(unifiedDrawerW()); syncFileWidenUI(); }
    if (activeWorkerKey) { if (wChanged) applyWorkerWidth(); if (curWdMode() === "screen") fitWdTerm(); }
  }, { passive: true });
