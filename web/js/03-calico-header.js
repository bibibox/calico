  // ───────────────────────────── Calico (super-agent) view
  let superSig = "";
  let chpOptimisticHandover = false, chpOptimisticTimer = 0;
  let chpPendingModelName = "";
  function chpStartOptimisticHandover() {
    chpOptimisticHandover = true;
    if (chpOptimisticTimer) clearTimeout(chpOptimisticTimer);
    chpOptimisticTimer = setTimeout(() => {
      chpOptimisticHandover = false;
      chpOptimisticTimer = 0;
      chpSig = "";
      chpPopSig = "";
      renderCalicoHead();
      renderRouterPendingBars();
    }, 15000);
  }
  function chpClearOptimisticHandover() {
    if (chpOptimisticTimer) { clearTimeout(chpOptimisticTimer); chpOptimisticTimer = 0; }
    chpOptimisticHandover = false;
  }
  function renderRouterPendingBars(onBeforeCalicoMutate) {
    const r = sup.router || {};
    if (!(r.alive && r.pending)) chpPendingModelName = "";
    // Model/settings switches now hand over seamlessly in the background without an amber top banner.
    const colBar = $("#calico-pending-bar");
    const setBar = $("#settings-pending-bar");
    const calicoChromeChanged = !!(colBar && (!colBar.hidden || colBar._html));
    const applyCalicoBars = () => {
      if (colBar) {
        colBar.hidden = true;
        colBar.classList?.remove("is-handover");
        if (colBar._html) { colBar._html = ""; colBar.innerHTML = ""; }
      }
    };
    if (calicoChromeChanged) {
      if (typeof onBeforeCalicoMutate === "function") {
        onBeforeCalicoMutate();
        applyCalicoBars();
      } else {
        preserveCalicoChromeAnchor(applyCalicoBars);
        syncCalicoTopHeight();
      }
    }
    if (setBar) {
      setBar.hidden = true;
      setBar.classList?.remove("is-handover");
      if (setBar._html) { setBar._html = ""; setBar.innerHTML = ""; }
    }
    if (toastHost?.children?.length > 0) syncToastTopOffset(toastHost);
    return calicoChromeChanged;
  }
  async function renderRouterModel(r) {
    const el = $("#router-model");
    if (!el) return;
    const key = [r.kind, r.model, r.effort].join("|");
    if (el._key === key) return;
    el._key = key;
    let model = r.model;
    if (!model && r.kind) {
      if (cachePreAuth) { el._key = ""; return; }
      const kind = normModelKind(r.kind);
      const cached = modelInfoResolved[kind + "@"];
      if (cached) {
        model = cached.default || "";
      } else {
        el.innerHTML = "";
        el.title = "";
        model = (await modelsFor(kind, "", { passive: true })).default || "";
      }
    }
    if (el._key !== key) return;
    const parts = [];
    if (model) {
      const fm = friendlyModelDisplay(model, { info: r.kind ? modelInfoResolved[normModelKind(r.kind) + "@"] : null, kind: r.kind, effort: r.effort, keepEffortInName: !r.effort });
      parts.push(esc(fm.name || model.split("/").pop()) + (r.model ? "" : esc(tx("common.defaultParen", "（默认）"))));
    }
    if (r.effort) parts.push(esc(tx("effort.prefix", "思考 {v}", { v: EFFORT_LABEL[r.effort] || r.effort })));
    el.innerHTML = parts.join(" · ");
    el.title = tx("calico.modelTitle", "Calico 自己用的模型{model}{effort}（设置 → Calico 与派活）", { model: model ? tx("calico.modelColon", "：{model}", { model }) : "", effort: r.effort ? tx("calico.effortComma", "，思考强度 {effort}", { effort: r.effort }) : "" });
    syncQuotaContext();
    renderCalicoHead();
  }

  const CHP_NUDGE_PCT = 75;
  const CHP_RING_C = 2 * Math.PI * 6;
  const CHP_DONE_WINDOW_MS = 90000;
  let chpSig = "", chpPopSig = "", chpPopSecs = [], chpOpen = false, chpInitBound = false, chpMaintOpen = false;
  let chpModelsInfo = null, chpModelsKind = "";
  let chpModelsLoading = false, chpModelsErr = false, chpModelsSeq = 0;
  let chpSettingsBase = null, chpSettingsLoaded = false, chpSettingsLoading = false;
  let chpSettingsStale = false, chpSettingsDirty = false, chpSettingsSeq = 0, chpSettingsInflight = null;
  let chpSettingsRouterModel = null, chpSettingsRouterKind = null, chpSettingsRouterPending = null;
  let chpSettingsHandledKey = "";
  let chpBusy = false, chpModelSaving = null, chpEffortSaving = null;
  let chpHandoverDoneAt = 0, chpPrevHandover = false;
  let chpReposRaf = 0;
  let chpEngines = null, chpEnginesLoaded = false;
  let chpEnginePreview = "", chpPreviewInfo = null, chpPreviewKind = "", chpPreviewModel = "";
  let chpPreviewEffort = "", chpPreviewEffortTouched = false;
  let chpPreviewLoading = false, chpPreviewErr = false, chpPreviewSeq = 0;
  let chpEngineSaving = false, chpEngineCanceling = false, chpRestoringPrimary = false, chpEngineErr = "", chpEngineBusyForce = false, chpEngineMenuOpen = false;
  function chpFocusEl(el) {
    if (el && typeof el.focus === "function" && !el.disabled) {
      try { el.focus({ preventScroll: true }); } catch { try { el.focus(); } catch {} }
    }
  }

  const CHP_ENGINE_SHORT = { claude: "Claude", codex: "Codex", antigravity: "Antigravity", cursor: "Cursor", pi: "Pi", omp: "Oh My Pi" };

  const chpPopEl = () => $("#calico-head-pop");
  const chpBtnEl = () => $("#calico-head-btn");
  const chpClampPct = (v) => { const n = Number(v) || 0; return Math.max(0, Math.min(100, Math.round(n))); };
  function chpCompactTokens(n) {
    n = Number(n) || 0;
    if (n >= 1_000_000) { const v = n / 1_000_000; return (v >= 10 ? Math.round(v) : Math.round(v * 10) / 10) + "M"; }
    if (n >= 1000) return Math.round(n / 1000) + "k";
    return String(n);
  }
  function chpCssEsc(v) {
    try { if (typeof CSS !== "undefined" && typeof CSS.escape === "function") return CSS.escape(String(v)); } catch {}
    return String(v).replace(/["\\]/g, "\\$&");
  }
  function chpPopShown(pop) {
    if (!pop) return false;
    if (pop.classList && pop.classList.contains("chp-fallback-open")) return true;
    return isPopoverShown(pop);
  }
  function supportsChpNativeAnchor() {
    return supportsNativeAnchorPositioning();
  }
  const chpKindKey = (k) => (k === "antigravity" ? "agy" : k === "cursor-agent" ? "cursor" : k === "oh-my-pi" ? "omp" : (k || "claude"));
  const chpRouterKindKey = (k) => (k ? chpKindKey(k) : "");
  const chpHasRouterSnap = (r) => !!(r && (r.kind || r.model || r.status || r.alive || r.pending));
  const chpRouterSyncKey = (r) => {
    r = r || {};
    return [chpRouterKindKey(r.kind || ""), typeof r.model === "string" ? r.model : "", r.pending ? 1 : 0].join("|");
  };
  function chpCancelSettingsRefresh() {
    chpSettingsSeq++;
    chpSettingsLoading = false;
    chpSettingsInflight = null;
  }
  function chpSyncSettingsBase(settings, router = sup.router) {
    if (!settings || typeof settings !== "object") return;
    chpSettingsBase = { ...settings };
    chpSettingsLoaded = true;
    chpSettingsLoading = false;
    chpSettingsInflight = null;
    chpSettingsStale = false;
    chpSettingsDirty = false;
    chpSettingsHandledKey = "";
    const r = router || {};
    if (chpHasRouterSnap(r)) {
      chpSettingsRouterModel = typeof r.model === "string" ? r.model : "";
      chpSettingsRouterKind = chpRouterKindKey(r.kind || "");
      chpSettingsRouterPending = !!r.pending;
    } else {
      chpSettingsRouterModel = null;
      chpSettingsRouterKind = null;
      chpSettingsRouterPending = null;
    }
  }
  function chpInvalidateSettingsCache(opts = {}) {
    chpCancelSettingsRefresh();
    chpSettingsDirty = true;
    if (opts.stale) chpSettingsStale = true;
    if (opts.engines) chpEnginesLoaded = false;
  }
  function chpSettingsDrifted(r = sup.router) {
    if (!chpSettingsLoaded || !chpSettingsBase) return false;
    if (chpSettingsStale) return true;
    r = r || {};
    const settingsModel = typeof chpSettingsBase.router_model === "string" ? chpSettingsBase.router_model : "";
    const settingsKind = chpRouterKindKey(chpSettingsBase.router_kind || "");
    const runningModel = typeof r.model === "string" ? r.model : "";
    const runningKind = chpRouterKindKey(r.kind || "");
    const pending = !!r.pending;
    if (chpSettingsRouterModel !== null && runningModel !== chpSettingsRouterModel && runningModel !== settingsModel) {
      return true;
    }
    if (chpSettingsRouterKind && runningKind && runningKind !== chpSettingsRouterKind && runningKind !== settingsKind) {
      return true;
    }
    if (chpSettingsRouterPending === true && !pending && runningModel !== settingsModel) {
      return true;
    }
    return false;
  }
  function chpUseSettingsBase(r = sup.router) {
    if (r && r.fallback_active) return false;
    return chpSettingsLoaded && !!chpSettingsBase && !chpSettingsDrifted(r);
  }
  function chpResolvedCheckedModel(r = sup.router) {
    r = r || {};
    if (chpUseSettingsBase(r)) {
      return typeof chpSettingsBase.router_model === "string" ? chpSettingsBase.router_model : "";
    }
    return typeof r.model === "string" ? r.model : "";
  }
  const CHP_EFFORT_DOWNGRADE = {
    ultra: ["max", "xhigh", "high", "medium", "low"],
    max: ["xhigh", "high", "medium", "low"],
    xhigh: ["high", "medium", "low"],
    high: ["medium", "low"],
    medium: ["low"],
  };
  function chpAlignEffort(rawEffort, choices) {
    if (!Array.isArray(choices) || choices.length === 0) return "";
    const norm = normalizeEffortValue(rawEffort);
    if (!norm) return "";
    const exact = choices.find((c) => normalizeEffortValue(c) === norm);
    if (exact) return exact;
    const chain = CHP_EFFORT_DOWNGRADE[norm];
    if (chain) {
      for (const cand of chain) {
        const hit = choices.find((c) => normalizeEffortValue(c) === cand);
        if (hit) return hit;
      }
    }
    return "";
  }
  // Thinking effort picked in the header popover: saved settings win (an empty
  // string or omitted omitempty field means 默认), the live router value is only
  // the fallback before the first /api/super/settings refresh or when the
  // settings snapshot drifted.
  function chpResolvedEffort(r = sup.router) {
    r = r || {};
    if (chpUseSettingsBase(r)) {
      return normalizeEffortValue(typeof chpSettingsBase.router_effort === "string" ? chpSettingsBase.router_effort : "");
    }
    const raw = ((chpSettingsBase && chpSettingsBase.router_effort) || r.effort || "");
    return normalizeEffortValue(raw);
  }
  function chpCurrentKind() {
    const r = sup.router || {};
    const raw = (chpUseSettingsBase(r) && chpSettingsBase.router_kind) || r.kind || (chpSettingsBase && chpSettingsBase.router_kind) || "claude";
    return chpKindKey(raw);
  }
  const chpWebKindOf = (k) => (k === "agy" ? "antigravity" : k === "cursor-agent" ? "cursor" : k === "oh-my-pi" ? "omp" : (k || "claude"));
  function chpCurrentWebKind() {
    const r = sup.router || {};
    const fromSettings = chpUseSettingsBase(r) && chpSettingsBase.router_kind;
    if (fromSettings) return chpWebKindOf(fromSettings);
    return chpWebKindOf(r.kind || (chpSettingsBase && chpSettingsBase.router_kind) || "claude");
  }
  function chpEngineLabel(webKind) {
    const wk = webKind ? chpWebKindOf(webKind) : "";
    const e = (chpEngines || []).find((x) => x && x.kind === wk);
    return (e && e.label) || CHP_ENGINE_SHORT[wk] || webKind;
  }

  async function ensureChpEngines(force) {
    if (chpEnginesLoaded && !force) return chpEngines;
    try {
      const data = await api("/api/super/engines");
      chpEngines = Array.isArray(data && data.engines) ? data.engines : [];
      chpEnginesLoaded = true;
    } catch {
      chpEngines = [];
    }
    chpPopSig = "";
    if (chpOpen) renderCalicoHeadPop();
    return chpEngines;
  }

  // Single source of truth for the trigger's dot + human-readable status.
  function chpHeadState(r) {
    const pct = chpClampPct(r && r.context);
    const handover = !!(r && r.handover) || chpOptimisticHandover;
    if (handover) {
      return { dot: "working", human: tx("calico.head.handoverBusy", "正在整理记忆…"), active: true, warn: false, pct, handover: true };
    }
    if (routerAuthBlocked(r)) return { ...routerOutageHead(r), active: false, warn: false, pct, handover: false };
    const st = (r && r.status) || "idle";
    if (st === "working" || st === "waiting") {
      if (r && r.health === "stuck") {
        return { dot: "error", human: tx("calico.head.stuck", "疑似卡住"), active: true, warn: false, health: "stuck", pct, handover: false };
      }
      if (r && r.health === "slow") {
        return { dot: "warn", human: tx("calico.head.slow", "处理较久"), active: true, warn: false, health: "slow", pct, handover: false };
      }
      if (r && r.turn_kind === "background") {
        return { dot: "working", human: tx("calico.head.background", "后台处理中"), active: false, warn: false, pct, handover: false };
      }
      return { dot: "working", human: tx("calico.head.thinking", "在想…"), active: true, warn: false, pct, handover: false };
    }
    if (st === "starting" || st === "dreaming") {
      if (st === "starting" && r && r.turn_kind === "background") {
        return { dot: calicoDot(st), human: tx("calico.head.background", "后台处理中"), active: false, warn: false, pct, handover: false };
      }
      return { dot: calicoDot(st), human: calicoStatus(st), active: true, warn: false, pct, handover: false };
    }
    if (st === "blocked") {
      return { dot: "blocked", human: calicoStatus("blocked"), active: false, warn: false, pct, handover: false };
    }
    if (st === "failed") {
      return { dot: "failed", human: calicoStatus("failed"), active: false, warn: false, pct, handover: false };
    }
    let n = 0, retrying = false, waiting = false;
    for (const w of sup.workers || []) {
      if (w.ended) continue;
      const status = workerStatus(w);
      if (status === "working" || status === "starting") n++;
      else if (status === "retrying") retrying = true;
      else if (status === "waiting") waiting = true;
    }
    const alive = !!(r && r.alive);
    const warn = alive && pct >= CHP_NUDGE_PCT;
    if (n > 0) {
      return { dot: "running", human: tx("calico.head.tasksRunning", "{n} 个任务在跑", { n }), active: true, warn, pct, handover: false };
    }
    if (retrying || waiting) {
      const dot = retrying ? "retrying" : "waiting";
      return { dot, human: STATUS_LABEL[dot], active: true, warn, pct, handover: false };
    }
    if (sup.paused) {
      return { dot: "idle", human: tx("calico.head.paused", "已暂停"), active: false, warn, pct, handover: false };
    }
    const outage = routerOutageHead(r);
    if (outage) return { ...outage, active: false, warn: false, pct, handover: false };
    if (r?.error?.code === "quota") {
      return { dot: "error", human: stopKindLabel("quota"), active: false, warn: false, pct, handover: false };
    }
    if (!alive) {
      return { dot: "asleep", human: tx("calico.head.asleep", "休眠中"), active: false, warn: false, pct, handover: false };
    }
    return { dot: "online", human: tx("calico.head.online", "在线"), idle: true, active: false, warn, pct, handover: false };
  }

  const chpWarmCatalogKeys = new Set();
  function chpCandidateKinds(r, primaryKind = "") {
    const setObj = (chpSettingsLoaded && chpSettingsBase) || autoCache?.settings?.data?.settings || null;
    const preferSet = !!(setObj?.router_kind) && !r?.fallback_active && (!chpSettingsLoaded || !chpSettingsDrifted(r));
    const raw = preferSet
      ? [primaryKind, setObj.router_kind, r?.kind || "", onb.data?.current || ""]
      : [primaryKind, r?.kind || "", setObj?.router_kind || "", onb.data?.current || ""];
    const out = [];
    for (const k of raw) {
      const nk = chpRouterKindKey(k);
      if (nk && !out.includes(nk)) out.push(nk);
    }
    return out;
  }
  function chpCatalogForKind(k) {
    if (!k) return null;
    const nk = typeof normModelKind === "function" ? normModelKind(k) : k;
    for (const info of [
      chpModelsKind === k ? chpModelsInfo : null,
      chpModelsKind === nk ? chpModelsInfo : null,
      modelInfoResolved[k + "@"],
      modelInfoResolved[nk + "@"],
      onbModelInfo(chpWebKindOf(k)),
    ]) {
      if (info && Array.isArray(info.models) && info.models.length) return info;
    }
    return null;
  }
  function chpResolveModelLabel(rawId, r, opts = {}) {
    const id = String(rawId || "").trim();
    if (!id) return "";
    const kinds = chpCandidateKinds(r, opts.primaryKind || "");
    const sepEffort = normalizeEffortValue(opts.effort);
    const keepEff = !sepEffort;
    for (const k of kinds) {
      const info = chpCatalogForKind(k);
      const hit = info?.models?.find((m) => m && m.id === id && (m.label || m.displayName || m.display_name));
      if (hit) return friendlyModelDisplay(id, { info, kind: k, effort: sepEffort, keepEffortInName: keepEff }).name;
    }
    for (const info of Object.values(modelInfoResolved)) {
      const hit = info?.models?.find((m) => m && m.id === id && (m.label || m.displayName || m.display_name));
      if (hit) return friendlyModelDisplay(id, { info, effort: sepEffort, keepEffortInName: keepEff }).name;
    }
    if (!cachePreAuth && typeof modelsFor === "function") {
      for (const k of kinds) {
        const nk = typeof normModelKind === "function" ? normModelKind(k) : k;
        if (hasModelCatalog(modelInfoResolved[nk + "@"])) continue;
        const warmKey = `${nk}|${id}`;
        if (chpWarmCatalogKeys.has(warmKey)) continue;
        chpWarmCatalogKeys.add(warmKey);
        modelsFor(nk, "", { passive: true }).then((info) => {
          if (hasModelCatalog(info)) renderCalicoHead();
        }).catch(() => {});
      }
    }
    return friendlyModelDisplay(id, { effort: sepEffort, keepEffortInName: keepEff }).name;
  }
  function chpQueuedSwitch(r = sup.router) {
    const ps = r && r.pending_switch;
    return ps && typeof ps === "object" && typeof ps.kind === "string" && ps.kind ? ps : null;
  }
  function chpQueuedSwitchSig(ps) {
    if (!ps) return "";
    return [ps.kind || "", ps.label || "", ps.model || "", ps.effort || "", ps.effort_explicit ? 1 : 0, ps.queued_at || ""].join("~");
  }
  function chpQueuedSwitchTarget(ps, r = sup.router) {
    if (!ps || !ps.kind) return "";
    const parts = [];
    const engName = (ps.label && String(ps.label).trim()) || chpEngineLabel(ps.kind);
    if (engName) parts.push(engName);
    const eff = normalizeEffortValue(ps.effort || "");
    const modelLbl = ps.model ? chpResolveModelLabel(ps.model, r, { primaryKind: ps.kind, effort: eff }) : "";
    if (modelLbl) parts.push(modelLbl);
    const effLbl = eff ? chpHeadEffortLabel(eff) : "";
    if (effLbl) {
      const escRe = (s) => new RegExp("\\(" + s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\)\\s*$", "i");
      const inModel = modelLbl && (escRe(eff).test(modelLbl) || (effLbl !== eff && escRe(effLbl).test(modelLbl)));
      if (!inModel) parts.push(effLbl);
    }
    return parts.join(" · ");
  }
  function chpHeadEngineKind(r) {
    const ps = !(r && (r.handover || chpOptimisticHandover)) ? chpQueuedSwitch(r) : null;
    const kinds = chpCandidateKinds(r, ps ? ps.kind : "");
    if (!kinds.length) return "";
    for (const k of kinds) {
      const raw = String(k || "").trim().toLowerCase();
      const alias = KIND_GLYPH_ALIAS[raw] || raw;
      if ((alias && GLYPHS[alias]) || (raw && pluginById.has(raw)) || inferBrandGlyphKey(raw)) return k;
    }
    return kinds[0];
  }
  function chpHeadEffort(r) {
    r = r || {};
    if (r.alive && r.pending) return "";
    if (!(r.handover || chpOptimisticHandover) && chpQueuedSwitch(r)) return "";
    const raw = r.alive
      ? (typeof r.effort === "string" ? r.effort : (chpUseSettingsBase(r) ? chpSettingsBase.router_effort : ""))
      : ((chpUseSettingsBase(r) && typeof chpSettingsBase.router_effort === "string" ? chpSettingsBase.router_effort : "") || r.effort || "");
    const eff = String(raw || "").trim().toLowerCase();
    if (!eff || eff === "default") return "";
    return eff;
  }
  function chpHeadEffortLabel(rawEffort) {
    const eff = String(rawEffort || "").trim().toLowerCase();
    if (!eff || eff === "default") return "";
    return EFFORT_LABEL[eff] || eff;
  }
  function chpPendingTargetName(r) {
    if (chpPendingModelName) return chpPendingModelName;
    const setObj = (chpSettingsLoaded && chpSettingsBase) || autoCache?.settings?.data?.settings;
    const targetModel = setObj && typeof setObj.router_model === "string" ? setObj.router_model : null;
    if (targetModel === null || targetModel === (r?.model || "")) return "";
    if (targetModel === "") return tx("calico.head.modelDefault", "默认模型");
    return chpResolveModelLabel(targetModel, r, { primaryKind: setObj.router_kind || r?.kind || "claude" });
  }
  function chpHeadModelText(r) {
    r = r || {};
    const ps = !(r.handover || chpOptimisticHandover) ? chpQueuedSwitch(r) : null;
    if (ps) {
      const target = chpQueuedSwitchTarget(ps, r);
      if (target) return tx("calico.head.engineQueuedSub", "本轮后切至 {target}", { target });
    }
    if (r.alive && r.pending) {
      const pendingName = chpPendingTargetName(r);
      if (pendingName) {
        return (r.handover || chpOptimisticHandover)
          ? tx("calico.head.modelSwitchingSub", "正在切换至 {name}…", { name: pendingName })
          : tx("calico.head.modelPendingSub", "已选 {name} · 空闲后生效", { name: pendingName });
      }
    }
    const kinds = chpCandidateKinds(r);
    const primaryKind = kinds[0] || "";
    let defId = "";
    for (const k of kinds) {
      const info = chpCatalogForKind(k);
      if (info?.default) { defId = info.default; break; }
    }
    const rawId = (r.alive ? r.model : (chpResolvedCheckedModel(r) || r.model)) || r.model || chpResolvedCheckedModel(r) || onb.data?.model || defId || "";
    if (!rawId) return primaryKind ? tx("calico.head.modelDefault", "默认模型") : "";
    return chpResolveModelLabel(rawId, r, { primaryKind, effort: chpHeadEffort(r) });
  }
  function chpHeadRawModelId(r) {
    r = r || {};
    const kinds = chpCandidateKinds(r);
    let defId = "";
    for (const k of kinds) {
      const info = chpCatalogForKind(k);
      if (info?.default) { defId = info.default; break; }
    }
    return (r.alive ? r.model : (chpResolvedCheckedModel(r) || r.model)) || r.model || chpResolvedCheckedModel(r) || onb.data?.model || defId || "";
  }

  function renderCalicoHead(r) {
    const btn = chpBtnEl(), dot = $("#calico-head-dot"), human = $("#calico-head-human");
    const engEl = $("#calico-head-eng"), modelEl = $("#calico-head-model"), effortEl = $("#calico-head-effort");
    const nudge = $("#calico-head-nudge"), nudgePct = $("#calico-head-nudge-pct");
    const ringFill = $("#calico-head-ring-fill"), ringSvg = $("#calico-head-ring");
    if (!btn || !dot || !human) return;
    r = r || (sup.router || {});
    chpHandleLiveRouter(r);
    if (r.handover) {
      chpClearOptimisticHandover();
      chpPrevHandover = true;
    } else if (chpPrevHandover) {
      chpPrevHandover = false;
      chpHandoverDoneAt = Date.now();
    }
    const st = chpHeadState(r);
    const barText = st.idle ? "" : st.human;
    const modelText = chpHeadModelText(r);
    const engKind = modelText ? chpHeadEngineKind(r) : "";
    const engHtml = engKind ? engineGlyph(engKind) : "";
    const engName = engKind ? engineDisplayName(engKind) : "";
    const rawModelId = modelText ? chpHeadRawModelId(r) : "";
    const rawEffort = modelText ? chpHeadEffort(r) : "";
    const effortLabel = rawEffort ? chpHeadEffortLabel(rawEffort) : "";
    const effortEscRe = (s) => new RegExp("\\(" + s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "\\)\\s*$", "i");
    const effortInLabel = rawEffort && (
      effortEscRe(rawEffort).test(modelText)
      || (effortLabel && effortLabel !== rawEffort && effortEscRe(effortLabel).test(modelText))
    );
    const effortText = effortLabel && !effortInLabel ? `· ${effortLabel}` : "";
    const dotCls = st.warn ? "warn" : st.dot;
    const queuedSw = !(r.handover || chpOptimisticHandover) ? chpQueuedSwitch(r) : null;
    const sig = [curLang(), dotCls, barText, engHtml, engName, modelText, rawModelId, effortText, chpQueuedSwitchSig(queuedSw), st.active ? 1 : 0, st.warn ? 1 : 0, st.pct, chpOpen ? 1 : 0].join("|");
    if (sig !== chpSig) {
      chpSig = sig;
      dot.className = "dot sm " + dotCls;
      human.textContent = barText;
      human.classList.toggle("is-active", !!st.active);
      if (engEl) {
        if (engHtml) {
          if (engEl.innerHTML !== engHtml) engEl.innerHTML = engHtml;
          if (engEl.title !== engName) engEl.title = engName;
          engEl.hidden = false;
        } else {
          engEl.title = "";
          engEl.hidden = true;
        }
      }
      if (modelEl) {
        modelEl.textContent = modelText;
        modelEl.title = queuedSw ? modelText : (rawModelId && rawModelId !== modelText ? rawModelId : "");
        modelEl.hidden = !modelText;
      }
      if (effortEl) {
        effortEl.textContent = effortText;
        effortEl.hidden = !effortText;
      }
      if (nudge) nudge.hidden = !st.warn;
      if (nudgePct) nudgePct.textContent = st.pct + "%";
      if (ringFill) {
        ringFill.style.setProperty("stroke-dasharray", CHP_RING_C.toFixed(2));
        ringFill.style.setProperty("stroke-dashoffset", (CHP_RING_C * (1 - st.pct / 100)).toFixed(2));
      }
      if (ringSvg) ringSvg.classList.toggle("is-warn", !!st.warn);
    }
    btn.setAttribute("aria-expanded", chpOpen ? "true" : "false");
    if (chpOpen) renderCalicoHeadPop();
  }

  function refreshChpSettings(opts = {}) {
    const force = !!opts?.force;
    if (chpSettingsLoading && chpSettingsInflight && !force) return chpSettingsInflight;
    const seq = ++chpSettingsSeq;
    const routerSnap = sup.router ? { ...sup.router } : {};
    chpSettingsLoading = true;
    const task = (async () => {
      try {
        const data = await api("/api/super/settings");
        if (seq !== chpSettingsSeq) return chpSettingsBase;
        if (data && data.settings && typeof data.settings === "object") {
          cacheSettingsData(data);
          chpSyncSettingsBase(data.settings, routerSnap);
        }
      } catch {} finally {
        if (seq === chpSettingsSeq) {
          chpSettingsLoading = false;
          chpSettingsInflight = null;
        }
      }
      return chpSettingsBase;
    })();
    chpSettingsInflight = task;
    return task;
  }

  function chpHandleLiveRouter(r = sup.router) {
    if (!chpSettingsLoaded || !chpSettingsBase) return;
    r = r || {};
    if (!chpHasRouterSnap(r)) return;
    const settingsModel = typeof chpSettingsBase.router_model === "string" ? chpSettingsBase.router_model : "";
    const settingsKind = chpRouterKindKey(chpSettingsBase.router_kind || "");
    const runningModel = typeof r.model === "string" ? r.model : "";
    const runningKind = chpRouterKindKey(r.kind || "");
    const pending = !!r.pending;

    // Seed baseline if settings were loaded before the first live router snapshot.
    if (chpSettingsRouterModel === null) {
      chpSettingsRouterModel = runningModel;
      chpSettingsRouterKind = runningKind;
      chpSettingsRouterPending = pending;
      return;
    }

    const modelChanged = runningModel !== chpSettingsRouterModel;
    const kindChanged = !!chpSettingsRouterKind && !!runningKind && runningKind !== chpSettingsRouterKind;
    const pendingChanged = chpSettingsRouterPending !== null && pending !== chpSettingsRouterPending;
    if (!modelChanged && !kindChanged && !pendingChanged) return;

    const modelMatches = runningModel === settingsModel;
    const kindMatches = !runningKind || !settingsKind || runningKind === settingsKind;

    if (modelMatches && kindMatches && !pending) {
      chpSettingsRouterModel = runningModel;
      if (runningKind) chpSettingsRouterKind = runningKind;
      chpSettingsRouterPending = false;
      chpSettingsStale = false;
      chpSettingsHandledKey = "";
      return;
    }

    const liveKey = chpRouterSyncKey(r);
    if (chpSettingsHandledKey === liveKey) return;

    const drifted = (modelChanged && !modelMatches)
      || (kindChanged && !kindMatches)
      || (chpSettingsRouterPending === true && !pending && !modelMatches);
    const pendingFlippedOn = chpSettingsRouterPending === false && pending;

    if (!drifted && !pendingFlippedOn) {
      chpSettingsRouterModel = runningModel;
      if (runningKind) chpSettingsRouterKind = runningKind;
      chpSettingsRouterPending = pending;
      return;
    }

    chpSettingsHandledKey = liveKey;
    if (!drifted && pendingFlippedOn) {
      chpSettingsRouterPending = true;
    }

    const wasStale = chpSettingsStale;
    chpInvalidateSettingsCache({ stale: drifted, engines: kindChanged && !kindMatches });
    if (drifted && !wasStale) chpPopSig = "";

    if (chpOpen && chpModelSaving === null && !chpEngineSaving) {
      if (kindChanged && !kindMatches) {
        ensureChpPopData(runningKind, { refreshSettings: true }).then(() => {
          if (chpOpen) { chpPopSig = ""; renderCalicoHeadPop(); }
        }).catch(() => {});
        ensureChpEngines(true).catch(() => {});
      } else {
        refreshChpSettings({ force: true }).then(() => {
          if (chpOpen) { chpPopSig = ""; renderCalicoHeadPop(); }
        }).catch(() => {});
      }
    }
  }

  async function ensureChpPopData(kind, opts = {}) {
    const force = !!opts?.refresh;
    const refreshSettings = opts?.refreshSettings !== false;
    const key = chpKindKey(kind);
    if (chpModelsKind !== key) {
      chpModelsKind = key;
      chpModelsInfo = null;
      chpModelsInfo = chpCatalogForKind(key);
      chpModelsErr = false;
      chpPopSig = "";
    }
    const needSettings = refreshSettings || !chpSettingsLoaded || chpSettingsDirty || chpSettingsDrifted();
    const settingsTask = needSettings ? refreshChpSettings({ force }) : Promise.resolve();

    const quiet = !force && hasModelCatalog(chpModelsInfo); // the list in memory stays up while a fresher one is asked for
    const modelsTask = (async () => {
      const seq = ++chpModelsSeq;
      if (!quiet) {
        chpModelsLoading = true;
        chpModelsErr = false;
        if (chpOpen) { chpPopSig = ""; renderCalicoHeadPop(); }
      }
      try {
        const info = await modelsFor(key, "", { refresh: force });
        if (seq !== chpModelsSeq || chpModelsKind !== key || (quiet && !hasModelCatalog(info))) return;
        chpModelsInfo = info || { models: [], efforts: [] };
        chpModelsErr = !hasModelCatalog(chpModelsInfo);
      } catch {
        if (seq !== chpModelsSeq || chpModelsKind !== key || quiet) return;
        chpModelsInfo = { models: [], efforts: [] };
        chpModelsErr = true;
      } finally {
        if (seq === chpModelsSeq) chpModelsLoading = false;
      }
    })();

    await Promise.all([settingsTask, modelsTask]);

    const resolvedKey = chpCurrentKind();
    if (resolvedKey && resolvedKey !== chpModelsKind) {
      await ensureChpPopData(resolvedKey, { refresh: force, refreshSettings: false });
    }
  }

  // @@ENGINE_DROPDOWN_START@@
  function chpEngineDropdownHtml(st) {
    const engines = Array.isArray(st.engines) ? st.engines : [];
    const cur = st.cur || "";
    const preview = st.preview || "";
    const open = !!st.open;
    const ariaLabel = st.ariaLabel || "Switch Calico engine";
    const iconOf = typeof st.iconOf === "function" ? st.iconOf : null;
    const ico = (k) => (iconOf ? `<span class="chp-eng-ico" aria-hidden="true">${iconOf(k)}</span>` : "");
    if (engines.length <= 1) {
      return `<div class="pop-id-engine chp-engine-static">${ico(cur)}${esc(st.staticText || "")}</div>`;
    }
    const curEng = engines.find((e) => e && e.kind === cur);
    const triggerName = (st.triggerName)
      || (curEng && (curEng.label || curEng.kind))
      || cur;
    const caretSvg = `<svg class="chp-eng-caret" viewBox="0 0 12 12" width="10" height="10" aria-hidden="true" focusable="false"><path d="M2.6 4.6 6 8l3.4-3.4" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
    const checkSvg = `<svg class="chp-eng-check" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false"><path d="M3.2 8.4l3.1 3.1 6.5-6.8" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
    const optsHtml = engines.map((e) => {
      if (!e || !e.kind) return "";
      const k = e.kind;
      const isCur = k === cur;
      const isPrev = k === preview;
      const name = e.label || k;
      const cls = ["chp-eng-opt"];
      if (isCur) cls.push("is-current");
      if (isPrev) cls.push("is-preview");
      return `<button type="button" class="${cls.join(" ")}" role="option" aria-selected="${isCur ? "true" : "false"}" tabindex="${isCur ? "0" : "-1"}" data-engine-opt="${esc(k)}">
          ${ico(k)}<span class="chp-eng-opt-name">${esc(name)}</span>
          ${checkSvg}
        </button>`;
    }).join("");
    const menuHtml = open
      ? `<div class="chp-eng-menu" id="chp-engine-menu" role="listbox" aria-label="${esc(ariaLabel)}">${optsHtml}</div>`
      : "";
    return `<div class="pop-id-engine chp-engine-dd" data-engine-dd>
        <button type="button" class="chp-eng-trigger" data-engine-menu-toggle aria-haspopup="listbox" aria-expanded="${open ? "true" : "false"}" aria-controls="chp-engine-menu" aria-label="${esc(st.triggerAria || triggerName)}">
          ${ico(cur)}<span class="chp-eng-trigger-name">${esc(triggerName)}</span>
          ${caretSvg}
        </button>
        ${menuHtml}
      </div>`;
  }
  // @@ENGINE_DROPDOWN_END@@

  // The popover's sections, top to bottom.
  function chpPopHtml(r, ctx) {
    const { pct, warn, doneNow, kindKey } = ctx;
    const handoverActive = !!(r.handover || chpBusy || chpOptimisticHandover);
    const headSt = chpHeadState(r);
    const badgeDot = handoverActive ? "working" : warn ? "warn" : headSt.dot;
    const badgeText = handoverActive
      ? tx("calico.head.handoverBusy", "正在整理记忆…")
      : doneNow
        ? tx("calico.head.handoverDone", "已交接 · 新会话已开启")
        : warn
          ? tx("calico.head.nudge", "临近交接")
          : headSt.human;
    const engine = AGENT_LABEL[kindKey] || AGENT_LABEL[r.kind] || pluginById.get(r.kind)?.label || KIND_LABEL[r.kind] || r.kind || "claude";
    const rotate = Number(r.rotate_at) || 0;

    const chpBadgeEstW = (s) => {
      let w = 0;
      for (const ch of String(s)) {
        const c = ch.codePointAt(0);
        if (ch === "…" || ch === "·") w += 11.5;
        else if ((c >= 0x2e80 && c <= 0x9fff) || (c >= 0x3000 && c <= 0x303f) || (c >= 0xff00 && c <= 0xffef)) w += 11.5;
        else if (ch === " ") w += 3.4;
        else w += 6.1;
      }
      return w;
    };
    const badgeOuterEst = 14 + 6 + 5 + chpBadgeEstW(badgeText); // badge padding 7*2 + dot 6 + gap 5
    const longBadge = badgeOuterEst > 90;

    const preview = !!chpEnginePreview;
    const curWeb = chpCurrentWebKind();
    const info = preview ? (chpPreviewInfo || { models: [], default: "" }) : (chpModelsInfo || (chpModelsLoading ? emptyModelInfo(kindKey) : { models: [], default: "" })); // loading: its usual effort levels hold their row
    const catalog = Array.isArray(info.models) ? info.models : [];
    const useSettings = chpUseSettingsBase(r);
    const settingsModel = useSettings && typeof chpSettingsBase.router_model === "string" ? chpSettingsBase.router_model : "";
    const runningModel = r.model || "";
    const checkedId = useSettings ? settingsModel : runningModel;
    const defaultChecked = useSettings ? !settingsModel : !runningModel;
    const catalogIds = new Set(catalog.map((m) => m && m.id).filter(Boolean));
    const rows = [{
      id: "",
      name: tx("calico.head.modelDefault", "默认模型"),
      sub: defaultModelName(info)
        ? tx("calico.nowModelDefault", "现在是 {name} · 默认", { name: defaultModelName(info) })
        : tx("calico.agentOwnSettingDot", "agent 自己的设置 · 默认"),
      checked: preview ? chpPreviewModel === "" : defaultChecked,
    }];
    const names = catalog.map((m) => (m?.id ? friendlyCatalogModelName(m) || m.id : ""));
    for (const [i, m] of catalog.entries()) {
      if (!m || !m.id) continue;
      const name = names[i];
      const cleanSubId = names.filter((n) => n === name).length > 1 ? m.id : cleanModelOptionSubId(m.id); // one model from two sources: whole
      const subParts = [];
      if (m.note) subParts.push(m.note);
      if (name && cleanSubId && cleanSubId.toLowerCase() !== name.toLowerCase()) subParts.push(cleanSubId);
      if (m.id === info.default) subParts.push(tx("common.default", "默认"));
      rows.push({
        id: m.id, name, sub: subParts.join(" · "),
        checked: preview ? m.id === chpPreviewModel : m.id === checkedId,
      });
    }
    if (!preview) {
      const extraId = checkedId || runningModel;
      if (extraId && !catalogIds.has(extraId)) {
        const extraName = friendlyCatalogModelName(extraId);
        const extraSub = cleanModelOptionSubId(extraId);
        rows.push({ id: extraId, name: extraName, sub: extraSub && extraSub.toLowerCase() !== extraName.toLowerCase() ? extraSub : "", checked: extraId === checkedId });
      }
    } else if (chpPreviewModel && !catalogIds.has(chpPreviewModel)) {
      const prevName = friendlyCatalogModelName(chpPreviewModel);
      const prevSub = cleanModelOptionSubId(chpPreviewModel);
      rows.push({ id: chpPreviewModel, name: prevName, sub: prevSub && prevSub.toLowerCase() !== prevName.toLowerCase() ? prevSub : "", checked: true });
    }
    const modelRowsHtml = rows.map((row) => {
      const checked = !!row.checked;
      const saving = !preview && chpModelSaving === row.id;
      const attr = preview ? "data-preview-model" : "data-pick-model";
      return `<button type="button" class="model-opt${saving ? " is-saving" : ""}" role="radio" aria-checked="${checked}" tabindex="${checked ? "0" : "-1"}" ${attr}="${esc(row.id)}">
        <span class="model-opt-txt"><span class="model-opt-name">${esc(row.name)}</span>${row.sub ? `<span class="model-opt-sub">${esc(row.sub)}</span>` : ""}</span>
        <svg class="model-check" viewBox="0 0 16 16" width="15" height="15" aria-hidden="true"><path d="M3.2 8.4l3.1 3.1 6.5-6.8" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>
      </button>`;
    }).join("");

    // Thinking effort: a compact segmented control under the model list. Shown
    // in both live and cross-engine preview states, and skipped entirely when
    // the selected engine/model exposes no effort levels (cursor,
    // effort-suffixed agy/pi models, or a catalog without efforts).
    const previewKindKey = chpPreviewKind || (preview ? chpKindKey(chpEnginePreview) : "");
    const effortChoices = typeof effortsFor === "function"
      ? (preview
        ? (chpPreviewInfo ? effortsFor(chpPreviewInfo, previewKindKey, chpPreviewModel) : [])
        : effortsFor(info, kindKey, checkedId))
      : [];
    const curEffort = preview ? chpAlignEffort(chpPreviewEffort, effortChoices) : chpResolvedEffort(r);
    const pickedEffort = effortChoices.includes(curEffort) ? curEffort : "";
    const effortHtml = effortChoices.length === 0 ? "" : (() => {
      const opts = [["", tx("common.default", "默认")], ...effortChoices.map((e) => [e, EFFORT_LABEL[e] || e])];
      const effAttr = preview ? "data-preview-effort" : "data-pick-effort";
      const btns = opts.map(([val, label]) => {
        const checked = val === pickedEffort;
        const saving = !preview && chpEffortSaving === val;
        return `<button type="button" class="eff-opt${saving ? " is-saving" : ""}" aria-pressed="${checked}" ${effAttr}="${esc(val)}"${preview && chpEngineSaving ? " disabled" : ""}>${esc(label)}</button>`;
      }).join("");
      return `
      <div class="pop-sec pop-sec-effort">
        <div class="pop-sec-label"><span>${esc(tx("effort.title", "思考强度"))}</span></div>
        <div class="eff-seg" role="group" aria-label="${esc(tx("effort.title", "思考强度"))}">${btns}</div>
      </div>`;
    })();

    const queuedSwitch = !preview && !handoverActive ? chpQueuedSwitch(r) : null;
    const engineList = Array.isArray(chpEngines) ? chpEngines : [];
    const engineSlotHtml = chpEngineDropdownHtml({
      engines: engineList,
      cur: curWeb,
      preview: chpEnginePreview || (queuedSwitch ? queuedSwitch.kind : ""),
      open: chpEngineMenuOpen,
      ariaLabel: tx("calico.head.engineSwitchAria", "切换 Calico 引擎"),
      triggerName: chpEngineLabel(curWeb),
      triggerAria: tx("calico.head.engineTriggerAria", "切换引擎（当前：{engine}）", { engine: chpEngineLabel(curWeb) }),
      staticText: tx("calico.head.engine", "引擎 · {engine}", { engine }),
      iconOf: engineGlyph,
    });

    const queuedSwitchBarHtml = queuedSwitch ? `
        <div class="chp-eng-queued" role="status" aria-live="polite">
          <div class="chp-eng-queued-head">
            <span class="dot sm waiting" aria-hidden="true"></span>
            <span class="chp-eng-queued-title">${esc(tx("calico.head.engineQueuedTitle", "已排队 · 本轮结束后自动切换"))}</span>
          </div>
          <div class="chp-eng-queued-target">${esc(tx("calico.head.engineQueuedTarget", "目标：{target}", { target: chpQueuedSwitchTarget(queuedSwitch, r) }))}</div>
          ${chpEngineErr ? `<div class="chp-eng-confirm-err" role="alert">${esc(chpEngineErr)}</div>` : ""}
          <div class="chp-eng-confirm-acts">
            <button type="button" class="pop-btn chp-eng-confirm-cancel" data-engine-queue-cancel${chpEngineSaving || chpEngineCanceling ? " disabled" : ""}>${esc(chpEngineCanceling ? tx("calico.head.engineQueueCanceling", "取消中…") : tx("calico.head.engineQueueCancel", "取消排队"))}</button>
            <button type="button" class="pop-btn chp-eng-confirm-primary" data-engine-queue-force${chpEngineSaving || chpEngineCanceling ? " disabled" : ""}>${esc(chpEngineSaving ? tx("calico.head.engineSwitching", "正在切换…") : tx("calico.head.engineForceConfirm", "不等了，强制切换"))}</button>
          </div>
        </div>` : "";

    const confirmBarHtml = preview ? `
        <div class="chp-eng-confirm" role="alertdialog" aria-labelledby="chp-eng-confirm-title">
          <div class="chp-eng-confirm-title" id="chp-eng-confirm-title">${esc(tx("calico.head.enginePreviewTitle", "切换到 {engine}", { engine: chpEngineLabel(chpEnginePreview) }))}</div>
          ${chpEngineBusyForce
            ? `${chpEngineErr ? `<div class="chp-eng-confirm-err" role="alert">${esc(chpEngineErr)}</div>` : ""}
          <div class="chp-eng-confirm-warn" id="chp-eng-force-hint">${esc(tx("calico.head.engineForceHint", "跳过当前轮交接，直接重启并切换"))}</div>`
            : `<div class="chp-eng-confirm-warn">${esc(tx("calico.head.engineSwitchConfirm", "切换引擎将交接并重启新会话（记忆自动保留）"))}</div>
          ${chpEngineErr ? `<div class="chp-eng-confirm-err" role="alert">${esc(chpEngineErr)}</div>` : ""}`}
          <div class="chp-eng-confirm-acts">
            <button type="button" class="pop-btn chp-eng-confirm-cancel" data-engine-cancel${chpEngineSaving ? " disabled" : ""}>${esc(tx("calico.head.engineCancel", "取消"))}</button>
            <button type="button" class="pop-btn chp-eng-confirm-primary" data-engine-confirm${chpEngineBusyForce ? ' data-engine-force="1" aria-describedby="chp-eng-force-hint"' : ""}${chpEngineSaving ? " disabled" : ""}>${esc(chpEngineSaving ? tx("calico.head.engineSwitching", "正在切换…") : (chpEngineBusyForce ? tx("calico.head.engineForceConfirm", "不等了，强制切换") : tx("calico.head.engineConfirm", "确认切换")))}</button>
          </div>
        </div>` : "";

    const modelHint = (r.pending || r.alive)
      ? tx("calico.head.modelAuto", "空闲后自动生效")
      : tx("calico.head.modelInstant", "即时生效");
    const rotateHint = rotate > 0
      ? tx("calico.head.autoRotate", "自动交接 {pct}%", { pct: rotate })
      : tx("calico.head.autoRotateOff", "自动交接已关");
    let desc;
    if (doneNow) {
      desc = tx("calico.head.ctxDescDone", "记忆已整理写入笔记并开启新会话，当前上下文非常充裕。");
    } else if (warn) {
      desc = tx("calico.head.ctxDescWarn", "接近 {pct}% 自动交接阈值，可现在整理记忆并开启新会话。", { pct: rotate > 0 ? rotate : CHP_NUDGE_PCT });
    } else if (rotate > 0) {
      desc = tx("calico.head.ctxDescNormal", "用到 {pct}% 时自动整理记忆并开新会话，平时无需关注。", { pct: rotate });
    } else {
      desc = tx("calico.head.ctxDescOff", "自动交接已关闭；需要时可点下方按钮，立即整理记忆并开启新会话。");
    }
    const tokensHtml = (r.context_used > 0 && r.context_window > 0)
      ? `<span class="ctx-tokens">${esc(tx("calico.head.tokens", "{used} / {window} tokens", { used: chpCompactTokens(r.context_used), window: chpCompactTokens(r.context_window) }))}</span>`
      : "";
    const handoverLabel = handoverActive
      ? tx("calico.head.handoverBusy", "正在整理记忆…")
      : doneNow
        ? tx("calico.head.handoverDone", "已交接 · 新会话已开启")
        : tx("calico.head.handoverBtn", "立即手动交接记忆");

    const modelsLoadingNow = preview ? chpPreviewLoading : chpModelsLoading;
    const modelsEmptyAfterLoad = !modelsLoadingNow && catalog.length === 0 && (preview ? chpPreviewErr : chpModelsErr);
    const modelStateHtml = modelsLoadingNow
      ? `<div class="model-list-state" aria-busy="true">${esc(tx("calico.head.modelsLoading", "正在读取可选模型…"))}</div>`
      : modelsEmptyAfterLoad
        ? `<div class="model-list-state is-empty" role="status"><span>${esc(tx("calico.head.modelsEmpty", "未读到更多模型"))}</span><button type="button" class="model-retry-btn" data-models-retry>${esc(tx("common.retry", "重试"))}</button></div>`
        : "";

    const fallbackBarHtml = (!preview && r.fallback_active) ? (() => {
      const pKind = chpWebKindOf(r.primary_kind || (chpSettingsBase && chpSettingsBase.router_kind) || "claude");
      const pModel = (typeof r.primary_model === "string" ? r.primary_model : "") || "";
      const primaryName = pModel ? `${chpEngineLabel(pKind)} · ${pModel}` : chpEngineLabel(pKind);
      return `<div class="chp-fallback-bar" role="status">
        <span class="chp-fallback-txt">${esc(tx("calico.head.fallbackActive", "当前运行于备用模型（主模型：{primary}）", { primary: primaryName }))}</span>
        <button type="button" class="chp-restore-btn" data-restore-primary${chpRestoringPrimary ? " disabled" : ""}>${esc(chpRestoringPrimary ? tx("calico.head.fallbackRestoring", "切回中…") : tx("calico.head.fallbackRestore", "切回主模型"))}</button>
      </div>`;
    })() : "";

    const pausedNow = !!sup.paused;
    const outdatedList = typeof outdatedOnlineMachines === "function" ? outdatedOnlineMachines() : [];
    const updQueued = typeof updateFlow !== "undefined" && updateFlow.phase === "queued";
    const updPending = updQueued ? (updateFlow.pending || null) : null;
    const queuedBannerHtml = updQueued ? (() => {
      const qLabel = updateQueuedLabel();
      const qSub = typeof updateQueuedSubLabel === "function" ? updateQueuedSubLabel(updPending) : "";
      const qVer = (updPending && updPending.version) || updateFlow.targetVersion || (typeof versionInfo !== "undefined" && versionInfo.latest) || "";
      const qMeta = [qVer, qSub].filter(Boolean).join(" · ");
      const canceling = !!updateFlow.canceling;
      return `
      <div class="pop-sec chp-update-queued-sec" role="status">
        <div class="chp-maint-update-queued">
          <div class="chp-maint-update-txt">
            <span class="chp-maint-update-lbl">${esc(qLabel)}</span>
            ${qMeta ? `<span class="chp-maint-sub">${esc(qMeta)}</span>` : ""}
          </div>
          <button type="button" class="chp-maint-cancel" data-chp-maint="update-cancel"${canceling ? " disabled" : ""}>${esc(canceling ? tx("upd.canceling", "取消中…") : tx("common.cancel", "取消"))}</button>
        </div>
      </div>`;
    })() : "";
    const applyAutoUpdate = updQueued && canApplyQueuedAutoUpdate();
    const showMaintUpdate = applyAutoUpdate || (!updQueued && !!(typeof updateFlow !== "undefined" && (updateFlow.busy || updateFlow.phase === "failed" || outdatedList.length > 0)));
    const maintUpdateLabel = applyAutoUpdate ? tx("upd.applyNow", "立即更新")
      : typeof updateFlow !== "undefined" && updateFlow.phase === "updating"
      ? tx("upd.updatingStep", "更新中{step}…", { step: updateFlow.total > 1 ? ` ${updateFlow.index}/${updateFlow.total}` : "" })
      : typeof updateFlow !== "undefined" && updateFlow.phase === "restarting"
        ? tx("upd.restarting", "重启中…")
        : typeof updateFlow !== "undefined" && updateFlow.phase === "reconnecting"
          ? tx("upd.reconnecting", "重连中…")
          : typeof updateFlow !== "undefined" && updateFlow.phase === "failed"
            ? tx("upd.retry", "重试更新")
            : tx("upd.toVer", "更新到 {ver}", { ver: (typeof updateFlow !== "undefined" && updateFlow.targetVersion) || (typeof versionInfo !== "undefined" && versionInfo.latest) || "" });
    const maintUpdateBtnHtml = showMaintUpdate
      ? `<button type="button" class="chp-maint-btn is-update" data-chp-maint="update"${!applyAutoUpdate && updateFlow.busy ? " disabled" : ""}><span>${esc(maintUpdateLabel)}</span></button>`
      : "";
    const maintFoldHtml = `
      <details class="pop-sec chp-maint-fold"${chpMaintOpen ? " open" : ""}>
        <summary class="chp-maint-sum"><span class="chp-maint-lbl">${esc(tx("calico.head.maintFold", "排障与维护"))}</span><span class="chp-maint-back" aria-hidden="true">${esc(tx("common.back", "返回"))}</span></summary>
        <div class="chp-maint-list">
          ${maintUpdateBtnHtml && maintUpdateBtnHtml + '<hr class="chp-maint-div" aria-hidden="true">'}
          <button type="button" class="chp-maint-btn" data-chp-maint="quota"><span>${esc(tx("calico.menuQuota", "订阅额度"))}</span><span class="chp-maint-sub" id="chp-quota-sub">${esc(tx("common.view", "查看"))}</span></button>
          <button type="button" class="chp-maint-btn is-nav" data-chp-maint="router-open"><span>${esc(tx("calico.menuRouterTerm", "查看 Calico 的终端"))}</span></button>
          <hr class="chp-maint-div" aria-hidden="true">
          <button type="button" class="chp-maint-btn" data-chp-maint="router-restart"><span>${esc(tx("calico.menuRestart", "重启 Calico"))}</span></button>
          <button type="button" class="chp-maint-btn" data-chp-maint="pause"><span>${esc(pausedNow ? tx("calico.menuResume", "恢复投递") : tx("calico.menuPause", "暂停投递"))}</span></button>
          <hr class="chp-maint-div" aria-hidden="true">
          <button type="button" class="chp-maint-btn is-nav" data-chp-maint="open-prefs"><span>${esc(tx("calico.head.openSettings", "打开全部设置"))}</span></button>
        </div>
      </details>`;

    return [`
      <div class="pop-head${longBadge ? " is-long-badge" : ""}">
        <div class="pop-id">
          <span class="pop-mark" aria-hidden="true"><svg viewBox="0 0 24 24"><path d="M2 12h5l3-8 4 16 3-8h5"/></svg></span>
          <div class="pop-id-text">
            <div class="pop-id-name">${esc(identityDisplayName())}</div>
            ${engineSlotHtml}
          </div>
        </div>
        <span class="pop-state-badge${warn ? " is-warn" : ""}">
          <span class="dot sm ${esc(badgeDot)}" aria-hidden="true"></span><span class="pop-state-badge-txt">${esc(badgeText)}</span>
        </span>
      </div>`, `
      <div class="pop-sec pop-sec-models">
        <div class="pop-sec-label">
          <span>${preview ? esc(tx("calico.head.enginePreviewSection", "预览 {engine} 的模型", { engine: chpEngineLabel(chpEnginePreview) })) : esc(tx("calico.head.modelSection", "切换模型"))}</span>
          <span class="pop-sec-hint">${preview ? "" : esc(modelHint)}</span>
        </div>
        ${fallbackBarHtml}
        ${queuedSwitchBarHtml}
        ${confirmBarHtml}
        <div class="model-list" role="radiogroup" aria-label="${esc(preview ? tx("calico.head.enginePreviewAria", "预览目标引擎的模型") : tx("calico.head.modelAria", "选择 Calico 模型"))}">
          ${modelRowsHtml}
        </div>
        ${modelStateHtml}
      </div>`, effortHtml, `
      <div class="pop-sec pop-sec-ctx">
        <div class="pop-sec-label">
          <span>${esc(tx("calico.head.ctxSection", "当前会话上下文"))}</span>
          <span class="pop-sec-hint">${esc(rotateHint)}</span>
        </div>
        <div class="ctx-box">
          <div class="ctx-row">
            <span class="ctx-pct-big${warn ? " is-warn" : ""}">${pct}%</span>
            ${tokensHtml}
          </div>
          <div class="ctx-bar" aria-hidden="true">
            <div class="ctx-bar-fill${warn ? " is-warn" : ""}" style="width:${pct}%"></div>
          </div>
          <p class="ctx-desc">${esc(desc)}</p>
          <div class="pop-actions">
            <button type="button" class="pop-btn${warn && !handoverActive ? " is-warn-cta" : ""}" data-handover-btn${handoverActive ? " disabled" : ""}>
              ${esc(handoverLabel)}
            </button>
          </div>
        </div>
      </div>`, queuedBannerHtml, maintFoldHtml].map((s) => s.trim()).filter(Boolean);
  }

  function cleanModelOptionSubId(rawId) {
    let s = String(rawId || "").trim();
    if (!s) return "";
    if (/(?:^|\S)\/\S/.test(s)) s = s.split("/").pop().trim();
    const segs = s.includes(":") ? s.split(":").map((x) => x.trim()).filter(Boolean) : null;
    if (segs && segs.length >= 2) {
      const last = segs[segs.length - 1];
      const isEff = /^(?:off|none|minimal|low|medium|high|xhigh|max|ultra|auto)$/i.test(last);
      s = isEff ? (segs.length >= 3 ? `${segs[segs.length - 2]}:${last}` : s) : last;
    }
    return s;
  }

  function renderCalicoHeadPop() {
    const pop = chpPopEl();
    if (!pop) return;
    const r = sup.router || {};
    const pct = chpClampPct(r.context);
    const warn = !!r.alive && !r.handover && !chpOptimisticHandover && pct >= CHP_NUDGE_PCT;
    const doneNow = !!(chpHandoverDoneAt && Date.now() - chpHandoverDoneAt < CHP_DONE_WINDOW_MS);
    const kindKey = chpCurrentKind();
    const sig = [
      curLang(), identityProfile.rev, kindKey,
      r.model || "", r.pending ? 1 : 0, r.context || 0, r.context_used || 0, r.context_window || 0,
      r.rotate_at || 0, r.handover ? 1 : 0, r.status || "", r.alive ? 1 : 0,
      r.fallback_active ? 1 : 0, r.primary_kind || "", r.primary_model || "", chpRestoringPrimary ? 1 : 0,
      chpBusy ? 1 : 0, chpModelSaving === null ? "" : chpModelSaving,
      chpEffortSaving === null ? "" : chpEffortSaving,
      chpOptimisticHandover ? 1 : 0, doneNow ? 1 : 0,
      chpSettingsLoaded ? 1 : 0, (chpSettingsBase && chpSettingsBase.router_model) || "",
      (chpSettingsBase && chpSettingsBase.router_effort) || "", r.effort || "",
      chpUseSettingsBase(r) ? 1 : 0, chpResolvedCheckedModel(r),
      chpModelsLoading ? 1 : 0, chpModelsErr ? 1 : 0,
      (chpModelsInfo && chpModelsInfo.default) || "",
      ((chpModelsInfo && chpModelsInfo.efforts) || []).join(","),
      ((chpModelsInfo && chpModelsInfo.models) || []).map((m) => m.id + ":" + (m.label || "") + ":" + ((m.efforts || []).join("/"))).join(","),
      chpEnginesLoaded ? 1 : 0,
      (chpEngines || []).map((e) => e.kind + (e.installed ? "1" : "0")).join(","),
      chpEngineMenuOpen ? 1 : 0,
      chpEnginePreview, chpPreviewKind, chpPreviewModel, chpPreviewEffort,
      chpPreviewLoading ? 1 : 0, chpPreviewErr ? 1 : 0,
      (chpPreviewInfo && chpPreviewInfo.default) || "",
      ((chpPreviewInfo && chpPreviewInfo.efforts) || []).join(","),
      ((chpPreviewInfo && chpPreviewInfo.models) || []).map((m) => m.id + ":" + (m.label || "") + ":" + ((m.efforts || []).join("/"))).join(","),
      chpEngineSaving ? 1 : 0, chpEngineCanceling ? 1 : 0, chpEngineErr, chpEngineBusyForce ? 1 : 0,
      chpQueuedSwitchSig(chpQueuedSwitch(r)),
      sup.paused ? 1 : 0, chpMaintOpen ? 1 : 0,
      typeof updateFlow !== "undefined" ? `${updateFlow.phase}:${updateFlow.index}/${updateFlow.total}:${updateFlow.canceling ? 1 : 0}:${updateFlow.pending?.version || ""}:${updateFlow.pending?.reason || ""}:${updateFlow.pending?.download_state || ""}:${updateFlow.pending?.source || ""}` : "",
      typeof outdatedOnlineMachines === "function" ? outdatedOnlineMachines().length : 0,
    ].join("|");
    if (sig === chpPopSig && pop.innerHTML) return;
    chpPopSig = sig;

    // Preserve keyboard focus and scroll position across signature-driven re-renders.
    const activeEl = document.activeElement;
    let activeSel = null;
    if (activeEl?.closest && pop.contains?.(activeEl)) {
      const attr = ["pick-model", "pick-effort", "preview-effort", "preview-model", "engine-menu-toggle", "engine-opt", "engine-confirm",
        "engine-cancel", "engine-queue-cancel", "engine-queue-force", "models-retry", "handover-btn", "chp-maint"].find((a) => activeEl.hasAttribute?.("data-" + a));
      if (attr) activeSel = `[data-${attr}="${chpCssEsc(activeEl.getAttribute("data-" + attr) || "")}"]`;
      else if (activeEl.classList?.contains?.("chp-maint-sum")) activeSel = ".chp-maint-sum";
    }
    const scrollTop = pop.scrollTop || 0, listTop = pop.querySelector?.(".model-list")?.scrollTop || 0;
    // Section by section: as the context meter moves, the model list stays as it is under the pointer.
    const secs = chpPopHtml(r, { pct, warn, doneNow, kindKey }), els = [...(pop.children || [])];
    if (els.length && els.length === secs.length && chpPopSecs.length === secs.length) {
      secs.forEach((html, i) => { if (html !== chpPopSecs[i]) els[i].outerHTML = html; });
    } else pop.innerHTML = secs.join("");
    chpPopSecs = secs;
    pop.scrollTop = scrollTop;
    const list = listTop && pop.querySelector?.(".model-list");
    if (list) list.scrollTop = listTop;
    try { window.__calicoQuota?.syncTriggers?.(); } catch {}
    if (activeSel) chpFocusEl(pop.querySelector(activeSel));
  }

  // The maintenance list takes the popover over while it is open; entered and left at the top.
  function setChpMaint(open) {
    if (open === chpMaintOpen) return; // a re-render's <details open> says so again
    chpMaintOpen = open;
    if (!open) { // drawn anew next time: the page's <details> may still be open
      chpPopSig = "";
      chpPopSecs = [];
    }
    const pop = chpPopEl();
    pop?.classList?.toggle?.("is-maint-open", open);
    if (!pop || !chpOpen) return;
    pop.scrollTop = 0;
    if (open && !prefersReducedMotion()) pop.querySelector?.(".chp-maint-list")?.animate?.([{ opacity: 0, transform: "translateY(-4px)" }, {}], { duration: 140, easing: "cubic-bezier(.22, 1, .36, 1)" });
    requestAnimationFrame(clipClampIfNeeded);
  }

  let chpLastReposW = 0;
  function resetChpPopPos(pop) {
    if (!pop) return;
    pop.classList?.remove?.("is-js-pos");
    const st = pop.style;
    if (!st) return;
    for (const prop of ["position", "top", "left", "right", "bottom", "width", "min-width", "max-width", "height", "max-height", "transform-origin"]) {
      st.removeProperty?.(prop);
    }
    st.position = "";
    st.top = "";
    st.left = "";
    st.right = "";
    st.bottom = "";
    st.width = "";
    st.minWidth = "";
    st.maxWidth = "";
    st.height = "";
    st.maxHeight = "";
    st.transformOrigin = "";
  }
  function clampChpPopBottom(pop) {
    if (!pop || typeof pop.getBoundingClientRect !== "function") return;
    const vh = window.innerHeight || document.documentElement?.clientHeight || 0;
    if (vh <= 0) return;
    const rc = pop.getBoundingClientRect();
    if (!rc || (!rc.width && !rc.height)) return;
    const avail = Math.max(120, Math.floor(vh - Math.max(8, rc.top) - 12));
    if (rc.bottom > vh - 8 || rc.height > avail) {
      if (pop.style?.setProperty) pop.style.setProperty("max-height", `${avail}px`);
      else if (pop.style) pop.style.maxHeight = `${avail}px`;
    }
  }
  function positionChpPopJS() {
    const pop = chpPopEl(), btn = chpBtnEl();
    if (!pop || !btn || !btn.getBoundingClientRect) return;
    pop.classList.add("is-js-pos");
    anchorPopover(pop, btn, {
      fixed: true,
      align: "start",
      gap: 8,
      margin: 12,
      fallbackVW: 1024,
      fallbackVH: 768,
      estWidth: 336,
      estHeight: 540,
      capWidthMargin: 24,
      capHeightMargin: 32,
      clampTop: false,
      transformOrigin: true,
    });
    clampChpPopBottom(pop);
  }
  function clipClampIfNeeded() {
    const pop = chpPopEl();
    if (!chpOpen || !pop) return;
    const vw = window.innerWidth || 0;
    const vh = window.innerHeight || 0;
    if (pop.classList.contains("chp-fallback-open") || !supportsChpNativeAnchor() || (vw > 0 && vw <= 430)) {
      positionChpPopJS();
      return;
    }
    if (!pop.getBoundingClientRect) return;
    const rc = pop.getBoundingClientRect();
    if (!rc || (!rc.width && !rc.height)) return;
    const minLeft = (vw > 760 && vw <= 1000) ? 58 : 8;
    if (rc.left < minLeft || (vw > 0 && rc.right > vw - 8) || rc.top < 8) {
      positionChpPopJS();
      return;
    }
    if (vh > 0 && rc.bottom > vh - 8) {
      clampChpPopBottom(pop);
      const rc2 = pop.getBoundingClientRect();
      if (rc2 && (rc2.bottom > vh - 8 || rc2.top < 8)) {
        positionChpPopJS();
      }
    }
  }
  function queueChpReposition() {
    if (chpReposRaf) return;
    chpReposRaf = requestAnimationFrame(() => {
      chpReposRaf = 0;
      const pop = chpPopEl();
      if (!chpOpen || !pop) return;
      const w = window.innerWidth || 0;
      const prevW = chpLastReposW || w;
      chpLastReposW = w;
      const crossedBreakpoint = (prevW <= 430) !== (w <= 430) || (prevW <= 760) !== (w <= 760) || (prevW <= 1000) !== (w <= 1000);
      if (crossedBreakpoint || pop.classList.contains("is-js-pos")) {
        resetChpPopPos(pop);
      }
      clipClampIfNeeded();
    });
  }

  function closeCalicoHeadPop() {
    chpOpen = false;
    chpEngineMenuOpen = false;
    setChpMaint(false);
    const btn = chpBtnEl(), pop = chpPopEl();
    if (btn) btn.setAttribute("aria-expanded", "false");
    if (pop) {
      resetChpPopPos(pop);
      pop.classList.remove("chp-fallback-open");
      if (hasNativePopover && typeof pop.hidePopover === "function") {
        try { if (isPopoverShown(pop)) pop.hidePopover(); } catch {}
      } else {
        pop.hidden = true;
      }
    }
  }

  function chpFocusInsidePop(force) {
    const pop = chpPopEl();
    if (!chpOpen || !pop || !pop.querySelector) return;
    if (!force && document.activeElement && pop.contains && pop.contains(document.activeElement)) return;
    if (chpMaintOpen) return chpFocusEl(pop.querySelector(".chp-maint-sum"));
    chpFocusEl(pop.querySelector('.model-opt[aria-checked="true"]') || pop.querySelector("[data-handover-btn]:not([disabled])"));
  }

  async function chpPickModel(id) {
    if (chpModelSaving !== null) return;
    const currentChecked = chpResolvedCheckedModel(sup.router);
    if (id === currentChecked) return;
    chpModelSaving = id;
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      if (!chpSettingsBase || chpSettingsDirty || chpSettingsDrifted(sup.router)) {
        chpCancelSettingsRefresh();
        const data = await api("/api/super/settings");
        if (data && data.settings && typeof data.settings === "object") {
          chpSyncSettingsBase(data.settings, sup.router);
        }
      }
      chpCancelSettingsRefresh();
      const wasFallback = !!(sup.router && sup.router.fallback_active);
      let res;
      const payload = { ...(chpSettingsBase || {}), router_model: id };
      if (wasFallback) {
        res = await api("/api/super/router/engine", {
          method: "POST",
          body: { kind: chpCurrentWebKind(), model: id, effort: "", confirm: true },
        });
      } else {
        res = await api("/api/super/settings", { body: { settings: payload } });
      }
      if (res?.settings) cacheSettingsData(res, true);
      chpCancelSettingsRefresh();
      chpModelSaving = null;
      const curKind = chpCurrentKind();
      const catModels = (chpModelsInfo && chpModelsInfo.models)
        || (modelInfoResolved[curKind + "@"] && modelInfoResolved[curKind + "@"].models)
        || (onbModelInfo(chpCurrentWebKind()).models)
        || [];
      const opt = catModels.find((m) => m && m.id === id);
      const name = id === "" ? tx("calico.head.modelDefault", "默认模型")
        : friendlyCatalogModelName(opt || id);
      const prevRunningModel = (sup.router && typeof sup.router.model === "string") ? sup.router.model : "";
      if (sup.router) {
        if (wasFallback) {
          sup.router.fallback_active = false;
          if (res && res.mode === "handover") chpStartOptimisticHandover();
          else { sup.router.model = id; sup.router.pending = false; }
        } else if (sup.router.alive) {
          if (id !== prevRunningModel) {
            sup.router.pending = true;
            chpPendingModelName = name;
          } else {
            chpPendingModelName = "";
          }
        } else {
          sup.router.model = id;
          sup.router.pending = false;
          chpPendingModelName = "";
        }
      }
      if (res && res.settings && typeof res.settings === "object") {
        chpSyncSettingsBase(res.settings, sup.router);
      } else {
        chpSyncSettingsBase(payload, sup.router);
      }
      if (onb.data && onbWebKind(onb.data.current) === chpCurrentWebKind()) onb.data.model = id;
      chpPopSig = "";
      renderCalicoHead();
      renderCalicoHeadPop();
      renderRouterPendingBars();
      syncQuotaContext();
      if (view === "calico" && onb.loadState === "ok" && onbPhase() === "ready") {
        try { renderSuper({ force: true }); } catch {}
      }
      const switchedMsg = (sup.router && sup.router.alive && !wasFallback && id !== prevRunningModel)
        ? tx("calico.head.modelSwitchedAuto", "已切至 {name}，本轮空闲后自动无感生效", { name })
        : tx("calico.head.modelSwitched", "已切换模型为 {name}", { name });
      toast(switchedMsg);
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } catch (err) {
      chpModelSaving = null;
      chpPopSig = "";
      renderCalicoHeadPop();
      toast(tx("calico.head.modelSwitchFailed", "模型切换失败，请稍后重试") + "：" + ((err && err.message) || ""), "attn");
    }
  }

  async function chpPickEffort(effort) {
    if (chpEffortSaving !== null) return;
    const next = String(effort || "").trim().toLowerCase();
    if (next === chpResolvedEffort(sup.router)) return;
    chpEffortSaving = next;
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      if (!chpSettingsBase || chpSettingsDirty || chpSettingsDrifted(sup.router)) {
        chpCancelSettingsRefresh();
        const data = await api("/api/super/settings");
        if (data && data.settings && typeof data.settings === "object") {
          chpSyncSettingsBase(data.settings, sup.router);
        }
      }
      chpCancelSettingsRefresh();
      const payload = { ...(chpSettingsBase || {}), router_effort: next };
      const res = await api("/api/super/settings", { body: { settings: payload } });
      if (res?.settings) cacheSettingsData(res, true);
      chpCancelSettingsRefresh();
      chpEffortSaving = null;
      if (res && res.settings && typeof res.settings === "object") {
        chpSyncSettingsBase(res.settings, sup.router);
      } else {
        chpSyncSettingsBase(payload, sup.router);
      }
      const runningEffort = String((sup.router && typeof sup.router.effort === "string" && sup.router.effort) || "").trim().toLowerCase();
      if (sup.router) {
        if (sup.router.alive && next !== runningEffort) {
          // A live router keeps its launch args until the next idle handover.
          sup.router.pending = true;
          chpPendingModelName = "";
        } else if (!sup.router.alive) {
          sup.router.effort = next;
          sup.router.pending = false;
        }
      }
      chpPopSig = "";
      renderCalicoHead();
      renderCalicoHeadPop();
      renderRouterPendingBars();
      syncQuotaContext();
      const label = next ? (EFFORT_LABEL[next] || next) : tx("common.default", "默认");
      toast((sup.router && sup.router.alive)
        ? tx("calico.head.effortSwitchedAuto", "思考强度已设为 {name}，本轮空闲后自动生效", { name: label })
        : tx("calico.head.effortSwitched", "思考强度已设为 {name}", { name: label }));
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } catch (err) {
      chpEffortSaving = null;
      chpPopSig = "";
      renderCalicoHeadPop();
      toast(tx("calico.head.effortSwitchFailed", "思考强度切换失败，请稍后重试") + "：" + ((err && err.message) || ""), "attn");
    }
  }

  function chpHandoverErrText(code, err) {
    switch (code) {
      case "handover_in_progress": return tx("calico.head.handoverErrInProgress", "已经在交接中了");
      case "router_busy": return tx("calico.head.handoverErrBusy", "Calico 还在回复，等这一轮结束再交接");
      case "router_down": return tx("calico.head.handoverErrDown", "Calico 终端还没运行，发一条消息唤醒它");
      case "hub_updating": return tx("calico.head.handoverErrUpdating", "Hub 正在更新，稍后再试");
      default: return tx("calico.head.handoverErrFailed", "交接失败，请稍后重试") + ((err && err.message) ? "：" + err.message : "");
    }
  }

  function pendingApplyHandoverErrText(code, err) {
    switch (code) {
      case "router_busy": return tx("calico.pendingApplyErrBusy", "Calico 正在回复这一轮，等回答结束再点即可交接重启");
      case "handover_in_progress": return tx("calico.pendingApplyErrInProgress", "已经在交接记忆中，完成后会自动用新设置开启新会话");
      case "hub_updating": return tx("calico.head.handoverErrUpdating", "Hub 正在更新，稍后再试");
      default: return tx("calico.pendingApplyErrFailed", "交接重启失败，请稍后重试") + ((err && err.message) ? "：" + err.message : "");
    }
  }

  async function chpManualHandover() {
    if (chpBusy || chpOptimisticHandover) return;
    chpBusy = true;
    chpStartOptimisticHandover();
    chpPopSig = "";
    renderCalicoHead();
    renderCalicoHeadPop();
    renderRouterPendingBars();
    try {
      const res = await api("/api/super/handover", { method: "POST", body: {} });
      if (res && typeof res.pct === "number" && sup.router) sup.router.context = res.pct;
      toast(tx("calico.head.handoverOk", "已开始交接：Calico 正在整理记忆，完成后自动开启新会话"));
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } catch (err) {
      chpClearOptimisticHandover();
      chpPopSig = "";
      renderCalicoHead();
      renderCalicoHeadPop();
      renderRouterPendingBars();
      syncQuotaContext();
      toast(chpHandoverErrText(err && err.code, err), "attn");
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } finally {
      chpBusy = false;
      chpPopSig = "";
      renderCalicoHeadPop();
    }
  }

  function chpEngineErrText(code, err) {
    switch (code) {
      case "invalid_engine": return tx("calico.head.engineErrInvalid", "不支持的引擎");
      case "engine_not_installed": return tx("calico.head.engineErrNotInstalled", "这台机器上没有安装该引擎");
      case "confirm_required": return tx("calico.head.engineErrConfirm", "请先确认切换");
      case "handover_in_progress": return tx("calico.head.handoverErrInProgress", "已经在交接中了");
      case "router_busy": return tx("calico.head.handoverErrBusy", "Calico 还在回复，等这一轮结束再切换");
      case "router_down": return tx("calico.head.handoverErrDown", "Calico 终端还没运行，切换后会直接开启新会话");
      case "hub_updating": return tx("calico.head.handoverErrUpdating", "Hub 正在更新，稍后再试");
      default: return tx("calico.head.engineSwitchFailed", "引擎切换失败，请稍后重试") + ((err && err.message) ? "：" + err.message : "");
    }
  }

  function chpSetEngineMenuOpen(open) {
    const next = !!open;
    if (chpEngineMenuOpen === next) return;
    chpEngineMenuOpen = next;
    chpPopSig = "";
    if (chpOpen) renderCalicoHeadPop();
  }
  function chpToggleEngineMenu() { chpSetEngineMenuOpen(!chpEngineMenuOpen); }

  function chpEngineMenuKey(e) {
    const pop = chpPopEl();
    const dd = e.target && e.target.closest ? e.target.closest("[data-engine-dd]") : null;
    if (!dd || !pop || !pop.contains(dd)) return false;
    const trigger = dd.querySelector("[data-engine-menu-toggle]");
    const opts = Array.from(dd.querySelectorAll("[data-engine-opt]"));
    const onTrigger = !!(e.target.closest && e.target.closest("[data-engine-menu-toggle]"));
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      chpSetEngineMenuOpen(false);
      chpFocusEl(trigger);
      return true;
    }
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (!chpEngineMenuOpen) {
        chpSetEngineMenuOpen(true);
        requestAnimationFrame(() => {
          const menu = chpPopEl() && chpPopEl().querySelector("[data-engine-dd]");
          const rows = menu ? Array.from(menu.querySelectorAll("[data-engine-opt]")) : [];
          chpFocusEl(rows.find((r) => r.getAttribute("aria-selected") === "true") || rows[0]);
        });
        return true;
      }
      const idx = opts.indexOf(document.activeElement);
      const next = idx < 0
        ? (e.key === "ArrowDown" ? 0 : opts.length - 1)
        : (idx + (e.key === "ArrowDown" ? 1 : opts.length - 1)) % opts.length;
      chpFocusEl(opts[next]);
      return true;
    }
    if ((e.key === "Enter" || e.key === " ") && onTrigger) {
      if (e.key === " ") e.preventDefault();
      return false;
    }
    if (e.key === "Home" || e.key === "End") {
      e.preventDefault();
      chpFocusEl(e.key === "Home" ? opts[0] : opts[opts.length - 1]);
      return true;
    }
    return false;
  }

  async function chpChooseEngine(kind, opts = {}) {
    if (chpEngineSaving || chpEngineCanceling || !kind) return;
    const force = !!opts?.refresh;
    const cur = chpCurrentWebKind();
    if (chpMaintOpen) { // the engine's models are behind the list
      setChpMaint(false);
      renderCalicoHeadPop();
    }
    if (kind === cur) {
      if (chpEnginePreview) chpCancelEnginePreview();
      if (chpQueuedSwitch(sup.router)) chpCancelQueuedEngineSwitch();
      return;
    }
    if (chpEnginePreview === kind && !force) return;
    const seq = ++chpPreviewSeq;
    const prevTouched = force && chpPreviewEffortTouched;
    const prevEffort = force ? chpPreviewEffort : "";
    chpEnginePreview = kind;
    chpPreviewInfo = null;
    chpPreviewKind = "";
    chpPreviewModel = "";
    chpPreviewEffort = "";
    chpPreviewEffortTouched = false;
    chpPreviewLoading = true;
    chpPreviewErr = false;
    chpEngineErr = "";
    chpEngineBusyForce = false;
    chpPopSig = "";
    renderCalicoHeadPop();
    const key = chpKindKey(kind);
    try {
      const info = await modelsFor(key, "", { refresh: force });
      // A newer option/cancel action may have superseded this catalog load.
      if (chpEnginePreview !== kind) return;
      if (seq !== chpPreviewSeq) return;
      chpPreviewInfo = info || { models: [], default: "" };
      chpPreviewKind = key;
      chpPreviewModel = (info && info.default) || "";
      const previewEfforts = typeof effortsFor === "function"
        ? effortsFor(chpPreviewInfo, key, chpPreviewModel)
        : [];
      const seedEffort = prevTouched ? prevEffort : chpResolvedEffort(sup.router);
      chpPreviewEffort = chpAlignEffort(seedEffort, previewEfforts);
      chpPreviewEffortTouched = prevTouched;
      chpPreviewErr = !hasModelCatalog(chpPreviewInfo);
    } catch {
      if (chpEnginePreview !== kind) return;
      if (seq !== chpPreviewSeq) return;
      chpPreviewInfo = { models: [], efforts: [] };
      chpPreviewKind = key;
      chpPreviewModel = "";
      chpPreviewEffort = "";
      chpPreviewEffortTouched = false;
      chpPreviewErr = true;
    } finally {
      if (seq === chpPreviewSeq) chpPreviewLoading = false;
    }
    chpPopSig = "";
    renderCalicoHeadPop();
  }

  function chpPickPreviewModel(id) {
    if (chpEngineSaving || !chpEnginePreview) return;
    chpPreviewModel = id || "";
    const previewKey = chpPreviewKind || chpKindKey(chpEnginePreview);
    const previewEfforts = chpPreviewInfo && typeof effortsFor === "function"
      ? effortsFor(chpPreviewInfo, previewKey, chpPreviewModel)
      : [];
    if (previewEfforts.length > 0) {
      const baseEffort = chpPreviewEffortTouched ? chpPreviewEffort : (chpPreviewEffort || chpResolvedEffort(sup.router));
      chpPreviewEffort = chpAlignEffort(baseEffort, previewEfforts);
    }
    chpEngineErr = "";
    chpEngineBusyForce = false;
    chpPopSig = "";
    renderCalicoHeadPop();
  }

  function chpPickPreviewEffort(effort) {
    if (chpEngineSaving || !chpEnginePreview) return;
    const norm = normalizeEffortValue(effort);
    const previewKey = chpPreviewKind || chpKindKey(chpEnginePreview);
    const previewEfforts = chpPreviewInfo && typeof effortsFor === "function"
      ? effortsFor(chpPreviewInfo, previewKey, chpPreviewModel)
      : [];
    if (norm) {
      const hit = previewEfforts.find((c) => normalizeEffortValue(c) === norm);
      if (!hit) return;
      chpPreviewEffort = hit;
    } else {
      chpPreviewEffort = "";
    }
    chpPreviewEffortTouched = true;
    chpEngineErr = "";
    chpEngineBusyForce = false;
    chpPopSig = "";
    renderCalicoHeadPop();
  }

  function chpCancelEnginePreview() {
    if (chpEngineSaving) return;
    chpPreviewSeq++;
    chpEnginePreview = "";
    chpPreviewInfo = null;
    chpPreviewKind = "";
    chpPreviewModel = "";
    chpPreviewEffort = "";
    chpPreviewEffortTouched = false;
    chpPreviewLoading = false;
    chpPreviewErr = false;
    chpEngineErr = "";
    chpEngineBusyForce = false;
    chpPopSig = "";
    renderCalicoHeadPop();
    const pop = chpPopEl();
    chpFocusEl(pop?.querySelector?.("[data-engine-menu-toggle]"));
  }

  function chpApplyEngineSwitchSuccess(res, kind, model, effort, force) {
    const switchedKind = (res && res.kind) || kind;
    // Leave preview mode and drop the old catalog cache; the pop re-renders
    // with the new engine's live model list.
    chpPreviewSeq++;
    chpEnginePreview = "";
    chpPreviewInfo = null;
    chpPreviewKind = "";
    chpPreviewModel = "";
    chpPreviewEffort = "";
    chpPreviewEffortTouched = false;
    chpPreviewLoading = false;
    chpPreviewErr = false;
    chpEngineErr = "";
    chpEngineBusyForce = false;
    chpEngineSaving = false;
    chpEngineCanceling = false;
    chpEngineMenuOpen = false;
    chpModelsInfo = null;
    chpModelsKind = "";
    chpModelsLoading = false;
    chpModelsErr = false;
    chpPopSig = "";
    ensureChpEngines(true);
    const nextEffort = (res && res.settings && typeof res.settings === "object")
      ? normalizeEffortValue(res.settings.router_effort || "")
      : effort;
    if (sup.router) sup.router.pending_switch = null;
    if (res && res.mode === "handover") {
      chpStartOptimisticHandover();
      if (typeof res.pct === "number" && sup.router) sup.router.context = res.pct;
    } else if (sup.router) {
      sup.router.kind = chpKindKey(switchedKind);
      sup.router.quota_kind = "";
      sup.router.model = model;
      sup.router.effort = nextEffort;
      sup.router.pending = res && res.mode === "restart" ? false : !!sup.router.alive;
    }
    if (res && res.settings && typeof res.settings === "object") {
      cacheSettingsData(res, true);
      chpSyncSettingsBase(res.settings, sup.router);
    }
    renderCalicoHead();
    renderCalicoHeadPop();
    renderRouterPendingBars();
    syncQuotaContext();
    ensureChpPopData(chpKindKey(switchedKind), { refreshSettings: false }).then(() => {
      if (chpOpen) { chpPopSig = ""; renderCalicoHeadPop(); }
    }).catch(() => {});
    toast(force && res && res.mode === "restart"
      ? tx("calico.head.engineForceSwitched", "已强制切换到 {engine}，正在直接重启新会话", { engine: chpEngineLabel(switchedKind) })
      : tx("calico.head.engineSwitched", "已切换到 {engine}，记忆自动保留，正在开启新会话", { engine: chpEngineLabel(switchedKind) }));
    api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
  }

  // The head's menu and the settings' button (data-act, 20) alike.
  async function restartCalico() {
    if (!await askUser({ icon: "restart", title: tx("calico.restartConfirm", "重启 Calico？"),
      text: [tx("calico.restartNote", "它会读自己的记忆恢复上下文，排队的消息不会丢。")], ok: tx("calico.restartOk", "重启") })) return;
    try {
      await api("/api/super/router/restart", { method: "POST", body: {} });
      toast(tx("calico.restarting", "Calico 正在重启"));
    } catch (err) { toast(err.message, "attn"); }
  }

  async function chpConfirmEngineSwitch(opts = {}) {
    if (chpEngineSaving || chpEngineCanceling || !chpEnginePreview) return;
    const kind = chpEnginePreview;
    const model = chpPreviewModel || "";
    const previewKey = chpPreviewKind || chpKindKey(kind);
    const previewEfforts = chpPreviewInfo && typeof effortsFor === "function"
      ? effortsFor(chpPreviewInfo, previewKey, model)
      : [];
    const effort = chpAlignEffort(chpPreviewEffort, previewEfforts);
    const explicitDefault = chpPreviewEffortTouched && previewEfforts.length > 0 && effort === "";
    const force = !!(opts && opts.force);
    chpEngineSaving = true;
    chpEngineErr = "";
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      chpCancelSettingsRefresh();
      const body = { kind, model, effort, confirm: true };
      if (explicitDefault) body.effort_explicit = true;
      if (force) body.force = true;
      const res = await api("/api/super/router/engine", {
        method: "POST",
        body,
      });
      chpCancelSettingsRefresh();
      if (res && (res.queued || res.mode === "queued")) {
        const ps = (res.pending_switch && typeof res.pending_switch === "object")
          ? res.pending_switch
          : { kind, label: chpEngineLabel(kind), model, effort, effort_explicit: explicitDefault };
        chpPreviewSeq++;
        chpEnginePreview = "";
        chpPreviewInfo = null;
        chpPreviewKind = "";
        chpPreviewModel = "";
        chpPreviewEffort = "";
        chpPreviewEffortTouched = false;
        chpPreviewLoading = false;
        chpPreviewErr = false;
        chpEngineErr = "";
        chpEngineBusyForce = false;
        chpEngineSaving = false;
        chpEngineMenuOpen = false;
        if (sup.router) sup.router.pending_switch = ps;
        if (res.settings && typeof res.settings === "object") {
          cacheSettingsData(res, true);
          chpSyncSettingsBase(res.settings, sup.router);
        }
        chpPopSig = "";
        renderCalicoHead();
        renderCalicoHeadPop();
        renderRouterPendingBars();
        toast(tx("calico.head.engineQueuedToast", "已排队，本轮结束后自动切换到 {target}", { target: chpQueuedSwitchTarget(ps, sup.router) }));
        api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
        return;
      }
      if (res && res.mode === "canceled") {
        chpPreviewSeq++;
        chpEnginePreview = "";
        chpPreviewInfo = null;
        chpPreviewKind = "";
        chpPreviewModel = "";
        chpPreviewEffort = "";
        chpPreviewEffortTouched = false;
        chpPreviewLoading = false;
        chpPreviewErr = false;
        chpEngineErr = "";
        chpEngineBusyForce = false;
        chpEngineSaving = false;
        chpEngineMenuOpen = false;
        if (sup.router) sup.router.pending_switch = null;
        chpPopSig = "";
        renderCalicoHead();
        renderCalicoHeadPop();
        renderRouterPendingBars();
        toast(tx("calico.head.engineQueueCanceled", "已取消排队的引擎切换"));
        api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
        return;
      }
      chpApplyEngineSwitchSuccess(res, kind, model, effort, force);
    } catch (err) {
      chpEngineSaving = false;
      chpEngineBusyForce = !!(err && err.code === "router_busy");
      chpEngineErr = chpEngineErrText(err && err.code, err);
      chpPopSig = "";
      renderCalicoHeadPop();
      if (chpEngineBusyForce && chpOpen) {
        chpFocusEl(chpPopEl()?.querySelector?.("[data-engine-confirm]"));
      }
      toast(chpEngineErr, "attn");
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    }
  }

  async function chpCancelQueuedEngineSwitch() {
    if (chpEngineCanceling || chpEngineSaving) return;
    chpEngineCanceling = true;
    chpEngineErr = "";
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      const res = await api("/api/super/router/engine/cancel", {
        method: "POST",
        body: {},
      });
      chpEngineCanceling = false;
      chpEngineErr = "";
      if (sup.router) sup.router.pending_switch = null;
      if (res && res.settings && typeof res.settings === "object") {
        cacheSettingsData(res, true);
        chpSyncSettingsBase(res.settings, sup.router);
      }
      chpPopSig = "";
      renderCalicoHead();
      renderCalicoHeadPop();
      renderRouterPendingBars();
      toast(tx("calico.head.engineQueueCanceled", "已取消排队的引擎切换"));
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } catch (err) {
      chpEngineCanceling = false;
      chpEngineErr = tx("calico.head.engineQueueCancelFailed", "取消排队失败，请稍后重试") + ((err && err.message) ? "：" + err.message : "");
      chpPopSig = "";
      renderCalicoHeadPop();
      toast(chpEngineErr, "attn");
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    }
  }

  async function chpForceQueuedEngineSwitch() {
    if (chpEngineSaving || chpEngineCanceling) return;
    const ps = chpQueuedSwitch(sup.router);
    if (!ps) return;
    const kind = ps.kind;
    const model = ps.model || "";
    const effort = normalizeEffortValue(ps.effort || "");
    const explicitDefault = !!ps.effort_explicit && effort === "";
    chpEngineSaving = true;
    chpEngineErr = "";
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      chpCancelSettingsRefresh();
      const body = { kind, model, effort, confirm: true, force: true };
      if (explicitDefault) body.effort_explicit = true;
      const res = await api("/api/super/router/engine", {
        method: "POST",
        body,
      });
      chpCancelSettingsRefresh();
      chpApplyEngineSwitchSuccess(res, kind, model, effort, true);
    } catch (err) {
      chpEngineSaving = false;
      chpEngineErr = chpEngineErrText(err && err.code, err);
      chpPopSig = "";
      renderCalicoHeadPop();
      toast(chpEngineErr, "attn");
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    }
  }

  async function chpRestorePrimary() {
    if (chpRestoringPrimary) return;
    chpRestoringPrimary = true;
    chpPopSig = "";
    renderCalicoHeadPop();
    try {
      const res = await api("/api/super/router/recover", {
        method: "POST",
        body: { restore_primary: true },
      });
      chpRestoringPrimary = false;
      chpModelsInfo = null;
      chpModelsKind = "";
      chpModelsLoading = false;
      chpModelsErr = false;
      chpEnginesLoaded = false;
      chpPopSig = "";
      if (sup.router) {
        sup.router.fallback_active = false;
        if (res && res.kind) {
          sup.router.kind = chpKindKey(res.kind);
          sup.router.quota_kind = "";
        }
        if (res && typeof res.model === "string") sup.router.model = res.model;
        if (res && res.mode === "handover") chpStartOptimisticHandover();
      }
      if (res && res.settings && typeof res.settings === "object") {
        chpSyncSettingsBase(res.settings, sup.router);
      }
      renderCalicoHead();
      renderCalicoHeadPop();
      renderRouterPendingBars();
      syncQuotaContext();
      const lbl = (res && res.label) || chpEngineLabel((res && res.kind) || chpCurrentWebKind());
      toast(tx("calico.head.fallbackRestored", "已切回主模型 {name}，正在开启新会话", { name: lbl }));
      api("/api/super").then((d) => applyLiveSuper(d)).catch(() => {});
    } catch (err) {
      chpRestoringPrimary = false;
      chpPopSig = "";
      renderCalicoHeadPop();
      toast(err?.message || tx("calico.quotaSwitchFailed", "切换失败，请稍后重试"), "attn");
    }
  }

  function initCalicoHeadPop() {
    if (chpInitBound) return;
    const btn = chpBtnEl(), pop = chpPopEl();
    if (!btn || !pop) return;
    chpInitBound = true;

    const openPop = () => {
      chpOpen = true;
      chpLastReposW = window.innerWidth || 0;
      resetChpPopPos(pop);
      btn.setAttribute("aria-expanded", "true");
      try { closeCalicoMenus(); } catch {}
      try { if (superSearchOpen && typeof closeSuperSearchFn === "function") closeSuperSearchFn(false); } catch {}
      const known = autoCache?.settings?.data?.settings;
      if (known && !chpSettingsLoaded) {
        chpSyncSettingsBase(known);
        chpSettingsDirty = true; // shown now, read again below and before any save
      }
      const data = ensureChpPopData(chpCurrentKind());
      renderCalicoHead();
      renderCalicoHeadPop();
      if (pop.classList.contains("chp-fallback-open") || !supportsChpNativeAnchor()) positionChpPopJS();
      const shown = chpResolvedCheckedModel();
      requestAnimationFrame(chpFocusInsidePop);
      data.then(() => {
        if (!chpOpen) return;
        renderCalicoHeadPop();
        chpFocusInsidePop(chpResolvedCheckedModel() !== shown);
      }).catch(() => {});
      ensureChpEngines().catch(() => {});
      requestAnimationFrame(clipClampIfNeeded);
      setTimeout(clipClampIfNeeded, 260);
    };

    pop.addEventListener("beforetoggle", (e) => {
      const opening = e && e.newState === "open";
      if (opening) openPop();
      else { chpOpen = false; btn.setAttribute("aria-expanded", "false"); }
    });
    pop.addEventListener("toggle", (e) => {
      const open = !!(e && e.newState === "open");
      chpOpen = open;
      btn.setAttribute("aria-expanded", open ? "true" : "false");
      if (!open) {
        resetChpPopPos(pop);
        pop.classList.remove("chp-fallback-open");
        chpEngineMenuOpen = false;
        setChpMaint(false);
      }
    });
    pop.addEventListener("keydown", (e) => {
      if (chpEngineMenuKey(e)) return;
      if (e.key === "Escape") {
        e.stopPropagation();
        closeCalicoHeadPop();
        chpFocusEl(btn);
        return;
      }
      if (chpMaintOpen || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
      const rows = $$('[role="radio"]', pop);
      if (!rows.length) return;
      const idx = rows.indexOf(document.activeElement);
      const next = idx < 0 ? 0 : (idx + (e.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length;
      e.preventDefault();
      chpFocusEl(rows[next]);
      rows[next].click();
    });

    window.addEventListener("resize", queueChpReposition, { passive: true });
    window.addEventListener("scroll", (e) => {
      if (chpOpen && e.target?.contains?.(btn)) queueChpReposition(); // what scrolls beside it moves neither
    }, { passive: true, capture: true });
    window.addEventListener("calico:lang", () => {
      chpSig = "";
      chpPopSig = "";
      renderCalicoHead();
      if (chpOpen) renderCalicoHeadPop();
    });

    if (!hasNativePopover) {
      // Progressive-enhancement path for engines without the Popover API.
      btn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        if (chpPopShown(pop)) { closeCalicoHeadPop(); return; }
        pop.hidden = false;
        pop.classList.add("chp-fallback-open");
        openPop();
      });
      document.addEventListener("click", (e) => {
        if (!chpOpen || !e.target || !e.target.closest) return;
        if (e.target.closest("#calico-head-pop") || e.target.closest("#calico-head-btn")) return;
        closeCalicoHeadPop();
      });
      document.addEventListener("keydown", (e) => {
        if (e.key === "Escape" && chpOpen) {
          e.preventDefault();
          closeCalicoHeadPop();
          try { btn.focus(); } catch {}
        }
      });
    }

    document.addEventListener("click", (e) => {
      if (!e.target || !e.target.closest) return;
      if (chpEngineMenuOpen && !e.target.closest("[data-engine-dd]")) {
        chpEngineMenuOpen = false;
        chpPopSig = "";
        queueMicrotask(() => { if (chpOpen) renderCalicoHeadPop(); });
      }
      const engToggle = e.target.closest("[data-engine-menu-toggle]");
      if (engToggle && pop.contains(engToggle)) { chpToggleEngineMenu(); return; }
      const engOpt = e.target.closest("[data-engine-opt]");
      if (engOpt && pop.contains(engOpt)) {
        chpSetEngineMenuOpen(false);
        chpChooseEngine(engOpt.dataset.engineOpt || "");
        return;
      }
      const previewModel = e.target.closest("[data-preview-model]");
      if (previewModel && pop.contains(previewModel)) { chpPickPreviewModel(previewModel.dataset.previewModel || ""); return; }
      const previewEff = e.target.closest("[data-preview-effort]");
      if (previewEff && pop.contains(previewEff) && !previewEff.disabled) { chpPickPreviewEffort(previewEff.dataset.previewEffort || ""); return; }
      const engCancel = e.target.closest("[data-engine-cancel]");
      if (engCancel && pop.contains(engCancel) && !engCancel.disabled) { chpCancelEnginePreview(); return; }
      const engConfirm = e.target.closest("[data-engine-confirm]");
      if (engConfirm && pop.contains(engConfirm) && !engConfirm.disabled) {
        chpConfirmEngineSwitch({ force: engConfirm.dataset?.engineForce === "1" || chpEngineBusyForce });
        return;
      }
      const engQueueCancel = e.target.closest("[data-engine-queue-cancel]");
      if (engQueueCancel && pop.contains(engQueueCancel) && !engQueueCancel.disabled) {
        chpCancelQueuedEngineSwitch();
        return;
      }
      const engQueueForce = e.target.closest("[data-engine-queue-force]");
      if (engQueueForce && pop.contains(engQueueForce) && !engQueueForce.disabled) {
        chpForceQueuedEngineSwitch();
        return;
      }
      const retryModels = e.target.closest("[data-models-retry]");
      if (retryModels && pop.contains(retryModels)) {
        if (chpEnginePreview) {
          chpChooseEngine(chpEnginePreview, { refresh: true });
        } else {
          ensureChpPopData(chpCurrentKind(), { refresh: true }).then(() => {
            if (chpOpen) { chpPopSig = ""; renderCalicoHeadPop(); chpFocusInsidePop(true); }
          }).catch(() => {});
        }
        return;
      }
      const restoreBtn = e.target.closest("[data-restore-primary]");
      if (restoreBtn && pop.contains(restoreBtn) && !restoreBtn.disabled) { chpRestorePrimary(); return; }
      const pickEff = e.target.closest("[data-pick-effort]");
      if (pickEff && pop.contains(pickEff)) { chpPickEffort(pickEff.dataset.pickEffort || ""); return; }
      const pick = e.target.closest("[data-pick-model]");
      if (pick && pop.contains(pick)) { chpPickModel(pick.dataset.pickModel || ""); return; }
      const ho = e.target.closest("[data-handover-btn]");
      if (ho && pop.contains(ho) && !ho.disabled) { chpManualHandover(); return; }
      const maintBtn = e.target.closest("[data-chp-maint]");
      if (maintBtn && pop.contains(maintBtn) && !maintBtn.disabled) {
        const mAct = maintBtn.dataset.chpMaint;
        if (mAct === "update-cancel") {
          if (typeof cancelQueuedUpdate === "function") cancelQueuedUpdate();
          return;
        }
        closeCalicoHeadPop();
        if (mAct === "update") {
          if (typeof runUpdateAll === "function") runUpdateAll();
          return;
        }
        if (mAct === "quota") { openQuota(); return; }
        if (mAct === "router-open") {
          const p = paneOf(ROUTER);
          if (p) location.hash = "#/p/" + encodeURIComponent(p); else toast(tx("calico.asleepHint", "Calico 还在休眠；发一条消息就会唤醒它"));
          return;
        }
        if (mAct === "router-restart") { restartCalico(); return; }
        if (mAct === "pause") {
          fetchSettingsCached().then((data) => {
            const cur = (data || {}).settings || {};
            return api("/api/super/settings", { body: { settings: { ...cur, paused: !cur.paused } } }).then((res) => {
              cacheSettingsData(res, true);
              toast(cur.paused ? tx("calico.resumedToast", "已恢复投递") : tx("calico.pausedToast", "已暂停投递"));
            });
          }).catch((err) => toast(err.message, "attn"));
          return;
        }
        if (mAct === "open-prefs") {
          location.hash = "#/prefs";
          return;
        }
      }
    });
    pop.addEventListener("toggle", (e) => {
      if (e.target && e.target.classList?.contains?.("chp-maint-fold")) {
        setChpMaint(!!e.target.open);
      }
    }, true);
    // Opening the other top-right surfaces must dismiss the head pop first.
    document.addEventListener("click", (e) => {
      if (e.target && e.target.closest && e.target.closest("#super-search-btn")) {
        closeCalicoHeadPop();
      }
    }, true);
  }
  initCalicoHeadPop();

