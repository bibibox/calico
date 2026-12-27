  // ───────────────────────────── automation view
  function parseAutoHashTab(h) {
    const s = String(h || "");
    if (!s.startsWith("#/auto?")) return "";
    try {
      const raw = (new URLSearchParams(s.slice(7)).get("tab") || "").trim().toLowerCase();
      return ["memory", "timers", "inbox", "integrations", "settings", "hooks", "threads"].includes(raw) ? normalizeAutoTab(raw) : "";
    } catch { return ""; }
  }
  function normalizeAutoTab(t) {
    if (t === "hooks") return "integrations";
    if (t === "threads") return "inbox";
    return ["memory", "timers", "inbox", "integrations", "settings"].includes(t) ? t : "memory";
  }
  let autoTab = normalizeAutoTab(store.get("autoTab", "memory"));
  var pendingFocusTimerId = "";
  // `final`: the DOM holds fresh unpaged data, so a miss means the timer is gone.
  function focusPendingTimerRow(body, final = false) {
    const id = String(pendingFocusTimerId || "").trim();
    if (!id || !body) return false;
    const escId = typeof CSS !== "undefined" && CSS.escape ? CSS.escape(id) : id.replace(/["\\]/g, "\\$&");
    const row = body.querySelector?.(`.tm-row[data-timer-id="${escId}"]`)
      || body.querySelector?.(`[data-del-timer="${escId}"]`)?.closest?.(".tm-row");
    if (row || final) pendingFocusTimerId = "";
    if (!row) return false;
    const fold = row.closest?.("details");
    if (fold) fold.open = true;
    const reduced = typeof prefersReducedMotion === "function" && prefersReducedMotion();
    row.scrollIntoView?.({ behavior: reduced ? "auto" : "smooth", block: "center" });
    row.classList?.remove("is-timer-focus");
    void row.offsetWidth;
    row.classList?.add("is-timer-focus");
    setTimeout(() => row.classList?.remove("is-timer-focus"), 1550);
    return true;
  }
  // Show one timer's row on the Timers tab; it only navigates, never edits.
  function openTimerDetail(id) {
    pendingFocusTimerId = id;
    autoTab = "timers";
    store.set("autoTab", "timers");
    if (location.hash === "#/auto") openAuto();
    else {
      location.hash = "#/auto";
      if (view !== "auto") route();
    }
  }
  document.addEventListener("click", (e) => {
    const a = e.target.closest?.("a[data-timer-ref]");
    if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    openTimerDetail(a.dataset.timerRef);
  });
  let inboxThread = "";
  let inboxRoutesOpen = false;
  const inboxExpanded = new Set();
  const timerRunsOpen = new Set();
  let inboxLoadSeq = 0;
  let autoTimer;
  let intPayload = null;
  let pluginsPayload = null;
  var intModal = $("#int-modal");
  var intModalKind = null;
  var intModalDraft = null;
  const timerModal = $("#timer-modal");
  const timerForm = $("#timer-form");
  const memImportFile = $("#mem-import-file");
  let memEditing = false;
  let memData = null;
  let memQuery = "";
  let memPreSearchOpen = null;
  let memSearchRemote = null;
  const memFileCache = new Map();
  const memDoneState = { files: [], total: 0, loaded: false, loading: false, hasMore: false, version: "" };
  const INT_ICONS = {
    feishu: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 17.5V6.8l7.2 4.2L19 5.5v10.2c0 1.4-.9 2.6-2.3 2.9L9.8 20c-2.6.5-4.8-1-4.8-2.5Z"/><path d="M12.2 11 19 15.2"/></svg>`,
    telegram: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 4.5 3.6 11.4c-.7.3-.7 1.3 0 1.6l4.4 1.6 1.7 5.2c.2.6 1 .7 1.4.2l2.5-2.9 4.5 3.3c.6.4 1.4.1 1.6-.6L22 5.6c.1-.7-.4-1.3-1-1.1Z"/><path d="m8 14.6 9.2-6.5"/></svg>`,
    wechat: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 4.5C5.6 4.5 2.5 7.1 2.5 10.3c0 1.8 1 3.4 2.6 4.5l-.6 2.3 2.5-1.2c.8.2 1.6.4 2.5.4"/><path d="M15 9.5c3.6 0 6.5 2.3 6.5 5.2 0 1.6-.9 3-2.3 4l.5 2-2.2-1.1c-.8.2-1.6.3-2.5.3-3.6 0-6.5-2.3-6.5-5.2s2.9-5.2 6.5-5.2Z"/><circle cx="12.8" cy="14.5" r=".8" fill="currentColor" stroke="none"/><circle cx="17.2" cy="14.5" r=".8" fill="currentColor" stroke="none"/></svg>`,
    github: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 19c-4.5 1.4-4.5-2.3-6.2-2.8m12.4 5.6v-3.5a3 3 0 0 0-.8-2.3c2.8-.3 5.8-1.4 5.8-6.3a4.9 4.9 0 0 0-1.3-3.4 4.6 4.6 0 0 0-.1-3.4s-1.1-.3-3.5 1.3a12.1 12.1 0 0 0-6.4 0C6.5 2.6 5.4 2.9 5.4 2.9a4.6 4.6 0 0 0-.1 3.4A4.9 4.9 0 0 0 4 9.7c0 4.9 3 6 5.8 6.3a3 3 0 0 0-.8 2.3v3.5"/></svg>`,
    gitforge: `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6.5" cy="6.5" r="2.2"/><circle cx="6.5" cy="17.5" r="2.2"/><circle cx="17.5" cy="9.5" r="2.2"/><path d="M6.5 8.7v6.6M17.5 11.7c0 3.2-2.2 5.8-8.8 5.8"/></svg>`,
    plug: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 22v-5M9 8V2M15 8V2M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z"/></svg>`,
    chat: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2zM8 9h8M8 13h5"/></svg>`,
    cpu: `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><path d="M9 1v3M15 1v3M9 20v3M15 20v3M20 9h3M20 14h3M1 9h3M1 14h3"/></svg>`,
    terminal: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m4 17 6-6-6-6M12 19h8"/></svg>`,
    gauge: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 14 4-4"/><path d="M3.34 19a10 10 0 1 1 17.32 0"/></svg>`,
    chart: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 3v18h18"/><path d="M18 17V9"/><path d="M13 17V5"/><path d="M8 17v-3"/></svg>`,
    activity: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M22 12h-4l-3 9L9 3l-3 9H2"/></svg>`,
    plus: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>`,
    download: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3v12m0 0-4-4m4 4 4-4M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>`,
    refresh: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>`,
    arrowUp: `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5m0 0-5 5m5-5 5 5"/></svg>`,
  };
  const ENGINE_OVERRIDE_ROWS = [
    ["claude", "Claude Code", "claude"],
    ["codex", "Codex", "codex"],
    ["agy", "Antigravity", "agy"],
  ];
  const RECOMMENDED_ROUTINE_DEFAULTS = {
    morning_brief: { enabled: false, at: "09:00" },
    weekly_review: { enabled: false, day: "mon", at: "09:00" },
    stale_follow: { enabled: false, at: "17:30" },
    proactive_checkin: { enabled: false, start_at: "09:00", end_at: "22:00", interval_hours: 4, prompt: "" },
  };
  const RECOMMENDED_ROUTINE_TOTAL = 4;
  let recommendedFoldOpen = false;
  var recommendedBase = null;
  let latestSettingsBase = null;
  function normalizeProactiveIntervalJS(raw) {
    const n = Number(raw);
    if (Number.isInteger(n) && n >= 1 && n <= 12) return n;
    return RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.interval_hours;
  }
  function recommendedRoutinesFrom(routines) {
    const r = routines && typeof routines === "object" ? routines : {};
    const pc = r.proactive_checkin && typeof r.proactive_checkin === "object" ? r.proactive_checkin : {};
    return {
      morning_brief: { ...RECOMMENDED_ROUTINE_DEFAULTS.morning_brief, ...(r.morning_brief || {}) },
      weekly_review: { ...RECOMMENDED_ROUTINE_DEFAULTS.weekly_review, ...(r.weekly_review || {}) },
      stale_follow: { ...RECOMMENDED_ROUTINE_DEFAULTS.stale_follow, ...(r.stale_follow || {}) },
      proactive_checkin: {
        enabled: !!pc.enabled,
        start_at: pc.start_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.start_at,
        end_at: pc.end_at || RECOMMENDED_ROUTINE_DEFAULTS.proactive_checkin.end_at,
        interval_hours: normalizeProactiveIntervalJS(pc.interval_hours),
        prompt: String(pc.prompt || ""),
      },
    };
  }
  function recommendedBaseSnapshot() {
    if (recommendedBase && typeof recommendedBase === "object") return recommendedBase;
    const cached = autoCache.settings?.data?.settings;
    if (cached && typeof cached === "object") return cached;
    if (latestSettingsBase && typeof latestSettingsBase === "object") return latestSettingsBase;
    return { ...RECOMMENDED_ROUTINE_DEFAULTS };
  }
  async function loadRecommendedRoutines() {
    try {
      const resp = await fetchSettingsCached();
      if (resp?.settings && typeof resp.settings === "object") {
        return recommendedRoutinesFrom(resp.settings);
      }
    } catch (err) {
      if (err?.aborted) throw err;
    }
    return recommendedRoutinesFrom(recommendedBaseSnapshot());
  }
  function patchHubSettings(patch) {
    return api("/api/super/settings", { method: "PATCH", body: patch });
  }

  // ───────────────────────────── Lazy panels delegating stubs (host & loader live in 20-input-menus-boot.js)
  function openIntModal(kind) { return runLazyPanelAction("openIntModal", [kind], { guarded: true }); }
  function openCliGuideModal() { return runLazyPanelAction("openCliGuideModal", [], { guarded: true }); }
  function openMemoryFromSearch(m, q) { return runLazyPanelAction("openMemoryFromSearch", [m, q], { guarded: true }); }
  function exportMemoryZipUI(btn) { return runLazyPanelAction("exportMemoryZipUI", [btn]); }
  function openTimerModal(pre) { return runLazyPanelAction("openTimerModal", [pre], { guarded: true }); }
  function closeIntModal(reason = "cancel") {
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj?.closeIntModal) return apiObj.closeIntModal(reason);
    if (intModal?.open) intModal.close(reason);
    return Promise.resolve();
  }
  function resetIntModalChrome() {
    const apiObj = mountAppPanelsIfRegistered();
    if (apiObj?.resetIntModalChrome) return apiObj.resetIntModalChrome();
    if (typeof stopPluginModalResources === "function") stopPluginModalResources();
  }
  function integrationsHTML(...args) { return mountAppPanelsIfRegistered()?.integrationsHTML?.(...args) || ""; }
  function integrationsSummaryText(...args) { return mountAppPanelsIfRegistered()?.integrationsSummaryText?.(...args) || ""; }
  function renderMemoryView(...args) { return mountAppPanelsIfRegistered()?.renderMemoryView?.(...args); }
  function buildRemoteSearchMemoryView(...args) { return mountAppPanelsIfRegistered()?.buildRemoteSearchMemoryView?.(...args) || args[0]; }
  function loadMoreDoneMemory(...args) { return mountAppPanelsIfRegistered()?.loadMoreDoneMemory?.(...args); }
  function focusPendingMemoryCard(...args) { return mountAppPanelsIfRegistered()?.focusPendingMemoryCard?.(...args) || false; }
  function inboxHTML(...args) { return mountAppPanelsIfRegistered()?.inboxHTML?.(...args) || ""; }
  function inboxRowHTML(...args) { return mountAppPanelsIfRegistered()?.inboxRowHTML?.(...args) || ""; }
  function buildInboxThreadFormatCtx(...args) { return mountAppPanelsIfRegistered()?.buildInboxThreadFormatCtx?.(...args) || {}; }
  function timersHTML(...args) { return mountAppPanelsIfRegistered()?.timersHTML?.(...args) || ""; }
  function settingsHTML(...args) { return mountAppPanelsIfRegistered()?.settingsHTML?.(...args) || ""; }
  function settingsCalicoHTML(...args) { return mountAppPanelsIfRegistered()?.settingsCalicoHTML?.(...args) || ""; }
  function settingsRouterKindOptsHTML(...args) { return mountAppPanelsIfRegistered()?.settingsRouterKindOptsHTML?.(...args) || ""; }
  function settingsWorkerKindOptsHTML(...args) { return mountAppPanelsIfRegistered()?.settingsWorkerKindOptsHTML?.(...args) || ""; }
  function localPluginsListHTML(...args) { return mountAppPanelsIfRegistered()?.localPluginsListHTML?.(...args) || ""; }
  function localPluginsSectionHTML(...args) { return mountAppPanelsIfRegistered()?.localPluginsSectionHTML?.(...args) || ""; }
  function patchLocalPluginsSection(...args) { return mountAppPanelsIfRegistered()?.patchLocalPluginsSection?.(...args) || false; }
  function pluginTopBarActionsHTML(...args) { return mountAppPanelsIfRegistered()?.pluginTopBarActionsHTML?.(...args) || ""; }
  function pluginUpdateBadgeInfo(...args) { return mountAppPanelsIfRegistered()?.pluginUpdateBadgeInfo?.(...args) || null; }
  function pluginSafeAutoUpdateEnabled(...args) { return !!mountAppPanelsIfRegistered()?.pluginSafeAutoUpdateEnabled?.(...args); }
  function pluginDiffListHTML(...args) { return mountAppPanelsIfRegistered()?.pluginDiffListHTML?.(...args) || ""; }
  function openPluginModal(...args) { return runLazyPanelAction("openPluginModal", args, { guarded: true }); }
  function renderPluginModal(...args) { return mountAppPanelsIfRegistered()?.renderPluginModal?.(...args); }
  function openPluginInstallModal(...args) { return runLazyPanelAction("openPluginInstallModal", args, { guarded: true }); }
  function openPluginBatchUpdateModal(...args) { return runLazyPanelAction("openPluginBatchUpdateModal", args, { guarded: true }); }
  function togglePluginCard(...args) { return runLazyPanelAction("togglePluginCard", args); }
  function checkAllPluginUpdates(...args) { return runLazyPanelAction("checkAllPluginUpdates", args); }
  function togglePluginSafeAutoUpdate(...args) { return runLazyPanelAction("togglePluginSafeAutoUpdate", args); }
  function stopPluginModalResources(...args) { return _panelsApi?.stopPluginModalResources?.(...args); }
  function switchPluginTab(...args) { return mountAppPanelsIfRegistered()?.switchPluginTab?.(...args); }
  function normalizePluginStringListItem(...args) { return mountAppPanelsIfRegistered()?.normalizePluginStringListItem?.(...args); }
  function normalizePluginStringListValue(...args) { return mountAppPanelsIfRegistered()?.normalizePluginStringListValue?.(...args); }
  function validatePluginField(...args) { return mountAppPanelsIfRegistered()?.validatePluginField?.(...args); }
  function bindSettings(...args) { return mountAppPanelsIfRegistered()?.bindSettings?.(...args); }
  function refreshFeishuModalHealth(...args) { return _panelsApi?.refreshFeishuModalHealth?.(...args); }
  function renderIntModal(...args) { return _panelsApi?.renderIntModal?.(...args); }
  function repaintIntegrationsGrid(...args) { return _panelsApi?.repaintIntegrationsGrid?.(...args); }
  function renderPluginInstallModal(...args) { return _panelsApi?.renderPluginInstallModal?.(...args); }
  function syncTimerForm(...args) { return _panelsApi?.syncTimerForm?.(...args); }
  function clearMemoryHighlights(...args) { return _panelsApi?.clearMemoryHighlights?.(...args); }
  function cancelMemoryDeferredRender(...args) { return _panelsApi?.cancelMemoryDeferredRender?.(...args); }
  function cancelMemorySearch(...args) { return _panelsApi?.cancelMemorySearch?.(...args); }
  function clearMemInsUndo(...args) { return _panelsApi?.clearMemInsUndo?.(...args); }
  function syncAutoTabsUI(activeTab) {
    const btns = $$("#auto-tabs button");
    for (const b of btns) {
      const on = b.dataset.tab === activeTab;
      b.classList.toggle("on", on);
      b.setAttribute?.("aria-selected", on ? "true" : "false");
      b.tabIndex = on ? 0 : -1;
    }
  }
  const autoTabsEl = $("#auto-tabs");
  if (autoTabsEl) {
    autoTabsEl.setAttribute?.("role", "tablist");
    autoTabsEl.setAttribute?.("aria-label", tx("auto.title", "自动化"));
    syncAutoTabsUI(autoTab);
    autoTabsEl.addEventListener("click", (e) => {
      const btn = e.target.closest("button");
      const t = btn?.dataset.tab;
      if (!t) return;
      if (view === "auto") captureViewScroll("auto", null, navCur);
      autoTab = normalizeAutoTab(t); store.set("autoTab", autoTab);
      if (location.hash.startsWith("#/auto?")) replaceHash("#/auto");
      btn.scrollIntoView?.({ block: "nearest", inline: "nearest" });
      const saved = scrollByRoute.get("auto:" + autoTab) || null;
      if ((!saved || !(saved.scrollTop > 0)) && $("#auto-body").scrollTop) {
        markProgrammaticScroll();
        $("#auto-body").scrollTop = 0;
      }
      openAuto(saved);
    });
    autoTabsEl.addEventListener("keydown", (e) => {
      const btns = $$("#auto-tabs button");
      if (!btns.length) return;
      const cur = btns.indexOf(document.activeElement);
      if (cur < 0) return;
      let next = -1;
      if (e.key === "ArrowRight") next = (cur + 1) % btns.length;
      else if (e.key === "ArrowLeft") next = (cur - 1 + btns.length) % btns.length;
      else if (e.key === "Home") next = 0;
      else if (e.key === "End") next = btns.length - 1;
      if (next < 0) return;
      e.preventDefault();
      btns[next].focus?.({ preventScroll: true });
      btns[next].scrollIntoView?.({ block: "nearest", inline: "nearest" });
      btns[next].click?.();
    });
  }

  // Clicking 自动化 while integrations or local plugins have errors jumps straight to 接入,
  // and resets migrated/removed tabs (such as legacy "settings") back to memory.
  const jumpAutoIntegrationsOnErr = () => {
    if (((sup.integrations_summary?.error || 0) + (sup.plugins_summary?.error || 0)) > 0) {
      autoTab = "integrations"; store.set("autoTab", autoTab);
      scrollByRoute.delete("auto:integrations");
      if (view === "auto") { markProgrammaticScroll(); $("#auto-body").scrollTop = 0; openAuto(); }
    } else if (!["memory", "timers", "inbox", "integrations"].includes(autoTab)) {
      autoTab = "memory"; store.set("autoTab", autoTab);
    }
  };
  $("#nav-auto-sub")?.addEventListener("click", jumpAutoIntegrationsOnErr);
  $("#nav-auto")?.addEventListener("click", jumpAutoIntegrationsOnErr);
  $("#rail-auto")?.addEventListener("click", jumpAutoIntegrationsOnErr);

  let autoOpenRAF = 0;
  let autoLoadSeq = 0;
  const INBOX_PAGE_SIZE = 40;
  let inboxRenderLimit = INBOX_PAGE_SIZE;
  let inboxObserver = null;
  let inboxObserverGen = 0;
  let inboxLoadingMore = false;
  let inboxLoadMoreRAF = 0;
  let inboxScrollFallbackCleanup = null;
  const autoCache = {
    memory: null,
    timers: null,       // { timers, activeCount, endedCount, endedHasMore, endedList, endedLoaded }
    inbox: null,        // { triggers, threads, nextBefore }
    integrations: null, // { intData, pluginsData }
    settings: null,     // { data }
  };
  let intWarmPromise = null;
  let settingsWarmPromise = null;
  let settingsCacheGen = 0;
  let settingsFetchedAt = 0;
  let pluginsFetchPromise = null;
  let pluginsFetchGen = 0;

  function applyAutoBodyMode(body, tab) {
    if (!body) return;
    body.classList.toggle("is-integrations", tab === "integrations");
    if (body._renderedTab && body._renderedTab !== tab) gmIn(body, "is-gm-panel-in", 1);
    else if (body._renderedTab === tab) gmIn(body, "");
  }

  function plgSig(plg, loading) {
    const autoOn = typeof pluginSafeAutoUpdateEnabled === "function" ? pluginSafeAutoUpdateEnabled(plg) : false;
    return (loading && !plg ? "L" : JSON.stringify(plg || null)) + "|au:" + (autoOn ? "1" : "0");
  }

  function fetchAutoPlugins() {
    if (pluginsFetchPromise) return pluginsFetchPromise;
    if (!pluginsPayload) apiEtags.delete("plugins");
    const gen = ++pluginsFetchGen;
    const p = api("/api/super/plugins", { etagKey: "plugins" }).then((plg) => {
      if (gen !== pluginsFetchGen) return pluginsPayload;
      if (plg && !plg._notModified) {
        pluginsPayload = plg;
        writeSidePluginsCache(plg);
        if (autoCache.integrations) autoCache.integrations.pluginsData = plg;
      }
      return pluginsPayload;
    }).catch(() => pluginsPayload).finally(() => {
      if (pluginsFetchPromise === p) pluginsFetchPromise = null;
      if (gen === pluginsFetchGen) renderSidePluginPages();
      if (gen !== pluginsFetchGen || view !== "auto" || autoTab !== "integrations" || !intPayload) return;
      if (!pluginsPayload && (intPayload.integrations || []).some((x) => x.extra?.provider_type === "cli")) repaintIntegrationsGrid(true);
      else patchLocalPluginsSection($("#auto-body"), pluginsPayload, false);
    });
    return (pluginsFetchPromise = p);
  }
  function syncPluginsOnSummaryChange() {
    if ((sup.plugins_summary?.total || 0) > 0 || (pluginsPayload?.plugins?.length || 0) > 0) {
      fetchAutoPlugins();
    } else if (sup.plugins_summary && !sup.plugins_summary.total) {
      clearSidePluginsCache();
      renderSidePluginPages();
    }
  }

  function warmAutoIntegrations() {
    if (!pluginsPayload && !pluginsFetchPromise) fetchAutoPlugins();
    if (autoCache.integrations) return Promise.resolve(autoCache.integrations);
    if (intWarmPromise) return intWarmPromise;
    intWarmPromise = api("/api/super/integrations", { etagKey: "integrations" }).catch(() => null).then((r) => {
      const nextInt = r && !r._notModified ? r : intPayload;
      if (nextInt) {
        intPayload = nextInt;
        autoCache.integrations = { intData: nextInt, pluginsData: pluginsPayload };
      }
      return autoCache.integrations;
    }).finally(() => {
      intWarmPromise = null;
    });
    return intWarmPromise;
  }

  function cacheSettingsData(resp, fromWrite = false) {
    if (!resp || typeof resp !== "object" || !resp.settings || typeof resp.settings !== "object") {
      return autoCache.settings?.data || null;
    }
    if (fromWrite) {
      settingsCacheGen++;
      settingsWarmPromise = null;
    }
    const prev = autoCache.settings?.data;
    const merged = prev && typeof prev === "object"
      ? { ...prev, ...resp, settings: { ...resp.settings } }
      : { ...resp, settings: { ...resp.settings } };
    autoCache.settings = { data: merged };
    settingsFetchedAt = Date.now();
    return merged;
  }

  function fetchSettingsCached() {
    const opts = arguments[0];
    const maxAgeMs = opts && typeof opts === "object" ? (Number(opts.maxAgeMs) || 0) : 0;
    if (settingsWarmPromise) return settingsWarmPromise;
    if (maxAgeMs > 0 && autoCache.settings?.data && settingsFetchedAt > 0 && (Date.now() - settingsFetchedAt) < maxAgeMs) {
      return Promise.resolve(autoCache.settings.data);
    }
    if (!autoCache.settings?.data) apiEtags.delete("settings");
    const gen = settingsCacheGen;
    const p = api("/api/super/settings", { etagKey: "settings" }).then((r) => {
      if (r?._notModified || gen !== settingsCacheGen) {
        if (r?._notModified && autoCache.settings?.data) settingsFetchedAt = Date.now();
        return autoCache.settings?.data || null;
      }
      const merged = cacheSettingsData(r);
      if (merged?.settings) recommendedBase = { ...(recommendedBase || {}), ...merged.settings };
      return merged;
    }).finally(() => {
      if (settingsWarmPromise === p) settingsWarmPromise = null;
    });
    return (settingsWarmPromise = p);
  }

  let larkCache = { at: 0, data: null, promise: null };

  function formatLarkStatusText(l, mode) {
    if (!l) return "";
    if (mode === "integrations") {
      return l.ready ? tx("int.larkReadyInt", "已就绪：发给 {who}（以机器人身份）", { who: l.who || tx("int.larkLocalUser", "本机登录用户") }) : tx("int.larkProblemInt", "{problem}，当前不可用", { problem: l.problem });
    }
    return l.ready ? tx("int.larkReadySet", "发给 {who}（以机器人身份）", { who: l.who || tx("int.larkCliUser", "lark-cli 登录的人") }) : tx("int.larkProblemSet", "{problem}，所以不会发", { problem: l.problem });
  }

  function loadLarkStatus(sel, mode, fresh = false) {
    const apply = (l) => {
      const el = $(sel);
      if (el && l) el.textContent = formatLarkStatusText(l, mode);
    };
    if (!fresh && larkCache.data && Date.now() - larkCache.at < 60000) {
      apply(larkCache.data);
      return;
    }
    if (!fresh && larkCache.promise) {
      larkCache.promise.then(apply).catch(() => {});
      return;
    }
    const p = api(fresh ? "/api/super/lark?fresh" : "/api/super/lark").then((l) => {
      larkCache = { at: Date.now(), data: l, promise: null };
      apply(l);
      return l;
    }).catch(() => {
      larkCache.promise = null;
      return null;
    });
    if (!fresh) larkCache.promise = p;
  }

  function scheduleAutoWarmup() {
    const nbNeedsWarm = typeof needsNotebookWarmup === "function" && needsNotebookWarmup();
    if (!nbNeedsWarm && (autoCache.integrations || intWarmPromise) && (autoCache.settings || settingsWarmPromise)) return;
    const run = () => {
      if (document.hidden || isLoginVisible()) return;
      if (typeof warmNotebook === "function") warmNotebook();
      if (!autoCache.integrations) warmAutoIntegrations();
      if (!autoCache.settings) fetchSettingsCached().catch(() => null);
    };
    if (typeof requestIdleCallback === "function") requestIdleCallback(run, { timeout: 1200 });
    else setTimeout(run, 350);
  }

  let autoScrollRAF = 0;
  function cancelAutoScrollRestore() {
    if (autoScrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(autoScrollRAF);
      autoScrollRAF = 0;
    }
  }
  function prepAutoScrollBeforeRender(body, restore) {
    cancelAutoScrollRestore();
    if (!body) return;
    if ((!restore || !(restore.scrollTop > 0)) && body.scrollTop) {
      markProgrammaticScroll();
      body.scrollTop = 0;
    }
  }
  function restoreAutoScroll(body, restore) {
    if (!body || !restore || !(restore.scrollTop > 0)) return;
    cancelAutoScrollRestore();
    const targetTop = restore.scrollTop;
    const apply = () => {
      autoScrollRAF = 0;
      if (view !== "auto" || !body.isConnected) return;
      markProgrammaticScroll();
      body.scrollTop = targetTop;
    };
    if (typeof requestAnimationFrame === "function") {
      autoScrollRAF = requestAnimationFrame(apply);
    } else {
      apply();
    }
  }

  function renderAutoTabFromCache(body, tab, restore = null) {
    if (!body || !isAppPanelsLoaded()) return false;
    if (tab === "memory" && autoCache.memory) {
      const r = autoCache.memory;
      memData = r;
      applyAutoBodyMode(body, "memory");
      body._memSig = computeMemorySig(r);
      body._renderedTab = "memory";
      body._tabRendered = true;
      renderMemoryView(body, r, { preserveOpen: false, restore });
      restoreAutoScroll(body, restore);
      return true;
    }
    if (tab === "timers" && autoCache.timers) {
      const c = autoCache.timers;
      applyAutoBodyMode(body, "timers");
      body._timersSig = computeTimersSig(c);
      body._renderedTab = "timers";
      body._tabRendered = true;
      body.innerHTML = timersHTML(c.timers, c);
      restoreAutoScroll(body, restore);
      return true;
    }
    if (tab === "inbox" && autoCache.inbox) {
      const c = autoCache.inbox;
      applyAutoBodyMode(body, "inbox");
      body._inboxSig = computeInboxSig(c.triggers, c.threads);
      body._inboxRendered = true;
      body._renderedTab = "inbox";
      body._tabRendered = true;
      body.innerHTML = inboxHTML(c.triggers, c.threads);
      scheduleInboxOverflowSync(body);
      restoreAutoScroll(body, restore);
      setupInboxInfiniteScroll(body);
      return true;
    }
    if (tab === "integrations" && autoCache.integrations) {
      const c = autoCache.integrations;
      intPayload = c.intData;
      if (c.pluginsData) {
        pluginsPayload = c.pluginsData;
        renderSidePluginPages();
      }
      const plgLoading = !pluginsPayload && !!pluginsFetchPromise;
      applyAutoBodyMode(body, "integrations");
      body._intSig = JSON.stringify(c.intData);
      body._pluginsSig = plgSig(pluginsPayload, plgLoading);
      body._renderedTab = "integrations";
      body._tabRendered = true;
      body.innerHTML = integrationsHTML(c.intData, pluginsPayload, plgLoading);
      restoreAutoScroll(body, restore);
      return true;
    }
    if (tab === "settings" && autoCache.settings) {
      mountSettingsView(body, autoCache.settings.data);
      restoreAutoScroll(body, restore);
      return true;
    }
    return false;
  }

  function openAuto(restore = null) {
    autoTab = normalizeAutoTab(autoTab);
    store.set("autoTab", autoTab);
    memEditing = false;
    if (autoTab !== "memory") {
      cancelMemoryDeferredRender();
      clearMemoryHighlights();
      cancelMemorySearch();
      memQuery = "";
      memPreSearchOpen = null;
      memSearchRemote = null;
      clearMemInsUndo();
    }
    if (autoTab !== "inbox") {
      disconnectInboxObserver();
    }
    const body = $("#auto-body");
    const sameTabCached = body._renderedTab === autoTab && !!body._tabRendered
      && !(autoTab === "settings" && autoCache.settings && body._settingsSig !== computeSettingsSig(autoCache.settings.data));
    prepAutoScrollBeforeRender(body, restore);
    syncAutoTabsUI(autoTab);
    clearInterval(autoTimer);
    if (autoOpenRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(autoOpenRAF);
      autoOpenRAF = 0;
    }
    if (sameTabCached) {
      applyAutoBodyMode(body, autoTab);
      restoreAutoScroll(body, restore);
      if (autoTab === "inbox") setupInboxInfiniteScroll(body);
      if (autoTab === "timers") focusPendingTimerRow(body);
      if (autoTab === "memory") focusPendingMemoryCard(body);
      if (typeof requestAnimationFrame === "function") {
        autoOpenRAF = requestAnimationFrame(() => {
          autoOpenRAF = 0;
          if (view === "auto") loadAuto(null);
        });
      } else {
        loadAuto(null);
      }
    } else if (renderAutoTabFromCache(body, autoTab, restore)) {
      if (autoTab === "timers") focusPendingTimerRow(body);
      if (autoTab === "memory") focusPendingMemoryCard(body);
      if (typeof requestAnimationFrame === "function") {
        autoOpenRAF = requestAnimationFrame(() => {
          autoOpenRAF = 0;
          if (view === "auto") loadAuto(null);
        });
      } else {
        loadAuto(null);
      }
    } else {
      // Cold first load: keep existing layout width steady (do NOT toggle .is-integrations
      // before the new tab's DOM mounts) to guarantee zero cross-tab width jolt/flash.
      body._memSig = "";
      body._inboxSig = "";
      body._inboxRendered = false;
      body._timersSig = "";
      body._pluginsSig = "";
      body._intSig = "";
      body._settingsSig = "";
      body._settingsPlgSig = "";
      body._tabRendered = false;
      loadAuto(restore);
    }
    if ((autoTab !== "integrations" && !autoCache.integrations) || (autoTab !== "settings" && !autoCache.settings)) {
      scheduleAutoWarmup();
    }
    if (autoTab === "inbox") autoTimer = setInterval(() => { if (!document.hidden && !isLoginVisible()) loadAuto(); }, 4000);
    if (autoTab === "memory") autoTimer = setInterval(() => { if (!document.hidden && !memEditing && !isLoginVisible()) loadAuto(); }, 5000);
    if (autoTab === "integrations") autoTimer = setInterval(() => { if (!document.hidden && !$("#int-modal")?.open && !isLoginVisible()) loadAuto(); }, 25000);
  }

  function inboxTextId(id) {
    return "inbox-text-" + String(id ?? "").replace(/[^A-Za-z0-9_-]/g, "_");
  }
  function hasSelectionInside(root) {
    try {
      const sel = window.getSelection?.();
      if (!sel || !sel.toString()) return false;
      return !!(
        (sel.anchorNode && root.contains(sel.anchorNode))
        || (sel.focusNode && root.contains(sel.focusNode))
      );
    } catch { return false; }
  }
  function captureInboxScrollAnchor(body) {
    if (!body || body.clientHeight <= 0) return null;
    const scrollTop = body.scrollTop;
    if (scrollTop <= 0) return { scrollTop: 0, id: "", offset: 0 };
    const bodyTop = body.getBoundingClientRect().top;
    for (const row of body.querySelectorAll(".inbox-row")) {
      const rect = row.getBoundingClientRect();
      if (rect.bottom > bodyTop + 1) {
        return { scrollTop, id: row.dataset.inboxId || "", offset: rect.top - bodyTop };
      }
    }
    return { scrollTop, id: "", offset: 0 };
  }
  function restoreInboxScrollAnchor(body, anchor) {
    if (!body || !anchor || body.clientHeight <= 0) return;
    if (anchor.id) {
      const row = [...body.querySelectorAll(".inbox-row")].find((el) => el.dataset.inboxId === anchor.id);
      if (row) {
        const bodyTop = body.getBoundingClientRect().top;
        const rowTop = row.getBoundingClientRect().top;
        const target = Math.max(0, body.scrollTop + (rowTop - bodyTop) - anchor.offset);
        markProgrammaticScroll();
        body.scrollTop = target;
        return;
      }
    }
    if (anchor.scrollTop > 0) {
      markProgrammaticScroll();
      body.scrollTop = anchor.scrollTop;
    }
  }
  function syncInboxRow(row) {
    if (!row) return false;
    const id = String(row.dataset?.inboxId || "");
    const textEl = row.querySelector(".inbox-text");
    const btn = row.querySelector(".inbox-toggle");
    if (!id || !textEl || !btn) return false;
    const expanded = inboxExpanded.has(id);
    row.classList.toggle("is-expanded", expanded);
    const truncated = !expanded && textEl.clientHeight > 0 && textEl.scrollHeight > textEl.clientHeight + 1;
    const expandable = expanded || truncated;
    row.classList.toggle("is-expandable", expandable);
    btn.hidden = !expandable;
    btn.setAttribute("aria-expanded", expanded ? "true" : "false");
    const togTxt = expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开");
    btn.setAttribute("aria-label", `${togTxt} #${id}`);
    const lbl = btn.querySelector(".inbox-toggle-lbl");
    if (lbl) lbl.textContent = togTxt;
    return expandable;
  }
  function syncInboxRows(rows) {
    if (!rows || !rows.length) return;
    // Two-phase read-then-write batching prevents O(N) forced synchronous layout thrashing.
    const measured = [];
    for (const row of rows) {
      const id = String(row.dataset?.inboxId || "");
      const textEl = row.querySelector(".inbox-text");
      const btn = row.querySelector(".inbox-toggle");
      if (!id || !textEl || !btn) continue;
      const expanded = inboxExpanded.has(id);
      const truncated = !expanded && textEl.clientHeight > 0 && textEl.scrollHeight > textEl.clientHeight + 1;
      measured.push({ row, id, btn, expanded, expandable: expanded || truncated });
    }
    for (const m of measured) {
      m.row.classList.toggle("is-expanded", m.expanded);
      m.row.classList.toggle("is-expandable", m.expandable);
      m.btn.hidden = !m.expandable;
      m.btn.setAttribute("aria-expanded", m.expanded ? "true" : "false");
      const togTxt = m.expanded ? tx("common.collapse", "收起") : tx("common.expand", "展开");
      m.btn.setAttribute("aria-label", `${togTxt} #${m.id}`);
      const lbl = m.btn.querySelector(".inbox-toggle-lbl");
      if (lbl) lbl.textContent = togTxt;
    }
  }
  function syncInboxOverflow(root = $("#auto-body")) {
    if (!root) return;
    syncInboxRows([...root.querySelectorAll(".inbox-row")]);
  }
  let inboxOverflowRAF = 0;
  function cancelInboxOverflowSync() {
    if (inboxOverflowRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(inboxOverflowRAF);
      inboxOverflowRAF = 0;
    }
  }
  function scheduleInboxOverflowSync(root = $("#auto-body")) {
    if (!root) return;
    cancelInboxOverflowSync();
    const run = () => {
      inboxOverflowRAF = 0;
      if (view === "auto" && autoTab === "inbox") syncInboxOverflow(root);
    };
    if (typeof requestAnimationFrame === "function") {
      inboxOverflowRAF = requestAnimationFrame(run);
    } else {
      run();
    }
  }
  function filteredInboxTriggers(ts) {
    const list = Array.isArray(ts) ? ts : [];
    return inboxThread ? list.filter((t) => t.thread === inboxThread) : list;
  }
  function disconnectInboxObserver() {
    inboxObserverGen++;
    inboxLoadingMore = false;
    cancelInboxOverflowSync();
    if (inboxLoadMoreRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(inboxLoadMoreRAF);
      inboxLoadMoreRAF = 0;
    }
    if (inboxObserver) {
      try { inboxObserver.disconnect(); } catch {}
      inboxObserver = null;
    }
    if (inboxScrollFallbackCleanup) {
      try { inboxScrollFallbackCleanup(); } catch {}
      inboxScrollFallbackCleanup = null;
    }
  }
  function loadMoreInboxRows(body = $("#auto-body")) {
    if (inboxLoadingMore) return false;
    if (!body || view !== "auto" || autoTab !== "inbox" || !autoCache.inbox) return false;
    const shown = filteredInboxTriggers(autoCache.inbox.triggers);
    const gen = inboxObserverGen;
    if (inboxRenderLimit >= shown.length) {
      if (autoCache.inbox.nextBefore) {
        inboxRenderLimit += INBOX_PAGE_SIZE;
        inboxLoadingMore = true;
        loadAuto().finally(() => {
          if (gen === inboxObserverGen) inboxLoadingMore = false;
        });
        return true;
      }
      disconnectInboxObserver();
      return false;
    }
    inboxLoadingMore = true;
    const foot = body.querySelector?.("#inbox-feed-foot");
    if (inboxObserver && foot && typeof inboxObserver.unobserve === "function") {
      try { inboxObserver.unobserve(foot); } catch {}
    }
    const commit = () => {
      inboxLoadMoreRAF = 0;
      if (gen !== inboxObserverGen || view !== "auto" || autoTab !== "inbox" || !autoCache.inbox) {
        inboxLoadingMore = false;
        return;
      }
      const curShown = filteredInboxTriggers(autoCache.inbox.triggers);
      const prevLimit = Math.min(inboxRenderLimit, curShown.length);
      const nextLimit = Math.min(curShown.length, prevLimit + INBOX_PAGE_SIZE);
      if (nextLimit <= prevLimit) {
        inboxLoadingMore = false;
        disconnectInboxObserver();
        return;
      }
      inboxRenderLimit = nextLimit;
      const batch = curShown.slice(prevLimit, nextLimit);
      const ul = body.querySelector?.("#inbox-list");
      if (ul && typeof ul.insertAdjacentHTML === "function" && batch.length) {
        const beforeCount = ul.children ? ul.children.length : 0;
        const fmtCtx = buildInboxThreadFormatCtx(autoCache.inbox.triggers, autoCache.inbox.threads);
        ul.insertAdjacentHTML("beforeend", batch.map((t) => inboxRowHTML(t, fmtCtx)).join(""));
        const added = ul.children ? [...ul.children].slice(beforeCount) : [];
        if (added.length) syncInboxRows(added);
        else syncInboxOverflow(body);
      } else {
        const prevTop = body.scrollTop;
        body.innerHTML = inboxHTML(autoCache.inbox.triggers, autoCache.inbox.threads);
        syncInboxOverflow(body);
        markProgrammaticScroll();
        body.scrollTop = prevTop;
      }
      body._inboxSig = computeInboxSig(autoCache.inbox.triggers, autoCache.inbox.threads);
      const curFoot = body.querySelector?.("#inbox-feed-foot");
      const hasMore = curShown.length > inboxRenderLimit || !!autoCache.inbox.nextBefore;
      if (curFoot) {
        if (hasMore) {
          curFoot.setAttribute?.("data-inbox-sentinel", "more");
          curFoot.dataset.inboxSentinel = "more";
          curFoot.classList.remove("is-done");
          const st = curFoot.querySelector?.(".inbox-feed-status");
          if (st) st.textContent = tx("inbox.loadingMore", "正在加载更多…");
        } else {
          curFoot.removeAttribute?.("data-inbox-sentinel");
          delete curFoot.dataset.inboxSentinel;
          curFoot.classList.add("is-done");
          const st = curFoot.querySelector?.(".inbox-feed-status");
          if (st) st.textContent = tx("inbox.allShown", "已显示全部 {n} 条", { n: curShown.length });
        }
      }
      inboxLoadingMore = false;
      if (hasMore) {
        if (inboxObserver && curFoot && typeof inboxObserver.observe === "function") {
          try { inboxObserver.observe(curFoot); } catch {}
        } else {
          setupInboxInfiniteScroll(body);
        }
      } else {
        disconnectInboxObserver();
      }
    };
    if (typeof requestAnimationFrame === "function") {
      inboxLoadMoreRAF = requestAnimationFrame(commit);
    } else {
      commit();
    }
    return true;
  }
  function setupInboxInfiniteScroll(body = $("#auto-body")) {
    disconnectInboxObserver();
    if (!body || view !== "auto" || autoTab !== "inbox") return;
    const sentinel = body.querySelector?.('[data-inbox-sentinel="more"]');
    if (!sentinel) return;
    const gen = inboxObserverGen;
    if (typeof IntersectionObserver === "function") {
      inboxObserver = new IntersectionObserver((entries) => {
        if (gen !== inboxObserverGen) return;
        if (entries.some((e) => e.isIntersecting)) {
          loadMoreInboxRows(body);
        }
      }, {
        root: body,
        rootMargin: "0px 0px 240px 0px",
        threshold: 0,
      });
      inboxObserver.observe(sentinel);
    } else if (typeof body.addEventListener === "function") {
      const onScroll = () => {
        if (gen !== inboxObserverGen || inboxLoadingMore) return;
        if (body.scrollHeight - body.scrollTop - body.clientHeight <= 240) {
          loadMoreInboxRows(body);
        }
      };
      body.addEventListener("scroll", onScroll, { passive: true });
      inboxScrollFallbackCleanup = () => body.removeEventListener("scroll", onScroll);
      onScroll();
    }
  }
  function selectInboxThread(nextThread) {
    inboxLoadSeq++;
    inboxThread = String(nextThread || "");
    inboxRenderLimit = INBOX_PAGE_SIZE;
    if (inboxThread) inboxRoutesOpen = false;
    const body = $("#auto-body");
    if (!body) return;
    disconnectInboxObserver();
    body._inboxRendered = false;
    if (autoCache.inbox) {
      if (body.scrollTop) {
        markProgrammaticScroll();
        body.scrollTop = 0;
      }
      body._inboxSig = computeInboxSig(autoCache.inbox.triggers, autoCache.inbox.threads);
      body._inboxRendered = true;
      body._renderedTab = "inbox";
      body._tabRendered = true;
      body.innerHTML = inboxHTML(autoCache.inbox.triggers, autoCache.inbox.threads);
      scheduleInboxOverflowSync(body);
      setupInboxInfiniteScroll(body);
    } else {
      loadAuto();
    }
  }
  function toggleInboxRow(row, id, { animate = true } = {}) {
    const key = String(id ?? row?.dataset?.inboxId ?? "");
    if (!row || !key) return false;
    const textEl = row.querySelector(".inbox-text");
    const wasExpanded = inboxExpanded.has(key);
    if (textEl?._inboxAnim) {
      try { textEl._inboxAnim.cancel(); } catch {}
      textEl._inboxAnim = null;
      textEl.style.overflow = "";
    }
    row.classList.remove("is-collapsing");
    const reduceMotion = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const canAnim = animate && !reduceMotion && textEl && typeof textEl.animate === "function";
    const startH = canAnim ? textEl.getBoundingClientRect().height : 0;
    if (wasExpanded) {
      inboxExpanded.delete(key);
    } else {
      inboxExpanded.add(key);
      if (inboxExpanded.size > 200) inboxExpanded.delete(inboxExpanded.values().next().value);
    }
    syncInboxRow(row);
    if (canAnim && startH > 0) {
      const endH = textEl.getBoundingClientRect().height;
      if (Math.abs(endH - startH) > 1) {
        if (wasExpanded) row.classList.add("is-collapsing");
        else textEl.style.overflow = "hidden";
        const anim = textEl.animate(
          [{ height: startH + "px" }, { height: endH + "px" }],
          { duration: wasExpanded ? 160 : 190, easing: "cubic-bezier(.22, 1, .36, 1)" },
        );
        textEl._inboxAnim = anim;
        const done = () => {
          if (textEl._inboxAnim !== anim) return;
          textEl._inboxAnim = null;
          textEl.style.overflow = "";
          row.classList.remove("is-collapsing");
        };
        anim.finished.then(done, done);
      }
    }
    return !wasExpanded;
  }
  if (typeof ResizeObserver === "function" && $("#auto-body")) {
    let lastAutoW = 0, autoResizeRAF = 0;
    new ResizeObserver(() => {
      const body = $("#auto-body");
      if (!body || view !== "auto" || autoTab !== "inbox") return;
      const w = Math.round(body.clientWidth);
      if (w <= 0 || w === lastAutoW) return;
      lastAutoW = w;
      if (autoResizeRAF) return;
      autoResizeRAF = requestAnimationFrame(() => {
        autoResizeRAF = 0;
        if (view === "auto" && autoTab === "inbox") syncInboxOverflow(body);
      });
    }).observe($("#auto-body"));
  }

  function refreshInboxIfStale() {
    const body = $("#auto-body");
    if (!body || !isAppPanelsLoaded() || view !== "auto" || autoTab !== "inbox" || !autoCache.inbox) return;
    if (pickOpen && body.contains(pickOpen)) return;
    const { triggers, threads } = autoCache.inbox;
    const sig = computeInboxSig(triggers, threads);
    if (sig === body._inboxSig && body._inboxRendered && body._renderedTab === "inbox") return;
    if (hasSelectionInside(body)) return;
    const anchor = body._inboxRendered ? captureInboxScrollAnchor(body) : null;
    disconnectInboxObserver();
    applyAutoBodyMode(body, "inbox");
    body._inboxSig = sig;
    body._inboxRendered = true;
    body._renderedTab = "inbox";
    body._tabRendered = true;
    body.innerHTML = inboxHTML(triggers, threads);
    scheduleInboxOverflowSync(body);
    restoreInboxScrollAnchor(body, anchor);
    setupInboxInfiniteScroll(body);
  }
  function computeInboxSig(triggers, threads) {
    const activeWorkers = (sup.workers || []).filter((w) => !w.ended).map((w) => w.name);
    return JSON.stringify({
      t: triggers,
      th: threads,
      nextBefore: autoCache.inbox?.nextBefore || "",
      f: inboxThread,
      lim: inboxRenderLimit,
      w: activeWorkers,
      tm: triggers.map((x) => when(x.at)),
      thm: threads.map((x) => when(x.last_at)),
      lang: curLang(),
    });
  }
  function computeMemoryWorkerSig() {
    const ws = typeof allKnownWorkers === "function" ? allKnownWorkers() : (sup.workers || []);
    return ws.map((w) => w.name + ":" + (w.label || "") + ":" + workerStatus(w)).join("|");
  }
  function computeMemorySig(r) {
    const base = r?.version ? `${r.version}|dc=${r.done_count || 0}` : JSON.stringify(r);
    return base + "|" + curLang() + "|" + computeMemoryWorkerSig();
  }
  function computeTimersSig(c) {
    return JSON.stringify({
      t: c?.timers || [],
      rr: c?.routineRuns || null,
      ec: c?.endedCount || 0,
      el: c?.endedList || [],
      em: !!c?.endedHasMore,
    });
  }
  function computeSettingsSig(r) {
    const s = r?.settings || null;
    const ms = (state.machines || []).filter((m) => !m.hub)
      .map((m) => `${m.id}:${m.alias || ""}:${m.name || ""}:${m.local ? 1 : 0}:${m.online ? 1 : 0}:${m.home || ""}`);
    return JSON.stringify({ s, rd: r?.router_dir || "", m: ms, lang: curLang() });
  }
  function computeSettingsPlgSig(r) {
    const wm = r?.settings?.worker_machine || "";
    const pRec = pluginCatalogByMachine.get("") || { dir: "~/.calico/agents", plugins: [], errors: [] };
    const wRec = wm ? (pluginCatalogByMachine.get(wm) || { plugins: [] }) : pRec;
    return JSON.stringify({ pd: pRec.dir || "~/.calico/agents", p: pRec.plugins, e: pRec.errors, wp: wRec.plugins });
  }
  function mountSettingsView(body, r, sig = computeSettingsSig(r)) {
    applyAutoBodyMode(body, "settings");
    body._settingsSig = sig;
    body._settingsPlgSig = computeSettingsPlgSig(r);
    body._renderedTab = "settings";
    body._tabRendered = true;
    body.innerHTML = settingsHTML(r);
    bindSettings($("#settings-form"));
  }
  function patchSettingsPluginsInPlace(body, nextSet) {
    if (!isAppPanelsLoaded()) return false;
    const isPrefs = view === "prefs";
    const form = isPrefs ? $("#prefs-settings-form") : $("#settings-form");
    if (!body || !form || !form.isConnected) return false;
    if (!isPrefs && (view !== "auto" || autoTab !== "settings" || body._renderedTab !== "settings")) return false;
    const pRec = pluginCatalogByMachine.get("") || { dir: "~/.calico/agents", plugins: [], errors: [] };
    const box = form.querySelector?.("#eng-plugins-box");
    if (box) box.innerHTML = localPluginsListHTML();
    const dirPill = form.querySelector?.("[data-engine-plugins-sec] .eng-dir-pill");
    if (dirPill) dirPill.textContent = pRec.dir || "~/.calico/agents";
    const syncKind = (sel, html) => {
      if (!sel || pickOpen === sel || sel._html === html) return;
      const cur = sel.value;
      sel._html = html;
      sel.innerHTML = html;
      sel.value = cur;
      syncPick(sel);
    };
    if (form.router_kind) syncKind(form.router_kind, settingsRouterKindOptsHTML(form.router_kind.value));
    if (form.worker_kind) {
      const wm = form.worker_machine?.value ?? (nextSet?.settings?.worker_machine || "");
      syncKind(form.worker_kind, settingsWorkerKindOptsHTML(form.worker_kind.value, wm));
    }
    const ovMap = (nextSet?.settings?.engine_overrides && typeof nextSet.settings.engine_overrides === "object") ? nextSet.settings.engine_overrides : {};
    for (const [k, , defaultCmd] of ENGINE_OVERRIDE_ROWS) {
      const cmdEl = form["engine_override_cmd_" + k];
      if (!cmdEl) continue;
      const fileOv = builtinFileOverrideFor(k, "");
      const cmdVal = String(cmdEl.value || ovMap[k]?.command || "").trim();
      cmdEl.placeholder = fileOv
        ? tx("set.engineOverrideFilePh", "当前由文件覆盖：{cmd}（输入可在此接管）", { cmd: fileOv.command })
        : defaultCmd;
      const badge = cmdEl.closest?.(".eng-ov-main")?.querySelector?.(".eng-ov-badge");
      if (badge && !cmdVal) {
        badge.textContent = fileOv
          ? tx("set.engineOverrideFileTag", "文件：{file}", { file: fileOv.source_file || (k + ".json") })
          : tx("common.default", "默认");
      }
    }
    body._settingsPlgSig = computeSettingsPlgSig(autoCache.settings?.data || nextSet);
    return true;
  }

  async function loadAuto(restore = null) {
    const body = $("#auto-body");
    const targetTab = autoTab;
    const seq = ++autoLoadSeq;
    const captureKeepTop = (sameTab) => {
      if (restore || !sameTab) return null;
      const st = body.scrollTop;
      if (st <= 0 || body.clientHeight <= 0) return null;
      return { scrollTop: st, atBottom: body.scrollHeight - st - body.clientHeight <= AT_BOTTOM_PX };
    };
    const applyAfter = (keepTop) => {
      if (restore) restoreAutoScroll(body, restore);
      else if (keepTop && !keepTop.atBottom) { markProgrammaticScroll(); body.scrollTop = keepTop.scrollTop; }
    };
    try {
      const panelsP = isAppPanelsLoaded() ? null : ensureAppPanelsLoaded();
      if (targetTab === "inbox") {
        // Avoid tearing down the inbox DOM while the user is interacting with its dropdown.
        if (pickOpen && body.contains(pickOpen)) return;
        const iSeq = ++inboxLoadSeq;
        const current = () => seq === autoLoadSeq && iSeq === inboxLoadSeq && view === "auto" && autoTab === "inbox"
          && !(pickOpen && body.contains(pickOpen));
        const [r] = await Promise.all([api("/api/super/triggers", { etagKey: "inbox" }), panelsP]);
        // A partial response's ETag says nothing about older pages.
        if (r?.next_before) apiEtags.delete("inbox");
        if (!current() || !r) return;
        const data = r._notModified ? autoCache.inbox : r;
        if (!data) return;
        const threads = data.threads || [];
        let triggers = data.triggers || [];
        let nextBefore = (r._notModified ? data.nextBefore : data.next_before) || "";
        if (nextBefore) {
          let shown = filteredInboxTriggers(triggers).length;
          if (shown < inboxRenderLimit) triggers = triggers.slice();
          while (nextBefore && shown < inboxRenderLimit) {
            const page = await api("/api/super/triggers?before=" + encodeURIComponent(nextBefore));
            if (!current()) return;
            const rows = page.triggers || [];
            triggers.push(...rows);
            shown += filteredInboxTriggers(rows).length;
            nextBefore = page.next_before || "";
          }
        }
        autoCache.inbox = { triggers, threads, nextBefore };
        const sameInbox = !!body._inboxRendered && (!body._renderedTab || body._renderedTab === "inbox");
        const sig = computeInboxSig(triggers, threads);
        if (sig === body._inboxSig && sameInbox) {
          restoreAutoScroll(body, restore);
          return;
        }
        // Preserve active user text selection during background refreshes.
        if (!restore && sameInbox && hasSelectionInside(body)) return;
        const focusToggleId = sameInbox && document.activeElement && body.contains(document.activeElement)
          ? document.activeElement.closest?.("[data-inbox-toggle]")?.dataset?.inboxToggle || ""
          : "";
        const focusRoutesBtn = sameInbox && document.activeElement && body.contains(document.activeElement)
          && !!document.activeElement.closest?.('[data-act="inbox-routes-toggle"]');
        const anchor = !restore && sameInbox ? captureInboxScrollAnchor(body) : null;
        disconnectInboxObserver();
        applyAutoBodyMode(body, "inbox");
        body._inboxSig = sig;
        body._inboxRendered = true;
        body._renderedTab = "inbox";
        body._tabRendered = true;
        gmKeyed(body, ".inbox-row", () => { body.innerHTML = inboxHTML(triggers, threads); }, sameInbox);
        scheduleInboxOverflowSync(body);
        if (restore) restoreAutoScroll(body, restore);
        else restoreInboxScrollAnchor(body, anchor);
        setupInboxInfiniteScroll(body);
        if (focusToggleId) {
          const btn = [...body.querySelectorAll("[data-inbox-toggle]")].find((el) => el.dataset.inboxToggle === focusToggleId);
          if (btn && !btn.hidden) btn.focus?.({ preventScroll: true });
        } else if (focusRoutesBtn) {
          body.querySelector?.('[data-act="inbox-routes-toggle"]')?.focus?.({ preventScroll: true });
        }
        return;
      } else if (targetTab === "memory") {
        const [r] = await Promise.all([api("/api/super/memory?summary=1&include_done=0", { etagKey: "memory" }), panelsP]);
        if (seq !== autoLoadSeq || view !== "auto" || autoTab !== "memory" || memEditing) return;
        let nextData = r;
        if (r?._notModified) {
          if (!autoCache.memory) return;
          nextData = autoCache.memory;
        } else {
          // If server version changed, refresh cached files/done list cleanly.
          if (autoCache.memory?.version && nextData.version && autoCache.memory.version !== nextData.version) {
            memFileCache.clear();
            if (memDoneState.loaded) {
              memDoneState.version = "";
            }
          }
          autoCache.memory = nextData;
        }
        memData = nextData;
        const sig = computeMemorySig(nextData);
        if (sig !== body._memSig || body._renderedTab !== "memory" || !body.querySelector("#mem-content")) {
          const first = !body._memSig || body._renderedTab !== "memory";
          const keepTop = captureKeepTop(!first && !!body._tabRendered);
          applyAutoBodyMode(body, "memory");
          body._memSig = sig;
          body._renderedTab = "memory";
          body._tabRendered = true;
          renderMemoryView(body, memQuery.trim() && memSearchRemote ? buildRemoteSearchMemoryView(nextData, memSearchRemote) : nextData, {
            preserveOpen: !first && !memQuery.trim(),
            restore,
          });
          if (!memQuery.trim() && memDoneState.loaded && nextData.version && memDoneState.version !== nextData.version) {
            const doneFold = body.querySelector?.("details.mem-done[open]");
            if (doneFold) loadMoreDoneMemory(doneFold, { reset: true });
          }
          applyAfter(keepTop);
        } else if (restore) {
          restoreAutoScroll(body, restore);
        }
        return;
      } else if (targetTab === "timers") {
        // A pending focus may name an ended timer past the loaded pages: fetch every timer once, unpaged.
        const focusAll = !!pendingFocusTimerId;
        const [r, routines] = await Promise.all([
          focusAll ? api("/api/super/timers") : api("/api/super/timers?ended_limit=0", { etagKey: "timers" }),
          loadRecommendedRoutines().catch(() => null),
          panelsP,
        ]);
        if (seq !== autoLoadSeq || view !== "auto" || autoTab !== "timers") return;
        let cacheObj = autoCache.timers;
        if (r?._notModified) {
          if (!cacheObj) return;
        } else {
          const prevEndedLoaded = !!cacheObj?.endedLoaded;
          const prevEndedList = prevEndedLoaded && cacheObj.endedCount === (r.ended_count ?? 0) ? (cacheObj.endedList || []) : [];
          const hasEndedMeta = typeof r.ended_count === "number";
          const builtinList = Array.isArray(r.builtin_timers) ? r.builtin_timers : [];
          let routineRuns = (r.routine_runs && typeof r.routine_runs === "object") ? { ...r.routine_runs } : {};
          const builtinRoutines = {};
          for (const bt of builtinList) {
            if (!bt || !bt.kind) continue;
            if (Array.isArray(bt.runs) && bt.runs.length) routineRuns[bt.kind] = bt.runs;
            if (bt.config && typeof bt.config === "object") builtinRoutines[bt.kind] = bt.config;
          }
          cacheObj = {
            timers: r.timers || [],
            builtinRoutines: Object.keys(builtinRoutines).length ? builtinRoutines : null,
            routineRuns,
            activeCount: typeof r.active_count === "number" ? r.active_count : null,
            endedCount: hasEndedMeta ? r.ended_count : null,
            endedHasMore: hasEndedMeta ? (prevEndedList.length > 0 ? prevEndedList.length < r.ended_count : !!r.ended_has_more) : false,
            endedList: prevEndedList,
            endedLoaded: prevEndedList.length > 0,
          };
          if (focusAll) {
            // Same shape as every ended page loaded, so later paged loads keep it.
            const ended = cacheObj.timers.filter((t) => !t.enabled);
            Object.assign(cacheObj, { timers: cacheObj.timers.filter((t) => t.enabled), endedCount: ended.length, endedHasMore: false, endedList: ended, endedLoaded: true });
          }
          autoCache.timers = cacheObj;
        }
        cacheObj.routines = routines || (cacheObj.builtinRoutines ? recommendedRoutinesFrom(cacheObj.builtinRoutines) : recommendedRoutinesFrom(recommendedBaseSnapshot()));
        const sig = computeTimersSig(cacheObj);
        if (sig === body._timersSig && body._renderedTab === "timers" && body._tabRendered) {
          restoreAutoScroll(body, restore);
          focusPendingTimerRow(body, focusAll);
          return;
        }
        const sameTimers = body._renderedTab === "timers" && !!body._tabRendered;
        const keepTop = captureKeepTop(sameTimers);
        const endedOpen = body._renderedTab === "timers" && !!body.querySelector("details[data-ended-timers][open]");
        const liveRecFold = body._renderedTab === "timers" ? body.querySelector("#tm-rec-fold") : null;
        if (liveRecFold) recommendedFoldOpen = !!liveRecFold.open;
        if (body._renderedTab === "timers") {
          body.querySelectorAll?.("details[data-tm-runs-key]").forEach((d) => {
            const rk = d.dataset?.tmRunsKey;
            if (!rk) return;
            if (d.open) timerRunsOpen.add(rk);
            else timerRunsOpen.delete(rk);
          });
        }
        applyAutoBodyMode(body, "timers");
        body._timersSig = sig;
        body._renderedTab = "timers";
        body._tabRendered = true;
        gmKeyed(body, ".tm-row,#tm-recommended", () => {
          body.innerHTML = timersHTML(cacheObj.timers, cacheObj);
          if (endedOpen) { const d = body.querySelector("details[data-ended-timers]"); if (d) d.open = true; }
        }, sameTimers, ".tm-row-meta");
        applyAfter(keepTop);
        focusPendingTimerRow(body, focusAll);
      } else if (targetTab === "integrations") {
        fetchAutoPlugins();
        const [r] = await Promise.all([
          intWarmPromise
            ? intWarmPromise.then((c) => c?.intData || API_NOT_MODIFIED)
            : api("/api/super/integrations", { etagKey: "integrations" }),
          panelsP,
        ]);
        if (seq !== autoLoadSeq || view !== "auto" || autoTab !== "integrations") return;
        const nextInt = r?._notModified ? (autoCache.integrations?.intData || intPayload) : r;
        if (!nextInt) return;
        const advOpen = body._renderedTab === "integrations" && !!body.querySelector("#int-adv-fold[open]");
        const focusedWebhook = document.activeElement?.id === "int-adv-webhook";
        const draftWebhook = focusedWebhook ? document.activeElement.value : null;
        intPayload = nextInt;
        autoCache.integrations = { intData: nextInt, pluginsData: pluginsPayload };
        const plgLoading = !pluginsPayload && !!pluginsFetchPromise;
        const sig = JSON.stringify(nextInt);
        const pSig = plgSig(pluginsPayload, plgLoading);
        if (!focusedWebhook) {
          if (sig !== body._intSig || body._renderedTab !== "integrations" || !body._tabRendered) {
            const sameInt = body._renderedTab === "integrations" && !!body._tabRendered;
            const keepTop = captureKeepTop(sameInt);
            applyAutoBodyMode(body, "integrations");
            body._intSig = sig;
            body._pluginsSig = pSig;
            body._renderedTab = "integrations";
            body._tabRendered = true;
            gmKeyed(body, ".int-card", () => {
              body.innerHTML = integrationsHTML(nextInt, pluginsPayload, plgLoading);
              if (advOpen) {
                const d = body.querySelector("#int-adv-fold");
                if (d) d.open = true;
                loadLarkStatus("#int-adv-lark-who", "integrations", false);
              }
            }, sameInt, ".int-foot");
            applyAfter(keepTop);
          } else {
            if (pSig !== body._pluginsSig) patchLocalPluginsSection(body, pluginsPayload, plgLoading);
            if (restore) restoreAutoScroll(body, restore);
          }
        } else if (draftWebhook !== null && $("#int-adv-webhook")) {
          $("#int-adv-webhook").value = draftWebhook;
        }
      } else {
        const localPlgP = loadAgentPlugins("", false);
        const [nextSet] = await Promise.all([fetchSettingsCached(), panelsP]);
        if (seq !== autoLoadSeq || view !== "auto" || autoTab !== "settings") return;
        if (!nextSet) return;
        const wm = nextSet.settings?.worker_machine || "";
        const sig = computeSettingsSig(nextSet);
        const sameSettings = body._renderedTab === "settings" && !!body._tabRendered;
        if (sig !== body._settingsSig || !sameSettings) {
          if (!sameSettings || !(pickOpen && body.contains(pickOpen))) {
            const keepTop = captureKeepTop(sameSettings);
            mountSettingsView(body, nextSet, sig);
            applyAfter(keepTop);
          }
        } else {
          if (computeSettingsPlgSig(nextSet) !== body._settingsPlgSig) patchSettingsPluginsInPlace(body, nextSet);
          if (restore) restoreAutoScroll(body, restore);
        }
        const plgTasks = [localPlgP];
        if (wm) plgTasks.push(loadAgentPlugins(wm, false));
        Promise.all(plgTasks).then(() => {
          if (seq !== autoLoadSeq || view !== "auto" || autoTab !== "settings") return;
          const curData = autoCache.settings?.data || nextSet;
          if (computeSettingsPlgSig(curData) !== body._settingsPlgSig) patchSettingsPluginsInPlace(body, curData);
        }).catch(() => {});
      }
    } catch (err) {
      if (err?.aborted) return;
      pendingFocusTimerId = "";
      body._inboxSig = ""; body._inboxRendered = false; body._tabRendered = false;
      body.innerHTML = `<p class="panel-intro">${esc(err.message)}</p>`;
    }
  }
